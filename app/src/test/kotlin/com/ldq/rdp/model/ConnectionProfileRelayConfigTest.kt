package com.ldq.rdp.model

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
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
}
