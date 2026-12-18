package com.ldq.rdp.tunnel

import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.TransportMode
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicLong
import java.util.concurrent.atomic.AtomicReference
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class IdleTunnelPrewarmSchedulerTest {

  private fun sampleProfile(
    id: String,
    room: String,
    mode: TransportMode = TransportMode.P2P_FIRST,
  ) = ConnectionProfile(
    id = id,
    name = "Device-$id",
    host = "192.168.1.10",
    transportMode = mode,
    tunnelServer = "relay.example.com",
    tunnelPort = 34880,
    tunnelRoom = room,
    tunnelToken = "tok-$id",
  )

  @Test
  fun prewarmsEligibleOnlineDevicesSeriallyAndSkipsRelayDirectOfflineDenied() {
    val activeDials = AtomicInteger(0)
    val maxConcurrent = AtomicInteger(0)
    val startedRooms = CopyOnWriteArrayList<String>()
    val startedConfigs = CopyOnWriteArrayList<String>()
    val closedRooms = CopyOnWriteArrayList<String>()
    val standbyClosedCount = AtomicInteger(0)
    val doneLatch = CountDownLatch(2)

    val bridge = object : TunnelBridge {
      override fun isAvailable(): Boolean = true
      override fun getLoadError(): String? = null
      override fun getLocalFingerprintJson(identityDir: String): String = """{"ok":true,"fingerprint":""}"""
      override fun startJson(configJson: String): String {
        val cur = activeDials.incrementAndGet()
        maxConcurrent.accumulateAndGet(cur, ::maxOf)
        try {
          Thread.sleep(60L)
          startedConfigs.add(configJson)
          val room = TunnelClientManager.parseJsonObject(configJson)["room"]?.toString().orEmpty()
          startedRooms.add(room)
          doneLatch.countDown()
          return """{"ok":true,"handle":0,"activeRoute":"p2p-v4","modeLabel":"P2P"}"""
        } finally {
          activeDials.decrementAndGet()
        }
      }
      override fun getStatusJson(handle: Long): String = """{"connected":true}"""
      override fun stop(handle: Long) = Unit
      override fun closeSharedRoom(room: String) {
        closedRooms.add(room)
      }
      override fun closeStandbyTunnels() {
        standbyClosedCount.incrementAndGet()
      }
      override fun listReadySharedRoomsJson(): String = """{"room-already-warm":{"route":"p2p-v4"}}"""
    }

    val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    try {
      val scheduler = IdleTunnelPrewarmScheduler(
        tunnelManager = TunnelClientManager(
          bridge = bridge,
          wifiHintJsonProvider = { "{}" },
          vpnHintJsonProvider = { "{}" },
          overlayDiscoveryEnabledProvider = { false },
        ),
        scope = scope,
        breatherMs = 10L,
      )

      val p1 = sampleProfile("p1", "room-1", TransportMode.P2P_FIRST)
      val pUnidir = sampleProfile("p-unidir", "room-unidir", TransportMode.P2P_FIRST)
      val pWarm = sampleProfile("p-warm", "room-already-warm", TransportMode.P2P_FIRST)
      val pRelay = sampleProfile("p-relay", "room-relay", TransportMode.RELAY_ONLY)
      val pDirect = sampleProfile("p-direct", "room-direct", TransportMode.DIRECT_TCP)
      val pOffline = sampleProfile("p-offline", "room-offline", TransportMode.P2P_FIRST)
      val pDenied = sampleProfile("p-denied", "room-denied", TransportMode.P2P_FIRST)

      val statuses = mapOf(
        p1.id to HostProbeStatus(profileId = p1.id, online = true, probed = true),
        pUnidir.id to HostProbeStatus(profileId = pUnidir.id, online = true, probed = true, controlDenied = false),
        pWarm.id to HostProbeStatus(profileId = pWarm.id, online = true, probed = true),
        pRelay.id to HostProbeStatus(profileId = pRelay.id, online = true, probed = true),
        pDirect.id to HostProbeStatus(profileId = pDirect.id, online = true, probed = true),
        pOffline.id to HostProbeStatus(profileId = pOffline.id, online = false, probed = true),
        pDenied.id to HostProbeStatus(profileId = pDenied.id, online = true, probed = true, controlDenied = true),
      )

      scheduler.onHostStatusesUpdated(
        profiles = listOf(p1, pUnidir, pWarm, pRelay, pDirect, pOffline, pDenied),
        statuses = statuses,
        identityDir = "/tmp/id",
      )

      assertTrue("expected both eligible devices to finish prewarming", doneLatch.await(5, TimeUnit.SECONDS))
      Thread.sleep(80L)

      assertEquals("prewarm must run strictly serially (1 at a time)", 1, maxConcurrent.get())
      assertEquals(listOf("room-1", "room-unidir"), startedRooms.toList())
      assertTrue(
        "prewarm must set idleStandby=true",
        startedConfigs.all { it.contains("\"idleStandby\":true") },
      )
      assertTrue("relay/denied rooms should be cleaned if standby existed", closedRooms.contains("room-relay"))
      assertTrue("controlDenied room should be cleaned if standby existed", closedRooms.contains("room-denied"))

      scheduler.onScreenOff()
      assertEquals(1, standbyClosedCount.get())
    } finally {
      scope.cancel()
    }
  }

  @Test
  fun appliesExponentialBackoffOnFailureAndResetsOnOfflineToOnlineTransition() {
    val nowMs = AtomicLong(1_000_000L)
    val dialCount = AtomicInteger(0)
    val firstAttemptLatch = CountDownLatch(1)
    val retryAfterOnlineLatch = CountDownLatch(2)

    val bridge = object : TunnelBridge {
      override fun isAvailable(): Boolean = true
      override fun getLoadError(): String? = null
      override fun getLocalFingerprintJson(identityDir: String): String = """{"ok":true,"fingerprint":""}"""
      override fun startJson(configJson: String): String {
        dialCount.incrementAndGet()
        firstAttemptLatch.countDown()
        retryAfterOnlineLatch.countDown()
        return """{"ok":false,"error":"punch timeout"}"""
      }
      override fun getStatusJson(handle: Long): String = """{"connected":false}"""
      override fun stop(handle: Long) = Unit
    }

    val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    try {
      val scheduler = IdleTunnelPrewarmScheduler(
        tunnelManager = TunnelClientManager(
          bridge = bridge,
          wifiHintJsonProvider = { "{}" },
          vpnHintJsonProvider = { "{}" },
          overlayDiscoveryEnabledProvider = { false },
        ),
        scope = scope,
        clockMs = { nowMs.get() },
        breatherMs = 5L,
      )

      val p = sampleProfile("p-fail", "room-fail", TransportMode.P2P_FIRST)
      val onlineStatus = mapOf(p.id to HostProbeStatus(profileId = p.id, online = true, probed = true))

      scheduler.onHostStatusesUpdated(listOf(p), onlineStatus, "/tmp/id")
      assertTrue(firstAttemptLatch.await(3, TimeUnit.SECONDS))
      Thread.sleep(60L)
      assertEquals(1, dialCount.get())

      // 10s later (< 30s backoff): must NOT retry while remaining online.
      nowMs.addAndGet(10_000L)
      scheduler.onHostStatusesUpdated(listOf(p), onlineStatus, "/tmp/id")
      Thread.sleep(100L)
      assertEquals("must respect 30s backoff after 1st failure", 1, dialCount.get())

      // Transition Offline -> Online immediately resets backoff and retries!
      scheduler.onHostStatusesUpdated(
        listOf(p),
        mapOf(p.id to HostProbeStatus(profileId = p.id, online = false, probed = true)),
        "/tmp/id",
      )
      scheduler.onHostStatusesUpdated(listOf(p), onlineStatus, "/tmp/id")
      assertTrue(retryAfterOnlineLatch.await(3, TimeUnit.SECONDS))
      assertEquals(2, dialCount.get())
    } finally {
      scope.cancel()
    }
  }

  @Test
  fun skipsPrewarmAndTearsDownStandbyWhenScreenLockedOrNonInteractive() {
    val dialCount = AtomicInteger(0)
    val standbyClosedCount = AtomicInteger(0)
    val bridge = object : TunnelBridge {
      override fun isAvailable(): Boolean = true
      override fun getLoadError(): String? = null
      override fun getLocalFingerprintJson(identityDir: String): String = """{"ok":true,"fingerprint":""}"""
      override fun startJson(configJson: String): String {
        dialCount.incrementAndGet()
        return """{"ok":true,"handle":0}"""
      }
      override fun getStatusJson(handle: Long): String = """{"connected":true}"""
      override fun stop(handle: Long) = Unit
      override fun closeStandbyTunnels() {
        standbyClosedCount.incrementAndGet()
      }
    }

    val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    try {
      val scheduler = IdleTunnelPrewarmScheduler(
        tunnelManager = TunnelClientManager(
          bridge = bridge,
          wifiHintJsonProvider = { "{}" },
          vpnHintJsonProvider = { "{}" },
          overlayDiscoveryEnabledProvider = { false },
        ),
        scope = scope,
        isScreenInteractive = { false },
        breatherMs = 5L,
      )
      val p = sampleProfile("p-lock", "room-lock", TransportMode.P2P_FIRST)
      val statuses = mapOf(p.id to HostProbeStatus(profileId = p.id, online = true, probed = true))

      scheduler.onHostStatusesUpdated(listOf(p), statuses, "/tmp/id")
      Thread.sleep(80L)

      assertEquals("must NOT prewarm when screen is locked or non-interactive", 0, dialCount.get())
      assertEquals("must tear down any standby tunnels when locked/non-interactive", 1, standbyClosedCount.get())
    } finally {
      scope.cancel()
    }
  }

  @Test
  fun penalizesPrematureDropsAndPreservesBackoffAcrossShortWifiFlaps() {
    val nowMs = AtomicLong(1_000_000L)
    val dialCount = AtomicInteger(0)
    val readyCallbackCount = AtomicInteger(0)
    val readyRoomsJson = AtomicReference("{}")
    val succeedNext = AtomicBoolean(true)

    val bridge = object : TunnelBridge {
      override fun isAvailable(): Boolean = true
      override fun getLoadError(): String? = null
      override fun getLocalFingerprintJson(identityDir: String): String = """{"ok":true,"fingerprint":""}"""
      override fun startJson(configJson: String): String {
        dialCount.incrementAndGet()
        return if (succeedNext.get()) {
          """{"ok":true,"handle":0,"localPort":12345,"activeRoute":"p2p-v4","modeLabel":"P2P"}"""
        } else {
          """{"ok":false,"error":"punch timeout"}"""
        }
      }
      override fun getStatusJson(handle: Long): String = """{"connected":true}"""
      override fun stop(handle: Long) = Unit
      override fun listReadySharedRoomsJson(): String = readyRoomsJson.get()
    }

    val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    try {
      val scheduler = IdleTunnelPrewarmScheduler(
        tunnelManager = TunnelClientManager(
          bridge = bridge,
          wifiHintJsonProvider = { "{}" },
          vpnHintJsonProvider = { "{}" },
          overlayDiscoveryEnabledProvider = { false },
        ),
        scope = scope,
        clockMs = { nowMs.get() },
        onRoomReady = { readyCallbackCount.incrementAndGet() },
        breatherMs = 5L,
      )
      val p = sampleProfile("p-wifi", "room-wifi", TransportMode.P2P_FIRST)
      val online = mapOf(p.id to HostProbeStatus(profileId = p.id, online = true, probed = true))
      val offline = mapOf(p.id to HostProbeStatus(profileId = p.id, online = false, probed = true))

      // 1. Prewarm connects, then drops within 40s (< 90s premature drop window).
      scheduler.onHostStatusesUpdated(listOf(p), online, "/tmp/id")
      Thread.sleep(80L)
      assertEquals(1, dialCount.get())
      assertEquals(1, readyCallbackCount.get())

      // Advance 40s: room disappeared from readyRooms -> penalized with 30s backoff (failCount=1)!
      nowMs.addAndGet(40_000L)
      readyRoomsJson.set("{}")
      succeedNext.set(false)
      scheduler.onHostStatusesUpdated(listOf(p), online, "/tmp/id")
      Thread.sleep(80L)
      assertEquals("premature drop (<90s) must apply 30s backoff instead of immediate redial", 1, dialCount.get())

      // Advance 35s (>30s backoff) -> 2nd dial attempt fails (failCount=2, 120s backoff).
      nowMs.addAndGet(35_000L)
      scheduler.onHostStatusesUpdated(listOf(p), online, "/tmp/id")
      Thread.sleep(80L)
      assertEquals(2, dialCount.get())

      // Simulate brief 50s Wi-Fi blacklist disconnect/reconnect flap (< 120s): MUST NOT reset backoff!
      nowMs.addAndGet(10_000L)
      scheduler.onHostStatusesUpdated(listOf(p), offline, "/tmp/id")
      nowMs.addAndGet(50_000L)
      scheduler.onHostStatusesUpdated(listOf(p), online, "/tmp/id")
      Thread.sleep(80L)
      assertEquals("short Wi-Fi offline flap after repeated failures must NOT reset 120s backoff", 2, dialCount.get())
    } finally {
      scope.cancel()
    }
  }
}
