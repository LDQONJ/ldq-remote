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

  @Test
  fun hostIdentityConfigHelpersGenerateBuildParseAndDispatchOverBridge() {
    val randA = TunnelClientManager.generateRandomHostTokenHex()
    val randB = TunnelClientManager.generateRandomHostTokenHex()
    assertEquals(32, randA.length)
    assertTrue(randA.matches(Regex("^[0-9a-f]{32}$")))
    assertTrue(randA != randB)

    val saveJson = TunnelClientManager.buildHostConfigSaveJson(
      stateDir = " /tmp/ldq-host ",
      hostName = " Pixel 9 ",
      room = " room-pixel ",
      token = " tok-1234567890 ",
    )
    val saveMap = TunnelClientManager.parseJsonObject(saveJson)
    assertEquals("/tmp/ldq-host", saveMap["stateDir"]?.toString())
    assertEquals("Pixel 9", saveMap["hostName"]?.toString())
    assertEquals("room-pixel", saveMap["room"]?.toString())
    assertEquals("tok-1234567890", saveMap["token"]?.toString())

    val parsed = TunnelClientManager.parseHostConfigResponse(
      """{"ok":true,"fingerprint":"AABBCC112233","room":"Pixel_9-AABBCC11","token":"secret-token-1234"}""",
      "fallback",
    ).getOrThrow()
    assertEquals("AABBCC112233", parsed.fingerprint)
    assertEquals("Pixel_9-AABBCC11", parsed.room)
    assertEquals("secret-token-1234", parsed.token)

    val errRes = TunnelClientManager.parseHostConfigResponse(
      """{"ok":false,"error":"token too short"}""",
      "fallback",
    )
    assertTrue(errRes.isFailure)
    assertEquals("token too short", errRes.exceptionOrNull()?.message)

    var capturedGetArgs: Pair<String, String>? = null
    var capturedSaveReq = ""
    val bridge = object : TunnelBridge {
      override fun isAvailable(): Boolean = true
      override fun getLoadError(): String? = null
      override fun getLocalFingerprintJson(identityDir: String): String = """{"ok":true,"fingerprint":"AA"}"""
      override fun startJson(configJson: String): String = """{"ok":false}"""
      override fun getStatusJson(handle: Long): String = """{"connected":false}"""
      override fun stop(handle: Long) = Unit
      override fun hostGetConfigJson(stateDir: String, hostName: String): String {
        capturedGetArgs = stateDir to hostName
        return """{"ok":true,"fingerprint":"DEADBEEF01","room":"Pixel_9-DEADBEEF","token":"0123456789abcdef"}"""
      }
      override fun hostSaveConfigJson(requestJson: String): String {
        capturedSaveReq = requestJson
        return """{"ok":true,"fingerprint":"DEADBEEF01","room":"CustomRoom","token":"fedcba9876543210"}"""
      }
    }
    val mgr = TunnelClientManager(bridge = bridge, wifiHintJsonProvider = { "" })
    val loaded = mgr.getHostConfig("/tmp/ldq-host", "Pixel 9").getOrThrow()
    assertEquals("/tmp/ldq-host" to "Pixel 9", capturedGetArgs)
    assertEquals("Pixel_9-DEADBEEF", loaded.room)
    assertEquals("0123456789abcdef", loaded.token)

    val saved = mgr.saveHostConfig("/tmp/ldq-host", "Pixel 9", "CustomRoom", "fedcba9876543210").getOrThrow()
    val sentSave = TunnelClientManager.parseJsonObject(capturedSaveReq)
    assertEquals("CustomRoom", sentSave["room"]?.toString())
    assertEquals("fedcba9876543210", sentSave["token"]?.toString())
    assertEquals("CustomRoom", saved.room)
    assertEquals("fedcba9876543210", saved.token)
  }

  @Test
  fun bidirectionalUnpairBridgeSerializationAndParsingWorkIncludingLanOnly() {
    val peerHostFp = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
    val localHostFp = "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"
    val lanOnlyProfile = ConnectionProfile(
      id = "p-lan-unpair",
      name = "LAN Peer",
      host = "",
      tunnelServer = "",
      tunnelPort = 34880,
      tunnelRoom = "lan-room",
      tunnelToken = "lan-secret-tok",
      peerCertFingerprint = peerHostFp,
    )

    var capturedUnpairReq = ""
    var passiveOnlineCalled = false
    var passiveOfflineCalled = false
    var capturedAckFps = ""
    var capturedAckMax = 0L
    val bridge = object : TunnelBridge {
      override fun isAvailable(): Boolean = true
      override fun getLoadError(): String? = null
      override fun getLocalFingerprintJson(identityDir: String): String = """{"ok":true,"fingerprint":"CC"}"""
      override fun startJson(configJson: String): String = """{"ok":false}"""
      override fun getStatusJson(handle: Long): String = """{"connected":false}"""
      override fun stop(handle: Long) = Unit
      override fun unpairRemotePeerJson(requestJson: String): String {
        capturedUnpairReq = requestJson
        return """{"ok":true,"acked":true}"""
      }
      override fun hostUnpinClientPassiveJson(handle: Long, fp: String): String {
        passiveOnlineCalled = true
        return """{"ok":true,"trustedClients":[]}"""
      }
      override fun hostUnpinClientPassiveOfflineJson(stateDir: String, fp: String): String {
        passiveOfflineCalled = true
        return """{"ok":true,"trustedClients":[]}"""
      }
      override fun hostAckPendingUnpairsJson(handle: Long, stateDir: String, fpsJson: String, maxUnpairedAtMs: Long): String {
        capturedAckFps = fpsJson
        capturedAckMax = maxUnpairedAtMs
        return """{"ok":true,"pendingUnpairs":[]}"""
      }
    }

    val mgr = TunnelClientManager(bridge = bridge, wifiHintJsonProvider = { "" })
    val unpairRes = mgr.unpairRemotePeer(
      profile = lanOnlyProfile,
      identityDir = "/tmp/id",
      localHostFingerprint = localHostFp,
      unpairedAtMs = 999888777L,
    ).getOrThrow()
    assertTrue(unpairRes.acked)
    val unpairMap = TunnelClientManager.parseJsonObject(capturedUnpairReq)
    assertEquals(peerHostFp, unpairMap["peerFingerprint"]?.toString())
    assertEquals(localHostFp, unpairMap["localHostFingerprint"]?.toString())
    assertEquals("lan-room", unpairMap["room"]?.toString())
    assertEquals("lan-secret-tok", unpairMap["token"]?.toString())
    assertEquals("999888777", unpairMap["unpairedAtMs"]?.toString())

    mgr.hostUnpinClient(1L, peerHostFp, passive = true).getOrThrow()
    mgr.hostUnpinClientOffline("/tmp/host", peerHostFp, passive = true).getOrThrow()
    mgr.hostAckPendingUnpairs(1L, "/tmp/host", listOf(peerHostFp), 999888777L).getOrThrow()
    assertTrue(passiveOnlineCalled)
    assertTrue(passiveOfflineCalled)
    assertTrue(capturedAckFps.contains(peerHostFp))
    assertEquals(999888777L, capturedAckMax)

    val probeParsed = TunnelClientManager.parseProbeResponse(
      """{"ok":true,"results":[{"profileId":"p1","online":false,"peerUnpaired":true,"peerUnpairedAtMs":888888}]}"""
    ).getOrThrow()
    assertTrue(probeParsed["p1"]!!.peerUnpaired)
    assertEquals(888888L, probeParsed["p1"]!!.peerUnpairedAtMs)

    val hostStatus = TunnelClientManager.parseHostStatusResponse(
      """{"ok":true,"pendingUnpairs":[{"clientFingerprint":"$peerHostFp","hostFingerprint":"$localHostFp","deviceName":"Peer","unpairedAtMs":777777}]}"""
    ).getOrThrow()
    assertEquals(1, hostStatus.pendingUnpairs.size)
    assertEquals(777777L, hostStatus.pendingUnpairs[0].unpairedAtMs)

    val pairParsed = TunnelClientManager.parsePairResponse(
      """{"ok":true,"hostName":"H","hostFingerprint":"$peerHostFp","hostClientFingerprint":"$localHostFp","serverHost":"1.2.3.4","serverPort":34880,"room":"r","token":"t","pairedAtMs":555555}"""
    ).getOrThrow()
    assertEquals(555555L, pairParsed.pairedAtMs)
  }
}
