package com.ldq.rdp.ui.session

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.IBinder
import androidx.core.app.NotificationCompat
import androidx.core.content.ContextCompat
import com.ldq.rdp.R
import com.ldq.rdp.rdp.RemoteSessionCoordinator
import com.ldq.rdp.ui.MainActivity

/**
 * Foreground service keeping network and video decoding threads alive while one or more remote
 * desktop sessions are displayed in floating mini-windows over other apps or the Android home screen.
 */
class FloatingSessionService : Service() {

  override fun onBind(intent: Intent?): IBinder? = null

  override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
    when (intent?.action) {
      ACTION_DISCONNECT_ALL -> {
        RemoteSessionCoordinator.disconnectAll(applicationContext)
        stopSelf()
        return START_NOT_STICKY
      }
      ACTION_DISCONNECT -> {
        val sid = intent.getStringExtra(EXTRA_SESSION_ID).orEmpty()
        if (sid.isNotBlank()) {
          RemoteSessionCoordinator.disconnectAndClose(applicationContext, sid)
        } else {
          RemoteSessionCoordinator.disconnectAll(applicationContext)
        }
        if (!RemoteSessionCoordinator.hasFloatingSessions.value) {
          stopSelf()
        }
        return START_NOT_STICKY
      }
      ACTION_REVEAL_ALL -> {
        RemoteSessionCoordinator.revealAllFloatingPopups()
        return START_NOT_STICKY
      }
      ACTION_RESUME_FULLSCREEN -> {
        val sid = intent.getStringExtra(EXTRA_SESSION_ID).orEmpty()
        if (sid.isNotBlank()) {
          RemoteSessionCoordinator.launchFullscreenFromFloating(applicationContext, sid)
        }
        return START_NOT_STICKY
      }
    }

    val floatingCount = intent?.getIntExtra(EXTRA_FLOATING_COUNT, 1)?.coerceAtLeast(1) ?: 1
    val primarySessionId = intent?.getStringExtra(EXTRA_SESSION_ID).orEmpty()
    val hostTitle = intent?.getStringExtra(EXTRA_HOST_TITLE).orEmpty().ifBlank { "LDQ 远控" }
    val summaryHosts = intent?.getStringExtra(EXTRA_SUMMARY_HOSTS).orEmpty().ifBlank { hostTitle }
    val notification = buildNotification(
      floatingCount = floatingCount,
      primarySessionId = primarySessionId,
      hostTitle = hostTitle,
      summaryHosts = summaryHosts,
    )
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
      startForeground(
        NOTIFICATION_ID,
        notification,
        ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PLAYBACK,
      )
    } else {
      startForeground(NOTIFICATION_ID, notification)
    }
    return START_NOT_STICKY
  }

  override fun onTaskRemoved(rootIntent: Intent?) {
    if (!RemoteSessionCoordinator.hasFloatingSessions.value) {
      stopSelf()
    }
    super.onTaskRemoved(rootIntent)
  }

  private fun buildNotification(
    floatingCount: Int,
    primarySessionId: String,
    hostTitle: String,
    summaryHosts: String,
  ): Notification {
    val nm = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
    val existing = nm.getNotificationChannel(CHANNEL_ID)
    if (existing == null) {
      nm.createNotificationChannel(
        NotificationChannel(
          CHANNEL_ID,
          "远控悬浮小窗后台保活",
          NotificationManager.IMPORTANCE_LOW,
        ).apply {
          setShowBadge(false)
          description = "切换应用或返回桌面时保持远程画面小窗实时传输"
        },
      )
    }

    val builder = NotificationCompat.Builder(this, CHANNEL_ID)
      .setSmallIcon(R.drawable.ic_stat_ldq_logo)
      .setColor(0xFF0078FF.toInt())
      .setOngoing(true)
      .setSilent(true)

    if (floatingCount <= 1 && primarySessionId.isNotBlank()) {
      val resumePending = PendingIntent.getActivity(
        this,
        1,
        RemoteSessionActivity.createResumeIntent(this, primarySessionId),
        PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
      )
      val disconnectPending = PendingIntent.getService(
        this,
        2,
        Intent(this, FloatingSessionService::class.java).apply {
          action = ACTION_DISCONNECT
          putExtra(EXTRA_SESSION_ID, primarySessionId)
        },
        PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
      )
      builder
        .setContentTitle("LDQ远程小窗运行中")
        .setContentText("正在实时显示 $hostTitle（点此回到全屏）")
        .setContentIntent(resumePending)
        .addAction(0, "回到全屏", resumePending)
        .addAction(0, "断开连接", disconnectPending)
    } else {
      val homePending = PendingIntent.getActivity(
        this,
        3,
        MainActivity.createHomeIntent(this),
        PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
      )
      val revealPending = PendingIntent.getService(
        this,
        4,
        Intent(this, FloatingSessionService::class.java).apply {
          action = ACTION_REVEAL_ALL
        },
        PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
      )
      val disconnectAllPending = PendingIntent.getService(
        this,
        5,
        Intent(this, FloatingSessionService::class.java).apply {
          action = ACTION_DISCONNECT_ALL
        },
        PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
      )
      builder
        .setContentTitle("LDQ多窗远控运行中（$floatingCount 个小窗）")
        .setContentText(summaryHosts)
        .setContentIntent(homePending)
        .addAction(0, "展开小窗", revealPending)
        .addAction(0, "全部断开", disconnectAllPending)
    }
    return builder.build()
  }

  companion object {
    private const val CHANNEL_ID = "ldq_remote_floating"
    private const val NOTIFICATION_ID = 1042
    private const val EXTRA_FLOATING_COUNT = "extra_floating_count"
    private const val EXTRA_SESSION_ID = "extra_session_id"
    private const val EXTRA_HOST_TITLE = "extra_host_title"
    private const val EXTRA_SUMMARY_HOSTS = "extra_summary_hosts"
    private const val ACTION_DISCONNECT = "com.ldq.rdp.action.FLOATING_DISCONNECT"
    private const val ACTION_DISCONNECT_ALL = "com.ldq.rdp.action.FLOATING_DISCONNECT_ALL"
    private const val ACTION_REVEAL_ALL = "com.ldq.rdp.action.FLOATING_REVEAL_ALL"
    private const val ACTION_RESUME_FULLSCREEN = "com.ldq.rdp.action.FLOATING_RESUME"

    fun start(
      context: Context,
      floatingCount: Int = 1,
      primarySessionId: String = "",
      primaryHostTitle: String = "",
      summaryHosts: String = "",
    ) {
      val intent = Intent(context, FloatingSessionService::class.java).apply {
        putExtra(EXTRA_FLOATING_COUNT, floatingCount)
        putExtra(EXTRA_SESSION_ID, primarySessionId)
        putExtra(EXTRA_HOST_TITLE, primaryHostTitle)
        putExtra(EXTRA_SUMMARY_HOSTS, summaryHosts)
      }
      ContextCompat.startForegroundService(context, intent)
    }

    fun stop(context: Context) {
      context.stopService(Intent(context, FloatingSessionService::class.java))
    }
  }
}
