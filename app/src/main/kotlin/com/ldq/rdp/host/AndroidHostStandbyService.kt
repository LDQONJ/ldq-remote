package com.ldq.rdp.host

import android.app.KeyguardManager
import android.app.Service
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.IBinder
import android.os.PowerManager
import android.os.SystemClock
import android.util.Log
import androidx.core.content.ContextCompat
import com.ldq.rdp.data.ProfileRepository
import com.ldq.rdp.tunnel.AndroidWifiNetworkHelper
import com.ldq.rdp.tunnel.IdleTunnelPrewarmer
import com.ldq.rdp.tunnel.NetworkKeepAliveLocks
import com.ldq.rdp.tunnel.TunnelClientManager
import com.ldq.rdp.ui.session.ShareDirectShortcutManager
import com.ldq.rdp.update.AppUpdateRepository
import com.ldq.rdp.update.FREE_P2P_AUTO_SYNC_STARTUP_BASE_MS
import com.ldq.rdp.update.FREE_P2P_AUTO_SYNC_STARTUP_JITTER_MS
import com.ldq.rdp.update.FreeP2PAutoSyncCoordinator
import com.ldq.rdp.update.hasFreeP2PRelayNodes
import com.ldq.rdp.update.nextFreeP2PAutoSyncDelayMs
import java.io.File
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withTimeoutOrNull

/**
 * Lightweight `specialUse` foreground service keeping the Android host discoverable & online
 * (without acquiring `MediaProjection` or media encoders) while the screen is unlocked.
 * Automatically stops the Go host on lock/screen-off to eliminate idle power/radio wakeups and
 * resumes on device unlock (`ACTION_USER_PRESENT`).
 */
class AndroidHostStandbyService : Service() {
  private val serviceScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
  private val syncMutex = Mutex()
  private val keepAliveLocks by lazy(LazyThreadSafetyMode.NONE) {
    NetworkKeepAliveLocks(
      context = applicationContext,
      wakeTag = "ldq-rdp:HostStandbyWakeLock",
      wifiTag = "ldq-rdp:HostStandbyWifiLock",
      enableSilentAudioOnAcquire = true,
    )
  }
  private var lockReceiver: BroadcastReceiver? = null
  private var clientPrewarmJob: Job? = null
  private var freeP2PSyncJob: Job? = null
  @Volatile private var lastClientPrewarmAtMs: Long = 0L
  @Volatile private var stopping: Boolean = false

  override fun onBind(intent: Intent?): IBinder? = null

  override fun onCreate() {
    super.onCreate()
    serviceRunning = true
    activeInstance = this
    AndroidHostCoordinator.initialize(applicationContext)
    if (!AndroidHostCoordinator.uiState.value.hasMediaProjection) {
      AndroidHostTunnelController.setNotificationOwner(AndroidHostTunnelController.NotificationOwner.STANDBY)
    }
  }

  override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
    when (intent?.action) {
      ACTION_USER_STOP_STANDBY -> {
        AndroidHostCoordinator.disableStandby(applicationContext)
        shutdownSelf()
        return START_NOT_STICKY
      }
      ACTION_STOP -> {
        shutdownSelf()
        return START_NOT_STICKY
      }
    }

