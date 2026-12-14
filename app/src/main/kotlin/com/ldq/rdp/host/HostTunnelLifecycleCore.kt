package com.ldq.rdp.host

import com.ldq.rdp.model.RelayServerEntry
import com.ldq.rdp.tunnel.HostStartConfig
import com.ldq.rdp.tunnel.HostStartResult
import com.ldq.rdp.tunnel.TunnelClientManager

internal data class HostLifecycleEnvironment(
  val stateDir: String,
  val clientIdentityDir: String,
  val hostName: String,
  val relayServers: List<RelayServerEntry>,
  val screenWidth: Int,
  val screenHeight: Int,
  val standbyHeartbeatSec: Int,
  val activeHeartbeatSec: Int,
  val prepareBeforeStart: () -> Unit = {},
)

internal interface HostLifecycleHooks {
  fun onHostStarted(started: HostStartResult) = Unit
  fun onBeforeStopHost() = Unit
  fun onRefreshNotification(force: Boolean) = Unit
  fun onTriggerStatusRefresh() = Unit
  fun onDismissConsentNotification() = Unit

  companion object {
    val NoOp: HostLifecycleHooks = object : HostLifecycleHooks {}
  }
}

/**
 * Serializes the single active Go `HostService` handle and stream-target lifecycle
 * across standby startup, on-demand MediaProjection attachment, and shutdown.
 */
