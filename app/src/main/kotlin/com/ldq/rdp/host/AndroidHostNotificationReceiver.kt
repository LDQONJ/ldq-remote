package com.ldq.rdp.host

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent

/**
 * Handles host notification actions ("断开" button and automatic restoration if the active
 * watching notification is dismissed by the user on Android 14+ / custom ROMs).
 */
class AndroidHostNotificationReceiver : BroadcastReceiver() {
  override fun onReceive(context: Context, intent: Intent?) {
    when (intent?.action) {
      ACTION_DISCONNECT_ACTIVE_CONTROLLERS -> {
        val pendingResult = goAsync()
        AndroidHostCoordinator.disconnectAllFromNotification(context.applicationContext) {
          pendingResult.finish()
        }
      }
      ACTION_RESTORE_HOST_NOTIFICATION -> {
        val pendingResult = goAsync()
        AndroidHostTunnelController.restoreWatchingNotificationAfterDismiss(context.applicationContext) {
          pendingResult.finish()
        }
      }
    }
  }

  companion object {
    const val ACTION_DISCONNECT_ACTIVE_CONTROLLERS = "com.ldq.rdp.action.HOST_NOTIF_DISCONNECT"
    const val ACTION_RESTORE_HOST_NOTIFICATION = "com.ldq.rdp.action.HOST_NOTIF_RESTORE"
  }
}
