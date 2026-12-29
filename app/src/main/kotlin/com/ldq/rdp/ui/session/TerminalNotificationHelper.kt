package com.ldq.rdp.ui.session

import android.Manifest
import android.app.Activity
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.ContextWrapper
import android.content.Intent
import android.content.pm.PackageManager
import android.media.RingtoneManager
import android.os.Build
import android.os.SystemClock
import android.os.VibrationEffect
import android.os.Vibrator
import android.os.VibratorManager
import android.provider.Settings
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import androidx.core.content.ContextCompat
import com.ldq.rdp.R
import com.ldq.rdp.ui.EXTRA_SELECT_TERMINAL_TAB
import com.ldq.rdp.ui.MainActivity

internal const val TERMINAL_ALERT_CHANNEL_ID = "terminal_alerts"

internal fun formatTerminalNotifySummary(settings: TerminalUiSettings): String {
  if (!settings.notifyEnabled) return "已关闭"
  if (settings.notifyAttention && settings.notifyDesktop) return "已开启"
  if (settings.notifyDesktop) return "系统通知"
  if (settings.notifyAttention) return "震动提醒"
  if (settings.notifyTabBadge) return "标签标记"
  if (settings.notifySound) return "提示音"
  return "已开启"
}

internal fun resolveTerminalNotificationText(
  tabTitle: String,
  hostName: String,
  isBell: Boolean,
  rawTitle: String,
  rawBody: String,
): Pair<String, String> {
  val cleanTab = tabTitle.trim().ifEmpty { hostName.trim().ifEmpty { "远程终端" } }
  val label = if (hostName.isNotBlank() && !cleanTab.contains(hostName)) {
    "$cleanTab · $hostName"
  } else {
    cleanTab
  }
  if (isBell) {
    return label to "终端发出了响铃提醒"
  }
  val title = rawTitle.trim()
  val body = rawBody.trim()
  return when {
    title.isNotEmpty() && body.isNotEmpty() -> title to body
    body.isNotEmpty() -> label to body
    title.isNotEmpty() -> label to title
    else -> label to "终端有新通知"
  }
}

internal fun areAndroidSystemNotificationsAvailable(context: Context): Boolean {
  val mgrEnabled = runCatching { NotificationManagerCompat.from(context).areNotificationsEnabled() }.getOrDefault(false)
  if (!mgrEnabled) return false
  if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
    val granted = ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) ==
      PackageManager.PERMISSION_GRANTED
    if (!granted) return false
  }
  return true
}

internal fun openAppNotificationSettings(context: Context) {
  val intent = Intent().apply {
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
      action = Settings.ACTION_APP_NOTIFICATION_SETTINGS
      putExtra(Settings.EXTRA_APP_PACKAGE, context.packageName)
    } else {
      action = Settings.ACTION_APPLICATION_DETAILS_SETTINGS
      data = android.net.Uri.fromParts("package", context.packageName, null)
    }
    addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
  }
  runCatching { context.startActivity(intent) }
}

private fun Context.findHostActivityClass(): Class<out Activity> {
  var cur: Context? = this
  while (cur is ContextWrapper) {
    if (cur is Activity) return cur.javaClass
    cur = cur.baseContext
  }
  return MainActivity::class.java
}

internal class TerminalNotificationDispatcher(context: Context) {
  private val appContext = context.applicationContext
  private val hostActivityClass: Class<out Activity> = context.findHostActivityClass()
  private val lastVibrateMs = HashMap<String, Long>()
  private val lastSoundMs = HashMap<String, Long>()
  private val lastNotifMs = HashMap<String, Long>()
  private val postedNotifIds = HashMap<String, Int>()
  private var channelCreated = false

  private fun notificationIdFor(tabLocalId: String): Int =
    41000 + (tabLocalId.hashCode() and 0x0FFF)

