package com.ldq.rdp.tunnel

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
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
import androidx.core.app.NotificationCompat
import androidx.core.content.ContextCompat
import com.ldq.rdp.R
import com.ldq.rdp.rdp.StatsCalculator
import com.ldq.rdp.ui.MainActivity

/**
 * Lightweight `specialUse` foreground service that keeps standalone TCP port-forwarding
 * tunnels alive when the user switches to other apps (such as Termux or a browser) or closes
 * the remote desktop viewer.
 */
class StandalonePortForwardService : Service() {

  private val keepAliveLocks by lazy(LazyThreadSafetyMode.NONE) {
    NetworkKeepAliveLocks(
      context = applicationContext,
      wakeTag = "ldq-rdp:StandalonePortForwardWakeLock",
      wifiTag = "ldq-rdp:StandalonePortForwardWifiLock",
    )
  }
  private var lockReceiver: BroadcastReceiver? = null
  @Volatile private var hasActiveSessions: Boolean = false

  override fun onBind(intent: Intent?): IBinder? = null

  override fun onCreate() {
    super.onCreate()
    registerScreenReceiver()
  }

  override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
    if (intent?.action == ACTION_STOP_ALL) {
      hasActiveSessions = false
      keepAliveLocks.release()
      StandalonePortForwardManager.stopAll(applicationContext)
      stopSelf()
      return START_NOT_STICKY
    }

    val active = StandalonePortForwardManager.orderedSessions.value
    if (active.isEmpty()) {
      if (StandalonePortForwardManager.hasPersistedEnabled(applicationContext)) {
        val restoringNotification = buildRestoringNotification()
        try {
          startForegroundCompat(restoringNotification)
          hasActiveSessions = true
          syncLocksWithScreenState()
          StandalonePortForwardManager.restoreIfNeeded(applicationContext)
          return START_STICKY
        } catch (t: Throwable) {
          Log.e(TAG, "StandalonePortForwardService restoring startForeground failed: ${t.message}", t)
        }
      }
      hasActiveSessions = false
      keepAliveLocks.release()
      stopSelf()
      return START_NOT_STICKY
    }

