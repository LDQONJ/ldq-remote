package com.ldq.rdp.ui.home

import com.ldq.rdp.host.AndroidHostUiState
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.SessionProtocol
import com.ldq.rdp.model.TransportMode
import com.ldq.rdp.rdp.ConnectionStats
import com.ldq.rdp.rdp.RdpSessionState
import com.ldq.rdp.tunnel.RemoteControllerInfo
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class DeviceControlStatusHelperTest {

  @Test
  fun matchesLocalFingerprintCaseInsensitivelyWithPrefixAndColons() {
    val fullFp = "AABBCCDDEEFF00112233445566778899AABBCCDDEEFF00112233445566778899"
    val colonFullFp = "aa:bb:cc:dd:ee:ff:00:11:22:33:44:55:66:77:88:99"
    val selfCtrl = RemoteControllerInfo(
      sessionId = "s1",
      clientFp = "aabbccddeeff0011",
      deviceName = "My Phone",
      deviceType = "android",
      protocol = "stream",
      startedAtMs = 1_000L,
    )
    val otherCtrl = RemoteControllerInfo(
      sessionId = "s2",
      clientFp = "1122334455667788",
      deviceName = "Office PC",
      deviceType = "pc",
      protocol = "rdp",
      startedAtMs = 2_000L,
    )

    assertTrue(isControllerSelf(selfCtrl, fullFp))
    assertTrue(isControllerSelf(selfCtrl, colonFullFp))
    assertFalse(isControllerSelf(otherCtrl, fullFp))
    assertFalse(isControllerSelf(selfCtrl, "short"))
    assertFalse(isControllerSelf(selfCtrl, ""))

    val externals = findExternalControllers(listOf(selfCtrl, otherCtrl), fullFp)
    assertEquals(1, externals.size)
    assertEquals("s2", externals.first().sessionId)
  }

  @Test
  fun formatsBadgesElapsedAndTakeoverMessages() {
    val fullFp = "AABBCCDDEEFF00112233445566778899AABBCCDDEEFF00112233445566778899"
    val selfOnly = listOf(
      RemoteControllerInfo(
        sessionId = "s1",
        clientFp = "aabbccddeeff0011",
        deviceName = "Phone",
        protocol = "stream",
        startedAtMs = 10_000L,
      )
    )
    val mixed = selfOnly + RemoteControllerInfo(
      sessionId = "s2",
      clientFp = "9988776655443322",
      deviceName = "Galaxy Tab S8+",
      protocol = "rdp",
      startedAtMs = 20_000L,
    )

    assertEquals("", formatDeviceControlledBadge(emptyList(), fullFp))
    assertEquals("本机远控中", formatDeviceControlledBadge(selfOnly, fullFp))
    assertEquals("2", formatDeviceControlledBadge(mixed, fullFp))
    assertEquals("1", formatDeviceControlledBadge(selfOnly, ""))

    assertEquals("00:00:00", formatControllerElapsed(0L, 50_000L))
    assertEquals("00:00:00", formatControllerElapsed(60_000L, 50_000L))
    assertEquals("03:15:36", formatControllerElapsed(1_000L, 1_000L + (3 * 3600 + 15 * 60 + 36) * 1000L))

    assertEquals(
      "当前正由 Galaxy Tab S8+ 远控（RDP），继续进入将接管该设备并断开对方连接。",
      formatTakeoverConfirmMessage(mixed.drop(1)),
    )
    assertEquals(
      "当前有 2 台设备（Phone、Galaxy Tab S8+）正在远控此设备，继续进入将接管并断开对方连接。",
      formatTakeoverConfirmMessage(mixed),
    )

    assertFalse(isControllerPc(RemoteControllerInfo(sessionId = "s1", clientFp = "11", deviceName = "Pixel", deviceType = "android")))
    assertFalse(isControllerPc(RemoteControllerInfo(sessionId = "s2", clientFp = "22", deviceName = "Tab", deviceType = "tablet")))
    assertTrue(isControllerPc(RemoteControllerInfo(sessionId = "s3", clientFp = "33", deviceName = "Office", deviceType = "pc")))
  }

  @Test
  fun visibleControllersAndCachedFilterExcludeSelfWhenInactive() {
    val fullFp = "AABBCCDDEEFF00112233445566778899AABBCCDDEEFF00112233445566778899"
    val selfCtrl = RemoteControllerInfo(
      sessionId = "s-self",
      clientFp = "aabbccddeeff0011",
      deviceName = "My Tab",
      deviceType = "tablet",
      protocol = "stream",
    )
    val extCtrl = RemoteControllerInfo(
      sessionId = "s-ext",
      clientFp = "9988776655443322",
      deviceName = "WorkPC",
      deviceType = "pc",
      protocol = "rdp",
    )
    val combined = listOf(selfCtrl, extCtrl)

    val cached = filterCachedExternalControllers(combined, fullFp)
    assertEquals(listOf(extCtrl), cached)
    assertTrue(filterCachedExternalControllers(combined, "").isEmpty())

    assertEquals(listOf(extCtrl), visibleControllersForHost(combined, fullFp, hasActiveSessionForHost = false))
    assertEquals(combined, visibleControllersForHost(combined, fullFp, hasActiveSessionForHost = true))
  }

  @Test
  fun homeLocalControlledCardShowsOnlyDuringActiveControlOrConsent() {
    assertFalse(shouldShowLocalControlledHomeCard(AndroidHostUiState()))
    assertFalse(
      shouldShowLocalControlledHomeCard(
        AndroidHostUiState(running = true, standbyActive = true, starting = false),
      ),
    )
    assertFalse(
      shouldShowLocalControlledHomeCard(
        AndroidHostUiState(running = true, hasMediaProjection = true, streaming = false),
      ),
    )
    assertTrue(
      shouldShowLocalControlledHomeCard(
        AndroidHostUiState(
          running = true,
          controllers = listOf(RemoteControllerInfo(sessionId = "s1", clientFp = "11", deviceName = "Tab")),
        ),
      ),
    )
    assertTrue(shouldShowLocalControlledHomeCard(AndroidHostUiState(running = true, streaming = true)))
    assertTrue(shouldShowLocalControlledHomeCard(AndroidHostUiState(awaitingConsentFrom = "HUAWEI")))

    assertFalse(hasHostSettingsAttention(AndroidHostUiState(running = true, standbyActive = true)))
    assertTrue(hasHostSettingsAttention(AndroidHostUiState(autoDegradedFromControl = true)))
    assertTrue(
      hasHostSettingsAttention(
        AndroidHostUiState(accessibilitySettingEnabled = true, accessibilityReady = false),
      ),
    )
    assertTrue(hasHostSettingsAttention(AndroidHostUiState(lastError = "权限失效")))
  }

  @Test
  fun formatsActiveRemoteSessionTagsLatencyAndNotices() {
    val streamP2p = ConnectionProfile(
      name = "HUAWEI S25 Ultra",
      host = "1.2.3.4",
      sessionProtocol = SessionProtocol.DIRECT_STREAM,
      transportMode = TransportMode.P2P_FIRST,
    )
    val p2pV6Stats = ConnectionStats(
      rttMs = 45.0,
      transportLabel = "P2P 直连",
      activeTunnelMode = "p2p",
      activeRoute = "p2p-v6",
      activeFamily = "v6",
    )
    assertEquals("串流 · P2P v6", formatActiveRemoteProtocolTransportTag(streamP2p, p2pV6Stats))
    assertEquals(
      ActiveSessionStatusBadge("45.0 ms", ActiveSessionTone.SUCCESS),
      resolveActiveRemoteLatencyBadge(streamP2p, p2pV6Stats, RdpSessionState.Connected(1080, 2400, "HUAWEI")),
    )

    val lanV4Stats = ConnectionStats(
      rttMs = 120.5,
      transportLabel = "LAN 直连",
      activeTunnelMode = "p2p",
      activeRoute = "lan-v4",
      activeFamily = "v4",
    )
    assertEquals("串流 · LAN v4", formatActiveRemoteProtocolTransportTag(streamP2p, lanV4Stats))

    val vLanV4Stats = ConnectionStats(
      rttMs = 18.0,
      transportLabel = "vLAN v4",
      activeTunnelMode = "p2p",
      activeRoute = "overlay-v4",
      activeFamily = "v4",
    )
    assertEquals("串流 · vLAN v4", formatActiveRemoteProtocolTransportTag(streamP2p, vLanV4Stats))
    assertEquals(
      ActiveSessionStatusBadge("120.5 ms", ActiveSessionTone.WARNING),
      resolveActiveRemoteLatencyBadge(streamP2p, lanV4Stats, RdpSessionState.Connected(1080, 2400, "HUAWEI")),
    )

    val relayStats = ConnectionStats(
      rttMs = -1.0,
      transportLabel = "中继转发",
      activeTunnelMode = "relay",
      activeRoute = "relay-v4",
      activeFamily = "v4",
    )
    assertEquals("串流 · 自动中继", formatActiveRemoteProtocolTransportTag(streamP2p, relayStats))
    assertEquals(
      "串流 · 中继",
      formatActiveRemoteProtocolTransportTag(streamP2p.copy(transportMode = TransportMode.RELAY_ONLY), relayStats),
    )
    assertEquals(
      ActiveSessionStatusBadge("探测中", ActiveSessionTone.SUCCESS),
      resolveActiveRemoteLatencyBadge(streamP2p, relayStats, RdpSessionState.Connected(1080, 2400, "HUAWEI")),
    )

    assertEquals("串流 · P2P", formatActiveRemoteProtocolTransportTag(streamP2p, null))

    val directTcp = streamP2p.copy(sessionProtocol = SessionProtocol.RDP, transportMode = TransportMode.DIRECT_TCP)
    assertEquals("RDP · 直连", formatActiveRemoteProtocolTransportTag(directTcp, null))
    assertEquals(
      ActiveSessionStatusBadge("直连", ActiveSessionTone.SUCCESS),
      resolveActiveRemoteLatencyBadge(directTcp, null, null),
    )

    assertNull(resolveActiveRemoteNotice(RdpSessionState.Connected(1920, 1080, "PC")))
    assertEquals(
      ActiveSessionStatusBadge("网络波动，正在尝试重连…", ActiveSessionTone.WARNING),
      resolveActiveRemoteNotice(RdpSessionState.Connecting("PC", detail = "", isReconnecting = true)),
    )
    assertEquals(
      ActiveSessionStatusBadge("更新完成后将自动重连 (12s)", ActiveSessionTone.WARNING),
      resolveActiveRemoteNotice(RdpSessionState.HostUpdating("PC", waitSeconds = 12)),
    )
    assertEquals(
      ActiveSessionStatusBadge("连接超时", ActiveSessionTone.DANGER),
      resolveActiveRemoteNotice(RdpSessionState.Error("连接超时")),
    )
    assertEquals(
      ActiveSessionStatusBadge("连接中断", ActiveSessionTone.DANGER),
      resolveActiveRemoteLatencyBadge(streamP2p, p2pV6Stats, RdpSessionState.Error("连接超时")),
    )
  }
}
