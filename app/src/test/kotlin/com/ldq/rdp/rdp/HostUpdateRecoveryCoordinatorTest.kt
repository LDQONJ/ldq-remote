package com.ldq.rdp.rdp

import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.TransportMode
import com.ldq.rdp.tunnel.TunnelBridge
import com.ldq.rdp.tunnel.TunnelClientManager
import com.ldq.rdp.tunnel.TunnelStartResult
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicLong
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class HostUpdateRecoveryCoordinatorTest {

  @Test
  fun waitsForSettleThenPollsUntilHostReadyAndAutoReconnects() {
    val probeCalls = AtomicInteger(0)
    val startCalls = AtomicInteger(0)
    val fakeNowMs = AtomicLong(10_000L)

    val bridge = object : TunnelBridge {
      override fun isAvailable(): Boolean = true
      override fun getLoadError(): String? = null
      override fun getLocalFingerprintJson(identityDir: String): String = """{"ok":true}"""

      override fun probeHostsJson(requestJson: String): String {
        val n = probeCalls.incrementAndGet()
        val online = n >= 2
        return """{"ok":true,"results":[{"profileId":"host-1","online":$online}]}"""
      }

      override fun startJson(configJson: String): String {
        val n = startCalls.incrementAndGet()
        // First dial shortly after online probe simulates host still finishing startup; second succeeds.
        return if (n == 1) {
          """{"ok":false,"error":"still starting"}"""
        } else {
          """{"ok":true,"handle":99,"localPort":42100,"localStreamPort":42101,"mode":"relay","modeLabel":"中继"}"""
        }
      }

      override fun getStatusJson(handle: Long): String = "{}"
      override fun stop(handle: Long) = Unit
    }

    val states = CopyOnWriteArrayList<RdpSessionState.HostUpdating>()
    val recoveredLatch = CountDownLatch(1)
    var recoveredResult: TunnelStartResult? = null

    val coord = HostUpdateRecoveryCoordinator(
      tunnelManager = TunnelClientManager(bridge),
      sleepFn = { ms ->
        Thread.sleep(5)
        fakeNowMs.addAndGet(ms)
      },
      clockMsFn = { fakeNowMs.get() },
    )

    val profile = ConnectionProfile(
      id = "host-1",
      name = "Work PC",
      host = "192.0.2.10",
      tunnelServer = "relay.example.com",
      tunnelRoom = "work-pc",
      tunnelToken = "tok",
      transportMode = TransportMode.P2P_FIRST,
    )

    assertTrue(
      coord.startWait(
        profile = profile,
        identityDir = "/tmp/id",
        preferredRoute = "",
        preferredAddr = "",
        emitState = { states.add(it) },
        onRecovered = { started ->
          recoveredResult = started
          coord.complete()
          recoveredLatch.countDown()
        },
      ),
    )

    assertTrue("expected HostUpdateRecoveryCoordinator to recover", recoveredLatch.await(5, TimeUnit.SECONDS))
    assertEquals(99L, recoveredResult?.handle)
    assertEquals(42101, recoveredResult?.localStreamPort)
    assertTrue("expected initial settle ticks without premature probes", states.size >= 3)
    assertTrue(probeCalls.get() >= 2)
    assertEquals(2, startCalls.get())
    assertFalse(coord.isActive())
  }

  @Test
  fun timerContinuesIncrementingPastThreeSecondsWhileProbeOrDialBlocks() {
    val fakeNowMs = AtomicLong(20_000L)
    val startCalls = AtomicInteger(0)

    val bridge = object : TunnelBridge {
      override fun isAvailable(): Boolean = true
      override fun getLoadError(): String? = null
      override fun getLocalFingerprintJson(identityDir: String): String = """{"ok":true}"""
      override fun probeHostsJson(requestJson: String): String =
        """{"ok":true,"results":[{"profileId":"host-1","online":true}]}"""

      override fun startJson(configJson: String): String {
        val n = startCalls.incrementAndGet()
        if (n == 1) {
          // Simulate a multi-second tunnel dial while the host is still restarting; the UI counter
          // must continue advancing beyond 3 seconds instead of freezing.
          Thread.sleep(360)
          return """{"ok":false,"error":"host restarting"}"""
        }
        return """{"ok":true,"handle":101,"localPort":42100,"localStreamPort":42101,"mode":"relay","modeLabel":"中继"}"""
      }

      override fun getStatusJson(handle: Long): String = "{}"
      override fun stop(handle: Long) = Unit
    }

    val states = CopyOnWriteArrayList<RdpSessionState.HostUpdating>()
    val recoveredLatch = CountDownLatch(1)
    val coord = HostUpdateRecoveryCoordinator(
      tunnelManager = TunnelClientManager(bridge),
      sleepFn = { ms ->
        // Compress 1000ms ticks to 60ms real wall-clock in unit tests so we exercise the live ticker.
        Thread.sleep((ms / 16L).coerceAtLeast(25L))
        fakeNowMs.addAndGet(ms)
      },
      clockMsFn = { fakeNowMs.get() },
    )

    val profile = ConnectionProfile(
      id = "host-1",
      name = "Work PC",
      host = "192.0.2.10",
      tunnelServer = "relay.example.com",
      tunnelRoom = "work-pc",
      tunnelToken = "tok",
      transportMode = TransportMode.P2P_FIRST,
    )

    assertTrue(
      coord.startWait(
        profile = profile,
        identityDir = "/tmp/id",
        preferredRoute = "p2p-v4",
        preferredAddr = "198.51.100.1:49365",
        emitState = { states.add(it) },
        onRecovered = {
          coord.complete()
          recoveredLatch.countDown()
        },
      ),
    )

    assertTrue(recoveredLatch.await(5, TimeUnit.SECONDS))
    val distinctSecs = states.map { it.waitSeconds }.distinct()
    val maxWaitSec = distinctSecs.maxOrNull() ?: 0
    assertTrue("expected waitSeconds to keep ticking past 3s while dial blocked, states=$distinctSecs", maxWaitSec >= 5)
    assertEquals("expected uninterrupted +1s increments without skipping seconds", (0..maxWaitSec).toList(), distinctSecs)
    assertFalse(coord.isActive())
  }

  @Test
  fun continuesWaitingAndRetriesWhenPostRecoveryHandshakeFailsBeforeConnected() {
    val fakeNowMs = AtomicLong(30_000L)
    val startCalls = AtomicInteger(0)
    val recoverAttempts = AtomicInteger(0)

    val bridge = object : TunnelBridge {
      override fun isAvailable(): Boolean = true
      override fun getLoadError(): String? = null
      override fun getLocalFingerprintJson(identityDir: String): String = """{"ok":true}"""
      override fun probeHostsJson(requestJson: String): String =
        """{"ok":true,"results":[{"profileId":"host-1","online":true}]}"""

      override fun startJson(configJson: String): String {
        val handle = 200L + startCalls.incrementAndGet()
        return """{"ok":true,"handle":$handle,"localPort":42100,"localStreamPort":42101,"mode":"p2p","modeLabel":"P2P"}"""
      }

      override fun getStatusJson(handle: Long): String = "{}"
      override fun stop(handle: Long) = Unit
    }

    val states = CopyOnWriteArrayList<RdpSessionState.HostUpdating>()
    val connectedLatch = CountDownLatch(1)
    var finalHandle = 0L

    val coord = HostUpdateRecoveryCoordinator(
      tunnelManager = TunnelClientManager(bridge),
      sleepFn = { ms ->
        Thread.sleep(10)
        fakeNowMs.addAndGet(ms)
      },
      clockMsFn = { fakeNowMs.get() },
    )

    val profile = ConnectionProfile(
      id = "host-1",
      name = "Work PC",
      host = "192.0.2.10",
      tunnelServer = "relay.example.com",
      tunnelRoom = "work-pc",
      tunnelToken = "tok",
      transportMode = TransportMode.P2P_FIRST,
    )

    assertTrue(
      coord.startWait(
        profile = profile,
        identityDir = "/tmp/id",
        preferredRoute = "",
        preferredAddr = "",
        emitState = { states.add(it) },
        onRecovered = { started ->
          val attempt = recoverAttempts.incrementAndGet()
          if (attempt == 1) {
            // Simulate streamer encoder still warming up on first connection attempt right after service restart.
            coord.refreshVerifyDeadline()
            coord.notifyAttemptFailed(HostUpdateRecoveryCoordinator.DEFAULT_STAGE2_DETAIL)
          } else {
            finalHandle = started.handle
            coord.complete()
            connectedLatch.countDown()
          }
        },
      ),
    )

    assertTrue("expected automatic retry after failed post-recovery handshake", connectedLatch.await(5, TimeUnit.SECONDS))
    assertEquals(2, recoverAttempts.get())
    assertEquals(202L, finalHandle)
    assertTrue("expected retry detail notice while staying in HostUpdating", states.any { it.detail == HostUpdateRecoveryCoordinator.DEFAULT_STAGE2_DETAIL })
    val secs = states.map { it.waitSeconds }
    for (i in 1 until secs.size) {
      assertTrue("expected monotonic timer without reset across retries, got $secs", secs[i] >= secs[i - 1])
    }
    assertFalse(coord.isActive())
  }

  @Test
  fun aggressiveP2PHostRecoveryEmitsOnlineDetailAndUsesFullPunchBudget() {
    val fakeNowMs = AtomicLong(40_000L)
    val startCalls = AtomicInteger(0)
    val capturedConfigs = CopyOnWriteArrayList<String>()
    val sawOnlineNoticeBeforeDialSucceeded = java.util.concurrent.atomic.AtomicBoolean(false)
    val states = CopyOnWriteArrayList<RdpSessionState.HostUpdating>()
    val recoveredLatch = CountDownLatch(1)

    val bridge = object : TunnelBridge {
      override fun isAvailable(): Boolean = true
      override fun getLoadError(): String? = null
      override fun getLocalFingerprintJson(identityDir: String): String = """{"ok":true}"""
      override fun probeHostsJson(requestJson: String): String =
        """{"ok":true,"results":[{"profileId":"mac-1","online":true,"hostLastSeenMs":300,"latencyMs":0,"probeRoute":"p2p"}]}"""

      override fun startJson(configJson: String): String {
        capturedConfigs.add(configJson)
        if (states.any { it.detail == HostUpdateRecoveryCoordinator.DEFAULT_ONLINE_CONNECTING_DETAIL }) {
          sawOnlineNoticeBeforeDialSucceeded.set(true)
        }
        val n = startCalls.incrementAndGet()
        return if (n == 1) {
          """{"ok":false,"error":"round 1 missed"}"""
        } else {
          """{"ok":true,"handle":301,"localPort":42110,"localStreamPort":42111,"mode":"p2p","modeLabel":"P2P直连"}"""
        }
      }

      override fun getStatusJson(handle: Long): String = "{}"
      override fun stop(handle: Long) = Unit
    }

    val coord = HostUpdateRecoveryCoordinator(
      tunnelManager = TunnelClientManager(bridge),
      sleepFn = { ms ->
        Thread.sleep(5)
        fakeNowMs.addAndGet(ms)
      },
      clockMsFn = { fakeNowMs.get() },
    )

    val profile = ConnectionProfile(
      id = "mac-1",
      name = "Mac-Studio.local",
      host = "",
      tunnelServer = "p2p-1.example.com:34880",
      tunnelRoom = "mac-room",
      tunnelToken = "tok",
      transportMode = TransportMode.P2P_FIRST,
      aggressivePunch = true,
    )

    assertTrue(
      coord.startWait(
        profile = profile,
        identityDir = "/tmp/id",
        preferredRoute = "",
        preferredAddr = "",
        emitState = { states.add(it) },
        onRecovered = {
          coord.complete()
          recoveredLatch.countDown()
        },
      ),
    )

    assertTrue("expected P2P recovery to succeed", recoveredLatch.await(5, TimeUnit.SECONDS))
    assertTrue("expected online notice before dial returned", sawOnlineNoticeBeforeDialSucceeded.get())
    assertTrue(states.any { it.detail == HostUpdateRecoveryCoordinator.DEFAULT_ONLINE_CONNECTING_DETAIL })
    assertTrue(states.any { it.detail == HostUpdateRecoveryCoordinator.DEFAULT_STAGE2_DETAIL })
    val cfg = capturedConfigs.first()
    assertTrue("expected aggressive punchTimeoutMs=1600 in $cfg", cfg.contains("\"punchTimeoutMs\":1600"))
    assertTrue("expected aggressive dialTimeoutMs=2800 in $cfg", cfg.contains("\"dialTimeoutMs\":2800"))
    assertTrue("expected aggressive maxTotalTimeoutMs=16000 in $cfg", cfg.contains("\"maxTotalTimeoutMs\":16000"))
    assertFalse("expected skipUnreachableRelays omitted when host confirmed online: $cfg", cfg.contains("\"skipUnreachableRelays\":true"))
  }

  @Test
  fun stalePreRestartOnlineEntryStaysFastUntilHeartbeatRefreshes() {
    val fakeNowMs = AtomicLong(50_000L)
    val probeCalls = AtomicInteger(0)
    val capturedConfigs = CopyOnWriteArrayList<String>()
    val sawOnlineBeforeSecondDial = java.util.concurrent.atomic.AtomicBoolean(false)
    val states = CopyOnWriteArrayList<RdpSessionState.HostUpdating>()
    val recoveredLatch = CountDownLatch(1)

    val bridge = object : TunnelBridge {
      override fun isAvailable(): Boolean = true
      override fun getLoadError(): String? = null
      override fun getLocalFingerprintJson(identityDir: String): String = """{"ok":true}"""
      override fun probeHostsJson(requestJson: String): String {
        val n = probeCalls.incrementAndGet()
        val lastSeen = if (n == 1) 15_000L else 600L
        return """{"ok":true,"results":[{"profileId":"mac-2","online":true,"hostLastSeenMs":$lastSeen,"latencyMs":0,"probeRoute":"p2p"}]}"""
      }

      override fun startJson(configJson: String): String {
        capturedConfigs.add(configJson)
        if (capturedConfigs.size == 1) {
          assertFalse(
            "expected stale first probe not to emit online connecting detail yet",
            states.any { it.detail == HostUpdateRecoveryCoordinator.DEFAULT_ONLINE_CONNECTING_DETAIL },
          )
          return """{"ok":false,"error":"stale host"}"""
        }
        sawOnlineBeforeSecondDial.set(
          states.any { it.detail == HostUpdateRecoveryCoordinator.DEFAULT_ONLINE_CONNECTING_DETAIL },
        )
        return """{"ok":true,"handle":401,"localPort":42120,"localStreamPort":42121,"mode":"p2p","modeLabel":"P2P直连"}"""
      }

      override fun getStatusJson(handle: Long): String = "{}"
      override fun stop(handle: Long) = Unit
    }

    val coord = HostUpdateRecoveryCoordinator(
      tunnelManager = TunnelClientManager(bridge),
      sleepFn = { ms ->
        Thread.sleep(5)
        fakeNowMs.addAndGet(ms)
      },
      clockMsFn = { fakeNowMs.get() },
    )

    val profile = ConnectionProfile(
      id = "mac-2",
      name = "Mac Mini",
      host = "",
      tunnelServer = "p2p-1.example.com:34880",
      tunnelRoom = "mac-room-2",
      tunnelToken = "tok",
      transportMode = TransportMode.P2P_FIRST,
      aggressivePunch = true,
    )

    assertTrue(
      coord.startWait(
        profile = profile,
        identityDir = "/tmp/id",
        preferredRoute = "",
        preferredAddr = "",
        emitState = { states.add(it) },
        onRecovered = {
          coord.complete()
          recoveredLatch.countDown()
        },
      ),
    )

    assertTrue(recoveredLatch.await(5, TimeUnit.SECONDS))
    assertEquals(2, capturedConfigs.size)
    assertTrue("expected fast cutoff on stale probe: ${capturedConfigs[0]}", capturedConfigs[0].contains("\"maxTotalTimeoutMs\":3200"))
    assertTrue("expected skipUnreachableRelays on stale probe: ${capturedConfigs[0]}", capturedConfigs[0].contains("\"skipUnreachableRelays\":true"))
    assertTrue("expected online detail once heartbeat refreshed", sawOnlineBeforeSecondDial.get())
    assertTrue("expected full aggressive budget after heartbeat refreshed: ${capturedConfigs[1]}", capturedConfigs[1].contains("\"maxTotalTimeoutMs\":16000"))
  }

  @Test
  fun timesOutCleanlyWhenHostIsConfirmedOnlineButDialKeepsFailing() {
    val fakeNowMs = AtomicLong(60_000L)
    val startCalls = AtomicInteger(0)
    val states = CopyOnWriteArrayList<RdpSessionState.HostUpdating>()
    val timedOutLatch = CountDownLatch(1)

    val bridge = object : TunnelBridge {
      override fun isAvailable(): Boolean = true
      override fun getLoadError(): String? = null
      override fun getLocalFingerprintJson(identityDir: String): String = """{"ok":true}"""
      override fun probeHostsJson(requestJson: String): String =
        """{"ok":true,"results":[{"profileId":"mac-3","online":true,"hostLastSeenMs":300,"latencyMs":0,"probeRoute":"p2p"}]}"""

      override fun startJson(configJson: String): String {
        startCalls.incrementAndGet()
        fakeNowMs.addAndGet(16_000L)
        return """{"ok":false,"error":"context deadline exceeded"}"""
      }

      override fun getStatusJson(handle: Long): String = "{}"
      override fun stop(handle: Long) = Unit
    }

    val coord = HostUpdateRecoveryCoordinator(
      tunnelManager = TunnelClientManager(bridge),
      sleepFn = { ms ->
        Thread.sleep(2)
        fakeNowMs.addAndGet(ms)
      },
      clockMsFn = { fakeNowMs.get() },
    )

    val profile = ConnectionProfile(
      id = "mac-3",
      name = "MacBook",
      host = "",
      tunnelServer = "p2p-1.example.com:34880",
      tunnelRoom = "mac-room-3",
      tunnelToken = "tok",
      transportMode = TransportMode.P2P_FIRST,
      aggressivePunch = true,
    )

    assertTrue(
      coord.startWait(
        profile = profile,
        identityDir = "/tmp/id",
        preferredRoute = "",
        preferredAddr = "",
        emitState = { st ->
          states.add(st)
          if (st.detail.contains("超时")) {
            timedOutLatch.countDown()
          }
        },
        onRecovered = { },
      ),
    )

    assertTrue("expected online dial timeout instead of 300s loop", timedOutLatch.await(5, TimeUnit.SECONDS))
    assertTrue("expected >= 3 full attempts before timing out, got ${startCalls.get()}", startCalls.get() >= 3)
    assertTrue("expected timeout before MAX_WAIT_SECONDS=300", (states.lastOrNull()?.waitSeconds ?: 999) < HostUpdateRecoveryCoordinator.MAX_WAIT_SECONDS)
    assertTrue(states.any { it.detail == "服务已上线，但自动重连超时，请点击立即重试" })
    Thread.sleep(40)
    assertFalse(coord.isActive())
  }

  @Test
  fun preRestartFreshLookingHeartbeatWithin6sDoesNotPromoteOnlineAt10s() {
    val startMs = 70_000L
    val fakeNowMs = AtomicLong(startMs)
    val probeCalls = AtomicInteger(0)
    val capturedConfigs = CopyOnWriteArrayList<String>()
    val sawOnlineBeforeReboot = java.util.concurrent.atomic.AtomicBoolean(false)
    val states = CopyOnWriteArrayList<RdpSessionState.HostUpdating>()
    val recoveredLatch = CountDownLatch(1)

    val bridge = object : TunnelBridge {
      override fun isAvailable(): Boolean = true
      override fun getLoadError(): String? = null
      override fun getLocalFingerprintJson(identityDir: String): String = """{"ok":true}"""
      override fun probeHostsJson(requestJson: String): String {
        val n = probeCalls.incrementAndGet()
        val elapsed = (fakeNowMs.get() - startMs).coerceAtLeast(0L)
        // Attempts 1..4 mirror a pre-restart registration from 1s before disconnect aging past 10s,
        // before the restarted host finally re-registers on attempt 5 with a fresh 300ms lastSeen.
        val lastSeen = if (n <= 4) elapsed + 1000L else 300L
        return """{"ok":true,"results":[{"profileId":"mac-4","online":true,"hostLastSeenMs":$lastSeen,"latencyMs":0,"probeRoute":"p2p"}]}"""
      }

      override fun startJson(configJson: String): String {
        val n = capturedConfigs.size + 1
        capturedConfigs.add(configJson)
        if (n <= 4) {
          if (states.any { it.detail == HostUpdateRecoveryCoordinator.DEFAULT_ONLINE_CONNECTING_DETAIL }) {
            sawOnlineBeforeReboot.set(true)
          }
          fakeNowMs.addAndGet(3_200L)
          return """{"ok":false,"error":"dead pre-restart host"}"""
        }
        return """{"ok":true,"handle":404,"localPort":42130,"localStreamPort":42131,"mode":"p2p","modeLabel":"P2P直连"}"""
      }

      override fun getStatusJson(handle: Long): String = "{}"
      override fun stop(handle: Long) = Unit
    }

    val coord = HostUpdateRecoveryCoordinator(
      tunnelManager = TunnelClientManager(bridge),
      sleepFn = { ms ->
        Thread.sleep(2)
        fakeNowMs.addAndGet(ms)
      },
      clockMsFn = { fakeNowMs.get() },
    )

    val profile = ConnectionProfile(
      id = "mac-4",
      name = "Mac Mini M4",
      host = "",
      tunnelServer = "p2p-1.example.com:34880",
      tunnelRoom = "mac-room-4",
      tunnelToken = "tok",
      transportMode = TransportMode.P2P_FIRST,
      aggressivePunch = true,
    )

    assertTrue(
      coord.startWait(
        profile = profile,
        identityDir = "/tmp/id",
        preferredRoute = "",
        preferredAddr = "",
        emitState = { states.add(it) },
        onRecovered = {
          coord.complete()
          recoveredLatch.countDown()
        },
      ),
    )

    assertTrue(recoveredLatch.await(5, TimeUnit.SECONDS))
    assertEquals(5, capturedConfigs.size)
    assertFalse("must not emit online detail for aging pre-restart registration", sawOnlineBeforeReboot.get())
    for (i in 0 until 4) {
      assertTrue("attempt ${i + 1} should stay fast-cutoff: ${capturedConfigs[i]}", capturedConfigs[i].contains("\"maxTotalTimeoutMs\":3200"))
      assertTrue("attempt ${i + 1} should skip unreachable relays: ${capturedConfigs[i]}", capturedConfigs[i].contains("\"skipUnreachableRelays\":true"))
    }
    assertTrue("attempt 5 should emit online detail after reboot", states.any { it.detail == HostUpdateRecoveryCoordinator.DEFAULT_ONLINE_CONNECTING_DETAIL })
    assertTrue("attempt 5 should get 16s aggressive headroom: ${capturedConfigs[4]}", capturedConfigs[4].contains("\"maxTotalTimeoutMs\":16000"))
  }
}
