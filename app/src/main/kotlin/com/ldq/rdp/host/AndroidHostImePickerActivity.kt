package com.ldq.rdp.host

import android.app.Activity
import android.app.ActivityOptions
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.view.KeyEvent
import android.view.MotionEvent
import android.view.inputmethod.InputMethodManager
import androidx.core.content.ContextCompat
import com.ldq.rdp.input.RdpAccessibilityService

/**
 * Transparent transient [Activity] used to invoke [InputMethodManager.showInputMethodPicker]
 * reliably on Android 10+ when a third-party/system IME is active and [AndroidHostService]
 * has no foreground window token. Exits automatically once the user picks an IME or dismisses
 * the system picker dialog.
 */
class AndroidHostImePickerActivity : Activity() {
  private val handler = Handler(Looper.getMainLooper())
  private var invokeScheduled = false
  private var pickerActuallyInvoked = false
  private var pickerInvokedAtMs = 0L
  private var focusLostAfterInvoke = false
  private var imeChangedReceiver: BroadcastReceiver? = null

  private val invokePickerTask = Runnable {
    if (isFinishing || isDestroyed || pickerActuallyInvoked) return@Runnable
    val imm = getSystemService(Context.INPUT_METHOD_SERVICE) as? InputMethodManager
    pickerActuallyInvoked = true
    pickerInvokedAtMs = SystemClock.uptimeMillis()
    if (imm != null) {
      imm.showInputMethodPicker()
    } else {
      finishQuietly()
    }
  }
  private val maxLifetimeTask = Runnable {
    finishQuietly()
  }

  override fun onCreate(savedInstanceState: Bundle?) {
    super.onCreate(savedInstanceState)
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
      overrideActivityTransition(OVERRIDE_TRANSITION_OPEN, 0, 0)
      overrideActivityTransition(OVERRIDE_TRANSITION_CLOSE, 0, 0)
    }

    val receiver = object : BroadcastReceiver() {
      override fun onReceive(context: Context?, intent: Intent?) {
        if (intent?.action == Intent.ACTION_INPUT_METHOD_CHANGED) {
          handler.postDelayed({ finishQuietly() }, 60L)
        }
      }
    }
    imeChangedReceiver = receiver
    runCatching {
      ContextCompat.registerReceiver(
        this,
        receiver,
        IntentFilter(Intent.ACTION_INPUT_METHOD_CHANGED),
        ContextCompat.RECEIVER_EXPORTED,
      )
    }

    handler.postDelayed(maxLifetimeTask, MAX_LIFETIME_MS)
  }

  override fun onWindowFocusChanged(hasFocus: Boolean) {
    super.onWindowFocusChanged(hasFocus)
    if (hasFocus) {
      if (!invokeScheduled) {
        invokeScheduled = true
        // Wait briefly so IME hide / ViewRootImpl.onPostWindowFocus settles before opening the picker.
        handler.postDelayed(invokePickerTask, PICKER_TRIGGER_DELAY_MS)
      } else if (pickerActuallyInvoked && focusLostAfterInvoke &&
        SystemClock.uptimeMillis() - pickerInvokedAtMs >= MIN_RETURN_FINISH_DELAY_MS
      ) {
        finishQuietly()
      }
    } else if (pickerActuallyInvoked) {
      focusLostAfterInvoke = true
    }
  }

  override fun onTouchEvent(event: MotionEvent?): Boolean {
    if (pickerActuallyInvoked &&
      event?.actionMasked == MotionEvent.ACTION_UP &&
      SystemClock.uptimeMillis() - pickerInvokedAtMs >= MIN_RETURN_FINISH_DELAY_MS
    ) {
      finishQuietly()
      return true
    }
    return super.onTouchEvent(event)
  }

  override fun dispatchKeyEvent(event: KeyEvent?): Boolean {
    if (pickerActuallyInvoked &&
      event?.keyCode == KeyEvent.KEYCODE_BACK &&
      event.action == KeyEvent.ACTION_UP
    ) {
      finishQuietly()
      return true
    }
    return super.dispatchKeyEvent(event)
  }

  override fun onStop() {
    super.onStop()
    if (pickerActuallyInvoked) {
      finishQuietly()
    }
  }

  override fun onDestroy() {
    handler.removeCallbacks(invokePickerTask)
    handler.removeCallbacks(maxLifetimeTask)
    imeChangedReceiver?.let { receiver ->
      runCatching { unregisterReceiver(receiver) }
    }
    imeChangedReceiver = null
    super.onDestroy()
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
    private const val PICKER_TRIGGER_DELAY_MS = 180L
    private const val MIN_RETURN_FINISH_DELAY_MS = 220L
    private const val MAX_LIFETIME_MS = 20_000L

    fun launch(context: Context): Boolean {
      val appCtx = context.applicationContext
      val intent = Intent(appCtx, AndroidHostImePickerActivity::class.java).apply {
        addFlags(
          Intent.FLAG_ACTIVITY_NEW_TASK or
            Intent.FLAG_ACTIVITY_NO_ANIMATION or
            Intent.FLAG_ACTIVITY_EXCLUDE_FROM_RECENTS,
        )
      }
      val opts = ActivityOptions.makeCustomAnimation(appCtx, 0, 0).toBundle()
      if (RdpAccessibilityService.startActivitySafely(intent, opts)) {
        return true
      }
      return runCatching {
        appCtx.startActivity(intent, opts)
        true
      }.getOrDefault(false)
    }
  }
}
