package com.ldq.rdp.tunnel

import com.ldq.rdp.data.ProfileRepository
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.mergeOverlayHintIps
import com.ldq.rdp.model.normalizeOverlayHintIps
import com.ldq.rdp.model.splitManualPeerHintIps
import com.ldq.rdp.ui.home.resolveDeviceTransportLabel
import com.ldq.rdp.ui.home.resolveStandaloneTunnelRouteLabel
import java.net.Inet4Address
import java.net.Inet6Address
import java.net.InetAddress
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class AndroidVpnNetworkHelperTest {
  @Test
  fun extractsTailscaleAndFiltersFakeIp() {
    val hint = AndroidVpnNetworkHelper.extractVpnNetworkHint(
      networkHandle = 8844221100L,
      interfaceName = "tun0",
      ipv4Inputs = listOf(
        WifiAddressInput(InetAddress.getByName("100.64.10.2") as Inet4Address, 32),
        WifiAddressInput(InetAddress.getByName("198.18.0.1") as Inet4Address, 16),
        WifiAddressInput(InetAddress.getByName("28.0.0.1") as Inet4Address, 24),
        WifiAddressInput(InetAddress.getByName("127.0.0.1") as Inet4Address, 8),
      ),
      ipv6Addresses = listOf(
        InetAddress.getByName("fd7a:115c:a1e0::2") as Inet6Address,
        InetAddress.getByName("fe80::1") as Inet6Address,
      ),
      routes = listOf(
        VpnRouteInput(InetAddress.getByName("0.0.0.0"), 0, isDefaultRoute = true),
        VpnRouteInput(InetAddress.getByName("198.18.0.0"), 15, isDefaultRoute = false),
        VpnRouteInput(InetAddress.getByName("100.64.10.9"), 32, isDefaultRoute = false),
        VpnRouteInput(InetAddress.getByName("198.18.0.5"), 32, isDefaultRoute = false),
        VpnRouteInput(InetAddress.getByName("fd7a:115c:a1e0::9"), 128, isDefaultRoute = false),
        VpnRouteInput(InetAddress.getByName("10.126.126.0"), 24, isDefaultRoute = false),
      ),
      dnsAddresses = listOf(
        InetAddress.getByName("100.100.100.100"),
        InetAddress.getByName("198.18.0.2"),
      ),
    )

    assertEquals(8844221100L, hint.networkHandle)
    assertEquals("tun0", hint.interfaceName)
    assertEquals(listOf("100.64.10.2"), hint.localIPv4s)
    assertEquals(listOf("10.126.126.0/24"), hint.subnets)
    assertEquals(listOf("100.64.10.9", "fd7a:115c:a1e0:0:0:0:0:9"), hint.hostRoutes)
    assertEquals(listOf("fd7a:115c:a1e0:0:0:0:0:2"), hint.localIPv6s)
    assertEquals(listOf("100.100.100.100"), hint.dnsServers)
    assertTrue(hint.hasDefaultRoute)

    val json = hint.toJson()
    val parsed = TunnelClientManager.parseJsonObject(json)
    assertEquals(8844221100L, parsed["networkHandle"]?.toString()?.toLongOrNull())
    assertEquals("tun0", parsed["interfaceName"])
    assertEquals(listOf("100.64.10.2"), parsed["localIPv4s"])
    assertEquals(listOf("10.126.126.0/24"), parsed["subnets"])
    assertEquals(listOf("100.64.10.9", "fd7a:115c:a1e0:0:0:0:0:9"), parsed["hostRoutes"])
    assertEquals(listOf("fd7a:115c:a1e0:0:0:0:0:2"), parsed["localIPv6s"])
    assertEquals(listOf("100.100.100.100"), parsed["dnsServers"])
    assertEquals("true", parsed["hasDefaultRoute"]?.toString())
  }

  @Test
  fun extractsEasyTierSlash24AndSkipsHalfSpaceSplitTunnelRoutes() {
    val hint = AndroidVpnNetworkHelper.extractVpnNetworkHint(
      networkHandle = 9911L,
      interfaceName = "tun1",
      ipv4Inputs = listOf(
        WifiAddressInput(InetAddress.getByName("10.126.126.3") as Inet4Address, 24),
      ),
      routes = listOf(
        VpnRouteInput(InetAddress.getByName("0.0.0.0"), 1, isDefaultRoute = false),
        VpnRouteInput(InetAddress.getByName("128.0.0.0"), 1, isDefaultRoute = false),
        VpnRouteInput(InetAddress.getByName("10.126.126.0"), 24, isDefaultRoute = false),
      ),
    )

    assertEquals(listOf("10.126.126.3"), hint.localIPv4s)
    assertEquals(listOf("10.126.126.0/24"), hint.subnets)
    assertFalse(hint.hasDefaultRoute)
    assertFalse(hint.hasFakeIp)
    assertEquals("{}", VpnNetworkHint().toJson())
  }

  @Test
  fun dropsPublicBypassRoutesAndFlagsProxyFakeIpVpn() {
    val hint = AndroidVpnNetworkHelper.extractVpnNetworkHint(
      networkHandle = 556677L,
      interfaceName = "tun0",
      ipv4Inputs = listOf(
        WifiAddressInput(InetAddress.getByName("172.19.0.1") as Inet4Address, 30),
      ),
      routes = listOf(
        VpnRouteInput(InetAddress.getByName("198.51.100.0"), 24, isDefaultRoute = false),
        VpnRouteInput(InetAddress.getByName("198.51.100.99"), 32, isDefaultRoute = false),
        VpnRouteInput(InetAddress.getByName("2001:db8::"), 32, isDefaultRoute = false),
        VpnRouteInput(InetAddress.getByName("10.2.0.0"), 24, isDefaultRoute = false),
      ),
      dnsAddresses = listOf(
        InetAddress.getByName("198.18.0.2"),
      ),
    )

    assertEquals(listOf("172.19.0.0/30", "10.2.0.0/24"), hint.subnets)
    assertTrue(hint.hostRoutes.isEmpty())
    assertTrue(hint.hasFakeIp)
    assertTrue(hint.toJson().contains(""""hasFakeIp":true"""))
  }

  @Test
  fun dropsFakeIpV6FromVpnHintAndOverlayHints() {
    val hint = AndroidVpnNetworkHelper.extractVpnNetworkHint(
      networkHandle = 667788L,
      interfaceName = "tun0",
      ipv6Addresses = listOf(
        InetAddress.getByName("fdfe:dcba:9876::1") as Inet6Address,
        InetAddress.getByName("fd7a:115c:a1e0::2") as Inet6Address,
      ),
    )

    assertTrue(hint.hasFakeIp)
    assertEquals(listOf("fd7a:115c:a1e0:0:0:0:0:2"), hint.localIPv6s)

    val norm = normalizeOverlayHintIps(listOf("fdfe:dcba:9876::1", "10.2.0.66", "fd7a:115c:a1e0::5"))
    assertEquals(listOf("10.2.0.66", "fd7a:115c:a1e0:0:0:0:0:5"), norm)
  }

  @Test
  fun normalizesAndMergesOverlayHintIpsAndProfilePairing() {
    val norm = normalizeOverlayHintIps(
      listOf(" 100.64.0.2:34881 ", "198.18.0.5", "10.126.126.2", "fd7a:115c:a1e0::5", "127.0.0.1", "8.8.8.8", "10.0.0.1", "10.0.0.2"),
    )
    assertEquals(listOf("100.64.0.2", "10.126.126.2", "fd7a:115c:a1e0:0:0:0:0:5", "10.0.0.1"), norm)

    val merged = mergeOverlayHintIps(
      preferred = listOf("100.64.0.9", "10.126.126.2"),
      existing = listOf("10.126.126.2", "fd7a:115c:a1e0::5", "10.0.0.1", "10.0.0.2"),
    )
    assertEquals(listOf("100.64.0.9", "10.126.126.2", "fd7a:115c:a1e0:0:0:0:0:5", "10.0.0.1"), merged)

    val manual = splitManualPeerHintIps("203.0.113.10, 100.64.0.2; 198.18.0.9 invalid-host 10.126.126.5")
    assertEquals(listOf("203.0.113.10", "100.64.0.2", "10.126.126.5"), manual)

    val paired = PairHostResult(
      hostName = "OfficePC",
      hostFingerprint = "A".repeat(64),
      localFingerprint = "B".repeat(64),
      serverHost = "",
      serverPort = 34880,
      room = "office-pc",
      token = "tok-1",
      overlayIps = listOf("100.64.0.9", "fd7a:115c:a1e0::9"),
    )
    val mergedProfiles = ProfileRepository.mergePairedProfile(emptyList(), paired)
    assertEquals(1, mergedProfiles.size)
    assertEquals(listOf("100.64.0.9", "fd7a:115c:a1e0:0:0:0:0:9"), mergedProfiles[0].overlayHintIps)
  }

  @Test
  fun encodesAndParsesOverlayFieldsInTunnelClientManagerAndLabels() {
    val pushedWifi = mutableListOf<String>()
    val pushedVpn = mutableListOf<String>()
    val pushedToggles = mutableListOf<Boolean>()
    val fakeBridge = object : TunnelBridge {
      override fun isAvailable(): Boolean = true
      override fun getLoadError(): String? = null
      override fun getLocalFingerprintJson(identityDir: String): String = """{"ok":true,"fingerprint":"ABC"}"""
      override fun pairHostJson(requestJson: String): String =
        """{"ok":true,"hostName":"PC","hostFingerprint":"${"A".repeat(64)}","room":"r1","token":"t1","overlayIps":["100.64.0.2"]}"""
      override fun probeHostsJson(requestJson: String): String =
        """{"ok":true,"results":[{"profileId":"p1","online":true,"latencyMs":14,"probeRoute":"overlay-v4","overlayIps":["100.64.0.2"]}]}"""
      override fun startJson(configJson: String): String =
        """{"ok":true,"handle":9,"localPort":12345,"mode":"p2p","modeLabel":"vLAN","activeRoute":"overlay-v6","overlayIps":["fd7a:115c:a1e0::2"]}"""
      override fun getStatusJson(handle: Long): String =
        """{"connected":true,"activeRoute":"overlay-v4","overlayIps":["100.64.0.2"]}"""
      override fun stop(handle: Long) = Unit
      override fun setWifiNetworkHintJson(hintJson: String) {
        pushedWifi.add(hintJson)
      }
      override fun setVpnNetworkHintJson(hintJson: String) {
        pushedVpn.add(hintJson)
      }
      override fun setOverlayDiscoveryEnabled(enabled: Boolean) {
        pushedToggles.add(enabled)
      }
    }
    var overlayEnabledFlag = false
    val vpnJsonSample = """{"networkHandle":77,"localIPv4s":["100.64.0.3"],"subnets":["10.126.126.0/24"]}"""
    val mgr = TunnelClientManager(
      bridge = fakeBridge,
      wifiHintJsonProvider = { "{}" },
      vpnHintJsonProvider = { vpnJsonSample },
      overlayDiscoveryEnabledProvider = { overlayEnabledFlag },
    )
    val profile = ConnectionProfile(
      id = "p1",
      name = "PC",
      host = "",
      tunnelRoom = "r1",
      tunnelToken = "t1",
      overlayHintIps = listOf("100.64.0.2", "fd7a:115c:a1e0::2"),
    )

    val pairReqJson = TunnelClientManager.buildPairRequestJson(
      identityDir = "/tmp/id",
      deviceName = "Phone",
      pinCode = "12345678",
      peerHintIps = listOf("100.64.0.2"),
      disableOverlayDiscovery = true,
    )
    assertTrue(pairReqJson.contains(""""peerHintIps":["100.64.0.2"]"""))
    assertTrue(pairReqJson.contains(""""disableOverlayDiscovery":true"""))

    val probeReqJson = TunnelClientManager.buildProbeHostsJson(
      profiles = listOf(profile),
      identityDir = "/tmp/id",
      forceOverlayScan = true,
      disableOverlayDiscovery = true,
    )
    assertTrue(probeReqJson.contains(""""overlayHintIps":["100.64.0.2","fd7a:115c:a1e0:0:0:0:0:2"]"""))
    assertTrue(probeReqJson.contains(""""forceOverlayScan":true"""))
    assertTrue(probeReqJson.contains(""""disableOverlayDiscovery":true"""))

    val pairRes = mgr.pairHost("/tmp/id", "Phone", pinCode = "12345678", peerHintIps = listOf("100.64.0.2")).getOrThrow()
    assertEquals(listOf("100.64.0.2"), pairRes.overlayIps)

    val probeMap = mgr.probeHosts(listOf(profile), "/tmp/id", forceOverlayScan = true).getOrThrow()
    assertEquals("overlay-v4", probeMap["p1"]?.probeRoute)
    assertEquals(listOf("100.64.0.2"), probeMap["p1"]?.overlayIps)

    overlayEnabledFlag = true
    val startRes = mgr.start(profile, "/tmp/id").getOrThrow()
    assertEquals(listOf("fd7a:115c:a1e0::2"), startRes.overlayIps)
    val status = mgr.getStatus(9L)!!
    assertEquals(listOf("100.64.0.2"), status.overlayIps)

    assertEquals(3, pushedWifi.size)
    assertEquals(listOf(vpnJsonSample, vpnJsonSample, vpnJsonSample), pushedVpn)
    assertEquals(listOf(false, false, true), pushedToggles)

    assertEquals("vLAN", resolveDeviceTransportLabel(profile, isOnline = true, probeStatus = probeMap["p1"]))
    assertEquals("vLAN 直连", resolveStandaloneTunnelRouteLabel(status))
  }
}