  private fun ensureChannel() {
    if (channelCreated) return
    channelCreated = true
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
      val mgr = appContext.getSystemService(NotificationManager::class.java) ?: return
      val ch = NotificationChannel(
        TERMINAL_ALERT_CHANNEL_ID,
        "终端通知提醒",
        NotificationManager.IMPORTANCE_HIGH,
      ).apply {
        description = "接收远程终端发送的进度、完成与响铃提醒"
        enableVibration(true)
      }
      mgr.createNotificationChannel(ch)
    }
  }

  /**
   * Dispatches terminal notification reactions and returns `true` if the tab should show
   * an unread notification badge dot.
   */
  fun dispatch(
    tabLocalId: String,
    tabTitle: String,
    hostName: String,
    isBell: Boolean,
    title: String,
    body: String,
    isActiveTab: Boolean,
    isAppForeground: Boolean,
    settings: TerminalUiSettings,
  ): Boolean {
    if (!settings.notifyEnabled) return false
    if (isBell && !settings.notifyOnBell) return false

    val now = SystemClock.elapsedRealtime()
    val shouldMarkUnread = !isActiveTab && settings.notifyTabBadge

    // 1. Lightweight haptic vibration (for background/inactive events, or rich OSC alerts)
    if (settings.notifyAttention && (!isAppForeground || !isActiveTab || !isBell)) {
      val prev = lastVibrateMs[tabLocalId] ?: 0L
      if (now - prev >= 1500L) {
        lastVibrateMs[tabLocalId] = now
        vibratePulse()
      }
    }

    // 2. Background system notification (with tap-to-focus tab)
    var postedSystemNotifWithSound = false
    if (settings.notifyDesktop && !isAppForeground) {
      val prev = lastNotifMs[tabLocalId] ?: 0L
      if (now - prev >= 3000L) {
        lastNotifMs[tabLocalId] = now
        val (summary, msgBody) = resolveTerminalNotificationText(
          tabTitle = tabTitle,
          hostName = hostName,
          isBell = isBell,
          rawTitle = title,
          rawBody = body,
        )
        if (postSystemNotification(tabLocalId, summary, msgBody, withSound = settings.notifySound)) {
          postedSystemNotifWithSound = settings.notifySound
        }
      }
    }

    // 3. Optional notification sound (avoid double sound if system notification already played one)
    if (settings.notifySound && !postedSystemNotifWithSound && (!isAppForeground || !isActiveTab)) {
      val prev = lastSoundMs[tabLocalId] ?: 0L
      if (now - prev >= 1200L) {
        lastSoundMs[tabLocalId] = now
        playNotificationTone()
      }
    }

    return shouldMarkUnread
  }

  fun cancelForTab(tabLocalId: String) {
    val nid = postedNotifIds.remove(tabLocalId) ?: return
    runCatching { NotificationManagerCompat.from(appContext).cancel(nid) }
  }

  fun cancelAll() {
    val mgr = runCatching { NotificationManagerCompat.from(appContext) }.getOrNull() ?: return
    for (nid in postedNotifIds.values) {
      runCatching { mgr.cancel(nid) }
    }
    postedNotifIds.clear()
  }

  private fun vibratePulse() {
    runCatching {
      val vibrator: Vibrator? = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
        appContext.getSystemService(VibratorManager::class.java)?.defaultVibrator
      } else {
        @Suppress("DEPRECATION")
        appContext.getSystemService(Context.VIBRATOR_SERVICE) as? Vibrator
      }
      if (vibrator == null || !vibrator.hasVibrator()) return
      if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
        vibrator.vibrate(VibrationEffect.createOneShot(45L, VibrationEffect.DEFAULT_AMPLITUDE))
      } else {
        @Suppress("DEPRECATION")
        vibrator.vibrate(45L)
      }
    }
  }

  private fun playNotificationTone() {
    runCatching {
      val uri = RingtoneManager.getDefaultUri(RingtoneManager.TYPE_NOTIFICATION) ?: return
      val ringtone = RingtoneManager.getRingtone(appContext, uri) ?: return
      ringtone.play()
    }
  }

  private fun postSystemNotification(
    tabLocalId: String,
    summary: String,
    body: String,
    withSound: Boolean,
  ): Boolean {
    if (!areAndroidSystemNotificationsAvailable(appContext)) return false
    ensureChannel()
    val nid = notificationIdFor(tabLocalId)
    val tapIntent = Intent(appContext, hostActivityClass).apply {
      addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP or Intent.FLAG_ACTIVITY_NEW_TASK)
      putExtra(EXTRA_SELECT_TERMINAL_TAB, tabLocalId)
    }
    val piFlags = PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
    val pendingIntent = PendingIntent.getActivity(appContext, nid, tapIntent, piFlags)

    val builder = NotificationCompat.Builder(appContext, TERMINAL_ALERT_CHANNEL_ID)
      .setSmallIcon(R.drawable.ic_stat_ldq_logo)
      .setContentTitle(summary)
      .setContentText(body)
      .setStyle(NotificationCompat.BigTextStyle().bigText(body))
      .setPriority(NotificationCompat.PRIORITY_HIGH)
      .setCategory(NotificationCompat.CATEGORY_MESSAGE)
      .setAutoCancel(true)
      .setOnlyAlertOnce(false)
      .setSilent(!withSound)
      .setContentIntent(pendingIntent)

    return runCatching {
      NotificationManagerCompat.from(appContext).notify(nid, builder.build())
      postedNotifIds[tabLocalId] = nid
      true
    }.getOrDefault(false)
  }
}
