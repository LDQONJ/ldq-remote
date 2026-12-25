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
    assertEquals("", FreeRdpEngine.normalizeCertFingerprint(null))
  }

  @Test
  fun libFreeRdpCertificateCallbacksCoalesceNullStringsBeforeDispatch() {
    val recorded = mutableListOf<List<String>>()
    val handler = object : com.freerdp.freerdpcore.services.LibFreeRDP.CallbackHandler {
      override fun onPreConnect(instance: Long) = Unit
      override fun onConnectionSuccess(instance: Long) = Unit
      override fun onConnectionFailure(instance: Long) = Unit
      override fun onDisconnecting(instance: Long) = Unit
      override fun onDisconnected(instance: Long) = Unit
      override fun onReconnecting(instance: Long) = Unit
      override fun onSettingsChanged(width: Int, height: Int, bpp: Int) = Unit
      override fun onGraphicsUpdate(x: Int, y: Int, width: Int, height: Int) = Unit
      override fun onGraphicsResize(width: Int, height: Int, bpp: Int) = Unit
      override fun onAuthenticate(u: StringBuilder?, d: StringBuilder?, p: StringBuilder?): Boolean = false
      override fun onVerifyCertificateEx(
        host: String?,
        port: Long,
        commonName: String?,
        subject: String?,
        issuer: String?,
        fingerprint: String?,
        flags: Long,
      ): Int {
        recorded += listOf(host!!, commonName!!, subject!!, issuer!!, fingerprint!!)
        return 2
      }
      override fun onRemoteClipboardChanged(data: String?) = Unit
      override fun onPointerSet(pixels: IntArray?, width: Int, height: Int, hotX: Int, hotY: Int) = Unit
      override fun onPointerSetNull() = Unit
      override fun onPointerSetDefault() = Unit
    }

    val inst = 99912345L
    com.freerdp.freerdpcore.services.LibFreeRDP.registerHandler(inst, handler)
    try {
      val method = com.freerdp.freerdpcore.services.LibFreeRDP::class.java.getDeclaredMethod(
        "OnVerifyCertificateEx",
        Long::class.javaPrimitiveType,
        String::class.java,
        Long::class.javaPrimitiveType,
        String::class.java,
        String::class.java,
        String::class.java,
        String::class.java,
        Long::class.javaPrimitiveType,
      )
      method.isAccessible = true
      val res = method.invoke(null, inst, "127.0.0.1", 3389L, null, null, null, "AA:BB", 0L) as Int
      assertEquals(2, res)
      assertEquals(listOf(listOf("127.0.0.1", "", "", "", "AA:BB")), recorded)
    } finally {
      com.freerdp.freerdpcore.services.LibFreeRDP.unregisterHandler(inst)
    }
  }
}
