package com.ldq.rdp.rdp

import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.TransportMode
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class FreeRdpDirectCertPolicyTest {

  @Test
  fun directTcpOmitsCertIgnoreWhileTunnelModesKeepCertIgnore() {
    val directProfile = ConnectionProfile(
      name = "Direct",
      host = "203.0.113.10",
      transportMode = TransportMode.DIRECT_TCP,
    )
    val directArgs = FreeRdpEngine.buildFreeRdpArgs(directProfile, hasH264 = true).toList()
    assertFalse(directArgs.contains("/cert:ignore"))

    val p2pProfile = directProfile.copy(transportMode = TransportMode.P2P_FIRST, host = "127.0.0.1")
    val p2pArgs = FreeRdpEngine.buildFreeRdpArgs(p2pProfile, hasH264 = true).toList()
    assertTrue(p2pArgs.contains("/cert:ignore"))

    val relayProfile = directProfile.copy(transportMode = TransportMode.RELAY_ONLY, host = "127.0.0.1")
    val relayArgs = FreeRdpEngine.buildFreeRdpArgs(relayProfile, hasH264 = true).toList()
    assertTrue(relayArgs.contains("/cert:ignore"))
  }

  @Test
  fun evaluateDirectCertPolicyHandlesFirstUseMatchChangedAndTunnel() {
    val fpA = "AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99"
    val fpALowerClean = "aabbccddeeff00112233445566778899"
    val fpB = "11:22:33:44:55:66:77:88:99:00:AA:BB:CC:DD:EE:FF"

    assertEquals(
      FreeRdpEngine.Companion.DirectCertAction.ALLOW_SILENT,
      FreeRdpEngine.evaluateDirectCertPolicy(TransportMode.P2P_FIRST, "", fpA),
    )
    assertEquals(
      FreeRdpEngine.Companion.DirectCertAction.PROMPT_FIRST_USE,
      FreeRdpEngine.evaluateDirectCertPolicy(TransportMode.DIRECT_TCP, "", fpA),
    )
    assertEquals(
      FreeRdpEngine.Companion.DirectCertAction.ALLOW_SILENT,
      FreeRdpEngine.evaluateDirectCertPolicy(TransportMode.DIRECT_TCP, fpA, fpALowerClean),
    )
    assertEquals(
      FreeRdpEngine.Companion.DirectCertAction.PROMPT_CHANGED,
      FreeRdpEngine.evaluateDirectCertPolicy(TransportMode.DIRECT_TCP, fpA, fpB),
    )
    assertEquals(
      "已取消连接",
      FreeRdpEngine.formatRdpConnectionError("raw error", authRejectedMissingCreds = false, certRejectedByUser = true),
    )
  }
}
