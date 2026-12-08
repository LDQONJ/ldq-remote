package com.ldq.rdp.rdp

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Test

class DirectStreamProtocolSessionEndedTest {

  @Test
  fun parsesSessionEndedAndFormatsReasonMessages() {
    val takeover = DirectStreamProtocol.parseSessionEnded(
      """{"reason":"taken_over","by":"Galaxy Tab S8+"}""".toByteArray(Charsets.UTF_8),
    )
    assertEquals("taken_over", takeover.reason)
    assertEquals("Galaxy Tab S8+", takeover.by)
    assertEquals(
      "当前远控已被 Galaxy Tab S8+ 接管",
      DirectStreamProtocol.formatSessionEndedMessage(takeover.reason, takeover.by),
    )

    val takeoverAnon = DirectStreamProtocol.parseSessionEnded(
      """{"reason":"taken_over"}""".toByteArray(Charsets.UTF_8),
    )
    assertEquals(
      "当前远控已被其他设备接管",
      DirectStreamProtocol.formatSessionEndedMessage(takeoverAnon.reason, takeoverAnon.by),
    )

    val kicked = DirectStreamProtocol.parseSessionEnded(
      """{"reason":"kicked","by":"OFFICE-PC"}""".toByteArray(Charsets.UTF_8),
    )
    assertEquals("kicked", kicked.reason)
    assertEquals("OFFICE-PC", kicked.by)
    assertEquals(
      "当前远控已被 OFFICE-PC 远程断开",
      DirectStreamProtocol.formatSessionEndedMessage(kicked.reason, kicked.by),
    )

    val malformed = DirectStreamProtocol.parseSessionEnded("not-json".toByteArray(Charsets.UTF_8))
    assertEquals("kicked", malformed.reason)
    assertEquals("", malformed.by)
    assertEquals(
      "当前远控已被远程断开",
      DirectStreamProtocol.formatSessionEndedMessage(malformed.reason, malformed.by),
    )

    val rejected = DirectStreamProtocol.parseSessionEnded(
      """{"reason":"consent_rejected","by":"Galaxy S22 Ultra"}""".toByteArray(Charsets.UTF_8),
    )
    assertEquals("consent_rejected", rejected.reason)
    assertEquals("Galaxy S22 Ultra 拒绝了屏幕共享授权", DirectStreamProtocol.formatSessionEndedMessage(rejected.reason, rejected.by))

    val timedOut = DirectStreamProtocol.parseSessionEnded(
      """{"reason":"consent_timeout","by":"Pixel 9"}""".toByteArray(Charsets.UTF_8),
    )
    assertEquals("consent_timeout", timedOut.reason)
    assertEquals("等待 Pixel 9 确认屏幕共享超时", DirectStreamProtocol.formatSessionEndedMessage(timedOut.reason, timedOut.by))

    val locked = DirectStreamProtocol.parseSessionEnded(
      """{"reason":"host_locked","by":"Phone"}""".toByteArray(Charsets.UTF_8),
    )
    assertEquals("host_locked", locked.reason)
    assertEquals("Phone 已锁屏，无法启用屏幕共享", DirectStreamProtocol.formatSessionEndedMessage(locked.reason, locked.by))

    val controlDenied = DirectStreamProtocol.parseSessionEnded(
      """{"reason":"control_denied","by":"Host-B"}""".toByteArray(Charsets.UTF_8),
    )
    assertEquals(DirectStreamProtocol.SESSION_ENDED_REASON_CONTROL_DENIED, controlDenied.reason)
    assertEquals("Host-B", controlDenied.by)
    assertEquals("Host-B 未允许你控制此设备", DirectStreamProtocol.formatSessionEndedMessage(controlDenied.reason, controlDenied.by))
    assertEquals("对方未允许你控制此设备", DirectStreamProtocol.formatSessionEndedMessage("control_denied", ""))

    val awaiting = DirectStreamProtocol.parseHostAwaitingConsent(
      """{"host":"Galaxy S22 Ultra","timeoutSec":60}""".toByteArray(Charsets.UTF_8),
    )
    assertEquals(0x0D, DirectStreamProtocol.MSG_HOST_AWAITING_CONSENT)
    assertEquals("Galaxy S22 Ultra", awaiting.hostName)
    assertEquals(60, awaiting.timeoutSec)
  }

  @Test
  fun transientReconnectAbortsWhenSessionEnded() {
    val plan = DirectStreamEngine.evaluateTransientReconnectPlan(
      manualDisconnect = false,
      sessionEstablished = true,
      currentAttempts = 0,
      profile = com.ldq.rdp.model.ConnectionProfile(
        name = "Win",
        host = "10.0.0.2",
        transportMode = com.ldq.rdp.model.TransportMode.P2P_FIRST,
      ),
      tunnelSnap = null,
      currentPreferredRoute = "",
      currentPreferredAddr = "",
      sessionEndedReason = "taken_over",
    )
    assertFalse(plan.shouldRetry)

    val planFromSnap = DirectStreamEngine.evaluateTransientReconnectPlan(
      manualDisconnect = false,
      sessionEstablished = true,
      currentAttempts = 0,
      profile = com.ldq.rdp.model.ConnectionProfile(
        name = "Win",
        host = "10.0.0.2",
        transportMode = com.ldq.rdp.model.TransportMode.P2P_FIRST,
      ),
      tunnelSnap = com.ldq.rdp.tunnel.TunnelStatusSnapshot(
        connected = false,
        sessionEndedReason = "kicked",
        sessionEndedBy = "PC-A",
      ),
      currentPreferredRoute = "",
      currentPreferredAddr = "",
    )
    assertFalse(planFromSnap.shouldRetry)

    val deniedPlan = DirectStreamEngine.evaluateTransientReconnectPlan(
      manualDisconnect = false,
      sessionEstablished = true,
      currentAttempts = 0,
      profile = com.ldq.rdp.model.ConnectionProfile(
        name = "Win",
        host = "10.0.0.2",
        transportMode = com.ldq.rdp.model.TransportMode.P2P_FIRST,
      ),
      tunnelSnap = com.ldq.rdp.tunnel.TunnelStatusSnapshot(
        connected = false,
        sessionEndedReason = DirectStreamProtocol.SESSION_ENDED_REASON_CONTROL_DENIED,
        sessionEndedBy = "PC-B",
      ),
      currentPreferredRoute = "",
      currentPreferredAddr = "",
    )
    assertFalse(deniedPlan.shouldRetry)
  }
}
