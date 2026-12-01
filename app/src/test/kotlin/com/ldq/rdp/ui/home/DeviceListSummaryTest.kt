package com.ldq.rdp.ui.home

import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.SessionProtocol
import com.ldq.rdp.model.TransportMode
import com.ldq.rdp.tunnel.HostProbeStatus
import org.junit.Assert.assertEquals
import org.junit.Test

class DeviceListSummaryTest {
  @Test
  fun formatsOnlyLatencyProtocolAndTransportCleanly() {
    val streamRelay = ConnectionProfile(
      name = "hk-win",
      host = "1.2.3.4",
      sessionProtocol = SessionProtocol.DIRECT_STREAM,
      transportMode = TransportMode.RELAY_ONLY,
      width = 2560,
      height = 1440,
      streamFps = 60,
    )
    assertEquals(
      "15ms · 串流 · 中继",
      formatDeviceListSummary(
        profile = streamRelay,
        isOnline = true,
        isOffline = false,
        probeStatus = HostProbeStatus(profileId = "1", online = true, probed = true, latencyMs = 15L),
      ),
    )

    val rdpRelay = streamRelay.copy(sessionProtocol = SessionProtocol.RDP, width = 0, height = 0)
    assertEquals(
      "57ms · RDP · 中继",
      formatDeviceListSummary(
        profile = rdpRelay,
        isOnline = true,
        isOffline = false,
        probeStatus = HostProbeStatus(profileId = "2", online = true, probed = true, latencyMs = 57L),
      ),
    )

    val streamP2p = streamRelay.copy(transportMode = TransportMode.P2P_FIRST)
    assertEquals(
      "12ms · 串流 · P2P",
      formatDeviceListSummary(
        profile = streamP2p,
        isOnline = true,
        isOffline = false,
        probeStatus = HostProbeStatus(profileId = "3", online = true, probed = true, latencyMs = 12L, probeRoute = "p2p"),
      ),
    )

    assertEquals(
      "8ms · 串流 · LAN",
      formatDeviceListSummary(
        profile = streamP2p,
        isOnline = true,
        isOffline = false,
        probeStatus = HostProbeStatus(profileId = "3-lan", online = true, probed = true, latencyMs = 8L, probeRoute = "lan"),
      ),
    )

    assertEquals(
      "在线 · 串流 · P2P",
      formatDeviceListSummary(
        profile = streamP2p,
        isOnline = true,
        isOffline = false,
        probeStatus = HostProbeStatus(profileId = "3-unmeasured", online = true, probed = true, latencyMs = 0L, probeRoute = "p2p"),
      ),
    )

    val rdpDirect = rdpRelay.copy(transportMode = TransportMode.DIRECT_TCP)
    assertEquals(
      "RDP · 直连",
      formatDeviceListSummary(
        profile = rdpDirect,
        isOnline = true,
        isOffline = false,
        probeStatus = HostProbeStatus(profileId = "4", online = true, probed = true, latencyMs = 0L),
      ),
    )

    assertEquals(
      "离线 · 串流 · P2P",
      formatDeviceListSummary(
        profile = streamP2p,
        isOnline = false,
        isOffline = true,
        probeStatus = HostProbeStatus(profileId = "5", online = false, probed = true, latencyMs = 20L),
      ),
    )
  }
}
