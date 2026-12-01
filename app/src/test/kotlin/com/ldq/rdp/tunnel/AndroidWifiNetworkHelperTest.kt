package com.ldq.rdp.tunnel

import com.ldq.rdp.model.ConnectionProfile
import java.net.Inet4Address
import java.net.Inet6Address
import java.net.InetAddress
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class AndroidWifiNetworkHelperTest {
  @Test
  fun computesDirectedBroadcastsAndSubnetsAcrossMasks() {
    val ip24 = InetAddress.getByName("192.168.50.9") as Inet4Address
    assertEquals("192.168.50.255", AndroidWifiNetworkHelper.computeDirectedBroadcast(ip24, 24))
    assertEquals("192.168.50.0/24", AndroidWifiNetworkHelper.computeNetworkCidr(ip24, 24))

    val ip23 = InetAddress.getByName("10.20.0.15") as Inet4Address
    assertEquals("10.20.1.255", AndroidWifiNetworkHelper.computeDirectedBroadcast(ip23, 23))
    assertEquals("10.20.0.0/23", AndroidWifiNetworkHelper.computeNetworkCidr(ip23, 23))

    val ip16 = InetAddress.getByName("172.16.4.5") as Inet4Address
    assertEquals("172.16.255.255", AndroidWifiNetworkHelper.computeDirectedBroadcast(ip16, 16))
    assertEquals("172.16.0.0/16", AndroidWifiNetworkHelper.computeNetworkCidr(ip16, 16))

    assertNull(AndroidWifiNetworkHelper.computeDirectedBroadcast(ip24, 32))
    assertNull(AndroidWifiNetworkHelper.computeDirectedBroadcast(ip24, 0))
  }

  @Test
  fun filtersFakeIpAndFormatsJsonHint() {
    val inputs = listOf(
      WifiAddressInput(InetAddress.getByName("192.168.50.9") as Inet4Address, 24),
      WifiAddressInput(InetAddress.getByName("198.18.0.1") as Inet4Address, 30),
      WifiAddressInput(InetAddress.getByName("28.0.0.1") as Inet4Address, 24),
      WifiAddressInput(InetAddress.getByName("127.0.0.1") as Inet4Address, 8),
    )
    val v6s = listOf(
      InetAddress.getByName("2001:db8:50::9") as Inet6Address,
      InetAddress.getByName("fe80::1") as Inet6Address,
      InetAddress.getByName("fd00::1") as Inet6Address,
    )
    val hint = AndroidWifiNetworkHelper.buildHintFromAddresses(
      networkHandle = 2300371892750L,
      ipv4Inputs = inputs,
      ipv6Addresses = v6s,
    )
    assertEquals(2300371892750L, hint.networkHandle)
    assertEquals(listOf("192.168.50.9"), hint.localIPv4s)
    assertEquals(listOf("192.168.50.255"), hint.broadcastIPv4s)
    assertEquals(listOf("192.168.50.0/24"), hint.subnets)
    assertEquals(listOf("2001:db8:50:0:0:0:0:9"), hint.localIPv6s)

    val json = hint.toJson()
    assertTrue(json.contains(""""networkHandle":2300371892750"""))
    assertTrue(json.contains(""""broadcastIPv4s":["192.168.50.255"]"""))
    assertTrue(json.contains(""""subnets":["192.168.50.0/24"]"""))
    assertEquals("{}", WifiNetworkHint().toJson())
  }

  @Test
  fun tunnelClientManagerPushesWifiHintBeforeOperations() {
    val pushedHints = mutableListOf<String>()
    val fakeBridge = object : TunnelBridge {
      override fun isAvailable(): Boolean = true
      override fun getLoadError(): String? = null
      override fun getLocalFingerprintJson(identityDir: String): String = """{"ok":true,"fingerprint":"ABC"}"""
      override fun pairHostJson(requestJson: String): String =
        """{"ok":false,"error":"test"}"""
      override fun probeHostsJson(requestJson: String): String = """{"ok":true,"results":{}}"""
      override fun fetchWallpaperJson(requestJson: String): String = """{"ok":false,"error":"test"}"""
      override fun startJson(configJson: String): String = """{"ok":false,"error":"test"}"""
      override fun getStatusJson(handle: Long): String = "{}"
      override fun stop(handle: Long) = Unit
      override fun startExtendStandbyJson(cfgJson: String): String = """{"ok":false,"error":"test"}"""
      override fun setWifiNetworkHintJson(hintJson: String) {
        pushedHints.add(hintJson)
      }
    }
    val sampleHint = """{"networkHandle":42,"localIPv4s":["192.168.50.9"],"broadcastIPv4s":["192.168.50.255"]}"""
    val mgr = TunnelClientManager(bridge = fakeBridge, wifiHintJsonProvider = { sampleHint })
    val profile = ConnectionProfile(
      name = "LAN-PC",
      host = "0.0.0.0",
      tunnelRoom = "room-1",
      tunnelToken = "tok-1",
    )

    mgr.pairHost("/tmp/id", "Phone", pinCode = "1234567890")
    mgr.probeHosts(listOf(profile), "/tmp/id")
    mgr.start(profile, "/tmp/id")
    mgr.fetchWallpaper(profile, "/tmp/id")
    mgr.startExtendStandby("/tmp/id", "Phone", 1920, 1080, listOf(profile))

    assertEquals(5, pushedHints.size)
    assertTrue(pushedHints.all { it == sampleHint })
  }
}
