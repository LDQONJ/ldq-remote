package com.ldq.rdp.host

import android.app.Activity
import android.app.ActivityOptions
import android.content.Context
import android.content.Intent
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.view.WindowManager

/**
 * Transparent transient [Activity] used solely as an Android 14+ fallback when an OEM ROM
 * ignores background [android.os.PowerManager.ACQUIRE_CAUSES_WAKEUP] wake locks during remote
 * tap-to-wake. Turns on the display above the keyguard and exits immediately without animation.
 */
class AndroidHostWakeActivity : Activity() {
  private val handler = Handler(Looper.getMainLooper())
  private val finishTask = Runnable { finishQuietly() }

  override fun onCreate(savedInstanceState: Bundle?) {
    super.onCreate(savedInstanceState)
    applyWakeWindowFlags()
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
      overrideActivityTransition(OVERRIDE_TRANSITION_OPEN, 0, 0)
      overrideActivityTransition(OVERRIDE_TRANSITION_CLOSE, 0, 0)
    }
    // Fail-safe auto-finish even if the display does not dispatch onResume promptly.
    handler.postDelayed(finishTask, 350L)
  }

  override fun onResume() {
    super.onResume()
    handler.removeCallbacks(finishTask)
    handler.postDelayed(finishTask, 90L)
  }

  override fun onDestroy() {
    handler.removeCallbacks(finishTask)
    super.onDestroy()
  }

  private fun applyWakeWindowFlags() {
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O_MR1) {
      setShowWhenLocked(true)
      setTurnScreenOn(true)
    } else {
      @Suppress("DEPRECATION")
      window.addFlags(
        WindowManager.LayoutParams.FLAG_SHOW_WHEN_LOCKED or
          WindowManager.LayoutParams.FLAG_TURN_SCREEN_ON,
      )
    }
    window.addFlags(
      WindowManager.LayoutParams.FLAG_NOT_TOUCHABLE or
        WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE,
    )
  }

  private fun finishQuietly() {
    if (isFinishing || isDestroyed) return
    finish()
    if (Build.VERSION.SDK_INT < Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
      @Suppress("DEPRECATION")
      overridePendingTransition(0, 0)
    }
  }

  companion object {
    fun launch(context: Context): Boolean {
      val appCtx = context.applicationContext
      val intent = Intent(appCtx, AndroidHostWakeActivity::class.java).apply {
        addFlags(
          Intent.FLAG_ACTIVITY_NEW_TASK or
            Intent.FLAG_ACTIVITY_NO_ANIMATION or
            Intent.FLAG_ACTIVITY_EXCLUDE_FROM_RECENTS,
        )
      }
      val opts = ActivityOptions.makeCustomAnimation(appCtx, 0, 0).toBundle()
      return runCatching {
        appCtx.startActivity(intent, opts)
        true
      }.getOrDefault(false)
    }
  }
}
