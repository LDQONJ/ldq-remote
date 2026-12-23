package com.ldq.rdp.rdp

import android.os.SystemClock
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.TransportMode
import com.ldq.rdp.tunnel.HostProbeStatus
import com.ldq.rdp.tunnel.TunnelClientManager
import com.ldq.rdp.tunnel.TunnelStartResult
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicLong

/**
 * Coordinates the client-side waiting loop when the controlled Windows host shuts down for
 * an upgrade or overwrite installation: keeps the UI in [RdpSessionState.HostUpdating], keeps
 * the elapsed timer ticking smoothly every second even while network probes/dials run, and
 * invokes [onRecovered] once the restarted host becomes reachable.
 */
internal class HostUpdateRecoveryCoordinator(
  private val tunnelManager: TunnelClientManager,
  private val sleepFn: (Long) -> Unit = Thread::sleep,
  private val clockMsFn: () -> Long = SystemClock::elapsedRealtime,
) {
  private val waitGeneration = AtomicLong(0L)
  private val active = AtomicBoolean(false)
  private val attemptInFlight = AtomicBoolean(false)
  private val verifyingSinceMs = AtomicLong(0L)
  private val onlineConfirmedSinceMs = AtomicLong(0L)
  private val lastAttemptEndMs = AtomicLong(0L)
  private val confirmedOnlineAttempts = AtomicInteger(0)
  private val prevHostLastSeenMs = AtomicLong(-1L)
  private val completedForGen = AtomicBoolean(false)
  private val stateLock = Any()
  private val emitLock = Any()
  private val lastEmittedSec = AtomicInteger(-1)
  @Volatile private var currentHostLabel: String = ""
  @Volatile private var currentDetail: String = DEFAULT_DETAIL
  @Volatile private var currentStartedAtMs: Long = 0L
  @Volatile private var currentEmitState: ((RdpSessionState.HostUpdating) -> Unit)? = null

  fun isActive(): Boolean = active.get()

  fun cancel() {
    synchronized(stateLock) {
      waitGeneration.incrementAndGet()
      active.set(false)
      attemptInFlight.set(false)
      verifyingSinceMs.set(0L)
      onlineConfirmedSinceMs.set(0L)
      confirmedOnlineAttempts.set(0)
      prevHostLastSeenMs.set(-1L)
      currentEmitState = null
    }
  }

  /**
   * Marks the recovery session completed once the desktop/stream handshake actually succeeds.
   */
  fun complete() {
    synchronized(stateLock) {
      if (!active.get()) return
      completedForGen.set(true)
      waitGeneration.incrementAndGet()
      active.set(false)
      attemptInFlight.set(false)
      verifyingSinceMs.set(0L)
      onlineConfirmedSinceMs.set(0L)
      confirmedOnlineAttempts.set(0)
      prevHostLastSeenMs.set(-1L)
      currentEmitState = null
    }
  }

  /**
   * Refreshes the verification deadline when reusing an already-healthy tunnel for an immediate
   * stream retry so the recovery coordinator does not spawn a duplicate tunnel mid-handshake.
   */
  fun refreshVerifyDeadline() {
    synchronized(stateLock) {
      if (active.get() && verifyingSinceMs.get() > 0L) {
        verifyingSinceMs.set(clockMsFn())
      }
    }
  }

  /**
   * Notifies the coordinator that a post-recovery tunnel/stream handshake attempt failed before
   * becoming interactive (for example while the restarted service is still spawning its encoder),
   * keeping the waiting UI and elapsed timer alive for automatic retry.
   */
  fun notifyAttemptFailed(detail: String = DEFAULT_STAGE2_DETAIL) {
    val gen: Long
    synchronized(stateLock) {
      if (!active.get()) return
      gen = waitGeneration.get()
      if (detail.isNotBlank()) {
        currentDetail = detail
      }
      verifyingSinceMs.set(0L)
      lastAttemptEndMs.set(clockMsFn())
      attemptInFlight.set(false)
    }
    emitStateForGen(gen)
  }

  private fun emitStateForGen(gen: Long, detailOverride: String? = null) {
    synchronized(emitLock) {
      if (waitGeneration.get() != gen || !active.get()) return
      val nowMs = clockMsFn()
      val elapsedSec = ((nowMs - currentStartedAtMs) / 1000L).toInt().coerceAtLeast(0)
      val sec = elapsedSec.coerceAtLeast(lastEmittedSec.get().coerceAtLeast(0))
      lastEmittedSec.set(sec)
      val detail = detailOverride ?: currentDetail
      currentEmitState?.invoke(
        RdpSessionState.HostUpdating(
          hostLabel = currentHostLabel,
          waitSeconds = sec,
          detail = detail,
        ),
      )
    }
  }

  fun startWait(
    profile: ConnectionProfile,
    identityDir: String,
    preferredRoute: String,
    preferredAddr: String,
    emitState: (RdpSessionState.HostUpdating) -> Unit,
    onRecovered: (TunnelStartResult) -> Unit,
  ): Boolean {
    val gen: Long
    val startedAtMs: Long
    synchronized(stateLock) {
      if (!active.compareAndSet(false, true)) return false
      gen = waitGeneration.incrementAndGet()
      startedAtMs = clockMsFn()
      currentStartedAtMs = startedAtMs
      currentHostLabel = profile.name.ifBlank { profile.host.ifBlank { profile.tunnelRoom } }
      currentDetail = DEFAULT_DETAIL
      currentEmitState = emitState
      lastEmittedSec.set(-1)
      attemptInFlight.set(false)
      verifyingSinceMs.set(0L)
      onlineConfirmedSinceMs.set(0L)
      lastAttemptEndMs.set(0L)
      confirmedOnlineAttempts.set(0)
      prevHostLastSeenMs.set(-1L)
      completedForGen.set(false)
    }

    emitStateForGen(gen)

    val launchWorkerIfDue: (Long) -> Unit = { nowMs ->
      val settleUntilMs = startedAtMs + INITIAL_SETTLE_MS
      val vSince = verifyingSinceMs.get()
      if (vSince > 0L && nowMs - vSince >= VERIFY_TIMEOUT_MS) {
        synchronized(stateLock) {
          if (waitGeneration.get() == gen && active.get() && verifyingSinceMs.get() == vSince) {
            verifyingSinceMs.set(0L)
            lastAttemptEndMs.set(nowMs)
            currentDetail = DEFAULT_STAGE2_DETAIL
            attemptInFlight.set(false)
          }
        }
      }
      val lastEnd = lastAttemptEndMs.get()
      val due = nowMs >= settleUntilMs &&
        verifyingSinceMs.get() == 0L &&
        (lastEnd == 0L || nowMs - lastEnd >= PROBE_INTERVAL_MS)
      if (due && waitGeneration.get() == gen && active.get() && attemptInFlight.compareAndSet(false, true)) {
        Thread({
          var handedOff = false
          try {
            if (waitGeneration.get() != gen || !active.get()) return@Thread
            val probeStatus = tunnelManager.probeHosts(listOf(profile), identityDir, timeoutMs = 1200)
              .getOrNull()
              ?.get(profile.id)
            if (waitGeneration.get() != gen || !active.get()) return@Thread
            if (probeStatus?.online == true) {
              val prevSeen = prevHostLastSeenMs.get()
              val curSeen = probeStatus.hostLastSeenMs
              if (curSeen > 0L) {
                prevHostLastSeenMs.set(curSeen)
              }
              val refreshedHeartbeat = prevSeen > 0L && curSeen in 1L until prevSeen
              val probeNow = clockMsFn()
              val elapsedSinceStartMs = (probeNow - startedAtMs).coerceAtLeast(0L)
              val policy = resolveRecoveryDialPolicy(
                profile = profile,
                probeStatus = probeStatus,
                elapsedSinceStartMs = elapsedSinceStartMs,
                refreshedHeartbeat = refreshedHeartbeat,
              )
              if (policy.hostConfirmedOnline) {
                confirmedOnlineAttempts.incrementAndGet()
                onlineConfirmedSinceMs.compareAndSet(0L, probeNow)
                synchronized(stateLock) {
                  if (waitGeneration.get() == gen && active.get() && !completedForGen.get()) {
                    currentDetail = DEFAULT_ONLINE_CONNECTING_DETAIL
                  }
                }
                emitStateForGen(gen)
              }

              val dial = tunnelManager.start(
                profile = profile,
                identityDir = identityDir,
                preferredRoute = "",
                preferredAddr = "",
                punchTimeoutMs = policy.punchTimeoutMs,
                dialTimeoutMs = policy.dialTimeoutMs,
                maxTotalTimeoutMs = policy.maxTotalTimeoutMs,
                skipUnreachableRelays = policy.skipUnreachableRelays,
                includePortForwards = !com.ldq.rdp.tunnel.StandalonePortForwardManager.isEnabled(profile.id),
              )
              val started = dial.getOrNull()
              if (started != null) {
                val stillActive = synchronized(stateLock) {
                  val ok = waitGeneration.get() == gen && active.get() && !completedForGen.get()
                  if (ok) {
                    currentDetail = DEFAULT_STAGE2_DETAIL
                    verifyingSinceMs.set(clockMsFn())
                    handedOff = true
                  }
                  ok
                }
                if (!stillActive) {
                  tunnelManager.stop(started.handle)
                  return@Thread
                }
                emitStateForGen(gen)
                try {
                  onRecovered(started)
                } catch (_: Throwable) {
                  notifyAttemptFailed(DEFAULT_STAGE2_DETAIL)
                }
                return@Thread
              }
            } else {
              onlineConfirmedSinceMs.set(0L)
              confirmedOnlineAttempts.set(0)
              prevHostLastSeenMs.set(-1L)
              var detailChanged = false
              synchronized(stateLock) {
                if (waitGeneration.get() == gen && active.get() && !completedForGen.get() && currentDetail != DEFAULT_DETAIL) {
                  currentDetail = DEFAULT_DETAIL
                  detailChanged = true
                }
              }
              if (detailChanged) {
                emitStateForGen(gen)
              }
            }
          } catch (_: Throwable) {
            // Keep recovery alive on transient probe/dial errors.
          } finally {
            if (!handedOff) {
              lastAttemptEndMs.set(clockMsFn())
              attemptInFlight.set(false)
            }
          }
        }, "ldq-host-update-probe").apply { isDaemon = true }.start()
      }
    }

    Thread({
      try {
        var lastTickSec = -1
        while (waitGeneration.get() == gen && active.get()) {
          val nowMs = clockMsFn()
          val elapsedMs = (nowMs - startedAtMs).coerceAtLeast(0L)
          val elapsedSec = (elapsedMs / 1000L).toInt()
          val onlineSince = onlineConfirmedSinceMs.get()
          val onlineDialTimedOut = onlineSince > 0L &&
            !attemptInFlight.get() &&
            verifyingSinceMs.get() == 0L &&
            confirmedOnlineAttempts.get() >= MIN_CONFIRMED_ONLINE_ATTEMPTS_BEFORE_TIMEOUT &&
            (nowMs - onlineSince) >= ONLINE_RECONNECT_TIMEOUT_MS
          if (elapsedSec >= MAX_WAIT_SECONDS || onlineDialTimedOut) {
            val timeoutDetail = if (onlineDialTimedOut) {
              "服务已上线，但自动重连超时，请点击立即重试"
            } else {
              "等待超时，请点击重试"
            }
            emitStateForGen(gen, timeoutDetail)
            synchronized(stateLock) {
              if (waitGeneration.get() == gen) {
                active.set(false)
                attemptInFlight.set(false)
                verifyingSinceMs.set(0L)
                onlineConfirmedSinceMs.set(0L)
              }
            }
            return@Thread
          }

          if (elapsedSec > lastTickSec) {
            lastTickSec = elapsedSec
            emitStateForGen(gen)
          }
          launchWorkerIfDue(nowMs)

          if (waitGeneration.get() != gen || !active.get()) break
          val nextTickWaitMs = (TICK_MS - (elapsedMs % TICK_MS)).coerceIn(25L, TICK_MS)
          val nextDueMs = when {
            verifyingSinceMs.get() > 0L -> Long.MAX_VALUE
            attemptInFlight.get() -> Long.MAX_VALUE
            else -> {
              val settleUntil = startedAtMs + INITIAL_SETTLE_MS
              val lastEnd = lastAttemptEndMs.get()
              val retryAt = if (lastEnd == 0L) settleUntil else maxOf(settleUntil, lastEnd + PROBE_INTERVAL_MS)
              (retryAt - nowMs).coerceAtLeast(25L)
            }
          }
          val sleepMs = minOf(nextTickWaitMs, nextDueMs).coerceIn(25L, TICK_MS)
          try {
            sleepFn(sleepMs)
          } catch (_: InterruptedException) {
            break
          }
        }
      } finally {
        synchronized(stateLock) {
          if (waitGeneration.get() == gen) {
            active.set(false)
            attemptInFlight.set(false)
            verifyingSinceMs.set(0L)
            onlineConfirmedSinceMs.set(0L)
          }
        }
      }
    }, "ldq-host-update-wait").apply { isDaemon = true }.start()
    return true
  }

  internal data class RecoveryDialPolicy(
    val hostConfirmedOnline: Boolean,
    val punchTimeoutMs: Int,
    val dialTimeoutMs: Int,
    val maxTotalTimeoutMs: Int,
    val skipUnreachableRelays: Boolean,
  )

  companion object {
    const val DEFAULT_DETAIL = "更新完成后将自动重连"
    const val DEFAULT_ONLINE_CONNECTING_DETAIL = "服务已上线，正在重新连接"
    const val DEFAULT_STAGE2_DETAIL = "服务已上线，正在等待画面"
    const val INITIAL_SETTLE_MS = 2000L
    const val PROBE_INTERVAL_MS = 400L
    const val TICK_MS = 1000L
    const val RECOVERY_PUNCH_TIMEOUT_MS = 1600
    const val RECOVERY_DIAL_TIMEOUT_MS = 2800
    const val RECOVERY_MAX_TOTAL_MS = 16000
    const val RECOVERY_NON_AGGRESSIVE_MAX_TOTAL_MS = 5000
    const val RECOVERY_FAST_PUNCH_TIMEOUT_MS = 1100
    const val RECOVERY_FAST_DIAL_TIMEOUT_MS = 1500
    const val RECOVERY_FAST_MAX_TOTAL_MS = 3200
    const val STALE_REGISTER_CLOCK_SKEW_MS = 1500L
    const val SERVER_REGISTRATION_TTL_MS = 62_000L
    const val ONLINE_RECONNECT_TIMEOUT_MS = 75_000L
    const val MIN_CONFIRMED_ONLINE_ATTEMPTS_BEFORE_TIMEOUT = 3
    const val VERIFY_TIMEOUT_MS = 28000L
    const val MAX_WAIT_SECONDS = 300

    /**
     * Chooses post-update tunnel dial budgets so stale pre-restart server entries fail fast,
     * while a freshly registered P2P host receives enough aggressive punch headroom (16s vs 2.8s)
     * to traverse symmetric / multi-egress NATs such as library Wi-Fi.
     */
    internal fun resolveRecoveryDialPolicy(
      profile: ConnectionProfile,
      probeStatus: HostProbeStatus,
      elapsedSinceStartMs: Long,
      refreshedHeartbeat: Boolean,
    ): RecoveryDialPolicy {
      val hostRegisteredAfterUpdateStart =
        elapsedSinceStartMs > STALE_REGISTER_CLOCK_SKEW_MS &&
          probeStatus.hostLastSeenMs + STALE_REGISTER_CLOCK_SKEW_MS < elapsedSinceStartMs
      val hostConfirmedOnline =
        probeStatus.latencyMs > 0L ||
          probeStatus.probeRoute == "lan" ||
          probeStatus.probeRoute == "relay" ||
          refreshedHeartbeat ||
          hostRegisteredAfterUpdateStart ||
          elapsedSinceStartMs >= SERVER_REGISTRATION_TTL_MS
      if (!hostConfirmedOnline) {
        return RecoveryDialPolicy(
          hostConfirmedOnline = false,
          punchTimeoutMs = RECOVERY_FAST_PUNCH_TIMEOUT_MS,
          dialTimeoutMs = RECOVERY_FAST_DIAL_TIMEOUT_MS,
          maxTotalTimeoutMs = RECOVERY_FAST_MAX_TOTAL_MS,
          skipUnreachableRelays = true,
        )
      }
      val needsAggressivePunchBudget =
        profile.transportMode != TransportMode.RELAY_ONLY && profile.aggressivePunch
      return RecoveryDialPolicy(
        hostConfirmedOnline = true,
        punchTimeoutMs = RECOVERY_PUNCH_TIMEOUT_MS,
        dialTimeoutMs = RECOVERY_DIAL_TIMEOUT_MS,
        maxTotalTimeoutMs = if (needsAggressivePunchBudget) {
          RECOVERY_MAX_TOTAL_MS
        } else {
          RECOVERY_NON_AGGRESSIVE_MAX_TOTAL_MS
        },
        skipUnreachableRelays = false,
      )
    }
  }
}
