package com.ldq.rdp.tunnel

import android.content.Context
import android.util.Log
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.PortForwardDirection
import com.ldq.rdp.model.PortForwardRule
import com.ldq.rdp.model.PortForwardStatus
import com.ldq.rdp.model.TransportMode
import com.ldq.rdp.model.normalizePortForwardRules
import com.ldq.rdp.model.validatePortForwardRules
import com.ldq.rdp.rdp.RemoteSessionCoordinator
import java.io.File
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicLong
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

data class StandalonePortForwardSessionUi(
  val profileId: String,
  val profileName: String,
  val hostOs: String = "",
  val connecting: Boolean = false,
  val connected: Boolean = false,
  val modeLabel: String = "",
  val activeRoute: String = "",
  val activeAddr: String = "",
  val bytesSent: Long = 0L,
  val bytesReceived: Long = 0L,
  val startedAtMs: Long = 0L,
  val rules: List<PortForwardRule> = emptyList(),
  val statuses: List<PortForwardStatus> = emptyList(),
  val reverseUnsupported: Boolean = false,
  val error: String? = null,
)

/**
 * Owns per-device persistent tunnel handles dedicated to TCP port forwarding, independent
 * of active remote-desktop sessions and backed by [StandalonePortForwardService] keepalive.
 */
object StandalonePortForwardManager {
  private const val TAG = "StandalonePortForward"

  private data class Entry(
    var profile: ConnectionProfile,
    var handle: Long = 0L,
    var connecting: Boolean = true,
    var connected: Boolean = false,
    var modeLabel: String = "",
    var activeRoute: String = "",
    var activeAddr: String = "",
    var bytesSent: Long = 0L,
    var bytesReceived: Long = 0L,
    var bankedTx: Long = 0L,
    var bankedRx: Long = 0L,
    val startedAtMs: Long = System.currentTimeMillis(),
    var statuses: List<PortForwardStatus> = emptyList(),
    var reverseUnsupported: Boolean = false,
    var error: String? = null,
    var job: Job? = null,
    var closed: Boolean = false,
    val generation: Long = 0L,
  )

  private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
  private val tunnelManager = TunnelClientManager()
  private val entries = ConcurrentHashMap<String, Entry>()
  private val order = ArrayList<String>()
  private val lock = Any()
  private val genSeq = AtomicLong(0L)

  private val _sessions = MutableStateFlow<Map<String, StandalonePortForwardSessionUi>>(emptyMap())
  val sessions: StateFlow<Map<String, StandalonePortForwardSessionUi>> = _sessions.asStateFlow()

  private val _orderedSessions = MutableStateFlow<List<StandalonePortForwardSessionUi>>(emptyList())
  val orderedSessions: StateFlow<List<StandalonePortForwardSessionUi>> = _orderedSessions.asStateFlow()

  fun isEnabled(profileId: String): Boolean {
    if (profileId.isBlank()) return false
    synchronized(lock) {
      val e = entries[profileId]
      return e != null && !e.closed
    }
  }

  fun statusesFor(profileId: String): Pair<List<PortForwardStatus>, Boolean>? {
    if (profileId.isBlank()) return null
    synchronized(lock) {
      val e = entries[profileId] ?: return null
      if (e.closed) return null
      return e.statuses to e.reverseUnsupported
    }
  }

  fun checkForwardPortConflict(excludeProfileId: String, rules: List<PortForwardRule>): String? {
    val standaloneProfiles = synchronized(lock) {
      entries.values
        .filter { !it.closed && it.profile.id != excludeProfileId }
        .map { it.profile to false }
    }
    val rcProfiles = runCatching {
      RemoteSessionCoordinator.activeSessions.value
        .filter { it.sessionId != excludeProfileId }
        .mapNotNull { summary ->
          RemoteSessionCoordinator.getSession(summary.sessionId)?.profileFlow?.value?.let { it to true }
        }
    }.getOrDefault(emptyList())
    return findForwardPortConflict(
      excludeProfileId = excludeProfileId,
      rules = rules,
      activeProfiles = standaloneProfiles + rcProfiles,
    )
  }

