package com.ldq.rdp.model

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class ConnectionProfileRelayConfigTest {
  private val samplePool = listOf(
    RelayPoolEntry(id = "r1", name = "Node-1", addr = "relay1.example.com:34880", token = "t1"),
    RelayPoolEntry(id = "r2", name = "Node-2", addr = "relay2.example.com:34880", token = "t2"),
  )

  @Test
  fun profileSaveBlockerAllowsLanOnlyWhenPairedInP2pMode() {
    assertNull(
      profileSaveBlockerMessage(
        sessionProtocol = SessionProtocol.DIRECT_STREAM,
        transportMode = TransportMode.P2P_FIRST,
        host = "",
        username = "",
        password = "",
        selectedRelayCount = 0,
        hasLegacyFallbackRelay = false,
        tunnelToken = "pair-secret-token",
      ),
    )

    assertNull(
      profileSaveBlockerMessage(
        sessionProtocol = SessionProtocol.RDP,
        transportMode = TransportMode.P2P_FIRST,
        host = "",
        username = "Administrator",
        password = "secret",
        selectedRelayCount = 0,
        hasLegacyFallbackRelay = false,
        tunnelToken = "pair-secret-token",
      ),
    )
  }

  @Test
  fun profileSaveBlockerRejectsRelayOnlyWithoutRelayNodes() {
    val blocker = profileSaveBlockerMessage(
      sessionProtocol = SessionProtocol.DIRECT_STREAM,
      transportMode = TransportMode.RELAY_ONLY,
      host = "",
      username = "",
      password = "",
      selectedRelayCount = 0,
      hasLegacyFallbackRelay = false,
      tunnelToken = "pair-secret-token",
    )
    assertNotNull(blocker)

    assertNull(
      profileSaveBlockerMessage(
        sessionProtocol = SessionProtocol.DIRECT_STREAM,
        transportMode = TransportMode.RELAY_ONLY,
        host = "",
        username = "",
        password = "",
        selectedRelayCount = 0,
        hasLegacyFallbackRelay = true,
        tunnelToken = "pair-secret-token",
      ),
    )
  }

  @Test
  fun profileSaveBlockerRejectsUnpairedP2pWithoutRelayAndMissingRdpCreds() {
    val unpairedNoRelay = profileSaveBlockerMessage(
      sessionProtocol = SessionProtocol.DIRECT_STREAM,
      transportMode = TransportMode.P2P_FIRST,
      host = "",
      username = "",
      password = "",
      selectedRelayCount = 0,
      hasLegacyFallbackRelay = false,
      tunnelToken = "",
    )
    assertNotNull(unpairedNoRelay)

    assertNull(
      profileSaveBlockerMessage(
        sessionProtocol = SessionProtocol.DIRECT_STREAM,
        transportMode = TransportMode.P2P_FIRST,
        host = "",
        username = "",
        password = "",
        selectedRelayCount = 1,
        hasLegacyFallbackRelay = false,
        tunnelToken = "",
      ),
    )

    val missingRdpCreds = profileSaveBlockerMessage(
      sessionProtocol = SessionProtocol.RDP,
      transportMode = TransportMode.P2P_FIRST,
      host = "",
      username = "Administrator",
      password = "",
      selectedRelayCount = 0,
      hasLegacyFallbackRelay = false,
      tunnelToken = "pair-secret-token",
    )
    assertNotNull(missingRdpCreds)
  }

  @Test
  fun initialEditorRelayPoolIdsPreservesEmptyForPairedLanOnlyProfile() {
    val pairedLanOnly = ConnectionProfile(
      name = "Workstation",
      host = "",
      sessionProtocol = SessionProtocol.DIRECT_STREAM,
      transportMode = TransportMode.P2P_FIRST,
      tunnelRoom = "pc-room",
      tunnelToken = "pair-secret-token",
      peerCertFingerprint = "ABCD",
    )
    assertEquals(
      emptyList<String>(),
      initialEditorRelayPoolIds(pairedLanOnly, samplePool, listOf("r1")),
    )

    val boundProfile = bindProfileToRelayPool(pairedLanOnly, listOf("r2"), samplePool)
    assertEquals(
      listOf("r2"),
      initialEditorRelayPoolIds(boundProfile, samplePool, listOf("r1")),
    )

    val clearedBackToLan = bindProfileToRelayPool(boundProfile, emptyList(), samplePool)
    assertEquals(emptyList<String>(), clearedBackToLan.relayPoolIds)
    assertEquals(emptyList<RelayServerEntry>(), clearedBackToLan.relayServers)
    assertEquals("", clearedBackToLan.tunnelServer)
    assertEquals("", clearedBackToLan.tunnelServerToken)
    assertEquals("pair-secret-token", clearedBackToLan.tunnelToken)
    assertEquals(
      emptyList<String>(),
      initialEditorRelayPoolIds(clearedBackToLan, samplePool, listOf("r1")),
    )
  }

  @Test
  fun initialEditorRelayPoolIdsUsesDefaultsOnlyForUnconfiguredNewProfile() {
    val freshManual = ConnectionProfile(
      name = "",
      host = "",
      sessionProtocol = SessionProtocol.RDP,
      transportMode = TransportMode.P2P_FIRST,
    )
    assertEquals(
      listOf("r2"),
      initialEditorRelayPoolIds(freshManual, samplePool, listOf("r2")),
    )
    assertEquals(
      listOf("r1", "r2"),
      initialEditorRelayPoolIds(freshManual, samplePool, emptyList()),
    )
  }

  @Test
  fun normalizeAndValidatePortForwardRulesChecksPortsAndConflicts() {
    val raw = listOf(
      PortForwardRule(id = "", name = " Web ", direction = PortForwardDirection.FORWARD, enabled = true, localPort = 18080, remotePort = 8080, remoteHost = ""),
      PortForwardRule(id = "r1", name = "API", direction = PortForwardDirection.REVERSE, enabled = true, localPort = 9000, remotePort = 19000, localHost = " 127.0.0.1 "),
    )
    val norm = normalizePortForwardRules(raw)
    assertEquals(2, norm.size)
    assertEquals("Web", norm[0].name)
    assertEquals("127.0.0.1", norm[0].remoteHost)
    assertEquals("127.0.0.1", norm[1].localHost)
    assertNull(validatePortForwardRules(norm))

    val outOfRange = listOf(PortForwardRule(id = "bad", localPort = 0, remotePort = 80))
    assertNotNull(validatePortForwardRules(outOfRange))

    for (reserved in listOf(3389, 34880, 34881, 34890)) {
      val revReserved = listOf(
        PortForwardRule(id = "rev-$reserved", direction = PortForwardDirection.REVERSE, enabled = true, localPort = 10000, remotePort = reserved),
      )
      assertNotNull(validatePortForwardRules(revReserved))
    }

    val dupFwd = listOf(
      PortForwardRule(id = "f1", direction = PortForwardDirection.FORWARD, enabled = true, localPort = 18080, remotePort = 80),
      PortForwardRule(id = "f2", direction = PortForwardDirection.FORWARD, enabled = true, localPort = 18080, remotePort = 81),
    )
    assertNotNull(validatePortForwardRules(dupFwd))
    assertNull(validatePortForwardRules(listOf(dupFwd[0], dupFwd[1].copy(enabled = false))))

    val dupRev = listOf(
      PortForwardRule(id = "r1", direction = PortForwardDirection.REVERSE, enabled = true, localPort = 9001, remotePort = 19001),
      PortForwardRule(id = "r2", direction = PortForwardDirection.REVERSE, enabled = true, localPort = 9002, remotePort = 19001),
    )
    assertNotNull(validatePortForwardRules(dupRev))
  }

  @Test
  fun expandAndSerializeRelayPoolPreservesP2POnlyFlag() {
    val pool = listOf(
      RelayPoolEntry(id = "p2p-1", name = "FreeP2P", addr = "p2p1.example.com", token = "t1", p2pOnly = true),
      RelayPoolEntry(id = "rel-1", name = "FullRelay", addr = "rel1.example.com", token = "t2", p2pOnly = false),
    )
    val bound = bindProfileToRelayPool(
      ConnectionProfile(name = "Host", host = "1.2.3.4", tunnelToken = "room-tok"),
      listOf("p2p-1", "rel-1"),
      pool,
    )
    assertEquals(2, bound.relayServers.size)
    assertTrue(bound.relayServers[0].p2pOnly)
    assertFalse(bound.relayServers[1].p2pOnly)

    val cfg = com.ldq.rdp.tunnel.TunnelClientManager.resolveEndpointConfig(bound, "/tmp/id")
    val json = com.ldq.rdp.tunnel.TunnelClientManager.buildStartConfigJson(cfg)
    assertTrue(json.contains("\"p2pOnly\":true"))
  }

  @Test
  fun reorderRelayPoolEntriesMovesFreeGroupAtomicallyAndAppendsMissing() {
    val m1 = RelayPoolEntry(id = "m1", name = "自建1", addr = "m1.example.com:34880", token = "t1")
    val f1 = RelayPoolEntry(id = "f1", name = "LDQ免费1", addr = "f1.example.com:34880", presetKey = "k1", p2pOnly = true)
    val f2 = RelayPoolEntry(id = "f2", name = "LDQ免费2", addr = "f2.example.com:34880", presetKey = "k2", p2pOnly = true)
    val m2 = RelayPoolEntry(id = "m2", name = "自建2", addr = "m2.example.com:34880", token = "t2")
    val m3 = RelayPoolEntry(id = "m3", name = "自建3", addr = "m3.example.com:34880", token = "t3")

    val reordered = reorderRelayPoolEntries(
      entries = listOf(m1, f1, f2, m2, m3),
      orderedIds = listOf("m2", FREE_P2P_GROUP_ID, "m1"),
    )
    assertEquals(listOf("m2", "f1", "f2", "m1", "m3"), reordered.map { it.id })
    assertEquals(listOf("m2", FREE_P2P_GROUP_ID, "m1", "m3"), buildRelayPoolDisplayItems(reordered).map { it.id })

    // Same order returns original instance without unnecessary reordering.
    val unchanged = reorderRelayPoolEntries(reordered, listOf("m2", "f2", "m1", "m3"))
    assertEquals(reordered.map { it.id }, unchanged.map { it.id })
  }
}