    val notif = AndroidHostTunnelController.buildHostNotification(applicationContext)
    try {
      if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
        runCatching {
          startForeground(
            AndroidHostTunnelController.HOST_NOTIFICATION_ID,
            notif,
            ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE or ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PLAYBACK,
          )
        }.onFailure {
          startForeground(
            AndroidHostTunnelController.HOST_NOTIFICATION_ID,
            notif,
            ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE,
          )
        }
      } else {
        startForeground(AndroidHostTunnelController.HOST_NOTIFICATION_ID, notif)
      }
    } catch (t: Throwable) {
      Log.e(TAG, "Standby startForeground failed: ${t.message}", t)
      serviceRunning = false
      stopSelf()
      return START_NOT_STICKY
    }

    stopping = false
    registerScreenLockReceiver()
    AndroidHostCoordinator.publishState { it.copy(standbyActive = true) }
    serviceScope.launch {
      syncTunnelWithLockState()
    }
    return START_NOT_STICKY
  }

  override fun onDestroy() {
    serviceRunning = false
    if (activeInstance === this) {
      activeInstance = null
    }
    unregisterScreenLockReceiver()
    cancelUnlockedClientPrewarm()
    cancelFreeP2PAutoSync()
    keepAliveLocks.release()
    serviceScope.cancel()
    if (!AndroidHostCoordinator.uiState.value.hasMediaProjection) {
      AndroidHostTunnelController.setNotificationOwner(null)
      AndroidHostTunnelController.stopTunnelHost(applicationContext, pausedLocked = false)
    } else {
      AndroidHostTunnelController.setNotificationOwner(AndroidHostTunnelController.NotificationOwner.MEDIA_PROJECTION)
    }
    AndroidHostCoordinator.publishState {
      it.copy(
        standbyActive = false,
        standbyPausedLocked = false,
        standbyLockedWithActiveConnections = false,
      )
    }
    super.onDestroy()
  }

  internal fun requestLockStateSync() {
    if (stopping) return
    serviceScope.launch {
      syncTunnelWithLockState()
    }
  }

  private suspend fun syncTunnelWithLockState(forceScreenOff: Boolean = false) = syncMutex.withLock {
    if (stopping) return@withLock
    val settings = AndroidHostCoordinator.settings.value
    val hasMediaProjection = AndroidHostCoordinator.uiState.value.hasMediaProjection
    val unlocked = !forceScreenOff && isScreenUnlockedAndInteractive(applicationContext)
    val hasActiveConnections = if (!unlocked) {
      AndroidHostTunnelController.hasActiveServiceConnections(applicationContext)
    } else {
      false
    }
    val decision = resolveStandbyLockDecision(
      standbyWhenUnlocked = settings.standbyWhenUnlocked,
      hasMediaProjection = hasMediaProjection,
      screenUnlockedAndInteractive = unlocked,
      hasActiveConnections = hasActiveConnections,
    )
    Log.i(
      TAG,
      "syncTunnelWithLockState unlocked=$unlocked hasProjection=$hasMediaProjection activeConns=$hasActiveConnections decision=$decision",
    )
    when (decision) {
      StandbyLockDecision.SHUTDOWN_STANDBY -> {
        cancelUnlockedClientPrewarm()
        cancelFreeP2PAutoSync()
        keepAliveLocks.release()
        shutdownSelf()
      }
      StandbyLockDecision.KEEP_PROJECTION_WITH_LOCKS -> {
        keepAliveLocks.acquire()
        AndroidHostCoordinator.publishState {
          it.copy(standbyLockedWithActiveConnections = true)
        }
        ensureFreeP2PAutoSyncLoop()
      }
      StandbyLockDecision.KEEP_PROJECTION_NO_LOCKS -> {
        keepAliveLocks.release()
        AndroidHostCoordinator.publishState {
          it.copy(standbyLockedWithActiveConnections = false)
        }
        ensureFreeP2PAutoSyncLoop()
      }
      StandbyLockDecision.START_OR_ATTACH_UNLOCKED -> {
        keepAliveLocks.release()
        AndroidHostCoordinator.publishState {
          it.copy(standbyLockedWithActiveConnections = false)
        }
        AndroidHostTunnelController.startOrAttachStandby(applicationContext)
        scheduleUnlockedClientPrewarm()
        ensureFreeP2PAutoSyncLoop()
      }
      StandbyLockDecision.KEEP_ALIVE_LOCKED_FOR_CONNECTIONS -> {
        cancelUnlockedClientPrewarm()
        keepAliveLocks.acquire()
        AndroidHostCoordinator.publishState {
          it.copy(standbyPausedLocked = false, standbyLockedWithActiveConnections = true)
        }
        AndroidHostTunnelController.refreshNotificationIfNeeded(applicationContext)
        ensureFreeP2PAutoSyncLoop()
      }
      StandbyLockDecision.PAUSE_FOR_SCREEN_LOCK -> {
        cancelUnlockedClientPrewarm()
        cancelFreeP2PAutoSync()
        keepAliveLocks.release()
        AndroidHostTunnelController.stopForScreenLock(applicationContext)
      }
    }
  }

  private fun cancelUnlockedClientPrewarm() {
    clientPrewarmJob?.cancel()
    clientPrewarmJob = null
  }

  private fun cancelFreeP2PAutoSync() {
    freeP2PSyncJob?.cancel()
    freeP2PSyncJob = null
  }

  private fun ensureFreeP2PAutoSyncLoop() {
    if (stopping || freeP2PSyncJob?.isActive == true) return
    freeP2PSyncJob = serviceScope.launch {
      var first = true
      while (!stopping) {
        val waitMs = if (first) {
          first = false
          nextFreeP2PAutoSyncDelayMs(
            baseMs = FREE_P2P_AUTO_SYNC_STARTUP_BASE_MS,
            maxJitterMs = FREE_P2P_AUTO_SYNC_STARTUP_JITTER_MS,
          )
        } else {
          nextFreeP2PAutoSyncDelayMs()
        }
        delay(waitMs)
        if (stopping) break
        val repository = ProfileRepository(applicationContext)
        val hasFree = runCatching { repository.hasFreeP2PRelayNodes() }.getOrDefault(false)
        if (!hasFree) continue
        if (!FreeP2PAutoSyncCoordinator.shouldRunAutoSync()) continue
        val mirrorPrefix = runCatching { AppUpdateRepository(applicationContext).loadMirrorPrefix() }.getOrDefault("")
        val curHostRelayIds = AndroidHostCoordinator.settings.value.relayPoolIds
        val allowAutoMount = !AndroidHostPreferences.isHostRelayUserModified(applicationContext)
        val res = repository.syncFreeP2PNodes(
          mirrorPrefix = mirrorPrefix,
          currentHostRelayIds = curHostRelayIds,
          autoMountHostIfEmpty = allowAutoMount,
          markAutoBootstrapDone = true,
        )
        res.onSuccess { outcome ->
          FreeP2PAutoSyncCoordinator.markSynced()
          val relaysMutated = outcome.added > 0 || outcome.updated > 0 || outcome.removed > 0
          if (outcome.hostRelayPoolChanged || relaysMutated) {
            AndroidHostCoordinator.applySyncedHostRelayPoolIds(
              context = applicationContext,
              syncedHostIds = outcome.hostRelayPoolIds,
              forceReloadRelays = relaysMutated,
            )
          }
          if (relaysMutated) {
            Log.i(TAG, "Standby auto-synced free P2P nodes: ${outcome.message}")
          }
        }.onFailure { err ->
          Log.i(TAG, "Standby periodic free P2P nodes sync deferred: ${err.message}")
        }
      }
    }
  }

  private fun scheduleUnlockedClientPrewarm() {
    if (stopping) return
    if (clientPrewarmJob?.isActive == true) return
    val now = SystemClock.elapsedRealtime()
    if (lastClientPrewarmAtMs > 0L && (now - lastClientPrewarmAtMs) < UNLOCK_CLIENT_PREWARM_COOLDOWN_MS) {
      return
    }
    lastClientPrewarmAtMs = now
    clientPrewarmJob = serviceScope.launch {
      delay(1_500L)
      if (stopping || !isScreenUnlockedAndInteractive(applicationContext)) return@launch

      AndroidWifiNetworkHelper.register(applicationContext)
      val repository = ProfileRepository(applicationContext)
      val profiles = runCatching { repository.loadProfiles() }.getOrDefault(emptyList())
      if (profiles.isEmpty()) {
        ShareDirectShortcutManager.syncShortcutsAsync(
          context = applicationContext,
          profiles = emptyList(),
          hostStatuses = emptyMap(),
        )
        return@launch
      }

      val tunnelManager = TunnelClientManager()
      val identityDir = File(applicationContext.filesDir, "ldq-tunnel").apply { mkdirs() }.absolutePath
      val fp = repository.readCachedClientFingerprint()
        .ifBlank { tunnelManager.getLocalFingerprint(identityDir).getOrDefault("") }
      val cachedStatuses = if (fp.isNotBlank()) {
        repository.loadCachedHostStatuses(profiles.map { it.id }.toSet(), fp)
      } else {
        emptyMap()
      }
      val initialReady = tunnelManager.listReadySharedRoomsDetailed()
      val initialMerged = TunnelClientManager.mergeReadySharedRoomsIntoStatuses(
        statuses = cachedStatuses,
        profiles = profiles,
        readyRooms = initialReady,
      )
      ShareDirectShortcutManager.syncShortcutsAsync(
        context = applicationContext,
        profiles = profiles,
        hostStatuses = initialMerged,
        readyRooms = initialReady.keys,
      )

      if (stopping || !isScreenUnlockedAndInteractive(applicationContext)) return@launch
      val probed = withTimeoutOrNull(4_500L) {
        tunnelManager.probeHosts(profiles, identityDir).getOrElse { emptyMap() }
      }.orEmpty()
      if (stopping || !isScreenUnlockedAndInteractive(applicationContext)) return@launch

      val readyRooms = tunnelManager.listReadySharedRoomsDetailed()
      val validIds = profiles.map { it.id }.toSet()
      val merged = TunnelClientManager.mergeReadySharedRoomsIntoStatuses(
        statuses = (initialMerged + probed).filterKeys { it in validIds },
        profiles = profiles,
        readyRooms = readyRooms,
      )
      if (probed.isNotEmpty() && fp.isNotBlank()) {
        repository.saveCachedHostStatuses(merged, fp)
      }
      IdleTunnelPrewarmer.onHostStatusesUpdated(
        context = applicationContext,
        profiles = profiles,
        statuses = merged,
        identityDir = identityDir,
      )
      ShareDirectShortcutManager.syncShortcutsAsync(
        context = applicationContext,
        profiles = profiles,
        hostStatuses = merged,
        readyRooms = readyRooms.keys,
      )
    }
  }

  private fun registerScreenLockReceiver() {
    unregisterScreenLockReceiver()
    val receiver = object : BroadcastReceiver() {
      override fun onReceive(context: Context?, intent: Intent?) {
        if (stopping) return
        val action = intent?.action ?: return
        when (action) {
          Intent.ACTION_SCREEN_OFF -> {
            Log.i(TAG, "Received ACTION_SCREEN_OFF; syncing standby with lock state")
            cancelUnlockedClientPrewarm()
            IdleTunnelPrewarmer.onScreenOff()
            val pending = runCatching { goAsync() }.getOrNull()
            serviceScope.launch {
              try {
                syncTunnelWithLockState(forceScreenOff = true)
              } finally {
                runCatching { pending?.finish() }
              }
            }
          }
          Intent.ACTION_USER_PRESENT,
          Intent.ACTION_SCREEN_ON -> {
            val unlockedNow = isScreenUnlockedAndInteractive(applicationContext)
            Log.i(TAG, "Received $action unlocked=$unlockedNow")
            serviceScope.launch {
              syncTunnelWithLockState()
              if (
                action == Intent.ACTION_USER_PRESENT &&
                !stopping &&
                !AndroidHostCoordinator.uiState.value.hasMediaProjection &&
                !isScreenUnlockedAndInteractive(applicationContext)
              ) {
                delay(300L)
                syncTunnelWithLockState()
              }
            }
          }
        }
      }
    }
    lockReceiver = receiver
    val filter = IntentFilter().apply {
      addAction(Intent.ACTION_SCREEN_OFF)
      addAction(Intent.ACTION_SCREEN_ON)
      addAction(Intent.ACTION_USER_PRESENT)
    }
    // ACTION_USER_PRESENT is dispatched by SystemUI (non-uid-1000), so Android 14+ drops it
    // unless the receiver is registered with RECEIVER_EXPORTED.
    runCatching {
      ContextCompat.registerReceiver(this, receiver, filter, SCREEN_LOCK_RECEIVER_FLAGS)
    }.onFailure { err ->
      Log.w(TAG, "Failed to register screen/lock receiver: ${err.message}", err)
    }
  }

  private fun unregisterScreenLockReceiver() {
    lockReceiver?.let { r -> runCatching { unregisterReceiver(r) } }
    lockReceiver = null
  }

  private fun shutdownSelf() {
    if (stopping) return
    stopping = true
    serviceRunning = false
    if (activeInstance === this) {
      activeInstance = null
    }
    unregisterScreenLockReceiver()
    cancelUnlockedClientPrewarm()
    cancelFreeP2PAutoSync()
    keepAliveLocks.release()
    if (!AndroidHostCoordinator.uiState.value.hasMediaProjection) {
      AndroidHostTunnelController.stopTunnelHost(applicationContext, pausedLocked = false)
      stopForeground(STOP_FOREGROUND_REMOVE)
    } else {
      AndroidHostCoordinator.publishState {
        it.copy(
          standbyActive = false,
          standbyPausedLocked = false,
          standbyLockedWithActiveConnections = false,
        )
      }
    }
    stopSelf()
  }

  internal enum class StandbyLockDecision {
    SHUTDOWN_STANDBY,
    KEEP_PROJECTION_WITH_LOCKS,
    KEEP_PROJECTION_NO_LOCKS,
    START_OR_ATTACH_UNLOCKED,
    KEEP_ALIVE_LOCKED_FOR_CONNECTIONS,
    PAUSE_FOR_SCREEN_LOCK,
  }

  companion object {
    private const val TAG = "AndroidHostStandby"
    private const val UNLOCK_CLIENT_PREWARM_COOLDOWN_MS = 60_000L
    internal const val SCREEN_LOCK_RECEIVER_FLAGS = ContextCompat.RECEIVER_EXPORTED
    const val ACTION_START = "com.ldq.rdp.action.HOST_STANDBY_START"
    const val ACTION_STOP = "com.ldq.rdp.action.HOST_STANDBY_STOP"
    const val ACTION_USER_STOP_STANDBY = "com.ldq.rdp.action.HOST_STANDBY_USER_STOP"

    internal fun resolveStandbyLockDecision(
      standbyWhenUnlocked: Boolean,
      hasMediaProjection: Boolean,
      screenUnlockedAndInteractive: Boolean,
      hasActiveConnections: Boolean,
    ): StandbyLockDecision {
      if (!standbyWhenUnlocked) {
        return StandbyLockDecision.SHUTDOWN_STANDBY
      }
      if (hasMediaProjection) {
        return if (!screenUnlockedAndInteractive && hasActiveConnections) {
          StandbyLockDecision.KEEP_PROJECTION_WITH_LOCKS
        } else {
          StandbyLockDecision.KEEP_PROJECTION_NO_LOCKS
        }
      }
      if (screenUnlockedAndInteractive) {
        return StandbyLockDecision.START_OR_ATTACH_UNLOCKED
      }
      return if (hasActiveConnections) {
        StandbyLockDecision.KEEP_ALIVE_LOCKED_FOR_CONNECTIONS
      } else {
        StandbyLockDecision.PAUSE_FOR_SCREEN_LOCK
      }
    }

    @Volatile private var serviceRunning: Boolean = false
    @Volatile private var activeInstance: AndroidHostStandbyService? = null

    fun isRunning(): Boolean = serviceRunning

    fun requestSync(context: Context) {
      val inst = activeInstance
      if (inst != null) {
        inst.requestLockStateSync()
      } else {
        start(context.applicationContext)
      }
    }

    fun isScreenUnlockedAndInteractive(context: Context): Boolean {
      val appCtx = context.applicationContext
      val pm = appCtx.getSystemService(Context.POWER_SERVICE) as? PowerManager
      val interactive = runCatching { pm?.isInteractive ?: true }.getOrDefault(true)
      if (!interactive) return false
      val km = appCtx.getSystemService(Context.KEYGUARD_SERVICE) as? KeyguardManager
      val locked = runCatching { km?.isKeyguardLocked ?: false }.getOrDefault(false)
      return !locked
    }

    fun start(context: Context) {
      val appCtx = context.applicationContext
      val intent = Intent(appCtx, AndroidHostStandbyService::class.java).apply {
        action = ACTION_START
      }
      ContextCompat.startForegroundService(appCtx, intent)
    }

    fun stop(context: Context) {
      val appCtx = context.applicationContext
      if (!serviceRunning) return
      runCatching {
        appCtx.startService(Intent(appCtx, AndroidHostStandbyService::class.java).apply { action = ACTION_STOP })
      }.onFailure {
        appCtx.stopService(Intent(appCtx, AndroidHostStandbyService::class.java))
      }
    }
  }
}
