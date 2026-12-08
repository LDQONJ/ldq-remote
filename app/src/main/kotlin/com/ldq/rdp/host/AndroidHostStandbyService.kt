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
import android.util.Log
import androidx.core.content.ContextCompat
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock

/**
 * Lightweight `specialUse` foreground service keeping the Android host discoverable & online
 * (without acquiring `MediaProjection` or media encoders) while the screen is unlocked.
 * Automatically stops the Go host on lock/screen-off to eliminate idle power/radio wakeups and
 * resumes on device unlock (`ACTION_USER_PRESENT`).
 */
class AndroidHostStandbyService : Service() {
  private val serviceScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
  private val syncMutex = Mutex()
  private var lockReceiver: BroadcastReceiver? = null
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
        startForeground(
          AndroidHostTunnelController.HOST_NOTIFICATION_ID,
          notif,
          ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE,
        )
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
    serviceScope.cancel()
    if (!AndroidHostCoordinator.uiState.value.hasMediaProjection) {
      AndroidHostTunnelController.setNotificationOwner(null)
      AndroidHostTunnelController.stopTunnelHost(applicationContext, pausedLocked = false)
    } else {
      AndroidHostTunnelController.setNotificationOwner(AndroidHostTunnelController.NotificationOwner.MEDIA_PROJECTION)
    }
    AndroidHostCoordinator.publishState {
      it.copy(standbyActive = false, standbyPausedLocked = false)
    }
    super.onDestroy()
  }

  internal fun requestLockStateSync() {
    if (stopping) return
    serviceScope.launch {
      syncTunnelWithLockState()
    }
  }

  private suspend fun syncTunnelWithLockState() = syncMutex.withLock {
    if (stopping) return@withLock
    val settings = AndroidHostCoordinator.settings.value
    if (!settings.standbyWhenUnlocked) {
      shutdownSelf()
      return@withLock
    }
    if (AndroidHostCoordinator.uiState.value.hasMediaProjection) {
      return@withLock
    }
    val unlocked = isScreenUnlockedAndInteractive(applicationContext)
    Log.i(TAG, "syncTunnelWithLockState unlocked=$unlocked")
    if (unlocked) {
      AndroidHostTunnelController.startOrAttachStandby(applicationContext)
    } else {
      AndroidHostTunnelController.stopForScreenLock(applicationContext)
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
            if (!AndroidHostCoordinator.uiState.value.hasMediaProjection) {
              Log.i(TAG, "Received ACTION_SCREEN_OFF; pausing Go standby host")
              serviceScope.launch {
                syncMutex.withLock {
                  if (!stopping && !AndroidHostCoordinator.uiState.value.hasMediaProjection) {
                    AndroidHostTunnelController.stopForScreenLock(applicationContext)
                  }
                }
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
    if (!AndroidHostCoordinator.uiState.value.hasMediaProjection) {
      AndroidHostTunnelController.stopTunnelHost(applicationContext, pausedLocked = false)
      stopForeground(STOP_FOREGROUND_REMOVE)
    } else {
      AndroidHostCoordinator.publishState { it.copy(standbyActive = false, standbyPausedLocked = false) }
    }
    stopSelf()
  }

  companion object {
    private const val TAG = "AndroidHostStandby"
    internal const val SCREEN_LOCK_RECEIVER_FLAGS = ContextCompat.RECEIVER_EXPORTED
    const val ACTION_START = "com.ldq.rdp.action.HOST_STANDBY_START"
    const val ACTION_STOP = "com.ldq.rdp.action.HOST_STANDBY_STOP"
    const val ACTION_USER_STOP_STANDBY = "com.ldq.rdp.action.HOST_STANDBY_USER_STOP"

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
