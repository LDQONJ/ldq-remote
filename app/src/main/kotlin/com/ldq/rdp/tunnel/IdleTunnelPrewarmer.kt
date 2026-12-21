package com.ldq.rdp.tunnel

import android.app.KeyguardManager
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import android.os.Build
import android.os.PowerManager
import android.util.Log
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.TransportMode
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch

/**
 * Strictly serial (1-device-at-a-time) background tunnel pre-warmer with exponential backoff.
 *
 * Pre-warms online P2P-first peers (including unidirectional permission where controlDenied == false)
 * into low-frequency IdleStandby tunnels so remote desktop, file transfer, and port forwarding
 * reuse the already-punched QUIC tunnel in 0ms.
 * Skips RELAY_ONLY, DIRECT_TCP, offline, and controlDenied devices, and tears down pure standby
 * tunnels immediately on screen-off.
 */
class IdleTunnelPrewarmScheduler(
  private val tunnelManager: TunnelClientManager = TunnelClientManager(),
  private val scope: CoroutineScope = CoroutineScope(SupervisorJob() + Dispatchers.IO),
  private val clockMs: () -> Long = { System.currentTimeMillis() },
  private val delayFn: suspend (Long) -> Unit = { delay(it) },
  private val isScreenInteractive: () -> Boolean = { true },
  private val onRoomReady: () -> Unit = {},
  private val breatherMs: Long = 500L,
  private val maxTotalTimeoutMs: Int = 18_000,
) {
  companion object {
    private const val TAG = "IdleTunnelPrewarm"

    const val PREMATURE_DROP_WINDOW_MS = 90_000L
    const val MIN_SUSTAINED_OFFLINE_RESET_MS = 120_000L
    private const val LOCAL_NETWORK_FLAP_GUARD_MS = 180_000L

    fun backoffMsForFailures(failCount: Int): Long = when {
      failCount <= 1 -> 30_000L
      failCount == 2 -> 120_000L
      failCount == 3 -> 300_000L
      else -> 900_000L
    }

    fun isProfileEligible(profile: ConnectionProfile, status: HostProbeStatus?): Boolean {
      if (profile.transportMode != TransportMode.P2P_FIRST) return false
      if (profile.idlePrewarmMode == com.ldq.rdp.model.IdlePrewarmMode.OFF) return false
      if (profile.tunnelRoom.isBlank() || profile.tunnelToken.isBlank()) return false
      if (!profile.hasConfiguredRelayServer() && profile.tunnelServer.isBlank()) return false
      if (status == null || !status.online || status.controlDenied) return false
      return true
    }
  }

  private data class BackoffState(
    var failCount: Int = 0,
    var nextRetryAtMs: Long = 0L,
    var lastOnline: Boolean = false,
    var offlineSinceMs: Long = 0L,
    var lastDialSuccessAtMs: Long = 0L,
    var wasReadyInPool: Boolean = false,
  )

  private val lock = Any()
  private val backoffByProfileId = HashMap<String, BackoffState>()
  private val queuedIds = LinkedHashSet<String>()
  private val latestProfiles = HashMap<String, ConnectionProfile>()
  private val latestStatuses = HashMap<String, HostProbeStatus>()
  private var latestIdentityDir: String = ""
  private var lastLocalNetworkLostAtMs: Long = 0L
  private var workerJob: Job? = null

  fun onHostStatusesUpdated(
    profiles: List<ConnectionProfile>,
    statuses: Map<String, HostProbeStatus>,
    identityDir: String,
  ) {
    if (!isScreenInteractive()) {
      onScreenOff()
      return
    }
    val roomsToDrop = ArrayList<String>()
    val nowMs = clockMs()
    var shouldStartWorker = false

    val sortedProfiles = profiles.toList()

    synchronized(lock) {
      latestIdentityDir = identityDir
      val validIds = sortedProfiles.map { it.id }.toSet()
      latestProfiles.keys.retainAll(validIds)
      latestStatuses.keys.retainAll(validIds)
      backoffByProfileId.keys.retainAll(validIds)
      queuedIds.retainAll(validIds)

      for (p in sortedProfiles) {
        latestProfiles[p.id] = p
        val st = statuses[p.id]
        if (st != null) {
          latestStatuses[p.id] = st
        } else {
          latestStatuses.remove(p.id)
        }

        if (p.tunnelRoom.isNotBlank() &&
          (p.transportMode != TransportMode.P2P_FIRST || st?.controlDenied == true)
        ) {
          roomsToDrop.add(p.tunnelRoom)
        }

        val state = backoffByProfileId.getOrPut(p.id) { BackoffState() }
        val wasOnline = state.lastOnline
        val isOnline = st?.online == true
        state.lastOnline = isOnline

        if (!isOnline) {
          if (state.offlineSinceMs == 0L) {
            state.offlineSinceMs = nowMs
          }
          state.wasReadyInPool = false
          val localFlapping = lastLocalNetworkLostAtMs > 0L && (nowMs - lastLocalNetworkLostAtMs) < LOCAL_NETWORK_FLAP_GUARD_MS
          val sustainedOffline = state.offlineSinceMs > 0L && (nowMs - state.offlineSinceMs) >= MIN_SUSTAINED_OFFLINE_RESET_MS
          if (!localFlapping && (state.failCount <= 1 || sustainedOffline)) {
            state.failCount = 0
            state.nextRetryAtMs = 0L
          }
          queuedIds.remove(p.id)
          continue
        }
        val offlineDurationMs = if (state.offlineSinceMs > 0L) (nowMs - state.offlineSinceMs).coerceAtLeast(0L) else 0L
        state.offlineSinceMs = 0L
        if (!wasOnline) {
          val localFlapping = lastLocalNetworkLostAtMs > 0L && (nowMs - lastLocalNetworkLostAtMs) < LOCAL_NETWORK_FLAP_GUARD_MS
          if (!localFlapping && (state.failCount <= 1 || offlineDurationMs >= MIN_SUSTAINED_OFFLINE_RESET_MS)) {
            state.failCount = 0
            state.nextRetryAtMs = 0L
          }
        }
        if (!isProfileEligible(p, st)) {
          queuedIds.remove(p.id)
          continue
        }
        if (state.nextRetryAtMs > 0L && nowMs < state.nextRetryAtMs) {
          continue
        }
        queuedIds.add(p.id)
      }

      if (queuedIds.isNotEmpty() && (workerJob == null || workerJob?.isActive != true)) {
        shouldStartWorker = true
        workerJob = scope.launch { runSerialQueue() }
      }
    }

    for (room in roomsToDrop) {
      tunnelManager.closeSharedRoom(room)
    }
    if (shouldStartWorker) {
      runCatching { Log.d(TAG, "Started serial idle prewarm worker") }
    }
  }

  fun onRoomInvalidated(room: String, profileId: String = "") {
    synchronized(lock) {
      if (profileId.isNotBlank()) {
        queuedIds.remove(profileId)
        backoffByProfileId.remove(profileId)
        latestProfiles.remove(profileId)
        latestStatuses.remove(profileId)
      }
    }
    if (room.isNotBlank()) {
      tunnelManager.closeSharedRoom(room)
    }
  }

  fun onLocalNetworkLost() {
    val nowMs = clockMs()
    synchronized(lock) {
      lastLocalNetworkLostAtMs = nowMs
      queuedIds.clear()
    }
    tunnelManager.closeStandbyTunnels()
  }

  fun onScreenOff() {
    val jobToCancel: Job?
    synchronized(lock) {
      queuedIds.clear()
      jobToCancel = workerJob
      workerJob = null
    }
    jobToCancel?.cancel()
    tunnelManager.closeStandbyTunnels()
  }

  private suspend fun runSerialQueue() {
    while (scope.isActive) {
      if (!isScreenInteractive()) {
        onScreenOff()
        return
      }
      val nextItem: Triple<ConnectionProfile, HostProbeStatus?, String>? = synchronized(lock) {
        val it = queuedIds.iterator()
        if (!it.hasNext()) {
          workerJob = null
          null
        } else {
          val id = it.next()
          it.remove()
          val prof = latestProfiles[id]
          val st = latestStatuses[id]
          if (prof == null) null else Triple(prof, st, latestIdentityDir)
        }
      }
      if (nextItem == null) {
        val hasMore = synchronized(lock) { queuedIds.isNotEmpty() }
        if (!hasMore) return
        continue
      }

      val (profile, status, identityDir) = nextItem
      if (!isProfileEligible(profile, status)) continue

      val readyRooms = tunnelManager.listReadySharedRooms()
      if (profile.tunnelRoom.trim() in readyRooms) {
        val nowReadyMs = clockMs()
        synchronized(lock) {
          backoffByProfileId[profile.id]?.apply {
            if (lastDialSuccessAtMs <= 0L || (nowReadyMs - lastDialSuccessAtMs) >= PREMATURE_DROP_WINDOW_MS) {
              failCount = 0
              nextRetryAtMs = 0L
            }
          }
        }
        continue
      }

      val nowMs = clockMs()
      val inBackoff = synchronized(lock) {
        val st = backoffByProfileId[profile.id]
        if (st != null && st.wasReadyInPool) {
          st.wasReadyInPool = false
          if (st.lastDialSuccessAtMs > 0L && (nowMs - st.lastDialSuccessAtMs) < PREMATURE_DROP_WINDOW_MS) {
            st.failCount += 1
            st.nextRetryAtMs = nowMs + backoffMsForFailures(st.failCount)
          }
        }
        st != null && st.nextRetryAtMs > 0L && nowMs < st.nextRetryAtMs
      }
      if (inBackoff) continue

      val res = tunnelManager.start(
        profile = profile,
        identityDir = identityDir,
        maxTotalTimeoutMs = maxTotalTimeoutMs,
        includePortForwards = false,
        idleStandby = true,
      )
      if (res.isSuccess) {
        val okAt = clockMs()
        synchronized(lock) {
          backoffByProfileId.getOrPut(profile.id) { BackoffState(lastOnline = true) }.apply {
            lastDialSuccessAtMs = okAt
            wasReadyInPool = true
          }
        }
        runCatching {
          val started = res.getOrNull()
          Log.i(TAG, "Idle prewarm ready: profile=${profile.id} route=${started?.activeRoute} addr=${started?.activeAddr}")
        }
        runCatching { onRoomReady() }
      } else {
        val errMsg = res.exceptionOrNull()?.message.orEmpty()
        // If preempted by foreground connect, don't count as failure.
        if (!errMsg.contains("取消") && !errMsg.contains("中断")) {
          val failAt = clockMs()
          synchronized(lock) {
            val st = backoffByProfileId.getOrPut(profile.id) { BackoffState(lastOnline = true) }
            st.wasReadyInPool = false
            st.failCount += 1
            st.nextRetryAtMs = failAt + backoffMsForFailures(st.failCount)
          }
        }
      }

      if (breatherMs > 0L) {
        delayFn(breatherMs)
      }
    }
  }
}

