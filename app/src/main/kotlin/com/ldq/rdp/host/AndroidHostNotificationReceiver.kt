package com.ldq.rdp.host

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent

/**
 * Handles the "断开" button inside the active host notification when a remote controller
 * is viewing or controlling this device.
 */
class AndroidHostNotificationReceiver : BroadcastReceiver() {
  override fun onReceive(context: Context, intent: Intent?) {
    if (intent?.action != ACTION_DISCONNECT_ACTIVE_CONTROLLERS) return
    val pendingResult = goAsync()
    AndroidHostCoordinator.disconnectAllFromNotification(context.applicationContext) {
      pendingResult.finish()
    }
  }

  companion object {
    const val ACTION_DISCONNECT_ACTIVE_CONTROLLERS = "com.ldq.rdp.action.HOST_NOTIF_DISCONNECT"
  }
}
