package com.ldq.rdp.tunnel

import com.ldq.rdp.data.ProfileRepository
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.PortForwardDirection
import com.ldq.rdp.model.PortForwardRule
import com.ldq.rdp.model.RelayPoolEntry
import com.ldq.rdp.model.RelayPoolState
import com.ldq.rdp.model.RelayServerEntry
import com.ldq.rdp.model.SessionProtocol
import com.ldq.rdp.model.TransportMode
import com.ldq.rdp.model.bindProfileToRelayPool
import com.ldq.rdp.model.bootstrapRelayPoolFromProfiles
import com.ldq.rdp.model.matchRelayPoolIdsForProfile
import com.ldq.rdp.model.propagateRelayPoolToProfiles
import com.ldq.rdp.model.syncPairedRelaysIntoPool
import com.ldq.rdp.rdp.ConnectionStats
import com.ldq.rdp.rdp.resolveQuickTransportSwitch
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class TunnelClientManagerTest {
  @Test
  fun resolvesDefaultP2PAndRelayConfigurationsIncludingCertPinning() {
    val defaultProfile = ConnectionProfile(
      name = "PC",
      host = "203.0.113.10",
      tunnelServer = "",
      tunnelPort = 34880,
      tunnelRoom = "win-pc",
      tunnelToken = "tok-1",
      peerCertFingerprint = "AABBCCDD00112233445566778899AABBCCDDEEFF00112233445566778899AABB",
    )
    assertEquals(TransportMode.P2P_FIRST, defaultProfile.transportMode)

    val p2pCfg = TunnelClientManager.resolveEndpointConfig(defaultProfile, "/data/user/0/com.ldq.rdp/files/ldq-tunnel")
    assertEquals("203.0.113.10", p2pCfg.serverHost)
    assertEquals(34880, p2pCfg.serverPort)
    assertEquals("win-pc", p2pCfg.room)
    assertEquals("p2p", p2pCfg.mode)
    assertTrue(p2pCfg.allowRelayFallback)
    assertEquals("AABBCCDD00112233445566778899AABBCCDDEEFF00112233445566778899AABB", p2pCfg.peerFingerprint)

    val relayCfg = TunnelClientManager.resolveEndpointConfig(
      defaultProfile.copy(
        transportMode = TransportMode.RELAY_ONLY,
        tunnelServer = "relay.example.com",
        tunnelServerToken = "srv-tok-9",
      ),
      "/tmp/id",
    )
    assertEquals("relay.example.com", relayCfg.serverHost)
    assertEquals("relay", relayCfg.mode)
    assertFalse(relayCfg.allowRelayFallback)
    assertEquals("srv-tok-9", relayCfg.serverToken)

    val json = TunnelClientManager.buildStartConfigJson(relayCfg)
    assertTrue(json.contains("\"mode\":\"relay\""))
    assertTrue(json.contains("\"allowRelayFallback\":false"))
    assertTrue(json.contains("\"serverToken\":\"srv-tok-9\""))
    assertTrue(json.contains("\"identityDir\":\"/tmp/id\""))
    assertTrue(json.contains("\"peerFingerprint\":\"AABBCCDD"))
  }

  @Test
  fun buildsAndParsesPairHostRequestsAndResponses() {
    val req = TunnelClientManager.buildPairRequestJson(
      identityDir = "/data/user/0/com.ldq.rdp/files/ldq-tunnel",
      deviceName = "Xiaomi Pad",
      pinCode = "K7M3P9WQ2R",
      serverHost = "203.0.113.10",
      serverPort = 34880,
      timeoutMs = 15000,
    )
    assertTrue(req.contains("\"deviceName\":\"Xiaomi Pad\""))
    assertTrue(req.contains("\"pinCode\":\"K7M3P9WQ2R\""))
    assertTrue(req.contains("\"serverHost\":\"203.0.113.10\""))
    assertTrue(req.contains("\"serverPort\":34880"))

    val fp = "0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF"
    val bridge = object : TunnelBridge {
      override fun isAvailable(): Boolean = true
      override fun getLoadError(): String? = null
      override fun getLocalFingerprintJson(identityDir: String): String = """{"ok":true,"fingerprint":"$fp"}"""
      override fun pairHostJson(requestJson: String): String =
        """{"ok":true,"hostName":"Workstation","hostFingerprint":"$fp","localFingerprint":"$fp","serverHost":"203.0.113.10","serverPort":34880,"room":"win-pc-9","token":"room-tok","serverToken":"srv-tok","targetPort":3389,"streamPort":34882}"""
      override fun startJson(configJson: String): String = "{}"
      override fun getStatusJson(handle: Long): String = "{}"
      override fun stop(handle: Long) = Unit
    }

    val paired = TunnelClientManager(bridge).pairHost(
      identityDir = "/tmp/id",
      deviceName = "Tab",
      qrUri = "ldq://pair?v=1&s=203.0.113.10:34880",
    ).getOrThrow()

    assertEquals("Workstation", paired.hostName)
    assertEquals(fp, paired.hostFingerprint)
    assertEquals("203.0.113.10", paired.serverHost)
    assertEquals(34880, paired.serverPort)
    assertEquals("win-pc-9", paired.room)
    assertEquals("room-tok", paired.token)
    assertEquals("srv-tok", paired.serverToken)
    assertEquals(34882, paired.streamPort)

    val failed = TunnelClientManager.parsePairResponse("""{"ok":false,"error":"配对码错误"}""")
    assertTrue(failed.isFailure)
    assertTrue(failed.exceptionOrNull()?.message?.contains("配对码错误") == true)
  }

  @Test
  fun mergesPairedHostIntoDefaultOrExistingProfilePreservingSettings() {
    val fp = "AABBCCDD00112233445566778899AABBCCDDEEFF00112233445566778899AABB"
    val placeholder = ConnectionProfile(
      id = "default-win",
      name = "主力 Windows 台式机",
      host = "203.0.113.10",
      width = 2560,
      height = 1600,
      streamFps = 90,
      tunnelServer = "203.0.113.10",
      tunnelRoom = "win-pc",
    )
    val paired = PairHostResult(
      hostName = "WORK-PC",
      hostFingerprint = fp.lowercase(),
      localFingerprint = fp,
      serverHost = "203.0.113.10",
      serverPort = 34880,
      room = "room-99",
      token = "room-tok",
      serverToken = "srv-tok",
      targetPort = 3389,
      streamPort = 34882,
    )

    val merged = ProfileRepository.mergePairedProfile(listOf(placeholder), paired)
    assertEquals(1, merged.size)
    assertEquals("WORK-PC", merged[0].name)
    assertEquals(SessionProtocol.DIRECT_STREAM, merged[0].sessionProtocol)
    assertEquals(2560, merged[0].width)
    assertEquals(90, merged[0].streamFps)
    assertEquals("room-99", merged[0].tunnelRoom)
    assertEquals("room-tok", merged[0].tunnelToken)
    assertEquals("srv-tok", merged[0].tunnelServerToken)
    assertEquals(fp, merged[0].peerCertFingerprint)

    // Re-pairing the same host keeps user's custom profile name.
    val renamed = merged[0].copy(name = "卧室主机")
    val rePaired = ProfileRepository.mergePairedProfile(listOf(renamed), paired.copy(token = "room-tok-2"))
    assertEquals(1, rePaired.size)
    assertEquals("卧室主机", rePaired[0].name)
    assertEquals("room-tok-2", rePaired[0].tunnelToken)

    // Newly paired host uses the Android device's native landscape resolution automatically
    // and keeps direct-RDP host clean instead of mirroring tunnelServer.
    val fresh = ProfileRepository.mergePairedProfile(
      emptyList(),
      paired,
      nativeResolution = 3088 to 1440,
    )
    assertEquals(1, fresh.size)
    assertEquals("", fresh[0].host)
    assertEquals(3088, fresh[0].width)
    assertEquals(1440, fresh[0].height)

    assertFalse(TransportMode.availableFor(SessionProtocol.DIRECT_STREAM).contains(TransportMode.DIRECT_TCP))
    assertTrue(TransportMode.availableFor(SessionProtocol.RDP).contains(TransportMode.DIRECT_TCP))
    assertTrue(
      ConnectionProfile.isDirectTargetMirroringTunnelServer(
        host = "203.0.113.10:34880",
        tunnelServer = "203.0.113.10:34880,[2001:db8::1]:34880",
        tunnelPort = 34880,
      )
    )
    assertFalse(
      ConnectionProfile.isDirectTargetMirroringTunnelServer(
        host = "192.168.1.50",
        tunnelServer = "203.0.113.10:34880",
        tunnelPort = 34880,
      )
    )
  }

  @Test
  fun parsesStartStatusFingerprintResponsesAndMergesStats() {
    val fp = TunnelClientManager.parseFingerprintResponse(
      """{"ok":true,"fingerprint":"0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF"}"""
    ).getOrThrow()
    assertEquals("0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF", fp)
    assertEquals("012345...ABCDEF", TunnelClientManager.shortFingerprint(fp))

    val startRes = TunnelClientManager.parseStartResponse(
      """{"ok":true,"handle":7,"localPort":45123,"localStreamPort":45124,"mode":"p2p","modeLabel":"UDP P2P","remoteAddr":"198.51.100.62:2115","observedPublic":"198.51.100.51:56764","peerPublic":"198.51.100.62:2115","localFingerprint":"$fp","peerFingerprint":"$fp"}"""
    ).getOrThrow()
    assertEquals(7L, startRes.handle)
    assertEquals(45123, startRes.localPort)
    assertEquals(45124, startRes.localStreamPort)
    assertEquals("UDP P2P", startRes.modeLabel)
    assertEquals(fp, startRes.peerFingerprint)

    val status = TunnelClientManager.parseStatusJson(
      """{"connected":true,"mode":"p2p","modeLabel":"UDP P2P","localPort":45123,"localStreamPort":45124,"remoteAddr":"198.51.100.62:2115","peerFingerprint":"$fp","rttMs":48.2,"minRttMs":41.0,"jitterMs":4.5,"lossPercent":0.25,"hostLossPercent":14.5,"hostCwndKB":8,"hostCapKbps":3200,"suggestRelay":true}"""
    )!!
    assertEquals(45124, status.localStreamPort)
    assertEquals(14.5, status.hostLossPercent, 0.01)
    assertEquals(8, status.hostCwndKB)
    assertEquals(3200L, status.hostCapKbps)
    assertTrue(status.suggestRelay)
    val merged = ConnectionStats(
      rttMs = 0.2,
      rxBytesPerSec = 1_000_000L,
      fps = 60,
      codecLabel = "AVC420",
    ).withTunnelStatus(status)

    assertEquals(48.2, merged.rttMs, 0.01)
    assertEquals(41.0, merged.minRttMs, 0.01)
    assertEquals(4.5, merged.jitterMs, 0.01)
    assertEquals(14.5, merged.packetLossPercent, 0.001)
    assertEquals(3200L, merged.serverBandwidthKbps)
    assertEquals("UDP P2P", merged.transportLabel)
    assertEquals("p2p", merged.activeTunnelMode)
    assertEquals("198.51.100.62:2115", merged.tunnelRemoteAddr)
    assertEquals("012345...ABCDEF", merged.peerFingerprintShort)
    assertEquals(1_000_000L, merged.rxBytesPerSec)
    assertEquals(60, merged.fps)
  }

  @Test
  fun resolvesQuickTransportSwitchLabelFromActiveChannelAndProfile() {
    val p2pProfile = ConnectionProfile(name = "PC", host = "203.0.113.10", transportMode = TransportMode.P2P_FIRST)
    val relayProfile = p2pProfile.copy(transportMode = TransportMode.RELAY_ONLY)

    val p2pSwitch = resolveQuickTransportSwitch(
      p2pProfile,
      ConnectionStats(transportLabel = "UDP P2P", activeTunnelMode = "p2p"),
    )
    assertEquals(TransportMode.RELAY_ONLY, p2pSwitch.targetMode)
    assertEquals("切至中继", p2pSwitch.label)

    val autoRelaySwitch = resolveQuickTransportSwitch(
      p2pProfile,
      ConnectionStats(transportLabel = "Relay v4 (自动)", activeTunnelMode = "relay"),
    )
    assertEquals(TransportMode.P2P_FIRST, autoRelaySwitch.targetMode)
    assertEquals("切回 P2P", autoRelaySwitch.label)

    val manualRelaySwitch = resolveQuickTransportSwitch(
      relayProfile,
      ConnectionStats(transportLabel = "Relay v4", activeTunnelMode = "relay"),
    )
    assertEquals(TransportMode.P2P_FIRST, manualRelaySwitch.targetMode)
    assertEquals("切至 P2P", manualRelaySwitch.label)
  }

  @Test
  fun parsesDualStackArraysRouteSuggestionsAndMergesServerAddrs() {
    val fp = "0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF"
    val cfg = TunnelClientManager.resolveEndpointConfig(
      ConnectionProfile(
        name = "DualPC",
        host = "203.0.113.10",
        tunnelServer = "203.0.113.10:34880,[2001:db8:1234::1]:34880",
        tunnelRoom = "win-pc",
        tunnelToken = "tok",
        peerCertFingerprint = fp,
      ),
      identityDir = "/tmp/id",
      preferredRoute = "p2p-v6",
    )
    val startReqJson = TunnelClientManager.buildStartConfigJson(cfg)
    assertTrue(startReqJson.contains("\"preferredRoute\":\"p2p-v6\""))
    assertTrue(startReqJson.contains("[2001:db8:1234::1]:34880"))

    val pairJson = """
      {"ok":true,"hostName":"DualHost","hostFingerprint":"$fp","localFingerprint":"$fp","serverHost":"203.0.113.10","serverPort":34880,"serverAddrs":["203.0.113.10:34880","[2001:db8:1234::1]:34880"],"room":"win-pc","token":"tok","targetPort":3389,"streamPort":34882}
    """.trimIndent()
    val paired = TunnelClientManager.parsePairResponse(pairJson).getOrThrow()
    assertEquals(listOf("203.0.113.10:34880", "[2001:db8:1234::1]:34880"), paired.serverAddrs)
    val mergedProfiles = ProfileRepository.mergePairedProfile(emptyList(), paired)
    assertEquals("203.0.113.10,[2001:db8:1234::1]:34880", mergedProfiles[0].tunnelServer)

    assertEquals(
      "203.0.113.10,[2001:db8::9]:34880",
      TunnelClientManager.mergeServerAddrLists("203.0.113.10", listOf("203.0.113.10:34880", "[2001:db8::9]:34880"), 34880),
    )

    val startRespJson = """
      {"ok":true,"handle":9,"localPort":41001,"localStreamPort":41002,"mode":"p2p","modeLabel":"P2P v6","activeRoute":"p2p-v6","activeFamily":"v6","remoteAddr":"[2001:db8::2]:50000","serverAddrs":["203.0.113.10:34880","[2001:db8:1234::1]:34880"],"peerFingerprint":"$fp"}
    """.trimIndent()
    val startRes = TunnelClientManager.parseStartResponse(startRespJson).getOrThrow()
    assertEquals("p2p-v6", startRes.activeRoute)
    assertEquals("v6", startRes.activeFamily)
    assertEquals(2, startRes.serverAddrs.size)

    val statusJson = """
      {"connected":true,"mode":"relay","modeLabel":"Relay v4","activeRoute":"relay-v4","activeFamily":"v4","localPort":41001,"remoteAddr":"203.0.113.10:34880","serverAddrs":["203.0.113.10:34880","[2001:db8:1234::1]:34880"],"rttMs":64.0,"jitterMs":3.0,"lossPercent":0.0,"suggestSwitch":true,"recommendedRoute":"p2p-v6","recommendedAddr":"[2001:db8::2]:50000","switchReason":"发现更优线路 P2P v6","candidateStats":[{"kind":"p2p-v6","label":"P2P v6","addr":"[2001:db8::2]:50000","reachable":true,"rttMs":28.5,"jitterMs":1.2,"lossPct":0.0,"score":32.3},{"kind":"relay-v4","label":"Relay v4","addr":"203.0.113.10:34880","reachable":true,"rttMs":64.0,"jitterMs":3.0,"lossPct":0.0,"score":97.0}]}
    """.trimIndent()
    val status = TunnelClientManager.parseStatusJson(statusJson)!!
    assertTrue(status.suggestSwitch)
    assertEquals("p2p-v6", status.recommendedRoute)
    assertEquals(2, status.candidateStats.size)
    val mergedStats = ConnectionStats(fps = 60, codecLabel = "HEVC").withTunnelStatus(status)
    assertEquals("relay-v4", mergedStats.activeRoute)
    assertEquals("v4", mergedStats.activeFamily)
    assertTrue(
      mergedStats.routeCandidatesSummary.contains("P2P v6 · 2001:db8::2 29ms") ||
        mergedStats.routeCandidatesSummary.contains("P2P v6 · 2001:db8::2 28ms"),
    )
  }

  @Test
  fun enforcesAutoSwitchRelayPreferenceAndOptionBRttGuard() {
    val p2pProfile = ConnectionProfile(
      name = "ARM-Host",
      host = "203.0.113.10",
      transportMode = TransportMode.P2P_FIRST,
      autoSwitchRelay = true,
    )
    assertTrue(TunnelClientManager.buildStartConfigJson(TunnelClientManager.resolveEndpointConfig(p2pProfile)).contains("\"autoSwitchRelay\":true"))
    val lockedP2pCfg = TunnelClientManager.resolveEndpointConfig(p2pProfile.copy(autoSwitchRelay = false))
    assertFalse(lockedP2pCfg.allowRelayFallback)
    assertFalse(lockedP2pCfg.autoSwitchRelay)
    assertEquals("p2p", lockedP2pCfg.mode)
    assertTrue(TunnelClientManager.buildStartConfigJson(lockedP2pCfg).contains("\"autoSwitchRelay\":false"))

    val manualRelayOverrideCfg = TunnelClientManager.resolveEndpointConfig(
      p2pProfile.copy(autoSwitchRelay = false),
      preferredRoute = "relay-v4",
    )
    assertEquals("relay", manualRelayOverrideCfg.mode)
    assertTrue(manualRelayOverrideCfg.allowRelayFallback)

    // 1. 90ms P2P must NEVER auto-switch onto 205ms relay even if tunnel suggests it.
    val slowRelaySnap = TunnelStatusSnapshot(
      connected = true,
      mode = "p2p",
      activeRoute = "p2p-v4",
      rttMs = 90.0,
      suggestRelay = true,
      suggestSwitch = true,
      recommendedRoute = "relay-v4",
      candidateStats = listOf(
        RouteQualitySnapshot(kind = "p2p-v4", reachable = true, rttMs = 90.0),
        RouteQualitySnapshot(kind = "relay-v4", reachable = true, rttMs = 205.0),
      ),
    )
    assertNull(TunnelClientManager.resolveAutoSwitchTarget(slowRelaySnap, p2pProfile))

    // 2. Fast relay (e.g. 95ms) is allowed when autoSwitchRelay=true, but blocked when autoSwitchRelay=false.
    val fastRelaySnap = slowRelaySnap.copy(
      candidateStats = listOf(
        RouteQualitySnapshot(kind = "p2p-v4", reachable = true, rttMs = 90.0),
        RouteQualitySnapshot(kind = "relay-v4", reachable = true, rttMs = 95.0),
      ),
    )
    assertEquals("relay-v4", TunnelClientManager.resolveAutoSwitchTarget(fastRelaySnap, p2pProfile))
    assertNull(TunnelClientManager.resolveAutoSwitchTarget(fastRelaySnap, p2pProfile.copy(autoSwitchRelay = false)))

    // 3. Direct dual-stack switch (p2p-v4 -> p2p-v6) still works when autoSwitchRelay=false.
    val dualStackSnap = TunnelStatusSnapshot(
      connected = true,
      mode = "p2p",
      activeRoute = "p2p-v4",
      rttMs = 90.0,
      suggestSwitch = true,
      recommendedRoute = "p2p-v6",
      candidateStats = listOf(
        RouteQualitySnapshot(kind = "p2p-v4", reachable = true, rttMs = 90.0),
        RouteQualitySnapshot(kind = "p2p-v6", reachable = true, rttMs = 45.0),
      ),
    )
    assertEquals("p2p-v6", TunnelClientManager.resolveAutoSwitchTarget(dualStackSnap, p2pProfile.copy(autoSwitchRelay = false)))

    // 4. Failover route selection after disconnect must stay on P2P when autoSwitchRelay=false.
    val relayRecommendedSnap = TunnelStatusSnapshot(
      connected = false,
      mode = "p2p",
      activeRoute = "p2p-v4",
      recommendedRoute = "relay-v4",
      recommendedAddr = "203.0.113.10:34880",
      candidateStats = listOf(
        RouteQualitySnapshot(kind = "relay-v4", addr = "203.0.113.10:34880", reachable = true, rttMs = 40.0),
      ),
    )
    val lockedFailover = com.ldq.rdp.rdp.DirectStreamEngine.selectFailoverRouteTarget(
      profile = p2pProfile.copy(autoSwitchRelay = false),
      tunnelSnap = relayRecommendedSnap,
      currentPreferredRoute = "",
      currentPreferredAddr = "",
      forceSwitchAltRelay = false,
      clearPinnedWhenUnavailable = false,
    )
    assertEquals("", lockedFailover.route)
  }

  @Test
  fun resolvesMultiNodeSameKindRelaySwitchingAndExactAddrSelection() {
    val nodeA = "203.0.113.10:34880"
    val nodeB = "198.51.100.22:34880"

    val relayProfile = ConnectionProfile(
      name = "MultiRelay",
      host = "relay1.example.com",
      tunnelServer = "relay1.example.com:34880,relay2.example.com:34880",
      transportMode = TransportMode.RELAY_ONLY,
    )
    val cfg = TunnelClientManager.resolveEndpointConfig(
      relayProfile,
      identityDir = "/tmp/id",
      preferredRoute = "relay-v4",
      preferredAddr = nodeB,
    )
    val startReq = TunnelClientManager.buildStartConfigJson(cfg)
    assertTrue(startReq.contains("\"preferredRoute\":\"relay-v4\""))
    assertTrue(startReq.contains("\"preferredAddr\":\"$nodeB\""))

    val startResp = TunnelClientManager.parseStartResponse(
      """{"ok":true,"handle":12,"localPort":42001,"localStreamPort":42002,"mode":"relay","modeLabel":"Relay v4","activeRoute":"relay-v4","activeAddr":"$nodeA","activeFamily":"v4","remoteAddr":"$nodeA"}""",
    ).getOrThrow()
    assertEquals(nodeA, startResp.activeAddr)

    // RELAY_ONLY must allow auto-switching between Node A and Node B even though both share kind="relay-v4".
    val multiRelaySnap = TunnelStatusSnapshot(
      connected = true,
      mode = "relay",
      activeRoute = "relay-v4",
      activeAddr = nodeA,
      remoteAddr = nodeA,
      rttMs = 135.0,
      suggestSwitch = true,
      recommendedRoute = "relay-v4",
      recommendedAddr = nodeB,
      candidateStats = listOf(
        RouteQualitySnapshot(kind = "relay-v4", label = "Relay v4", addr = nodeA, reachable = true, rttMs = 135.0, score = 163.5),
        RouteQualitySnapshot(kind = "relay-v4", label = "Relay v4", addr = nodeB, reachable = true, rttMs = 48.0, score = 76.5),
      ),
    )
    val target = TunnelClientManager.resolveAutoSwitchRouteTarget(multiRelaySnap, relayProfile)
    assertEquals(RouteSwitchTarget("relay-v4", nodeB), target)

    val mergedStats = ConnectionStats().withTunnelStatus(multiRelaySnap)
    assertEquals(nodeA, mergedStats.activeAddr)
    assertTrue(mergedStats.routeCandidatesSummary.contains("203.0.113.10"))
    assertTrue(mergedStats.routeCandidatesSummary.contains("198.51.100.22"))
    assertFalse(mergedStats.routeCandidatesSummary.contains(":34880"))

    // Already on nodeB -> must NOT trigger redundant self-switch.
    val alreadyOnB = multiRelaySnap.copy(activeAddr = nodeB, remoteAddr = nodeB)
    assertNull(TunnelClientManager.resolveAutoSwitchRouteTarget(alreadyOnB, relayProfile))

    // P2P -> Relay Option B RTT guard matches exact (kind, addr) when two relay-v4 nodes exist.
    val p2pProfile = relayProfile.copy(transportMode = TransportMode.P2P_FIRST, autoSwitchRelay = true)
    val p2pMixedRelays = TunnelStatusSnapshot(
      connected = true,
      mode = "p2p",
      activeRoute = "p2p-v4",
      rttMs = 90.0,
      suggestRelay = true,
      suggestSwitch = true,
      recommendedRoute = "relay-v4",
      recommendedAddr = nodeB,
      candidateStats = listOf(
        RouteQualitySnapshot(kind = "relay-v4", addr = nodeA, reachable = true, rttMs = 210.0),
        RouteQualitySnapshot(kind = "relay-v4", addr = nodeB, reachable = true, rttMs = 92.0),
      ),
    )
    assertEquals(RouteSwitchTarget("relay-v4", nodeB), TunnelClientManager.resolveAutoSwitchRouteTarget(p2pMixedRelays, p2pProfile))
    assertNull(
      TunnelClientManager.resolveAutoSwitchRouteTarget(
        p2pMixedRelays.copy(recommendedAddr = nodeA),
        p2pProfile,
      ),
    )
  }

  @Test
  fun probesHostStatusesAndFetchesWallpaperThumbnails() {
    val sampleJpg = byteArrayOf(0xFF.toByte(), 0xD8.toByte(), 0xFF.toByte(), 0xE0.toByte(), 0x01, 0x02)
    val sampleB64 = java.util.Base64.getEncoder().encodeToString(sampleJpg)
    val bridge = object : TunnelBridge {
      override fun isAvailable(): Boolean = true
      override fun getLoadError(): String? = null
      override fun getLocalFingerprintJson(identityDir: String): String = """{"ok":true}"""
      override fun probeHostsJson(requestJson: String): String {
        assertTrue(requestJson.contains("\"room\":\"studio-a\""))
        assertTrue(requestJson.contains("\"transportMode\":\"DIRECT_TCP\""))
        return """{"ok":true,"results":[{"profileId":"p1","online":true,"latencyMs":18,"hostLastSeenMs":1200,"hostName":"WORK-WIN","wallpaperHash":"abc12345","peerFingerprint":"FP1"},{"profileId":"p2","online":false,"error":"timeout"}]}"""
      }
      override fun fetchWallpaperJson(requestJson: String): String {
        assertTrue(requestJson.contains("\"knownHash\":\"\""))
        assertTrue(requestJson.contains("\"timeoutMs\":9000"))
        return """{"ok":true,"unchanged":false,"hash":"abc12345","wallpaperBase64":"$sampleB64"}"""
      }
      override fun fetchSessionWallpaperJson(handle: Long, knownHash: String): String {
        return """{"ok":true,"unchanged":true,"hash":"abc12345"}"""
      }
      override fun startJson(configJson: String): String = "{}"
      override fun getStatusJson(handle: Long): String = "{}"
      override fun stop(handle: Long) = Unit
    }

    val p1 = ConnectionProfile(
      id = "p1",
      name = "Studio PC",
      host = "",
      transportMode = TransportMode.P2P_FIRST,
      tunnelServer = "203.0.113.10",
      tunnelPort = 34880,
      tunnelRoom = "studio-a",
      tunnelToken = "tok",
    )
    val p2 = ConnectionProfile(
      id = "p2",
      name = "LAN RDP",
      host = "192.168.1.50",
      port = 3389,
      transportMode = TransportMode.DIRECT_TCP,
    )

    val mgr = TunnelClientManager(bridge)
    val statusMap = mgr.probeHosts(listOf(p1, p2), "/tmp/id").getOrThrow()
    assertEquals(2, statusMap.size)
    assertTrue(statusMap["p1"]!!.probed)
    assertTrue(statusMap["p1"]!!.online)
    assertEquals(18L, statusMap["p1"]!!.latencyMs)
    assertEquals("abc12345", statusMap["p1"]!!.wallpaperHash)
    assertTrue(statusMap["p2"]!!.probed)
    assertFalse(statusMap["p2"]!!.online)

    val fetched = mgr.fetchWallpaper(p1, "/tmp/id", "").getOrThrow()
    assertFalse(fetched.unchanged)
    assertEquals("abc12345", fetched.hash)
    assertTrue(fetched.jpegBytes.contentEquals(sampleJpg))

    val unchanged = mgr.fetchSessionWallpaper(9L, "abc12345").getOrThrow()
    assertTrue(unchanged.unchanged)
    assertEquals("abc12345", unchanged.hash)
    assertEquals(0, unchanged.jpegBytes.size)
  }

  @Test
  fun allowsRelayFreeLanStartAndWallpaperFetchForPairedP2PProfilesWhileBlockingRelayOnly() {
    var capturedStartJson = ""
    var capturedWallpaperJson = ""
    val sampleJpg = byteArrayOf(0xFF.toByte(), 0xD8.toByte(), 0xFF.toByte(), 0xE0.toByte(), 0x09)
    val sampleB64 = java.util.Base64.getEncoder().encodeToString(sampleJpg)
    val bridge = object : TunnelBridge {
      override fun isAvailable(): Boolean = true
      override fun getLoadError(): String? = null
      override fun getLocalFingerprintJson(identityDir: String): String = """{"ok":true}"""
      override fun startJson(configJson: String): String {
        capturedStartJson = configJson
        return """{"ok":true,"handle":42,"localPort":43001,"localStreamPort":43002,"mode":"p2p","modeLabel":"LAN v4","activeRoute":"lan-v4","activeAddr":"192.168.1.10:54321","activeFamily":"v4","remoteAddr":"192.168.1.10:54321","observedPublic":"lan-direct","peerPublic":"192.168.1.10:54321"}"""
      }
      override fun fetchWallpaperJson(requestJson: String): String {
        capturedWallpaperJson = requestJson
        return """{"ok":true,"unchanged":false,"hash":"lan-wp-1","wallpaperBase64":"$sampleB64"}"""
      }
      override fun getStatusJson(handle: Long): String = "{}"
      override fun stop(handle: Long) = Unit
    }

    val lanOnlyP2P = ConnectionProfile(
      id = "lan-host",
      name = "LAN PC",
      host = "",
      tunnelServer = "",
      tunnelRoom = "home-pc",
      tunnelToken = "lan-room-secret",
      transportMode = TransportMode.P2P_FIRST,
    )
    val mgr = TunnelClientManager(bridge)

    val startRes = mgr.start(lanOnlyP2P, "/tmp/id").getOrThrow()
    assertEquals("lan-v4", startRes.activeRoute)
    assertEquals("lan-direct", startRes.observedPublic)
    assertTrue(capturedStartJson.contains("\"serverHost\":\"\""))
    assertTrue(capturedStartJson.contains("\"mode\":\"p2p\""))

    val wpRes = mgr.fetchWallpaper(lanOnlyP2P, "/tmp/id", "").getOrThrow()
    assertEquals("lan-wp-1", wpRes.hash)
    assertTrue(capturedWallpaperJson.contains("\"serverHost\":\"\""))

    // RELAY_ONLY or untokenized profiles still reject blank serverHost cleanly.
    val relayWithoutServer = lanOnlyP2P.copy(transportMode = TransportMode.RELAY_ONLY)
    assertTrue(mgr.start(relayWithoutServer, "/tmp/id").isFailure)
    assertTrue(mgr.fetchWallpaper(relayWithoutServer, "/tmp/id", "").isFailure)
    val noTokenP2P = lanOnlyP2P.copy(tunnelToken = "")
    assertTrue(mgr.start(noTokenP2P, "/tmp/id").isFailure)
  }

  @Test
  fun parsesHostUpdatingStatusSnapshotFlags() {
    val snap = TunnelClientManager.parseStatusJson(
      """{"connected":false,"hostUpdating":true,"hostUpdatingReason":"host_updating","mode":"relay"}""",
    )!!
    assertFalse(snap.connected)
    assertTrue(snap.hostUpdating)
    assertEquals("host_updating", snap.hostUpdatingReason)
  }

  @Test
  fun resolvedRelayServersKeepsExplicitPerServerSecretsAndMigratesLegacyFields() {
    val explicit = ConnectionProfile(
      id = "hetero",
      name = "Hetero",
      host = "",
      tunnelRoom = "room-x",
      tunnelToken = "room-secret-must-not-copy",
      tunnelServerToken = "legacy-secret-ignored",
      tunnelServer = "relay1.example.com:34880,relay2.example.com:34880",
      relayServers = listOf(
        RelayServerEntry("relay1.example.com:34880", "tok-1"),
        RelayServerEntry("relay2.example.com:34880", ""),
      ),
    )
    val resolved = explicit.resolvedRelayServers()
    assertEquals(2, resolved.size)
    assertEquals("tok-1", resolved[0].token)
    assertEquals("", resolved[1].token)

    val legacy = ConnectionProfile(
      id = "legacy",
      name = "Legacy",
      host = "",
      tunnelServer = "old1.example.com, [2001:db8::1]",
      tunnelPort = 35000,
      tunnelRoom = "old-room",
      tunnelToken = "old-room-tok",
      tunnelServerToken = "old-srv-tok",
    )
    val legacyResolved = legacy.resolvedRelayServers()
    assertEquals(2, legacyResolved.size)
    assertEquals("old1.example.com:35000", legacyResolved[0].addr)
    assertEquals("old-srv-tok", legacyResolved[0].token)
    assertEquals("[2001:db8::1]:35000", legacyResolved[1].addr)
    assertEquals("old-srv-tok", legacyResolved[1].token)

    assertTrue(
      ConnectionProfile.isDirectTargetMirroringTunnelServer(
        host = "relay2.example.com",
        tunnelServer = "",
        tunnelPort = 34880,
        relayServers = resolved,
      )
    )
  }

  @Test
  fun tunnelClientManagerSerializesAndParsesHeterogeneousRelayServersAndReconciles() {
    var capturedStart = ""
    var capturedProbe = ""
    var capturedWallpaper = ""
    var capturedExtend = ""
    val sampleB64 = java.util.Base64.getEncoder().encodeToString(byteArrayOf(0xFF.toByte(), 0xD8.toByte(), 0xFF.toByte()))
    val bridge = object : TunnelBridge {
      override fun isAvailable(): Boolean = true
      override fun getLoadError(): String? = null
      override fun getLocalFingerprintJson(identityDir: String): String = """{"ok":true}"""
      override fun startJson(configJson: String): String {
        capturedStart = configJson
        return """{"ok":true,"handle":7,"localPort":41001,"localStreamPort":41002,"mode":"relay","modeLabel":"Relay","activeRoute":"relay-v4","activeAddr":"relay1.example.com:34880","relayServers":[{"addr":"relay1.example.com:34880","token":"tok-1"},{"addr":"relay2.example.com:34880","token":""}]}"""
      }
      override fun probeHostsJson(requestJson: String): String {
        capturedProbe = requestJson
        return """{"ok":true,"results":[]}"""
      }
      override fun fetchWallpaperJson(requestJson: String): String {
        capturedWallpaper = requestJson
        return """{"ok":true,"unchanged":false,"hash":"wp-h","wallpaperBase64":"$sampleB64"}"""
      }
      override fun startExtendStandbyJson(cfgJson: String): String {
        capturedExtend = cfgJson
        return """{"ok":true,"handle":88}"""
      }
      override fun getStatusJson(handle: Long): String =
        """{"connected":true,"mode":"relay","relayServers":[{"addr":"relay1.example.com:34880","token":"tok-1"},{"addr":"relay2.example.com:34880","token":""}]}"""
      override fun stop(handle: Long) = Unit
    }

    val prof = ConnectionProfile(
      id = "p-hetero",
      name = "Work PC",
      host = "",
      tunnelServer = "relay1.example.com:34880,relay2.example.com:34880",
      tunnelRoom = "work-room",
      tunnelToken = "room-pass",
      relayServers = listOf(
        RelayServerEntry("relay1.example.com:34880", "tok-1"),
        RelayServerEntry("relay2.example.com:34880", ""),
      ),
    )
    val mgr = TunnelClientManager(bridge)
    val startRes = mgr.start(prof, "/tmp/id").getOrThrow()
    assertEquals(2, startRes.relayServers.size)
    assertEquals("tok-1", startRes.relayServers[0].token)
    assertEquals("", startRes.relayServers[1].token)

    val expectedFrag = """"relayServers":[{"addr":"relay1.example.com:34880","token":"tok-1"},{"addr":"relay2.example.com:34880","token":""}]"""
    assertTrue("start missing relayServers: $capturedStart", capturedStart.contains(expectedFrag))
    mgr.probeHosts(listOf(prof), "/tmp/id").getOrThrow()
    assertTrue("probe missing relayServers: $capturedProbe", capturedProbe.contains(expectedFrag))
    mgr.fetchWallpaper(prof, "/tmp/id").getOrThrow()
    assertTrue("wallpaper missing relayServers: $capturedWallpaper", capturedWallpaper.contains(expectedFrag))
    mgr.startExtendStandby("/tmp/id", "Phone", 2400, 1080, listOf(prof))
    assertTrue("extend missing relayServers: $capturedExtend", capturedExtend.contains(expectedFrag))

    val fp = "0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF"
    val parsedPair = TunnelClientManager.parsePairResponse(
      """{"ok":true,"hostName":"H","hostFingerprint":"$fp","localFingerprint":"$fp","room":"r","token":"rt","serverHost":"relay1:34880","relayServers":[{"addr":"relay1:34880","token":"t1"},{"addr":"relay2:34880","token":""}]}"""
    ).getOrThrow()
    val mergedPaired = ProfileRepository.mergePairedProfile(emptyList(), parsedPair)
    assertEquals(1, mergedPaired.size)
    assertEquals(listOf(RelayServerEntry("relay1:34880", "t1"), RelayServerEntry("relay2:34880", "")), mergedPaired[0].relayServers)
    assertEquals("", mergedPaired[0].tunnelServerToken)

    val snap = mgr.getStatus(7L)!!
    assertEquals(listOf(RelayServerEntry("relay1.example.com:34880", "tok-1"), RelayServerEntry("relay2.example.com:34880", "")), snap.relayServers)

    val reconciled = TunnelClientManager.reconcileRelayServerEntriesFromAddressList(
      addressList = "relay2.example.com:34880,relay3.example.com:34880",
      existing = prof.resolvedRelayServers(),
      defaultPort = 34880,
    )
    assertEquals(
      listOf(
        RelayServerEntry("relay2.example.com:34880", ""),
        RelayServerEntry("relay3.example.com:34880", ""),
      ),
      reconciled,
    )
  }

  @Test
  fun globalRelayPoolBootstrapsSynchronizesPairingAndPropagatesUpdates() {
    val legacyProfile = ConnectionProfile(
      id = "dev-1",
      name = "Work PC",
      host = "",
      tunnelRoom = "work",
      tunnelToken = "room-tok",
      tunnelServer = "relay-gz2.example.com:34880",
      relayServers = listOf(RelayServerEntry("relay-gz2.example.com:34880", "gz-tok")),
    )
    val (bootstrappedPool, bootstrappedProfiles) = bootstrapRelayPoolFromProfiles(
      existingPool = RelayPoolState(),
      profiles = listOf(legacyProfile),
    )
    assertTrue(bootstrappedPool.bootstrappedFromV1)
    assertEquals(1, bootstrappedPool.entries.size)
    assertEquals("relay-gz2", bootstrappedPool.entries[0].name)
    assertEquals(listOf(bootstrappedPool.entries[0].id), bootstrappedProfiles[0].relayPoolIds)
    assertEquals(listOf(bootstrappedPool.entries[0].id), bootstrappedPool.defaultPairIds)

    // Rename node to a custom user label & pair another host that uses the same relay + one brand new open relay.
    val renamedPool = bootstrappedPool.copy(
      entries = listOf(bootstrappedPool.entries[0].copy(name = "广州移动")),
    )
    val (syncedPool, matchedIds) = syncPairedRelaysIntoPool(
      existingPool = renamedPool,
      pairedEntries = listOf(
        RelayServerEntry("relay-gz2.example.com:34880", "gz-tok-rotated", name = "对端旧名"),
        RelayServerEntry("relay-hk3.example.com:34880", ""),
        RelayServerEntry("p2p-1.example.com:34880", "p2p-tok", name = "LDQ免费P2P节点-1"),
      ),
      sourceHostName = "HK-PC",
    )
    assertEquals(3, syncedPool.entries.size)
    assertEquals(3, matchedIds.size)
    assertEquals("广州移动", syncedPool.entries[0].name)
    assertEquals("gz-tok-rotated", syncedPool.entries[0].token)
    assertEquals("relay-hk3", syncedPool.entries[1].name)
    assertEquals("", syncedPool.entries[1].token)
    assertEquals("LDQ免费P2P节点-1", syncedPool.entries[2].name)
    assertEquals("p2p-tok", syncedPool.entries[2].token)

    // Bind profile via IDs -> expands RelayServers + TunnelServer; updating pool entry propagates to profile.
    val bound = bindProfileToRelayPool(
      bootstrappedProfiles[0],
      listOf(syncedPool.entries[0].id, syncedPool.entries[1].id, syncedPool.entries[2].id),
      syncedPool.entries,
    )
    assertEquals("relay-gz2.example.com:34880,relay-hk3.example.com:34880,p2p-1.example.com:34880", bound.tunnelServer)
    assertEquals(
      listOf(
        RelayServerEntry("relay-gz2.example.com:34880", "gz-tok-rotated", name = "广州移动"),
        RelayServerEntry("relay-hk3.example.com:34880", "", name = "relay-hk3"),
        RelayServerEntry("p2p-1.example.com:34880", "p2p-tok", name = "LDQ免费P2P节点-1"),
      ),
      bound.relayServers,
    )
    assertEquals(
      listOf(syncedPool.entries[0].id, syncedPool.entries[1].id, syncedPool.entries[2].id),
      matchRelayPoolIdsForProfile(bound, syncedPool.entries),
    )

    val editedPool: List<RelayPoolEntry> = listOf(
      syncedPool.entries[0].copy(addr = "gz-new.example.com:34880", token = "new-gz-tok"),
      syncedPool.entries[1],
      syncedPool.entries[2],
    )
    val propagated = propagateRelayPoolToProfiles(editedPool, listOf(bound))
    assertEquals("gz-new.example.com:34880,relay-hk3.example.com:34880,p2p-1.example.com:34880", propagated[0].tunnelServer)
    assertEquals("new-gz-tok", propagated[0].relayServers[0].token)
    assertEquals("LDQ免费P2P节点-1", propagated[0].relayServers[2].name)

    // Verify JSON pair response parsing retains relay label names.
    val fp = "0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF"
    val parsedNamedPair = TunnelClientManager.parsePairResponse(
      """{"ok":true,"hostName":"PC","hostFingerprint":"$fp","room":"r1","token":"t1","relayServers":[{"name":"节点-GZ","addr":"relay-gz2.example.com:34880","token":"gz-tok"}]}""",
    ).getOrThrow()
    assertEquals(1, parsedNamedPair.relayServers.size)
    assertEquals("节点-GZ", parsedNamedPair.relayServers[0].name)
  }

  @Test
  fun p2pOnlyServerRelayDisabledParsingAndSwitchGuard() {
    val rawStatus = """
      {
        "connected": true,
        "mode": "p2p",
        "modeLabel": "UDP P2P IPv4",
        "activeRoute": "p2p-v4",
        "activeAddr": "198.51.100.2:50000",
        "rttMs": 22.0,
        "suggestSwitch": true,
        "suggestRelay": true,
        "recommendedRoute": "relay-v4",
        "recommendedAddr": "203.0.113.10:34880",
        "relayDisabled": true,
        "candidateStats": [
          {"kind":"p2p-v4","label":"P2P v4","addr":"198.51.100.2:50000","reachable":true,"rttMs":22.0},
          {"kind":"relay-v4","label":"中继 IPv4","nodeName":"LDQ免费P2P节点-1","addr":"203.0.113.10:34880","reachable":false,"relayDisabled":true,"rttMs":0.0}
        ]
      }
    """.trimIndent()
    val snap = TunnelClientManager.parseStatusJson(rawStatus)
      ?: throw AssertionError("expected parsed status")
    assertTrue(snap.relayDisabled)
    assertEquals(2, snap.candidateStats.size)
    assertEquals("LDQ免费P2P节点-1", snap.candidateStats[1].nodeName)
    assertTrue(snap.candidateStats[1].relayDisabled)
    assertTrue(TunnelClientManager.isSessionRelayDisabled(snap))
    assertTrue(TunnelClientManager.isRouteRelayDisabled(snap, "relay-v4", "203.0.113.10:34880"))
    assertTrue(TunnelClientManager.shouldBlockSwitchToRelay(snap, isLiveSession = true))
    assertFalse(TunnelClientManager.shouldBlockSwitchToRelay(snap, isLiveSession = false))

    val profile = ConnectionProfile(
      id = "p2p-only",
      name = "Work PC",
      host = "",
      tunnelServer = "203.0.113.10:34880",
      tunnelToken = "tok",
      transportMode = TransportMode.P2P_FIRST,
      autoSwitchRelay = true,
    )
    assertEquals(null, TunnelClientManager.resolveAutoSwitchRouteTarget(snap, profile))
    assertEquals(
      "当前节点仅提供P2P打洞直连远控，暂不提供中继服务",
      TunnelClientManager.ERR_RELAY_DISABLED_BY_SERVER,
    )

    val stats = com.ldq.rdp.rdp.ConnectionStats().withTunnelStatus(snap)
    assertTrue(stats.relayDisabled)

    // Mixed pool: one P2P-only node and one full relay -> session can still relay on full node.
    val mixedSnap = snap.copy(
      relayDisabled = false,
      candidateStats = listOf(
        RouteQualitySnapshot(kind = "p2p-v4", addr = "198.51.100.2:50000", reachable = true, rttMs = 80.0),
        RouteQualitySnapshot(kind = "relay-v4", addr = "203.0.113.10:34880", reachable = false, relayDisabled = true),
        RouteQualitySnapshot(kind = "relay-v4", addr = "203.0.113.20:34880", reachable = true, relayDisabled = false, rttMs = 42.0),
      ),
      recommendedAddr = "203.0.113.20:34880",
    )
    assertFalse(TunnelClientManager.isSessionRelayDisabled(mixedSnap))
    assertTrue(TunnelClientManager.isRouteRelayDisabled(mixedSnap, "relay-v4", "203.0.113.10:34880"))
    assertFalse(TunnelClientManager.isRouteRelayDisabled(mixedSnap, "relay-v4", "203.0.113.20:34880"))
    val autoTarget = TunnelClientManager.resolveAutoSwitchRouteTarget(mixedSnap, profile)
    assertEquals(RouteSwitchTarget("relay-v4", "203.0.113.20:34880"), autoTarget)
  }

  @Test
  fun mergePairedProfileKeepsStrictRelayServersWithoutMergingExtraServerAddrs() {
    val fp = "FEDCBA9876543210FEDCBA9876543210FEDCBA9876543210FEDCBA9876543210"
    val pairJson = """
      {
        "ok": true,
        "hostName": "StrictV4Host",
        "hostFingerprint": "$fp",
        "localFingerprint": "$fp",
        "serverHost": "198.51.100.10",
        "serverPort": 34880,
        "serverAddrs": ["198.51.100.10:34880", "[2001:db8::99]:34880"],
        "relayServers": [
          {"name": "仅IPv4节点", "addr": "198.51.100.10:34880", "token": "tok-v4"}
        ],
        "room": "strict-v4",
        "token": "room-tok",
        "targetPort": 3389,
        "streamPort": 34890
      }
    """.trimIndent()
    val paired = TunnelClientManager.parsePairResponse(pairJson).getOrThrow()
    val merged = ProfileRepository.mergePairedProfile(emptyList(), paired)
    assertEquals(1, merged.size)
    assertEquals("198.51.100.10:34880", merged[0].tunnelServer)
    assertEquals(
      listOf(RelayServerEntry(addr = "198.51.100.10:34880", token = "tok-v4", name = "仅IPv4节点")),
      merged[0].relayServers,
    )
  }

  @Test
  fun buildPairRequestJsonIncludesDeviceType() {
    val tabletJson = TunnelClientManager.buildPairRequestJson(
      identityDir = "/data/user/0/com.ldq.rdp/files/ldq-tunnel",
      deviceName = "samsung SM-X800",
      pinCode = "ABCDE12345",
      deviceType = "tablet",
    )
    assertTrue(tabletJson.contains(""""deviceType":"tablet""""))

    val phoneJson = TunnelClientManager.buildPairRequestJson(
      identityDir = "/data/user/0/com.ldq.rdp/files/ldq-tunnel",
      deviceName = "samsung SM-S9080",
      pinCode = "ABCDE12345",
      deviceType = "mobile",
    )
    assertTrue(phoneJson.contains(""""deviceType":"mobile""""))
  }

  @Test
  fun parseProbeResponsePreservesProbeRoute() {
    val raw = """
      {
        "ok": true,
        "results": [
          {"profileId": "lan-1", "online": true, "latencyMs": 7, "probeRoute": "lan"},
          {"profileId": "p2p-1", "online": true, "latencyMs": 0, "probeRoute": "p2p"},
          {"profileId": "rel-1", "online": true, "latencyMs": 145, "probeRoute": "relay"}
        ]
      }
    """.trimIndent()
    val parsed = TunnelClientManager.parseProbeResponse(raw).getOrThrow()
    assertEquals("lan", parsed["lan-1"]?.probeRoute)
    assertEquals(7L, parsed["lan-1"]?.latencyMs)
    assertEquals("p2p", parsed["p2p-1"]?.probeRoute)
    assertEquals(0L, parsed["p2p-1"]?.latencyMs)
    assertEquals("relay", parsed["rel-1"]?.probeRoute)
    assertEquals(145L, parsed["rel-1"]?.latencyMs)

    val macProbeRaw = """
      {
        "ok": true,
        "results": [
          {"profileId": "mac-1", "online": true, "latencyMs": 19, "probeRoute": "p2p", "hostOs": "darwin"}
        ]
      }
    """.trimIndent()
    val macParsed = TunnelClientManager.parseProbeResponse(macProbeRaw).getOrThrow()
    assertEquals("darwin", macParsed["mac-1"]?.hostOs)

    val fp = "1111111111111111111111111111111111111111111111111111111111111111"
    val macPair = TunnelClientManager.parsePairResponse(
      """{"ok":true,"hostFingerprint":"$fp","room":"mac-studio","token":"t","hostOs":"macOS"}"""
    ).getOrThrow()
    assertEquals("darwin", macPair.hostOs)
  }

  @Test
  fun portForwardsStartConfigStatusParsingAndLiveBridgeUpdate() {
    val rules = listOf(
      PortForwardRule(
        id = "f1",
        name = "Web",
        direction = PortForwardDirection.FORWARD,
        enabled = true,
        localPort = 18080,
        remotePort = 8080,
      ),
      PortForwardRule(
        id = "r1",
        name = "LocalDbg",
        direction = PortForwardDirection.REVERSE,
        enabled = true,
        localPort = 9222,
        remotePort = 19222,
      ),
    )
    val profile = ConnectionProfile(
      id = "pf-pc",
      name = "PF PC",
      host = "",
      tunnelServer = "203.0.113.10:34880",
      tunnelToken = "tok",
      transportMode = TransportMode.P2P_FIRST,
      portForwards = rules,
    )
    val epCfg = TunnelClientManager.resolveEndpointConfig(profile, "/tmp/id")
    assertEquals(2, epCfg.portForwards.size)
    val startJson = TunnelClientManager.buildStartConfigJson(epCfg)
    assertTrue(startJson.contains(""""portForwards":["""))
    assertTrue(startJson.contains(""""direction":"forward""""))
    assertTrue(startJson.contains(""""direction":"reverse""""))
    assertTrue(startJson.contains(""""remotePort":19222"""))

    val rawStatus = """
      {
        "connected": true,
        "mode": "p2p",
        "modeLabel": "UDP P2P IPv4",
        "reverseForwardUnsupported": true,
        "portForwardStatuses": [
          {"ruleId":"f1","direction":"forward","enabled":true,"active":true,"localPort":18080,"remotePort":8080,"activeConns":3,"bytesTx":512,"bytesRx":2048,"error":""}
        ]
      }
    """.trimIndent()
    val snap = TunnelClientManager.parseStatusJson(rawStatus)
      ?: throw AssertionError("expected parsed status")
    assertTrue(snap.reverseForwardUnsupported)
    assertEquals(1, snap.portForwardStatuses.size)
    assertEquals(3, snap.portForwardStatuses[0].activeConns)
    assertEquals(2048L, snap.portForwardStatuses[0].bytesRx)

    val stats = ConnectionStats().withTunnelStatus(snap)
    assertTrue(stats.reverseForwardUnsupported)
    assertEquals(1, stats.portForwardStatuses.size)
    assertTrue(stats.portForwardStatuses[0].active)

    var capturedHandle = 0L
    var capturedJson = ""
    val fakeBridge = object : TunnelBridge {
      override fun isAvailable(): Boolean = true
      override fun getLoadError(): String? = null
      override fun getLocalFingerprintJson(identityDir: String): String = """{"ok":true,"fingerprint":"AA"}"""
      override fun startJson(configJson: String): String = """{"ok":false}"""
      override fun getStatusJson(handle: Long): String = "{}"
      override fun setPortForwardsJson(handle: Long, rulesJson: String): String {
        capturedHandle = handle
        capturedJson = rulesJson
        return """{"ok":true,"statuses":[{"ruleId":"f1","direction":"forward","enabled":true,"active":true,"localPort":18080,"remotePort":8080,"activeConns":0,"bytesTx":0,"bytesRx":0,"error":""}]}"""
      }
      override fun stop(handle: Long) = Unit
    }
    val mgr = TunnelClientManager(bridge = fakeBridge, wifiHintJsonProvider = { "{}" })

    val badRes = mgr.setPortForwards(
      77L,
      listOf(PortForwardRule(id = "bad", direction = PortForwardDirection.REVERSE, enabled = true, localPort = 9000, remotePort = 3389)),
    )
    assertTrue(badRes.isFailure)
    assertEquals(0L, capturedHandle)

    val okRes = mgr.setPortForwards(77L, rules).getOrThrow()
    assertEquals(77L, capturedHandle)
    assertTrue(capturedJson.contains(""""localPort":18080"""))
    assertEquals(1, okRes.size)
    assertTrue(okRes[0].active)
  }

  @Test
  fun enforcesAggressivePunchConfigAndAllowsRelayToP2PUpgrade() {
    val baseProfile = ConnectionProfile(
      name = "Aggressive-PC",
      host = "203.0.113.10",
      tunnelServer = "203.0.113.10:34880",
      tunnelToken = "tok",
      transportMode = TransportMode.P2P_FIRST,
      autoSwitchRelay = false,
    )
    assertTrue(baseProfile.aggressivePunch)
    val defaultEnabledCfg = TunnelClientManager.resolveEndpointConfig(baseProfile, "/tmp/id")
    assertTrue(defaultEnabledCfg.aggressivePunch)
    assertTrue(TunnelClientManager.buildStartConfigJson(defaultEnabledCfg).contains("\"aggressivePunch\":true"))

    val disabledProfile = baseProfile.copy(aggressivePunch = false)
    val defCfg = TunnelClientManager.resolveEndpointConfig(disabledProfile, "/tmp/id")
    assertFalse(defCfg.aggressivePunch)
    assertTrue(TunnelClientManager.buildStartConfigJson(defCfg).contains("\"aggressivePunch\":false"))

    val aggProfile = baseProfile.copy(punchStrengthUpdatedAtMs = 1730000001234L)
    val aggP2pCfg = TunnelClientManager.resolveEndpointConfig(aggProfile, "/tmp/id")
    assertTrue(aggP2pCfg.aggressivePunch)
    assertEquals(1730000001234L, aggP2pCfg.punchStrengthUpdatedAtMs)
    val aggStartJson = TunnelClientManager.buildStartConfigJson(aggP2pCfg)
    assertTrue(aggStartJson.contains("\"aggressivePunch\":true"))
    assertTrue(aggStartJson.contains("\"punchStrengthUpdatedAtMs\":1730000001234"))
    val parsedPolicySnap = TunnelClientManager.parseStatusJson(
      """{"connected":true,"punchStrength":"gentle","punchStrengthUpdatedAtMs":1730000005678}""",
    )
    assertEquals("gentle", parsedPolicySnap?.punchStrength)
    assertEquals(1730000005678L, parsedPolicySnap?.punchStrengthUpdatedAtMs)
    val sigReqJson = TunnelClientManager.buildSyncPunchStrengthJson(aggP2pCfg, "gentle", 1730000009999L)
    assertTrue(sigReqJson.contains("\"punchStrength\":\"gentle\""))
    assertTrue(sigReqJson.contains("\"updatedAtMs\":1730000009999"))
    val sigResp = TunnelClientManager.parseSyncPunchStrengthResponse(
      """{"ok":true,"punchStrength":"aggressive","updatedAtMs":1730000012345}""",
    ).getOrThrow()
    assertEquals("aggressive" to 1730000012345L, sigResp)

    val aggRelayOnlyCfg = TunnelClientManager.resolveEndpointConfig(
      aggProfile.copy(transportMode = TransportMode.RELAY_ONLY),
      "/tmp/id",
    )
    assertFalse(aggRelayOnlyCfg.aggressivePunch)
    assertTrue(TunnelClientManager.buildStartConfigJson(aggRelayOnlyCfg).contains("\"aggressivePunch\":false"))

    val aggExplicitRelayCfg = TunnelClientManager.resolveEndpointConfig(
      aggProfile,
      "/tmp/id",
      preferredRoute = "relay-v4",
    )
    assertFalse(aggExplicitRelayCfg.aggressivePunch)

    val relayToP2pSnap = TunnelStatusSnapshot(
      connected = true,
      mode = "relay",
      activeRoute = "relay-v4",
      activeAddr = "203.0.113.10:34880",
      rttMs = 80.0,
      suggestSwitch = true,
      recommendedRoute = "p2p-v4",
      recommendedAddr = "198.51.100.77:51820",
      candidateStats = listOf(
        RouteQualitySnapshot(kind = "relay-v4", addr = "203.0.113.10:34880", reachable = true, rttMs = 80.0),
        RouteQualitySnapshot(kind = "p2p-v4", addr = "198.51.100.77:51820", reachable = true, rttMs = 18.0),
      ),
    )
    assertEquals(
      RouteSwitchTarget("p2p-v4", "198.51.100.77:51820"),
      TunnelClientManager.resolveAutoSwitchRouteTarget(relayToP2pSnap, aggProfile),
    )

    var bridgedHandle = 0L
    var bridgedEnabled = false
    val fakeBridge = object : TunnelBridge {
      override fun isAvailable(): Boolean = true
      override fun getLoadError(): String? = null
      override fun getLocalFingerprintJson(identityDir: String): String = "{}"
      override fun startJson(configJson: String): String = "{}"
      override fun getStatusJson(handle: Long): String = "{}"
      override fun setAggressivePunch(handle: Long, enabled: Boolean) {
        bridgedHandle = handle
        bridgedEnabled = enabled
      }
      override fun stop(handle: Long) = Unit
    }
    TunnelClientManager(bridge = fakeBridge, wifiHintJsonProvider = { "{}" }).setAggressivePunch(88L, true)
    assertEquals(88L, bridgedHandle)
    assertTrue(bridgedEnabled)
  }

  @Test
  fun pairHostRequestPreservesRelayServerTokensAndServerToken() {
    val pairJson = TunnelClientManager.buildPairRequestJson(
      identityDir = "/tmp/id",
      deviceName = "S22U",
      pinCode = "AB12CD34",
      serverHost = "p2p-1.example.com",
      serverPort = 34880,
      relayServers = listOf(
        RelayServerEntry(addr = "p2p-1.example.com:34880", token = "p2p-tok-1"),
        RelayServerEntry(addr = "p2p-2.example.com:34880", token = "custom-tok"),
      ),
      serverToken = "fallback-tok",
    )
    assertTrue(pairJson.contains("\"pinCode\":\"AB12CD34\""))
    assertTrue(pairJson.contains("\"relayServers\":["))
    assertTrue(pairJson.contains("\"addr\":\"p2p-1.example.com:34880\",\"token\":\"p2p-tok-1\""))
    assertTrue(pairJson.contains("\"addr\":\"p2p-2.example.com:34880\",\"token\":\"custom-tok\""))
    assertTrue(pairJson.contains("\"serverToken\":\"fallback-tok\""))
    assertTrue(pairJson.contains("\"timeoutMs\":20000"))

    var capturedPairJson = ""
    val fakePairBridge = object : TunnelBridge {
      override fun isAvailable(): Boolean = true
      override fun getLoadError(): String? = null
      override fun getLocalFingerprintJson(identityDir: String): String = "{}"
      override fun startJson(configJson: String): String = "{}"
      override fun pairHostJson(requestJson: String): String {
        capturedPairJson = requestJson
        return """{"ok":false,"error":"已连接信令服务器，但未找到匹配该配对码的设备"}"""
      }
      override fun getStatusJson(handle: Long): String = "{}"
      override fun stop(handle: Long) = Unit
    }
    val mgr = TunnelClientManager(bridge = fakePairBridge, wifiHintJsonProvider = { "{}" })
    val res = mgr.pairHost(
      identityDir = "/tmp/id",
      deviceName = "S22U",
      pinCode = "AB12CD34",
      relayServers = listOf(RelayServerEntry(addr = "p2p-1.example.com:34880", token = "p2p-tok-1")),
      serverToken = "fallback-tok",
    )
    assertTrue(res.isFailure)
    assertTrue(capturedPairJson.contains("\"token\":\"p2p-tok-1\""))
    assertTrue(capturedPairJson.contains("\"serverToken\":\"fallback-tok\""))
    assertEquals("已连接信令服务器，但未找到匹配该配对码的设备", res.exceptionOrNull()?.message)
  }

  @Test
  fun parsesReadySharedRoomsAndMergesStandbyLatencyIntoHostStatuses() {
    val ready = TunnelClientManager.parseReadySharedRoomsResponse(
      """
      {
        "mac-room":{"route":"p2p-v4","modeLabel":"P2P v4","idleStandby":true,"rttMs":1.4},
        "lan-room":{"route":"lan-v4","modeLabel":"LAN v4","idleStandby":true,"rttMs":0.8},
        "relay-room":{"route":"relay-v4","modeLabel":"Relay v4","idleStandby":true,"rttMs":48.2}
      }
      """.trimIndent(),
    )
    assertEquals(3, ready.size)
    assertEquals(1.4, ready["mac-room"]!!.rttMs, 0.001)
    assertTrue(ready["mac-room"]!!.idleStandby)

    val pMac = ConnectionProfile(id = "id-mac", name = "Mac", host = "1.2.3.4", tunnelRoom = "mac-room")
    val pLan = ConnectionProfile(id = "id-lan", name = "LAN", host = "192.168.1.9", tunnelRoom = "lan-room")
    val pRelay = ConnectionProfile(id = "id-rel", name = "Win", host = "2.3.4.5", tunnelRoom = "relay-room")

    val merged = TunnelClientManager.mergeReadySharedRoomsIntoStatuses(
      statuses = mapOf(
        // Online p2pOnly peer whose UDP probe could not measure direct RTT (latencyMs=0).
        pMac.id to HostProbeStatus(profileId = pMac.id, online = true, probed = true, latencyMs = 0L, probeRoute = "p2p", hostOs = "darwin"),
        // Relay slot should not overwrite an already-probed direct LAN RTT.
        pRelay.id to HostProbeStatus(profileId = pRelay.id, online = true, probed = true, latencyMs = 5L, probeRoute = "lan"),
      ),
      profiles = listOf(pMac, pLan, pRelay),
      readyRooms = ready,
    )

    assertEquals(1L, merged[pMac.id]?.latencyMs)
    assertEquals("p2p", merged[pMac.id]?.probeRoute)
    assertEquals("darwin", merged[pMac.id]?.hostOs)
    assertTrue(merged[pLan.id]?.online == true)
    assertEquals(1L, merged[pLan.id]?.latencyMs)
    assertEquals("lan", merged[pLan.id]?.probeRoute)
    assertEquals(5L, merged[pRelay.id]?.latencyMs)
    assertEquals("lan", merged[pRelay.id]?.probeRoute)
  }
}
