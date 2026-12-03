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
  }
}