internal class HostTunnelLifecycleCore(
  private val tunnelManager: TunnelClientManager,
  private val onPublishState: ((AndroidHostUiState) -> AndroidHostUiState) -> Unit,
  private val onLogInfo: (String) -> Unit = {},
  private val onLogWarn: (String) -> Unit = {},
  private val onLogError: (String, Throwable) -> Unit = { _, _ -> },
) {
  private val lock = Any()
  private val lifecycleLock = Any()

  @Volatile private var hostHandle: Long = 0L
  @Volatile private var activeConsentReqId: Long = 0L
  @Volatile private var currentStreamTargetAddr: String = ""

  fun currentHandle(): Long = hostHandle

  fun isConsentRequestPending(reqId: Long): Boolean = reqId > 0L && activeConsentReqId == reqId

  fun setActiveConsentRequest(reqId: Long) {
    synchronized(lock) {
      activeConsentReqId = reqId
    }
  }

  fun clearConsentRequestIfMatching(reqId: Long, clearAll: Boolean = false): Boolean {
    return synchronized(lock) {
      if (activeConsentReqId == reqId || clearAll) {
        activeConsentReqId = 0L
        true
      } else {
        false
      }
    }
  }

  fun startOrAttachStandby(
    envProvider: () -> HostLifecycleEnvironment,
    hooks: HostLifecycleHooks = HostLifecycleHooks.NoOp,
  ): Boolean = synchronized(lifecycleLock) {
    val existingHandle = synchronized(lock) { hostHandle }
    if (existingHandle > 0L) {
      onLogInfo("Standby attaching to existing Go HostService handle=$existingHandle")
      onPublishState {
        it.copy(running = true, standbyActive = true, standbyPausedLocked = false)
      }
      hooks.onRefreshNotification(true)
      hooks.onTriggerStatusRefresh()
      return@synchronized true
    }
    val env = envProvider()
    return@synchronized startTunnelHostLockedSafe(
      env = env,
      streamTargetAddr = "pending",
      streamAuthToken = "",
      onDemandStream = true,
      dispW = env.screenWidth,
      dispH = env.screenHeight,
      markStandbyActive = true,
      hooks = hooks,
    )
  }

  fun attachMediaProjection(
    streamTargetAddr: String,
    streamAuthToken: String,
    consentReqId: Long,
    dispW: Int,
    dispH: Int,
    markStandbyActiveWhenStarting: Boolean,
    envProvider: () -> HostLifecycleEnvironment,
    hooks: HostLifecycleHooks = HostLifecycleHooks.NoOp,
  ): Boolean = synchronized(lifecycleLock) {
    hooks.onDismissConsentNotification()
    val existingHandle = synchronized(lock) { hostHandle }
    onLogInfo("attachMediaProjection handle=$existingHandle consentReqId=$consentReqId target=$streamTargetAddr")
    if (existingHandle > 0L) {
      synchronized(lock) {
        activeConsentReqId = 0L
        currentStreamTargetAddr = streamTargetAddr
      }
      onPublishState { it.copy(awaitingConsentFrom = "") }
      if (consentReqId > 0L) {
        val responded = tunnelManager.respondHostStreamRequest(
          handle = existingHandle,
          reqId = consentReqId,
          accept = true,
          streamTargetAddr = streamTargetAddr,
          streamAuthToken = streamAuthToken,
        ).getOrDefault(false)
        if (!responded) {
          tunnelManager.hostSetStreamTarget(existingHandle, streamTargetAddr, streamAuthToken)
        }
      } else {
        tunnelManager.hostSetStreamTarget(existingHandle, streamTargetAddr, streamAuthToken)
      }
      if (dispW > 0 && dispH > 0) {
        tunnelManager.hostUpdateScreenSize(existingHandle, dispW, dispH)
      }
      onPublishState {
        it.copy(
          running = true,
          starting = false,
          hasMediaProjection = true,
          standbyPausedLocked = false,
          lastError = "",
        )
      }
      hooks.onRefreshNotification(true)
      hooks.onTriggerStatusRefresh()
      return@synchronized true
    }

    val env = envProvider()
    return@synchronized startTunnelHostLockedSafe(
      env = env,
      streamTargetAddr = streamTargetAddr,
      streamAuthToken = streamAuthToken,
      onDemandStream = true,
      dispW = dispW,
      dispH = dispH,
      markStandbyActive = markStandbyActiveWhenStarting,
      hooks = hooks,
    )
  }

  fun detachMediaProjection(
    keepStandbyOnline: Boolean,
    expectedTargetAddr: String? = null,
    hooks: HostLifecycleHooks = HostLifecycleHooks.NoOp,
  ) = synchronized(lifecycleLock) {
    val (h, activeTarget) = synchronized(lock) { hostHandle to currentStreamTargetAddr }
    if (expectedTargetAddr != null && activeTarget != expectedTargetAddr) {
      onLogInfo(
        "Ignoring stale detachMediaProjection expectedTarget=$expectedTargetAddr currentTarget=$activeTarget handle=$h",
      )
      return@synchronized
    }
    onLogInfo("detachMediaProjection keepStandbyOnline=$keepStandbyOnline handle=$h")
    if (keepStandbyOnline) {
      if (h > 0L) {
        synchronized(lock) {
          currentStreamTargetAddr = "pending"
        }
        tunnelManager.hostSetStreamTarget(h, "pending", "")
      }
      onPublishState {
        it.copy(
          hasMediaProjection = false,
          streaming = false,
          audioCapturing = false,
          videoCodecLabel = "",
          streamWidth = 0,
          streamHeight = 0,
          streamFps = 0,
          awaitingConsentFrom = "",
          standbyActive = true,
          running = h > 0L,
        )
      }
      hooks.onRefreshNotification(true)
      hooks.onTriggerStatusRefresh()
    } else {
      stopTunnelHostLocked(pausedLocked = false, hooks = hooks)
    }
  }

  fun stopTunnelHost(
    pausedLocked: Boolean = false,
    hooks: HostLifecycleHooks = HostLifecycleHooks.NoOp,
  ) = synchronized(lifecycleLock) {
    stopTunnelHostLocked(pausedLocked = pausedLocked, hooks = hooks)
  }

  private fun stopActiveHandleLocked(hooks: HostLifecycleHooks): Long {
    val handleToStop = synchronized(lock) {
      val current = hostHandle
      hostHandle = 0L
      activeConsentReqId = 0L
      currentStreamTargetAddr = ""
      current
    }
    hooks.onBeforeStopHost()
    hooks.onDismissConsentNotification()
    if (handleToStop > 0L) {
      runCatching { tunnelManager.stopHost(handleToStop) }
    }
    return handleToStop
  }

  private fun stopTunnelHostLocked(pausedLocked: Boolean, hooks: HostLifecycleHooks) {
    stopActiveHandleLocked(hooks)
    onPublishState {
      it.copy(
        running = false,
        starting = false,
        streaming = false,
        audioCapturing = false,
        hasMediaProjection = false,
        activeServiceConnCount = 0,
        standbyPausedLocked = pausedLocked,
        standbyLockedWithActiveConnections = false,
        awaitingConsentFrom = "",
        controllers = emptyList(),
        pairing = null,
      )
    }
    if (pausedLocked) {
      hooks.onRefreshNotification(true)
    }
  }

  private fun startTunnelHostLockedSafe(
    env: HostLifecycleEnvironment,
    streamTargetAddr: String,
    streamAuthToken: String,
    onDemandStream: Boolean,
    dispW: Int,
    dispH: Int,
    markStandbyActive: Boolean,
    hooks: HostLifecycleHooks,
  ): Boolean {
    // Structural guard: a second Go HostService would bind a duplicate UDP socket and orphan polling on the old handle.
    val stoppedStale = stopActiveHandleLocked(hooks)
    if (stoppedStale > 0L) {
      onLogWarn("Stopped stale Go HostService handle=$stoppedStale before starting new host")
    }
    env.prepareBeforeStart()
    val res = tunnelManager.startHost(
      HostStartConfig(
        stateDir = env.stateDir,
        hostName = env.hostName,
        relayServers = env.relayServers,
        streamTargetAddr = streamTargetAddr,
        streamAuthToken = streamAuthToken,
        lanPairPort = 0,
        screenWidth = dispW,
        screenHeight = dispH,
        onDemandStream = onDemandStream,
        registerIntervalSec = env.activeHeartbeatSec,
        standbyRegisterIntervalSec = env.standbyHeartbeatSec,
        clientIdentityDir = env.clientIdentityDir,
      ),
    )
    return res.fold(
      onSuccess = { started ->
        synchronized(lock) {
          hostHandle = started.handle
          currentStreamTargetAddr = streamTargetAddr
        }
        onLogInfo("Started Go HostService handle=${started.handle} target=$streamTargetAddr onDemand=$onDemandStream")
        onPublishState {
          it.copy(
            running = true,
            starting = false,
            standbyActive = markStandbyActive,
            standbyPausedLocked = false,
            hasMediaProjection = streamTargetAddr != "pending",
            room = started.room,
            hostName = started.hostName,
            fingerprint = started.fingerprint,
            localPort = started.localPort,
            localPort6 = started.localPort6,
            lanPairPort = started.lanPairPort,
            lastError = "",
          )
        }
        hooks.onRefreshNotification(true)
        hooks.onHostStarted(started)
        true
      },
      onFailure = { err ->
        onLogError("Go HostService start failed: ${err.message}", err)
        onPublishState {
          it.copy(
            running = false,
            starting = false,
            lastError = err.message ?: "启动被控端通道失败",
          )
        }
        false
      },
    )
  }
}
