package com.ldq.rdp.tunnel

import android.content.Context
import com.ldq.rdp.model.AndroidDeviceNameResolver
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.DeviceDisplayResolver
import java.io.File
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

/**
 * Maintains foreground UDP standby beacons (`MsgExtendBeacon`) for all paired hosts and
 * dispatches incoming host-initiated `MsgExtendInvite` events cleanly to launch extended display.
 */
object ExtendStandbyCoordinator {
  private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
  private val tunnelManager = TunnelClientManager()
  private val lock = Any()

  private var pollJob: Job? = null
  private var activeHandle: Long = 0L
  private var lastConfigSig: String = ""
  private var inviteCallback: ((ExtendInvitePayload) -> Unit)? = null

  private val _isRunning = MutableStateFlow(false)
  val isRunning: StateFlow<Boolean> = _isRunning.asStateFlow()

  fun syncForegroundStandby(
    context: Context,
    profiles: List<ConnectionProfile>,
    onInvite: (ExtendInvitePayload) -> Unit,
  ) {
    val paired = profiles.filter { it.tunnelRoom.isNotBlank() && it.tunnelToken.isNotBlank() }
    if (paired.isEmpty()) {
      stop()
      return
    }
    val appCtx = context.applicationContext
    AndroidWifiNetworkHelper.register(appCtx)
    val (natW, natH) = DeviceDisplayResolver.resolveExtendNativeSize(
      context = appCtx,
      orientation = "landscape",
      adaptiveCutout = false,
    )
    val sig = buildString {
      append(natW).append('x').append(natH)
      paired.forEach { p ->
        append('|').append(p.id)
          .append(':').append(p.tunnelRoom)
          .append(':').append(p.tunnelToken.hashCode())
          .append(':').append(p.tunnelServer)
          .append(':').append(p.relayServers.joinToString(",") { "${it.addr}#${it.token.hashCode()}" })
          .append(':').append(p.tunnelPort)
          .append(':').append(p.peerCertFingerprint)
      }
    }

    synchronized(lock) {
      inviteCallback = onInvite
      if (sig == lastConfigSig && activeHandle > 0L && pollJob?.isActive == true) {
        return
      }
      stopLocked()
      val idDir = File(appCtx.filesDir, "ldq-tunnel").apply { mkdirs() }.absolutePath
      val modelName = AndroidDeviceNameResolver.resolve(appCtx)
      val handle = tunnelManager.startExtendStandby(
        identityDir = idDir,
        deviceName = modelName,
        screenWidth = natW,
        screenHeight = natH,
        profiles = paired,
      ).getOrNull() ?: return

      activeHandle = handle
      lastConfigSig = sig
      _isRunning.value = true
      pollJob = scope.launch {
        try {
          while (isActive) {
            val res = tunnelManager.pollExtendInvite(handle, timeoutMs = 1200)
            val invite = res.getOrNull()
            if (invite != null) {
              val cb = synchronized(lock) { inviteCallback }
              withContext(Dispatchers.Main.immediate) {
                cb?.invoke(invite)
              }
            } else if (res.isFailure) {
              delay(400L)
            }
          }
        } finally {
          _isRunning.value = false
        }
      }
    }
  }

  fun stop() {
    synchronized(lock) {
      inviteCallback = null
      stopLocked()
    }
  }

  private fun stopLocked() {
    pollJob?.cancel()
    pollJob = null
    val h = activeHandle
    activeHandle = 0L
    lastConfigSig = ""
    _isRunning.value = false
    if (h > 0L) {
      runCatching { tunnelManager.stopExtendStandby(h) }
    }
  }
}
