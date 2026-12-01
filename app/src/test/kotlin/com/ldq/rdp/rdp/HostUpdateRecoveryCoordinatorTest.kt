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
}
