package com.ldq.rdp.rdp

import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.TransportMode
import com.ldq.rdp.tunnel.RouteQualitySnapshot
import com.ldq.rdp.tunnel.TunnelStatusSnapshot
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class ConnectionStatsCalculatorTest {
  @Test
  fun computesBandwidthFpsAndPacketLossDeltas() {
    val calc = StatsCalculator()

    val first = LongArray(15) { -1L }.apply {
      this[0] = 1_000_000L // inBytes
      this[1] = 10_000L // outBytes
      this[4] = 12_500L // rtt 12.5 ms
      this[5] = 10_000L // min rtt 10.0 ms
      this[6] = 1_500L // jitter 1.5 ms
      this[7] = 2L // total retrans
      this[9] = 1000L // segs out
      this[12] = 50_000L // server netCharBandwidth kbps
      this[13] = 13L // server avg rtt ms
      this[14] = 3L // GFX + H264 (AVC420)
    }
    val initial = calc.update(nowMs = 1000L, rawStats = first, totalFrames = 10L, targetBitrateMbps = 15)
    assertEquals(12.5, initial.rttMs, 0.01)
    assertEquals(1.5, initial.jitterMs, 0.01)
    assertEquals("AVC420", initial.codecLabel)

    val second = first.copyOf().apply {
      this[0] = 2_000_000L // +1 MB in 1s -> 1_000_000 B/s
      this[1] = 15_000L // +5 KB in 1s -> 5_000 B/s
      this[7] = 4L // +2 retrans
      this[9] = 1200L // +200 segs -> 1.0% loss
    }
    val delta = calc.update(nowMs = 2000L, rawStats = second, totalFrames = 55L, targetBitrateMbps = 15)
    assertEquals(1_000_000L, delta.rxBytesPerSec)
    assertEquals(5_000L, delta.txBytesPerSec)
    assertEquals(45, delta.fps)
    assertEquals(1.0, delta.packetLossPercent, 0.01)
    assertEquals("8.0Mbps", StatsCalculator.formatBitrateShort(delta.rxBytesPerSec))
    assertEquals("8.0 Mbps", StatsCalculator.formatBitrateSpaced(delta.rxBytesPerSec))
    assertEquals("860.1 Kbps", StatsCalculator.formatBitrateSpaced(107_513L))
    assertEquals("00:02:13", StatsCalculator.formatElapsedHms(133L))
  }

  @Test
  fun detectsHighRttAndHighPacketLossIndependently() {
    assertFalse(ConnectionStats(rttMs = -1.0, packetLossPercent = 0.0).isRttHigh())
    assertFalse(ConnectionStats(rttMs = -1.0, packetLossPercent = 0.0).isPacketLossHigh())

    // Boundary checks: strict > 100ms and > 10%
    val exactBoundary = ConnectionStats(rttMs = 100.0, packetLossPercent = 10.0)
    assertFalse(exactBoundary.isRttHigh())
    assertFalse(exactBoundary.isPacketLossHigh())

    val highRttOnly = ConnectionStats(rttMs = 100.1, packetLossPercent = 2.5)
    assertTrue(highRttOnly.isRttHigh())
    assertFalse(highRttOnly.isPacketLossHigh())

    val highLossOnly = ConnectionStats(rttMs = 35.0, packetLossPercent = 10.1)
    assertFalse(highLossOnly.isRttHigh())
    assertTrue(highLossOnly.isPacketLossHigh())

    val bothHigh = ConnectionStats(rttMs = 150.0, packetLossPercent = 18.0)
    assertTrue(bothHigh.isRttHigh())
    assertTrue(bothHigh.isPacketLossHigh())
  }

  @Test
  fun sortsReachableRouteCandidatesFixedOrderAndFormatsDisplayAddrs() {
    val snapshot = TunnelStatusSnapshot(
      connected = true,
      mode = "relay",
      modeLabel = "Relay v4",
      activeRoute = "relay-v4",
      activeFamily = "v4",
      remoteAddr = "203.0.113.10:34880",
      rttMs = 35.0,
      candidateStats = listOf(
        RouteQualitySnapshot(kind = "p2p-v4", label = "P2P v4", reachable = false, rttMs = 0.0, score = 999.0),
        RouteQualitySnapshot(kind = "relay-v6", label = "Relay v6", addr = "[2001:db8::2]:34880", reachable = true, rttMs = 42.0, score = 54.0),
        RouteQualitySnapshot(kind = "relay-v4", label = "Relay v4", addr = "203.0.113.10:34880", reachable = true, rttMs = 35.0, score = 48.0),
        RouteQualitySnapshot(kind = "p2p-v6", label = "P2P v6", reachable = true, rttMs = 57.0, score = 59.0),
      ),
    )

    val merged = ConnectionStats().withTunnelStatus(snapshot)
    assertEquals(3, merged.routeCandidates.size)
    assertEquals(listOf("p2p-v6", "relay-v6", "relay-v4"), merged.routeCandidates.map { it.kind })
    assertTrue(merged.routeCandidatesSummary.contains("P2P v6 57ms"))
    assertTrue(merged.routeCandidatesSummary.contains("Relay v4 · 203.0.113.10 35ms"))
    assertTrue(merged.routeCandidatesSummary.contains("Relay v6 · 2001:db8::2 42ms"))

    assertEquals("203.0.113.10", formatRouteAddrForDisplay("203.0.113.10:34880"))
    assertEquals("2001:db8::2", formatRouteAddrForDisplay("[2001:db8::2]:34880"))
    assertEquals("2001:db8::2", formatRouteAddrForDisplay("[2001:db8::2]"))
    assertEquals("2001:db8::2", formatRouteAddrForDisplay("2001:db8::2"))

    val namedRelaySnapshot = TunnelStatusSnapshot(
      connected = true,
      mode = "relay",
      modeLabel = "中继 IPv4",
      activeRoute = "relay-v4",
      activeAddr = "203.0.113.20:34880",
      rttMs = 28.0,
      candidateStats = listOf(
        RouteQualitySnapshot(kind = "relay-v4", label = "中继 IPv4", addr = "203.0.113.20:34880", reachable = true, rttMs = 28.0, nodeName = "节点-GZ"),
        RouteQualitySnapshot(kind = "p2p-v4", label = "P2P IPv4", addr = "198.51.100.5:50000", reachable = true, rttMs = 15.0),
      ),
    )
    val namedStats = ConnectionStats().withTunnelStatus(namedRelaySnapshot)
    assertTrue(namedStats.routeCandidatesSummary.contains("中继 IPv4 · 节点-GZ 28ms"))
    assertTrue(namedStats.routeCandidatesSummary.contains("P2P IPv4 · 198.51.100.5 15ms"))
    assertEquals("节点-GZ", formatRouteNodeDisplay(namedStats.routeCandidates[1]))

    val deduped = sortRouteQualitySnapshotsForDisplay(
      listOf(
        RouteQualitySnapshot(kind = "p2p-v4", label = "P2P v4", addr = "198.51.100.40:41001", reachable = false, lossPct = 100.0),
        RouteQualitySnapshot(kind = "p2p-v4", label = "P2P v4", addr = "198.51.100.40:41002", reachable = false, lossPct = 100.0),
        RouteQualitySnapshot(kind = "p2p-v4", label = "P2P v4", addr = "203.0.113.143:51001", reachable = false, lossPct = 100.0),
        RouteQualitySnapshot(kind = "p2p-v4", label = "P2P v4", addr = "203.0.113.143:51002", reachable = true, rttMs = 35.0),
        RouteQualitySnapshot(kind = "relay-v4", label = "Relay v4", addr = "203.0.113.10:34880", reachable = true, rttMs = 25.0, nodeName = "A"),
        RouteQualitySnapshot(kind = "relay-v4", label = "Relay v4", addr = "203.0.113.10:34881", reachable = true, rttMs = 30.0, nodeName = "B"),
      ),
    )
    assertEquals(
      listOf("198.51.100.40:41001", "203.0.113.143:51002", "203.0.113.10:34880", "203.0.113.10:34881"),
      deduped.map { it.addr },
    )

    val filteredStats = ConnectionStats().withTunnelStatus(
      TunnelStatusSnapshot(
        connected = true,
        mode = "p2p",
        modeLabel = "P2P",
        activeRoute = "p2p-v4",
        activeAddr = "198.51.100.5:50000",
        rttMs = 15.0,
        candidateStats = listOf(
          RouteQualitySnapshot(kind = "p2p-v4", label = "P2P v4", addr = "198.51.100.5:50000", reachable = true, rttMs = 15.0),
          RouteQualitySnapshot(kind = "relay-v4", label = "Relay v4", addr = "203.0.113.99:34880", reachable = true, relayDisabled = true, rttMs = 20.0, nodeName = "LDQ免费P2P节点-1"),
        ),
      ),
    )
    assertEquals(listOf("198.51.100.5:50000"), filteredStats.routeCandidates.map { it.addr })
    assertFalse(filteredStats.routeCandidatesSummary.contains("LDQ免费P2P节点-1"))
  }

  @Test
  fun formatsHudTransportModeIntoThreeCanonicalLabels() {
    val p2pProfile = ConnectionProfile(name = "win-pc", host = "203.0.113.10", transportMode = TransportMode.P2P_FIRST)
    val relayProfile = ConnectionProfile(name = "win-pc", host = "203.0.113.10", transportMode = TransportMode.RELAY_ONLY)

    assertEquals(
      "vLAN",
      resolveHudTransportModeLabel(
        p2pProfile,
        ConnectionStats(activeTunnelMode = "p2p", activeRoute = "overlay-v4", transportLabel = "vLAN v4"),
      ),
    )
    assertEquals(
      "vLAN",
      resolveHudTransportModeLabel(
        p2pProfile,
        ConnectionStats(activeTunnelMode = "p2p", activeRoute = "", transportLabel = "vLAN v6"),
      ),
    )
    assertEquals(
      "LAN",
      resolveHudTransportModeLabel(
        p2pProfile,
        ConnectionStats(activeTunnelMode = "p2p", activeRoute = "lan-v4", transportLabel = "LAN v4"),
      ),
    )
    assertEquals(
      "LAN",
      resolveHudTransportModeLabel(
        p2pProfile,
        ConnectionStats(activeTunnelMode = "p2p", activeRoute = "lan-v6", transportLabel = "LAN v6 (自动)"),
      ),
    )
    assertEquals(
      "P2P",
      resolveHudTransportModeLabel(
        p2pProfile,
        ConnectionStats(activeTunnelMode = "p2p", activeRoute = "p2p-v6", transportLabel = "P2P v6"),
      ),
    )
    assertEquals(
      "RDP 直连",
      resolveHudTransportModeLabel(
        ConnectionProfile(name = "win-pc", host = "127.0.0.1", transportMode = TransportMode.DIRECT_TCP),
        ConnectionStats(activeTunnelMode = "tcp", transportLabel = "TCP 直连"),
      ),
    )
    assertEquals(
      "Relay",
      resolveHudTransportModeLabel(
        relayProfile,
        ConnectionStats(activeTunnelMode = "relay", activeRoute = "relay-v4", transportLabel = "Relay v4"),
      ),
    )
    assertEquals(
      "Relay (Auto)",
      resolveHudTransportModeLabel(
        p2pProfile,
        ConnectionStats(activeTunnelMode = "relay", activeRoute = "relay-v4", transportLabel = "Relay v4 (自动)"),
      ),
    )
    assertEquals(
      "Relay",
      resolveHudTransportModeLabel(
        p2pProfile.copy(autoSwitchRelay = false),
        ConnectionStats(activeTunnelMode = "relay", activeRoute = "relay-v4", transportLabel = "Relay v4"),
      ),
    )
  }
}