  internal fun findForwardPortConflict(
    excludeProfileId: String,
    rules: List<PortForwardRule>,
    activeProfiles: Iterable<Pair<ConnectionProfile, Boolean>>,
  ): String? {
    val wantedLocalPorts = rules
      .asSequence()
      .filter { it.enabled && it.direction == PortForwardDirection.FORWARD }
      .map { it.localPort }
      .toSet()
    if (wantedLocalPorts.isEmpty()) return null

    for ((otherProf, isRemoteControl) in activeProfiles) {
      if (otherProf.id == excludeProfileId) continue
      for (r in otherProf.portForwards) {
        if (r.enabled && r.direction == PortForwardDirection.FORWARD && r.localPort in wantedLocalPorts) {
          val devName = otherProf.name.ifBlank { otherProf.tunnelRoom.ifBlank { "另一台设备" } }
          return if (isRemoteControl) {
            "本机端口 ${r.localPort} 已被远控设备「$devName」占用"
          } else {
            "本机端口 ${r.localPort} 已被设备「$devName」的端口映射占用"
          }
        }
      }
    }
    return null
  }

  fun start(
    context: Context,
    profile: ConnectionProfile,
    onPeerFingerprintPinned: ((String) -> Unit)? = null,
    onResult: ((Result<Unit>) -> Unit)? = null,
  ) {
    val appCtx = context.applicationContext
    if (profile.transportMode == TransportMode.DIRECT_TCP) {
      onResult?.invoke(Result.failure(IllegalStateException("IP 直连模式未使用加密隧道，暂不支持独立端口映射")))
      return
    }
    val normRules = normalizePortForwardRules(profile.portForwards)
    validatePortForwardRules(normRules)?.let { errMsg ->
      onResult?.invoke(Result.failure(IllegalStateException(errMsg)))
      return
    }
    checkForwardPortConflict(profile.id, normRules)?.let { errMsg ->
      onResult?.invoke(Result.failure(IllegalStateException(errMsg)))
      return
    }
    val cleanProfile = profile.copy(portForwards = normRules)

    synchronized(lock) {
      val existing = entries[cleanProfile.id]
      if (existing != null && !existing.closed) {
        onResult?.invoke(Result.success(Unit))
        return
      }
    }

    val gen = genSeq.incrementAndGet()
    val entry = Entry(
      profile = cleanProfile,
      connecting = true,
      connected = false,
      error = null,
      generation = gen,
    )

    synchronized(lock) {
      entries[cleanProfile.id] = entry
      if (!order.contains(cleanProfile.id)) {
        order.add(cleanProfile.id)
      }
    }
    publishState(appCtx)

    val job = scope.launch {
      // Release any port forwarding listeners currently held by an active remote session for this device
      // off the main thread so standalone takes ownership without port/reverse collision.
      val activeRc = runCatching { RemoteSessionCoordinator.getSession(cleanProfile.id) }.getOrNull()
      if (activeRc != null) {
        val latch = CountDownLatch(1)
        activeRc.engine.setPortForwards(emptyList()) {
          latch.countDown()
        }
        runCatching { latch.await(800, TimeUnit.MILLISECONDS) }
      }
      val abortedBeforeDial = synchronized(lock) {
        val cur = entries[cleanProfile.id]
        cur !== entry || cur.closed || cur.generation != gen
      }
      if (abortedBeforeDial) {
        restoreRulesToRemoteSessionIfActive(cleanProfile.id)
        return@launch
      }

      val identityDir = File(appCtx.filesDir, "ldq-tunnel").apply { mkdirs() }.absolutePath
      var startRes = dialWithInterruptRetry(cleanProfile, identityDir)
      if (startRes.isFailure) {
        val err = startRes.exceptionOrNull() ?: IllegalStateException("建立端口映射隧道失败")
        var shouldCleanup = false
        synchronized(lock) {
          val cur = entries[cleanProfile.id]
          if (cur === entry && cur.generation == gen && !cur.closed) {
            cur.closed = true
            entries.remove(cleanProfile.id)
            order.remove(cleanProfile.id)
            shouldCleanup = true
          }
        }
        if (shouldCleanup) {
          restoreRulesToRemoteSessionIfActive(cleanProfile.id)
          publishState(appCtx)
        }
        onResult?.invoke(Result.failure(err))
        return@launch
      }

      val started = startRes.getOrThrow()
      var cancelledEarly = false
      synchronized(lock) {
        val cur = entries[cleanProfile.id]
        if (cur !== entry || cur.closed || cur.generation != gen) {
          cancelledEarly = true
        } else {
          cur.handle = started.handle
          cur.connecting = false
          cur.connected = true
          cur.modeLabel = started.modeLabel
          cur.activeRoute = started.activeRoute
          cur.activeAddr = started.activeAddr.ifBlank { started.remoteAddr }
          cur.error = null
        }
      }
      if (cancelledEarly) {
        runCatching { tunnelManager.stop(started.handle) }
        return@launch
      }

      if (started.peerFingerprint.isNotBlank() &&
        !started.peerFingerprint.equals(cleanProfile.peerCertFingerprint, ignoreCase = true)
      ) {
        onPeerFingerprintPinned?.invoke(started.peerFingerprint)
      }

      // Immediately hydrate initial statuses
      tunnelManager.getStatus(started.handle)?.let { snap ->
        applySnapshotToEntry(cleanProfile.id, gen, snap)
      }
      publishState(appCtx)
      onResult?.invoke(Result.success(Unit))

      monitorLoop(appCtx, entry, identityDir)
    }
    synchronized(lock) {
      if (entries[cleanProfile.id] === entry && !entry.closed) {
        entry.job = job
      }
    }
  }