object IdleTunnelPrewarmer {
  private val receiverLock = Any()
  @Volatile private var receiverRegistered = false
  @Volatile private var appContextRef: Context? = null
  private val _readySeq = MutableStateFlow(0L)
  val readySeq: StateFlow<Long> = _readySeq.asStateFlow()

  private val scheduler = IdleTunnelPrewarmScheduler(
    isScreenInteractive = {
      val ctx = appContextRef
      if (ctx == null) {
        true
      } else {
        runCatching {
          val pm = ctx.getSystemService(Context.POWER_SERVICE) as? PowerManager
          val km = ctx.getSystemService(Context.KEYGUARD_SERVICE) as? KeyguardManager
          (pm?.isInteractive != false) && (km?.isKeyguardLocked != true)
        }.getOrDefault(true)
      }
    },
    onRoomReady = { _readySeq.update { it + 1L } },
  )

  private fun ensureScreenOffReceiver(context: Context) {
    val appCtx = context.applicationContext
    appContextRef = appCtx
    if (receiverRegistered) return
    synchronized(receiverLock) {
      if (receiverRegistered) return
      val filter = IntentFilter(Intent.ACTION_SCREEN_OFF)
      val receiver = object : BroadcastReceiver() {
        override fun onReceive(c: Context?, intent: Intent?) {
          if (intent?.action == Intent.ACTION_SCREEN_OFF) {
            onScreenOff()
          }
        }
      }
      runCatching {
        val cm = appCtx.getSystemService(Context.CONNECTIVITY_SERVICE) as? ConnectivityManager
        val req = NetworkRequest.Builder()
          .addCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
          .build()
        cm?.registerNetworkCallback(req, object : ConnectivityManager.NetworkCallback() {
          override fun onLost(network: Network) {
            scheduler.onLocalNetworkLost()
          }
        })
      }
      runCatching {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
          appCtx.registerReceiver(receiver, filter, Context.RECEIVER_NOT_EXPORTED)
        } else {
          appCtx.registerReceiver(receiver, filter)
        }
        receiverRegistered = true
      }
    }
  }

  fun onHostStatusesUpdated(
    context: Context,
    profiles: List<ConnectionProfile>,
    statuses: Map<String, HostProbeStatus>,
    identityDir: String,
  ) {
    ensureScreenOffReceiver(context)
    scheduler.onHostStatusesUpdated(profiles, statuses, identityDir)
  }

  fun onRoomInvalidated(room: String, profileId: String = "") {
    scheduler.onRoomInvalidated(room, profileId)
  }

  fun onLocalNetworkLost() {
    scheduler.onLocalNetworkLost()
  }

  fun onScreenOff() {
    scheduler.onScreenOff()
  }
}
