package com.ldq.rdp.tunnel

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent

/**
 * Restores persisted standalone TCP port-forwarding tunnels after device reboot or APK update.
 */
class StandalonePortForwardBootReceiver : BroadcastReceiver() {
  override fun onReceive(context: Context, intent: Intent?) {
    val action = intent?.action ?: return
    if (
      action != Intent.ACTION_BOOT_COMPLETED &&
      action != Intent.ACTION_MY_PACKAGE_REPLACED
    ) {
      return
    }
    if (!StandalonePortForwardManager.hasPersistedEnabled(context)) {
      return
    }
    val pendingResult = goAsync()
    StandalonePortForwardManager.restoreIfNeeded(context) {
      pendingResult.finish()
    }
  }
}