  private fun dialWithInterruptRetry(profile: ConnectionProfile, identityDir: String): Result<TunnelStartResult> {
    val first = tunnelManager.start(
      profile = profile,
      identityDir = identityDir,
      includePortForwards = true,
    )
    if (first.isSuccess) return first
    val msg = first.exceptionOrNull()?.message.orEmpty()
    if (msg.contains("中断") || msg.contains("取消")) {
      Thread.sleep(250L)
      return tunnelManager.start(
        profile = profile,
        identityDir = identityDir,
        includePortForwards = true,
      )
    }
    return first
  }

  private suspend fun monitorLoop(
    appCtx: Context,
    entry: Entry,
    identityDir: String,
  ) {
    val profileId = entry.profile.id
    val gen = entry.generation
    var retryAttempt = 0

    while (scope.isActive) {
      delay(1500L)

      val handleNow: Long
      val curProfile: ConnectionProfile
      synchronized(lock) {
        val cur = entries[profileId]
        if (cur !== entry || cur.closed || cur.generation != gen) {
          return
        }
        handleNow = cur.handle
        curProfile = cur.profile
      }

      if (handleNow > 0L) {
        val snap = tunnelManager.getStatus(handleNow)
        if (
          snap != null && (
            snap.sessionEndedReason.equals("control_denied", ignoreCase = true) ||
              snap.sessionEndedReason.equals("idle_access_denied", ignoreCase = true)
          )
        ) {
          stop(appCtx, profileId)
          return
        }
        if (snap != null && snap.connected) {
          retryAttempt = 0
          if (applySnapshotToEntry(profileId, gen, snap)) {
            publishState(appCtx)
          }
          continue
        }

        // Disconnected unexpectedly: bank bytes and close dead handle.
        synchronized(lock) {
          val cur = entries[profileId]
          if (cur === entry && !cur.closed && cur.generation == gen) {
            if (snap != null) {
              cur.bankedTx += snap.bytesSent
              cur.bankedRx += snap.bytesReceived
            }
            cur.handle = 0L
            cur.connected = false
            cur.connecting = true
            cur.error = when {
              snap?.hostUpdating == true -> "被控端正在更新，等待自动重连"
              snap != null && snap.error.isNotBlank() -> snap.error
              else -> "隧道连接已断开，正在重连"
            }
          }
        }
        runCatching { tunnelManager.stop(handleNow) }
        publishState(appCtx)
      }

      val backoffMs = when {
        retryAttempt < 2 -> 2000L
        retryAttempt < 5 -> 5000L
        else -> 10_000L
      }
      retryAttempt++
      delay(backoffMs)

      val redialProf: ConnectionProfile
      synchronized(lock) {
        val cur = entries[profileId]
        if (cur !== entry || cur.closed || cur.generation != gen) {
          return
        }
        redialProf = cur.profile
      }

      val res = dialWithInterruptRetry(redialProf, identityDir)
      res.onSuccess { started ->
        var stopNew = false
        synchronized(lock) {
          val cur = entries[profileId]
          if (cur !== entry || cur.closed || cur.generation != gen) {
            stopNew = true
          } else {
            cur.handle = started.handle
            cur.connecting = false
            cur.connected = true
            cur.modeLabel = started.modeLabel
            cur.activeRoute = started.activeRoute
            cur.activeAddr = started.activeAddr.ifBlank { started.remoteAddr }
            cur.error = null
          }
        }
        if (stopNew) {
          runCatching { tunnelManager.stop(started.handle) }
          return
        }
        tunnelManager.getStatus(started.handle)?.let { snap ->
          applySnapshotToEntry(profileId, gen, snap)
        }
        publishState(appCtx)
      }.onFailure { err ->
        synchronized(lock) {
          val cur = entries[profileId]
          if (cur === entry && !cur.closed && cur.generation == gen) {
            cur.connecting = false
            cur.connected = false
            cur.error = err.message ?: "重连失败"
          }
        }
        publishState(appCtx)
      }
    }
  }

