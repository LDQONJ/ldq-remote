package com.ldq.rdp

import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.RelayServerEntry
import com.ldq.rdp.model.normalizeHostOs
import com.ldq.rdp.tunnel.HostStartConfig
import com.ldq.rdp.tunnel.TunnelBridge
import com.ldq.rdp.tunnel.TunnelClientManager
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

private class FakeHostTunnelBridge : TunnelBridge {
  var lastStartConfigJson: String = ""

  override fun isAvailable(): Boolean = true
  override fun getLoadError(): String? = null
  override fun getLocalFingerprintJson(identityDir: String): String = """{"ok":true,"fingerprint":"AA"}"""
  override fun startJson(configJson: String): String = """{"ok":false,"error":"unused"}"""
  override fun getStatusJson(handle: Long): String = """{"connected":false}"""
  override fun stop(handle: Long) = Unit

  override fun startHostJson(configJson: String): String {
    lastStartConfigJson = configJson
    return """{"ok":true,"handle":42,"room":"pixel-room","hostName":"Pixel 9","fingerprint":"${"A1".repeat(32)}","localPort":50001,"localPort6":50002,"lanPairPort":34881}"""
  }

  override fun getHostStatusJson(handle: Long): String =
    """{"ok":true,"running":true,"room":"pixel-room","hostName":"Pixel 9","fingerprint":"${"A1".repeat(32)}","localPort":50001,"localPort6":50002,"lanPairPort":34881,"controllers":[{"sessionId":"s1","clientFp":"abcd","deviceName":"Win-PC","deviceType":"pc","hostOs":"windows","protocol":"stream","startedAtMs":100}],"pairing":{"active":true,"pinCode":"23456ABCDE","formattedPinCode":"23456-ABCDE","uri":"ldq://pair?r=pixel-room","remainingSec":170},"trustedClients":[{"fingerprint":"${"B2".repeat(32)}","shortFingerprint":"B2B2B2","name":"Win-PC","deviceType":"pc","source":"pinned"}]}"""

  override fun hostStartPairingJson(handle: Long): String =
    """{"ok":true,"pairing":{"active":true,"pinCode":"23456ABCDE","formattedPinCode":"23456-ABCDE","uri":"ldq://pair?r=pixel-room","remainingSec":180}}"""

  override fun hostRenameClientJson(handle: Long, fp: String, name: String): String =
    """{"ok":true,"changed":true,"trustedClients":[{"fingerprint":"${"B2".repeat(32)}","shortFingerprint":"B2B2B2","name":"Home-PC","source":"pinned"}]}"""
}

class HostOsAndroidCompatTest {
  @Test
  fun normalizeHostOsAndProfileFlagsRecognizeAndroid() {
    assertEquals("android", normalizeHostOs("android"))
    assertEquals("android", normalizeHostOs(" Android "))
    assertEquals("darwin", normalizeHostOs("macOS"))
    assertEquals("windows", normalizeHostOs("win32"))

    val androidProfile = ConnectionProfile(name = "", host = "", hostOs = "android")
    assertTrue(androidProfile.isAndroidHost)
    assertFalse(androidProfile.isMacOsHost)
    assertTrue(androidProfile.isStreamOnlyHost)
    assertEquals("Android 设备", androidProfile.fallbackDisplayName())

    val macProfile = ConnectionProfile(name = "", host = "", hostOs = "darwin")
    assertTrue(macProfile.isMacOsHost)
    assertFalse(macProfile.isAndroidHost)
    assertTrue(macProfile.isStreamOnlyHost)
    assertEquals("Mac 主机", macProfile.fallbackDisplayName())
  }

  @Test
  fun tunnelClientManagerHostBridgeSerializesAndParsesCorrectly() {
    val bridge = FakeHostTunnelBridge()
    val mgr = TunnelClientManager(bridge = bridge, wifiHintJsonProvider = { "{}" })

    val started = mgr.startHost(
      HostStartConfig(
        stateDir = "/data/user/0/com.ldq.rdp/files/ldq-host",
        hostName = "Pixel 9",
        relayServers = listOf(RelayServerEntry(addr = "relay.example.com:34880", token = "rtok")),
        streamTargetAddr = "127.0.0.1:45678",
        streamAuthToken = "authhex",
      ),
    ).getOrThrow()

    assertEquals(42L, started.handle)
    assertEquals("pixel-room", started.room)
    assertEquals(34881, started.lanPairPort)
    assertTrue(bridge.lastStartConfigJson.contains("127.0.0.1:45678"))
    assertTrue(bridge.lastStartConfigJson.contains("authhex"))

    val status = mgr.getHostStatus(started.handle).getOrThrow()
    assertTrue(status.running)
    assertEquals(1, status.controllers.size)
    assertEquals("Win-PC", status.controllers[0].deviceName)
    assertEquals("windows", status.controllers[0].hostOs)
    assertEquals("23456-ABCDE", status.pairing?.formattedPinCode)
    assertEquals(1, status.trustedClients.size)

    val renamed = mgr.hostRenameClient(started.handle, "B2".repeat(32), "Home-PC").getOrThrow()
    assertTrue(renamed.changed)
    assertEquals("Home-PC", renamed.trustedClients[0].name)
  }
}
