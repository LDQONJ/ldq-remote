package com.ldq.rdp.host

import com.ldq.rdp.model.RelayServerEntry
import com.ldq.rdp.tunnel.HostStartResult
import com.ldq.rdp.tunnel.RemoteControllerInfo
import com.ldq.rdp.tunnel.TunnelBridge
import com.ldq.rdp.tunnel.TunnelClientManager
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicLong
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class HostTunnelLifecycleCoreTest {
  private class FakeHostTunnelBridge : TunnelBridge {
    private val nextHandle = AtomicLong(1L)
    val startHostCount = AtomicInteger(0)
    val stopHostCalls = CopyOnWriteArrayList<Long>()
    val activeHandles = mutableSetOf<Long>()
    val streamTargets = CopyOnWriteArrayList<Pair<Long, String>>()
    val consentResponses = CopyOnWriteArrayList<Triple<Long, Long, String>>()
    val screenUpdates = CopyOnWriteArrayList<Triple<Long, Int, Int>>()
    @Volatile var consentResolved = true

    override fun isAvailable(): Boolean = true
    override fun getLoadError(): String? = null
    override fun getLocalFingerprintJson(identityDir: String): String = """{"ok":false}"""
    override fun startJson(configJson: String): String = """{"ok":false}"""
    override fun getStatusJson(handle: Long): String = """{"ok":false}"""
    override fun stop(handle: Long) = Unit

    @Synchronized
    override fun startHostJson(configJson: String): String {
      val handle = nextHandle.getAndIncrement()
      startHostCount.incrementAndGet()
      activeHandles += handle
      return """{"ok":true,"handle":$handle,"room":"huawei-room","hostName":"TestHost","fingerprint":"${"a".repeat(64)}","localPort":40001,"localPort6":40002,"lanPairPort":34881}"""
    }

    @Synchronized
    override fun stopHost(handle: Long) {
      stopHostCalls += handle
      activeHandles.remove(handle)
    }

    override fun hostRespondStreamRequestJson(
      handle: Long,
      reqId: Long,
      accept: Boolean,
      reason: String,
      targetAddr: String,
      authToken: String,
    ): String {
      consentResponses += Triple(handle, reqId, targetAddr)
      if (consentResolved && accept && targetAddr.isNotBlank()) {
        streamTargets += handle to targetAddr
      }
      return """{"ok":true,"resolved":$consentResolved}"""
    }

    override fun hostSetStreamTarget(handle: Long, targetAddr: String, authToken: String) {
      streamTargets += handle to targetAddr
    }

    override fun hostUpdateScreenSize(handle: Long, width: Int, height: Int) {
      screenUpdates += Triple(handle, width, height)
    }
  }

  private class RecordingHooks : HostLifecycleHooks {
    val startedHandles = CopyOnWriteArrayList<Long>()
    val beforeStopCount = AtomicInteger(0)
    val refreshCount = AtomicInteger(0)
    val statusTriggerCount = AtomicInteger(0)
    val dismissConsentCount = AtomicInteger(0)

    override fun onHostStarted(started: HostStartResult) {
      startedHandles += started.handle
    }

    override fun onBeforeStopHost() {
      beforeStopCount.incrementAndGet()
    }

    override fun onRefreshNotification(force: Boolean) {
      refreshCount.incrementAndGet()
    }

    override fun onTriggerStatusRefresh() {
      statusTriggerCount.incrementAndGet()
    }

    override fun onDismissConsentNotification() {
      dismissConsentCount.incrementAndGet()
    }
  }

  private fun env(width: Int = 1440, height: Int = 3088): HostLifecycleEnvironment = HostLifecycleEnvironment(
    stateDir = "/tmp/host",
    clientIdentityDir = "/tmp/tunnel",
    hostName = "TestHost",
    relayServers = listOf(RelayServerEntry(addr = "relay.example.com:34880")),
    screenWidth = width,
    screenHeight = height,
    standbyHeartbeatSec = 25,
    activeHeartbeatSec = 12,
  )

  private fun newCore(bridge: FakeHostTunnelBridge): Pair<HostTunnelLifecycleCore, () -> AndroidHostUiState> {
    var state = AndroidHostUiState()
    val manager = TunnelClientManager(bridge = bridge, wifiHintJsonProvider = { "" })
    val core = HostTunnelLifecycleCore(
      tunnelManager = manager,
      onPublishState = { transform ->
        synchronized(manager) {
          state = transform(state)
        }
      },
    )
    return core to { synchronized(manager) { state } }
  }

  @Test
  fun repeatedAndConcurrentStartOrAttachStandbyOnlyStartsSingleHost() {
    val bridge = FakeHostTunnelBridge()
    val (core, readState) = newCore(bridge)
    val hooks = RecordingHooks()
    val envCalls = AtomicInteger(0)

    val threads = 6
    val startGate = CountDownLatch(1)
    val doneGate = CountDownLatch(threads)
    val pool = Executors.newFixedThreadPool(threads)
    val results = CopyOnWriteArrayList<Boolean>()

    repeat(threads) {
      pool.submit {
        startGate.await(3, TimeUnit.SECONDS)
        results += core.startOrAttachStandby(
          envProvider = {
            envCalls.incrementAndGet()
            env()
          },
          hooks = hooks,
        )
        doneGate.countDown()
      }
    }
    startGate.countDown()
    assertTrue(doneGate.await(5, TimeUnit.SECONDS))
    pool.shutdownNow()

    assertEquals(List(threads) { true }, results.toList())
    assertEquals(1, bridge.startHostCount.get())
    assertEquals(1, envCalls.get())
    assertEquals(1L, core.currentHandle())
    assertEquals(listOf(1L), hooks.startedHandles.toList())
    assertEquals(setOf(1L), bridge.activeHandles.toSet())
    assertTrue(readState().running)
    assertTrue(readState().standbyActive)
    assertFalse(readState().hasMediaProjection)
  }

  @Test
  fun preAuthorizedProjectionAttachAndReconnectReuseSingleStandbyHandle() {
    val bridge = FakeHostTunnelBridge()
    val (core, readState) = newCore(bridge)
    val hooks = RecordingHooks()

    assertTrue(core.startOrAttachStandby(envProvider = { env() }, hooks = hooks))
    // Repeat standby attach as unlocked/resume triggers another sync
    assertTrue(core.startOrAttachStandby(envProvider = { env() }, hooks = hooks))
    assertEquals(1, bridge.startHostCount.get())

    // User pre-authorizes MediaProjection (consentReqId = 0)
    assertTrue(
      core.attachMediaProjection(
        streamTargetAddr = "127.0.0.1:41001",
        streamAuthToken = "tok1",
        consentReqId = 0L,
        dispW = 1440,
        dispH = 3088,
        markStandbyActiveWhenStarting = true,
        envProvider = { env() },
        hooks = hooks,
      ),
    )
    assertEquals(1, bridge.startHostCount.get())
    assertEquals(1L, core.currentHandle())
    assertTrue(readState().hasMediaProjection)
    assertEquals(listOf(1L to "127.0.0.1:41001"), bridge.streamTargets.toList())
    assertEquals(listOf(Triple(1L, 1440, 3088)), bridge.screenUpdates.toList())

    // Controller disconnects or pre-auth stream ends, keeping standby alive
    core.detachMediaProjection(keepStandbyOnline = true, hooks = hooks)
    assertFalse(readState().hasMediaProjection)
    assertTrue(readState().running)
    assertTrue(readState().standbyActive)
    assertEquals(1L, core.currentHandle())

    // Subsequent remote consent attaches with consentReqId on the same single handle
    bridge.consentResolved = false
    assertTrue(
      core.attachMediaProjection(
        streamTargetAddr = "127.0.0.1:41002",
        streamAuthToken = "tok2",
        consentReqId = 99L,
        dispW = 1440,
        dispH = 3088,
        markStandbyActiveWhenStarting = true,
        envProvider = { env() },
        hooks = hooks,
      ),
    )
    assertEquals(1, bridge.startHostCount.get())
    assertEquals(
      listOf(1L to "127.0.0.1:41001", 1L to "pending", 1L to "127.0.0.1:41002"),
      bridge.streamTargets.toList(),
    )
  }

  @Test
  fun staleAbortDetachDoesNotClobberNewerStreamTarget() {
    val bridge = FakeHostTunnelBridge()
    val (core, readState) = newCore(bridge)
    val hooks = RecordingHooks()

    assertTrue(
      core.attachMediaProjection(
        streamTargetAddr = "127.0.0.1:42002",
        streamAuthToken = "tok2",
        consentReqId = 0L,
        dispW = 1080,
        dispH = 2400,
        markStandbyActiveWhenStarting = true,
        envProvider = { env() },
        hooks = hooks,
      ),
    )

    // Delayed abort cleanup from an older streamer target must be ignored
    core.detachMediaProjection(
      keepStandbyOnline = true,
      expectedTargetAddr = "127.0.0.1:42001",
      hooks = hooks,
    )
    assertTrue(readState().hasMediaProjection)
    assertTrue(bridge.streamTargets.none { it.second == "pending" })

    // Matching detach stops cleanly when standby is disabled
    core.detachMediaProjection(keepStandbyOnline = false, hooks = hooks)
    assertEquals(0L, core.currentHandle())
    assertEquals(listOf(1L), bridge.stopHostCalls.toList())
    assertTrue(bridge.activeHandles.isEmpty())
    assertFalse(readState().running)
    assertFalse(readState().hasMediaProjection)
  }

  @Test
  fun hostWatchingNotificationTextFormatsControllerNamesAndDetectsActiveState() {
    assertFalse(isHostWatchingActive(AndroidHostUiState()))
    assertFalse(isHostWatchingActive(AndroidHostUiState(hasMediaProjection = true, standbyActive = true)))
    assertTrue(isHostWatchingActive(AndroidHostUiState(streaming = true)))
    assertTrue(
      isHostWatchingActive(
        AndroidHostUiState(
          controllers = listOf(RemoteControllerInfo(sessionId = "s1", clientFp = "fp1", deviceName = "HUAWEI Mate")),
        ),
      ),
    )

    assertEquals(
      "HUAWEI Mate 正在查看本机屏幕",
      formatHostWatchingNotificationText(
        controllers = listOf(RemoteControllerInfo(sessionId = "s1", clientFp = "fp1", deviceName = "HUAWEI Mate")),
        streaming = true,
      ),
    )
    assertEquals(
      "HUAWEI Mate、Mac mini 正在查看本机屏幕",
      formatHostWatchingNotificationText(
        controllers = listOf(
          RemoteControllerInfo(sessionId = "s1", clientFp = "fp1", deviceName = "HUAWEI Mate"),
          RemoteControllerInfo(sessionId = "s2", clientFp = "fp2", deviceName = "Mac mini"),
          RemoteControllerInfo(sessionId = "s3", clientFp = "fp3", deviceName = "HUAWEI Mate"),
        ),
        streaming = true,
      ),
    )
    assertEquals(
      "HUAWEI P70 正在查看本机屏幕",
      formatHostWatchingNotificationText(
        controllers = emptyList(),
        streaming = true,
        fallbackCaller = "HUAWEI P70",
      ),
    )
    assertEquals(
      "控制端 正在查看本机屏幕",
      formatHostWatchingNotificationText(
        controllers = emptyList(),
        streaming = true,
        fallbackCaller = "",
      ),
    )
  }
}