  private fun applySnapshotToEntry(profileId: String, gen: Long, snap: TunnelStatusSnapshot): Boolean {
    synchronized(lock) {
      val cur = entries[profileId] ?: return false
      if (cur.closed || cur.generation != gen) return false
      val newTx = cur.bankedTx + snap.bytesSent
      val newRx = cur.bankedRx + snap.bytesReceived
      val newAddr = snap.activeAddr.ifBlank { snap.remoteAddr }
      val newErr = if (!snap.connected && snap.error.isNotBlank()) snap.error else null
      val changed =
        cur.connected != snap.connected ||
          cur.connecting != !snap.connected ||
          cur.modeLabel != snap.modeLabel ||
          cur.activeRoute != snap.activeRoute ||
          cur.activeAddr != newAddr ||
          cur.bytesSent != newTx ||
          cur.bytesReceived != newRx ||
          cur.statuses != snap.portForwardStatuses ||
          cur.reverseUnsupported != snap.reverseForwardUnsupported ||
          cur.error != newErr
      cur.connected = snap.connected
      cur.connecting = !snap.connected
      cur.modeLabel = snap.modeLabel
      cur.activeRoute = snap.activeRoute
      cur.activeAddr = newAddr
      cur.bytesSent = newTx
      cur.bytesReceived = newRx
      cur.statuses = snap.portForwardStatuses
      cur.reverseUnsupported = snap.reverseForwardUnsupported
      cur.error = newErr
      return changed
    }
  }

  /**
   * Updates rules on an active standalone session (used both from HomeScreen UI and in-session
   * [RemoteControlPanel] / [RemoteSessionCoordinator]).
   */
  fun setRulesOnActive(
    context: Context,
    updatedProfile: ConnectionProfile,
    onResult: ((Result<List<PortForwardStatus>>) -> Unit)? = null,
  ): Boolean {
    val norm = normalizePortForwardRules(updatedProfile.portForwards)
    validatePortForwardRules(norm)?.let { msg ->
      onResult?.invoke(Result.failure(IllegalStateException(msg)))
      return true
    }
    checkForwardPortConflict(updatedProfile.id, norm)?.let { msg ->
      onResult?.invoke(Result.failure(IllegalStateException(msg)))
      return true
    }

    val handleToUpdate: Long
    val gen: Long
    synchronized(lock) {
      val cur = entries[updatedProfile.id] ?: return false
      if (cur.closed) return false
      cur.profile = updatedProfile.copy(portForwards = norm)
      handleToUpdate = cur.handle
      gen = cur.generation
    }
    val appCtx = context.applicationContext
    publishState(appCtx)

    if (handleToUpdate <= 0L) {
      onResult?.invoke(Result.success(emptyList()))
      return true
    }
    scope.launch {
      val res = tunnelManager.setPortForwards(handleToUpdate, norm)
      res.onSuccess { statuses ->
        synchronized(lock) {
          val cur = entries[updatedProfile.id]
          if (cur != null && !cur.closed && cur.generation == gen) {
            cur.statuses = statuses
            cur.error = null
          }
        }
        publishState(appCtx)
      }.onFailure { err ->
        Log.w(TAG, "setPortForwards failed for ${updatedProfile.id}: ${err.message}")
      }
      onResult?.invoke(res)
    }
    return true
  }