    val notification = buildNotification(active)
    try {
      startForegroundCompat(notification)
      hasActiveSessions = true
      syncLocksWithScreenState()
      return START_STICKY
    } catch (t: Throwable) {
      Log.e(TAG, "StandalonePortForwardService startForeground failed: ${t.message}", t)
      hasActiveSessions = false
      keepAliveLocks.release()
      stopSelf()
      return START_NOT_STICKY
    }
  }

  private fun startForegroundCompat(notification: Notification) {
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
      runCatching {
        startForeground(
          NOTIFICATION_ID,
          notification,
          ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE or ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PLAYBACK,
        )
      }.onFailure {
        startForeground(
          NOTIFICATION_ID,
          notification,
          ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE,
        )
      }
    } else {
      startForeground(NOTIFICATION_ID, notification)
    }
  }

  override fun onDestroy() {
    hasActiveSessions = false
    unregisterScreenReceiver()
    keepAliveLocks.release()
    super.onDestroy()
  }

  private fun syncLocksWithScreenState(forceScreenOff: Boolean = false) {
    if (!hasActiveSessions) {
      keepAliveLocks.release()
      return
    }
    val screenOff = forceScreenOff || !isScreenInteractive()
    keepAliveLocks.acquire(keepSilentAudio = screenOff)
  }

  private fun isScreenInteractive(): Boolean {
    val pm = getSystemService(Context.POWER_SERVICE) as? PowerManager
    return runCatching { pm?.isInteractive ?: true }.getOrDefault(true)
  }

  private fun registerScreenReceiver() {
    unregisterScreenReceiver()
    val receiver = object : BroadcastReceiver() {
      override fun onReceive(context: Context?, intent: Intent?) {
        when (intent?.action) {
          Intent.ACTION_SCREEN_OFF -> syncLocksWithScreenState(forceScreenOff = true)
          Intent.ACTION_SCREEN_ON,
          Intent.ACTION_USER_PRESENT -> syncLocksWithScreenState(forceScreenOff = false)
        }
      }
    }
    lockReceiver = receiver
    val filter = IntentFilter().apply {
      addAction(Intent.ACTION_SCREEN_OFF)
      addAction(Intent.ACTION_SCREEN_ON)
      addAction(Intent.ACTION_USER_PRESENT)
    }
    runCatching {
      ContextCompat.registerReceiver(this, receiver, filter, ContextCompat.RECEIVER_EXPORTED)
    }
  }

  private fun unregisterScreenReceiver() {
    lockReceiver?.let { r -> runCatching { unregisterReceiver(r) } }
    lockReceiver = null
  }

  private fun ensureNotificationChannel() {
    val nm = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
    if (nm.getNotificationChannel(CHANNEL_ID) == null) {
      nm.createNotificationChannel(
        NotificationChannel(
          CHANNEL_ID,
          "独立端口映射后台保活",
          NotificationManager.IMPORTANCE_LOW,
        ).apply {
          setShowBadge(false)
          description = "保持独立开启的 TCP 端口映射在后台持续转发"
        },
      )
    }
  }

  private fun buildRestoringNotification(): Notification {
    ensureNotificationChannel()
    val openHomeIntent = MainActivity.createHomeIntent(this)
    val contentPending = PendingIntent.getActivity(
      this,
      10,
      openHomeIntent,
      PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
    )
    val stopAllPending = PendingIntent.getService(
      this,
      11,
      Intent(this, StandalonePortForwardService::class.java).apply {
        action = ACTION_STOP_ALL
      },
      PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
    )
    return NotificationCompat.Builder(this, CHANNEL_ID)
      .setSmallIcon(R.drawable.ic_stat_ldq_logo)
      .setColor(0xFF0078FF.toInt())
      .setContentTitle("正在恢复独立端口映射")
      .setContentText("正在重新建立之前启用的端口映射连接...")
      .setOngoing(true)
      .setSilent(true)
      .setContentIntent(contentPending)
      .addAction(0, "全部断开", stopAllPending)
      .build()
  }

  private fun buildNotification(sessions: List<StandalonePortForwardSessionUi>): Notification {
    ensureNotificationChannel()

    val totalTx = sessions.sumOf { it.bytesSent }
    val totalRx = sessions.sumOf { it.bytesReceived }
    val trafficStr = "↑${StatsCalculator.formatBytesTotal(totalTx)} ↓${StatsCalculator.formatBytesTotal(totalRx)}"

    val title: String
    val content: String
    if (sessions.size == 1) {
      val s = sessions[0]
      val enabledRules = s.rules.count { it.enabled }
      val runningRules = s.statuses.count { it.active }
      val ruleErr = s.statuses.firstOrNull { it.enabled && it.error.isNotBlank() }?.error
      title = "端口映射运行中 · ${s.profileName}"
      content = when {
        s.error != null -> "${s.error} · $trafficStr"
        !ruleErr.isNullOrBlank() -> "$ruleErr · 规则 $runningRules/$enabledRules"
        s.connecting -> "正在建立隧道连接 ($enabledRules 条规则)"
        enabledRules == 0 -> "已连接（暂无启用规则） · $trafficStr"
        else -> "运行 $runningRules/$enabledRules 条规则 · $trafficStr"
      }
    } else {
      title = "${sessions.size} 台设备端口映射运行中"
      val names = sessions.take(3).joinToString("、") { it.profileName } +
        if (sessions.size > 3) " 等" else ""
      content = "$names · $trafficStr"
    }

    val openHomeIntent = MainActivity.createHomeIntent(this)
    val contentPending = PendingIntent.getActivity(
      this,
      10,
      openHomeIntent,
      PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
    )
    val stopAllPending = PendingIntent.getService(
      this,
      11,
      Intent(this, StandalonePortForwardService::class.java).apply {
        action = ACTION_STOP_ALL
      },
      PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
    )

    return NotificationCompat.Builder(this, CHANNEL_ID)
      .setSmallIcon(R.drawable.ic_stat_ldq_logo)
      .setColor(0xFF0078FF.toInt())
      .setContentTitle(title)
      .setContentText(content)
      .setOngoing(true)
      .setSilent(true)
      .setContentIntent(contentPending)
      .addAction(0, "全部断开", stopAllPending)
      .build()
  }

  companion object {
    private const val TAG = "StandalonePFService"
    private const val CHANNEL_ID = "ldq_standalone_port_forward"
    private const val NOTIFICATION_ID = 43021
    private const val ACTION_STOP_ALL = "com.ldq.rdp.action.STOP_ALL_PORT_FORWARDS"

    @Volatile
    private var lastSummarySignature: String = ""

    fun sync(context: Context, sessions: List<StandalonePortForwardSessionUi>) {
      val appCtx = context.applicationContext
      if (sessions.isEmpty()) {
        lastSummarySignature = ""
        runCatching { appCtx.stopService(Intent(appCtx, StandalonePortForwardService::class.java)) }
        return
      }
      val sig = buildString {
        append(sessions.size)
        for (s in sessions) {
          append('|').append(s.profileId)
            .append(':').append(s.connected)
            .append(':').append(s.connecting)
            .append(':').append(s.statuses.count { it.active })
            .append('/').append(s.rules.count { it.enabled })
            .append(':').append(s.bytesSent / 4096L)
            .append(':').append(s.bytesReceived / 4096L)
            .append(':').append(s.error.orEmpty())
            .append(':').append(s.statuses.firstOrNull { it.enabled && it.error.isNotBlank() }?.error.orEmpty())
        }
      }
      if (sig == lastSummarySignature) {
        return
      }
      val intent = Intent(appCtx, StandalonePortForwardService::class.java)
      runCatching {
        ContextCompat.startForegroundService(appCtx, intent)
      }.onSuccess {
        lastSummarySignature = sig
      }.onFailure { err ->
        lastSummarySignature = ""
        Log.w(TAG, "startForegroundService failed: ${err.message}")
      }
    }
  }
}
