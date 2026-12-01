package com.ldq.rdp.rdp

import android.os.SystemClock
import com.ldq.rdp.model.ConnectionProfile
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
  private val lastAttemptEndMs = AtomicLong(0L)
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
      lastAttemptEndMs.set(0L)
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
            val online = tunnelManager.probeHosts(listOf(profile), identityDir, timeoutMs = 1200)
              .getOrNull()
              ?.get(profile.id)
              ?.online == true
            if (waitGeneration.get() != gen || !active.get()) return@Thread
            if (online) {
              val dial = tunnelManager.start(
                profile = profile,
                identityDir = identityDir,
                preferredRoute = "",
                preferredAddr = "",
                punchTimeoutMs = RECOVERY_PUNCH_TIMEOUT_MS,
                dialTimeoutMs = RECOVERY_DIAL_TIMEOUT_MS,
                maxTotalTimeoutMs = RECOVERY_MAX_TOTAL_MS,
                skipUnreachableRelays = true,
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
        while (waitGeneration.get() == gen && active.get()) {
          val nowMs = clockMsFn()
          val elapsedMs = (nowMs - startedAtMs).coerceAtLeast(0L)
          val elapsedSec = (elapsedMs / 1000L).toInt()
          if (elapsedSec >= MAX_WAIT_SECONDS) {
            emitStateForGen(gen, "等待超时，请点击重试")
            synchronized(stateLock) {
              if (waitGeneration.get() == gen) {
                active.set(false)
                attemptInFlight.set(false)
                verifyingSinceMs.set(0L)
              }
            }
            return@Thread
          }

          emitStateForGen(gen)
          launchWorkerIfDue(nowMs)

          if (waitGeneration.get() != gen || !active.get()) break
          val sleepMs = (TICK_MS - (elapsedMs % TICK_MS)).coerceIn(50L, TICK_MS)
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
          }
        }
      }
    }, "ldq-host-update-wait").apply { isDaemon = true }.start()
    return true
  }

  companion object {
    const val DEFAULT_DETAIL = "更新完成后将自动重连"
    const val DEFAULT_STAGE2_DETAIL = "服务已上线，正在等待画面"
    const val INITIAL_SETTLE_MS = 2000L
    const val PROBE_INTERVAL_MS = 1200L
    const val TICK_MS = 1000L
    const val RECOVERY_PUNCH_TIMEOUT_MS = 900
    const val RECOVERY_DIAL_TIMEOUT_MS = 1200
    const val RECOVERY_MAX_TOTAL_MS = 2800
    const val VERIFY_TIMEOUT_MS = 28000L
    const val MAX_WAIT_SECONDS = 300
  }
}