  fun syncProfileUpdate(context: Context, updatedProfile: ConnectionProfile) {
    val norm = normalizePortForwardRules(updatedProfile.portForwards)
    var handleToUpdate = 0L
    var gen = 0L
    var rulesChanged = false
    synchronized(lock) {
      val cur = entries[updatedProfile.id] ?: return
      if (cur.closed) return
      rulesChanged = cur.profile.portForwards != norm
      cur.profile = updatedProfile.copy(portForwards = norm)
      handleToUpdate = cur.handle
      gen = cur.generation
    }
    val appCtx = context.applicationContext
    publishState(appCtx)
    if (rulesChanged && handleToUpdate > 0L) {
      scope.launch {
        val res = tunnelManager.setPortForwards(handleToUpdate, norm)
        res.onSuccess { statuses ->
          synchronized(lock) {
            val cur = entries[updatedProfile.id]
            if (cur != null && !cur.closed && cur.generation == gen) {
              cur.statuses = statuses
            }
          }
          publishState(appCtx)
        }
      }
    }
  }

  private fun restoreRulesToRemoteSessionIfActive(profileId: String) {
    if (isEnabled(profileId)) return
    val activeRc = runCatching { RemoteSessionCoordinator.getSession(profileId) }.getOrNull() ?: return
    val rules = activeRc.profileFlow.value.portForwards
    if (rules.any { it.enabled }) {
      activeRc.engine.setPortForwards(rules)
    }
  }

  fun stop(context: Context, profileId: String) {
    if (profileId.isBlank()) return
    val appCtx = context.applicationContext
    val removed: Entry?
    synchronized(lock) {
      removed = entries.remove(profileId)
      order.remove(profileId)
      removed?.closed = true
    }
    if (removed != null) {
      removed.job?.cancel()
      val h = removed.handle
      scope.launch {
        if (h > 0L) {
          runCatching { tunnelManager.stop(h) }
        }
        restoreRulesToRemoteSessionIfActive(profileId)
      }
    }
    publishState(appCtx)
  }

  fun stopAll(context: Context) {
    val appCtx = context.applicationContext
    val allRemoved: List<Entry>
    synchronized(lock) {
      allRemoved = entries.values.toList()
      allRemoved.forEach { it.closed = true }
      entries.clear()
      order.clear()
    }
    for (entry in allRemoved) {
      entry.job?.cancel()
      val h = entry.handle
      val pid = entry.profile.id
      scope.launch {
        if (h > 0L) {
          runCatching { tunnelManager.stop(h) }
        }
        restoreRulesToRemoteSessionIfActive(pid)
      }
    }
    publishState(appCtx)
  }

  private fun publishState(appCtx: Context) {
    val list: List<StandalonePortForwardSessionUi>
    val map: Map<String, StandalonePortForwardSessionUi>
    synchronized(lock) {
      val built = ArrayList<StandalonePortForwardSessionUi>(entries.size)
      for (id in order) {
        val e = entries[id] ?: continue
        if (e.closed) continue
        built += StandalonePortForwardSessionUi(
          profileId = e.profile.id,
          profileName = e.profile.name.ifBlank { e.profile.tunnelRoom.ifBlank { "远端设备" } },
          hostOs = e.profile.hostOs,
          connecting = e.connecting,
          connected = e.connected,
          modeLabel = e.modeLabel,
          activeRoute = e.activeRoute,
          activeAddr = e.activeAddr,
          bytesSent = e.bytesSent,
          bytesReceived = e.bytesReceived,
          startedAtMs = e.startedAtMs,
          rules = e.profile.portForwards,
          statuses = e.statuses,
          reverseUnsupported = e.reverseUnsupported,
          error = e.error,
        )
      }
      list = built
      map = built.associateBy { it.profileId }
    }
    _orderedSessions.value = list
    _sessions.value = map
    StandalonePortForwardService.sync(appCtx, list)
  }
}
