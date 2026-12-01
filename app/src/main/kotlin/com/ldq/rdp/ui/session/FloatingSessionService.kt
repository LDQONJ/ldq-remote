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

/**
 * Foreground service keeping network and video decoding threads alive while the remote desktop
 * session is displayed in the floating mini-window over other apps or the Android home screen.
 */
class FloatingSessionService : Service() {

  override fun onBind(intent: Intent?): IBinder? = null

  override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
    when (intent?.action) {
      ACTION_DISCONNECT -> {
        RemoteSessionCoordinator.disconnectAndClose(applicationContext)
        stopSelf()
        return START_NOT_STICKY
      }
      ACTION_RESUME_FULLSCREEN -> {
        startActivity(RemoteSessionActivity.createResumeIntent(applicationContext))
        return START_NOT_STICKY
      }
    }

    val hostTitle = intent?.getStringExtra(EXTRA_HOST_TITLE).orEmpty().ifBlank { "Windows 远控" }
    val notification = buildNotification(hostTitle)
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
    if (!RemoteSessionCoordinator.isFloatingMode.value) {
      stopSelf()
    }
    super.onTaskRemoved(rootIntent)
  }

  private fun buildNotification(hostTitle: String): Notification {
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

    val resumePending = PendingIntent.getActivity(
      this,
      1,
      RemoteSessionActivity.createResumeIntent(this),
      PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
    )
    val disconnectIntent = Intent(this, FloatingSessionService::class.java).apply {
      action = ACTION_DISCONNECT
    }
    val disconnectPending = PendingIntent.getService(
      this,
      2,
      disconnectIntent,
      PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
    )

    return NotificationCompat.Builder(this, CHANNEL_ID)
      .setSmallIcon(R.drawable.ic_launcher_foreground)
      .setContentTitle("LDQ远程小窗运行中")
      .setContentText("正在实时显示 $hostTitle（点此回到全屏）")
      .setOngoing(true)
      .setSilent(true)
      .setContentIntent(resumePending)
      .addAction(0, "回到全屏", resumePending)
      .addAction(0, "断开连接", disconnectPending)
      .build()
  }

  companion object {
    private const val CHANNEL_ID = "ldq_remote_floating"
    private const val NOTIFICATION_ID = 1042
    private const val EXTRA_HOST_TITLE = "extra_host_title"
    private const val ACTION_DISCONNECT = "com.ldq.rdp.action.FLOATING_DISCONNECT"
    private const val ACTION_RESUME_FULLSCREEN = "com.ldq.rdp.action.FLOATING_RESUME"

    fun start(context: Context, hostTitle: String) {
      val intent = Intent(context, FloatingSessionService::class.java).apply {
        putExtra(EXTRA_HOST_TITLE, hostTitle)
      }
      ContextCompat.startForegroundService(context, intent)
    }

    fun stop(context: Context) {
      context.stopService(Intent(context, FloatingSessionService::class.java))
    }
  }
}
