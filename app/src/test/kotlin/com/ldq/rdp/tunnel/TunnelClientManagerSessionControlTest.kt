package com.ldq.rdp.tunnel

import com.ldq.rdp.model.ConnectionProfile
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class TunnelClientManagerSessionControlTest {

  @Test
  fun parsesProbeActiveControllersAndStatusSessionEndedFields() {
    val probeRaw = """{
      "ok": true,
      "results": [{
        "profileId": "p1",
        "online": true,
        "latencyMs": 32,
        "probeRoute": "relay",
        "hostLastSeenMs": 1700000000000,
        "hostName": "HUAWEI",
        "wallpaperHash": "abc123",
        "peerFingerprint": "DEADBEEF",
        "activeControllers": [
          {
            "sessionId": "sess-1",
            "clientFp": "0011223344556677",
            "deviceName": "Galaxy Tab S8+",
            "deviceType": "android",
            "protocol": "stream",
            "startedAtMs": 1700000100000
          }
        ]
      }]
    }"""
    val parsed = TunnelClientManager.parseProbeResponse(probeRaw).getOrThrow()
    val st = parsed["p1"]!!
    assertTrue(st.online)
    assertEquals(1, st.activeControllers.size)
    assertEquals("sess-1", st.activeControllers[0].sessionId)
    assertEquals("0011223344556677", st.activeControllers[0].clientFp)
    assertEquals("Galaxy Tab S8+", st.activeControllers[0].deviceName)
    assertEquals("android", st.activeControllers[0].deviceType)
    assertEquals("stream", st.activeControllers[0].protocol)
    assertEquals(1700000100000L, st.activeControllers[0].startedAtMs)

    val statusSnap = TunnelClientManager.parseStatusJson(
      """{"connected":false,"sessionEndedReason":"taken_over","sessionEndedBy":"WorkPC"}"""
    )!!
    assertEquals("taken_over", statusSnap.sessionEndedReason)
    assertEquals("WorkPC", statusSnap.sessionEndedBy)
  }

  @Test
  fun buildsStartAndKickPayloadsAndDispatchesKickOverBridge() {
    val profile = ConnectionProfile(
      id = "p1",
      name = "WorkHost",
      host = "1.2.3.4",
      tunnelServer = "relay.example.com",
      tunnelPort = 34880,
      tunnelRoom = "room-1",
      tunnelToken = "tok-1",
      peerCertFingerprint = "AABBCCDD",
    )
    val endpoint = TunnelClientManager.resolveEndpointConfig(profile, "/tmp/id")
    val startJson = TunnelClientManager.buildStartConfigJson(endpoint)
    val startMap = TunnelClientManager.parseJsonObject(startJson)
    assertTrue(startMap["deviceName"]?.toString()?.isNotBlank() == true)
    assertEquals("android", startMap["deviceType"]?.toString())

    var capturedKickJson = ""
    val bridge = object : TunnelBridge {
      override fun isAvailable(): Boolean = true
      override fun getLoadError(): String? = null
      override fun getLocalFingerprintJson(identityDir: String): String = """{"ok":true,"fingerprint":"AA"}"""
      override fun startJson(configJson: String): String = """{"ok":false}"""
      override fun getStatusJson(handle: Long): String = """{"connected":false}"""
      override fun stop(handle: Long) = Unit
      override fun kickRemoteSessionJson(requestJson: String): String {
        capturedKickJson = requestJson
        return """{"ok":true,"kickedCount":1,"controllers":[]}"""
      }
    }
    val mgr = TunnelClientManager(bridge = bridge, wifiHintJsonProvider = { "" })
    val res = mgr.kickRemoteSession(profile, "/tmp/id", sessionId = "sess-9").getOrThrow()
    assertEquals(1, res.kickedCount)
    assertTrue(res.controllers.isEmpty())

    val reqMap = TunnelClientManager.parseJsonObject(capturedKickJson)
    assertEquals("room-1", reqMap["room"]?.toString())
    assertEquals("sess-9", reqMap["sessionId"]?.toString())
    assertEquals("AABBCCDD", reqMap["peerFingerprint"]?.toString())
  }

  @Test
  fun parsesHostStandbyConfigAndConsentPollResponses() {
    val startJson = TunnelClientManager.buildStartHostJson(
      HostStartConfig(
        stateDir = "/tmp/ldq-host",
        hostName = "Galaxy S22",
        streamTargetAddr = "pending",
        onDemandStream = true,
        registerIntervalSec = 12,
        standbyRegisterIntervalSec = 25,
      ),
    )
    val startMap = TunnelClientManager.parseJsonObject(startJson)
    assertEquals("true", startMap["onDemandStream"]?.toString())
    assertEquals("12", startMap["registerIntervalSec"]?.toString())
    assertEquals("25", startMap["standbyRegisterIntervalSec"]?.toString())
    assertEquals("pending", startMap["streamTargetAddr"]?.toString())

    val emptyPoll = TunnelClientManager.parseHostStreamConsentPollResponse("""{"ok":true,"hasEvent":false}""").getOrThrow()
    assertEquals(null, emptyPoll)

    val reqPoll = TunnelClientManager.parseHostStreamConsentPollResponse(
      """{"ok":true,"hasEvent":true,"event":{"type":"request","reqId":7,"clientFp":"AA11","clientName":"MyPC","deviceType":"windows","timeoutSec":45}}""",
    ).getOrThrow()!!
    assertEquals("request", reqPoll.type)
    assertEquals(7L, reqPoll.reqId)
    assertEquals("MyPC", reqPoll.clientName)
    assertEquals(45, reqPoll.timeoutSec)

    val resolved = TunnelClientManager.parseHostStreamConsentRespondResponse("""{"ok":true,"resolved":true}""").getOrThrow()
    assertTrue(resolved)
  }
}
