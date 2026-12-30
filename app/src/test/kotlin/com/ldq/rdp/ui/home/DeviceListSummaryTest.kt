package com.ldq.rdp.ui.home

import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.SessionProtocol
import com.ldq.rdp.model.TransportMode
import com.ldq.rdp.tunnel.HostProbeStatus
import com.ldq.rdp.tunnel.TunnelStatusSnapshot
import com.ldq.rdp.ui.components.MinimalGlyph
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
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

  @Test
  fun formatsDeviceDetailHeaderWithoutRedundantRouteAndMergesDetailRows() {
    val streamP2p = ConnectionProfile(
      name = "HUAWEI",
      host = "1.2.3.4",
      sessionProtocol = SessionProtocol.DIRECT_STREAM,
      transportMode = TransportMode.P2P_FIRST,
      width = 3088,
      height = 1440,
      streamFps = 60,
    )
    assertEquals(
      "在线 · 35ms",
      formatDeviceDetailStatusLabel(
        profile = streamP2p,
        isLiveSession = false,
        isOnline = true,
        isOffline = false,
        isPaired = true,
        hasManualTunnel = false,
        probeStatus = HostProbeStatus(profileId = "1", online = true, probed = true, latencyMs = 35L, probeRoute = "p2p"),
      ),
    )
    assertEquals(
      "在线",
      formatDeviceDetailStatusLabel(
        profile = streamP2p,
        isLiveSession = false,
        isOnline = true,
        isOffline = false,
        isPaired = true,
        hasManualTunnel = false,
        probeStatus = HostProbeStatus(profileId = "1", online = true, probed = true, latencyMs = 0L, probeRoute = "lan"),
      ),
    )
    assertEquals(
      "未允许控制 · 35ms",
      formatDeviceDetailStatusLabel(
        profile = streamP2p,
        isLiveSession = false,
        isOnline = true,
        isOffline = false,
        isPaired = true,
        hasManualTunnel = false,
        probeStatus = HostProbeStatus(
          profileId = "1",
          online = true,
          probed = true,
          latencyMs = 35L,
          probeRoute = "p2p",
          controlDenied = true,
        ),
      ),
    )
    assertEquals(
      "未允许控制",
      formatDeviceDetailStatusLabel(
        profile = streamP2p,
        isLiveSession = false,
        isOnline = true,
        isOffline = false,
        isPaired = true,
        hasManualTunnel = false,
        probeStatus = HostProbeStatus(
          profileId = "1",
          online = true,
          probed = true,
          latencyMs = 0L,
          probeRoute = "lan",
          controlDenied = true,
        ),
      ),
    )
    assertEquals("显示参数" to "3088×1440 · 60fps", formatDeviceDetailResolutionAndFps(streamP2p))
    assertEquals(
      "串流 · P2P",
      formatDeviceDetailProtocolAndTransport(
        profile = streamP2p,
        isOnline = true,
        probeStatus = HostProbeStatus(profileId = "1", online = true, probed = true, latencyMs = 35L, probeRoute = "p2p"),
      ),
    )

    val rdpDirect = streamP2p.copy(sessionProtocol = SessionProtocol.RDP, transportMode = TransportMode.DIRECT_TCP)
    assertEquals("目标分辨率" to "3088×1440", formatDeviceDetailResolutionAndFps(rdpDirect))
    assertEquals(
      "RDP · 直连",
      formatDeviceDetailProtocolAndTransport(profile = rdpDirect, isOnline = false, probeStatus = null),
    )
  }

  @Test
  fun exposesControlPanelAlignedSettingsSectionsForHorizontalTileBar() {
    assertEquals(
      listOf(
        Triple("显示画质", "显示与画质", MinimalGlyph.NAV_DISPLAY),
        Triple("键鼠触控", "键鼠与触控", MinimalGlyph.NAV_INPUT),
        Triple("安全隐私", "安全与隐私", MinimalGlyph.NAV_SECURITY),
        Triple("网络线路", "网络与线路", MinimalGlyph.NAV_NETWORK),
        Triple("P2P 设置", "P2P 设置", MinimalGlyph.NAV_P2P),
        Triple("声音设置", "声音设置", MinimalGlyph.NAV_AUDIO),
        Triple("更多设置", "更多设置", MinimalGlyph.NAV_MORE),
      ),
      ProfileSettingsSection.entries.map { Triple(it.tileLabel, it.dialogTitle, it.glyph) },
    )
  }

  @Test
  fun exposesFileTransferTileInDetailRowAndResolvesStandaloneTunnelAvailabilityAndRoutes() {
    val specs = buildDeviceDetailTileSpecs()
    assertEquals(
      listOf("显示画质", "键鼠触控", "安全隐私", "网络线路", "终端", "文件传输", "端口映射", "P2P 设置", "声音设置", "更多设置"),
      specs.map { it.label },
    )
    assertEquals(MinimalGlyph.NAV_TERMINAL, specs.first { it.kind == DeviceDetailTileKind.TERMINAL }.glyph)
    assertEquals(MinimalGlyph.NAV_FILES, specs.first { it.kind == DeviceDetailTileKind.FILE_TRANSFER }.glyph)
    assertEquals(MinimalGlyph.NAV_PORT_FORWARD, specs.first { it.kind == DeviceDetailTileKind.PORT_FORWARD }.glyph)

    val streamP2p = ConnectionProfile(
      name = "win",
      host = "1.2.3.4",
      sessionProtocol = SessionProtocol.DIRECT_STREAM,
      transportMode = TransportMode.P2P_FIRST,
    )
    val rdpRelay = streamP2p.copy(sessionProtocol = SessionProtocol.RDP, transportMode = TransportMode.RELAY_ONLY)
    val rdpDirect = streamP2p.copy(sessionProtocol = SessionProtocol.RDP, transportMode = TransportMode.DIRECT_TCP)
    assertTrue(canOpenStandaloneFileTransfer(streamP2p))
    assertTrue(canOpenStandaloneFileTransfer(rdpRelay))
    assertFalse(canOpenStandaloneFileTransfer(rdpDirect))

    assertEquals("", resolveStandaloneTunnelRouteLabel(null))
    assertEquals("", resolveStandaloneTunnelRouteLabel(TunnelStatusSnapshot(connected = false)))
    assertEquals("LAN 直连", resolveStandaloneTunnelRouteLabel(TunnelStatusSnapshot(connected = true, mode = "p2p", activeRoute = "lan")))
    assertEquals("P2P 直连", resolveStandaloneTunnelRouteLabel(TunnelStatusSnapshot(connected = true, mode = "p2p", activeRoute = "p2p")))
    assertEquals("中继", resolveStandaloneTunnelRouteLabel(TunnelStatusSnapshot(connected = true, mode = "relay", activeRoute = "relay")))
  }

  @Test
  fun formatsAndroidDeviceDetailResolutionUsing5TierSummary() {
    val autoPhone = ConnectionProfile(
      name = "Galaxy S23 Ultra",
      host = "1.2.3.4",
      hostOs = "android",
      hostScreenWidth = 1440,
      hostScreenHeight = 3088,
      androidResolutionMode = "auto",
      sessionProtocol = SessionProtocol.DIRECT_STREAM,
      streamFps = 60,
    )
    assertEquals("显示参数" to "自动 · 60fps", formatDeviceDetailResolutionAndFps(autoPhone))

    val midPhone = autoPhone.copy(androidResolutionMode = "1920")
    assertEquals("显示参数" to "896×1920 · 60fps", formatDeviceDetailResolutionAndFps(midPhone))

    val nativePhone = autoPhone.copy(androidResolutionMode = "native")
    assertEquals("显示参数" to "1440×3088 (原生) · 60fps", formatDeviceDetailResolutionAndFps(nativePhone))
  }
}
