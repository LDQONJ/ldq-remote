package com.ldq.rdp.host

import android.content.Context
import android.graphics.Color
import android.graphics.PixelFormat
import android.hardware.display.DisplayManager
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.os.PowerManager
import android.os.SystemClock
import android.provider.Settings
import android.util.Log
import android.view.Display
import android.view.Gravity
import android.view.View
import android.view.WindowManager

data class BrightnessBackupSnapshot(
  val brightness: Int,
  val mode: Int,
)

interface ScreenDimBackend {
  fun canWriteSystemSettings(): Boolean
  fun readSystemBrightness(): Int
  fun readSystemBrightnessMode(): Int
  fun writeSystemBrightness(value: Int): Boolean
  fun writeSystemBrightnessMode(mode: Int): Boolean
  fun loadBackup(): BrightnessBackupSnapshot?
  fun saveBackup(snapshot: BrightnessBackupSnapshot)
  fun clearBackup()
  fun setOverlayDimmed(dimmed: Boolean): Boolean
  fun setOverlayKeepScreenOn(keepOn: Boolean): Boolean
  fun setWakeLockHeld(held: Boolean): Boolean
  fun isScreenInteractive(): Boolean = true
  fun wakeUpScreen(): Boolean = false
}

/**
 * Pure stateful controller coordinating system-brightness dimming, keep-unlocked wake/screen lock
 * prevention, and original-state restoration.
 * Designed independently of Android framework classes so transitions are unit-testable on the JVM.
 */
class ScreenDimmerController(
  private val backend: ScreenDimBackend,
) {
  private val lock = Any()
  @Volatile private var dimmed: Boolean = false
  @Volatile private var keepUnlocked: Boolean = false

  fun isDimmed(): Boolean = dimmed

  fun isKeepUnlocked(): Boolean = keepUnlocked

  fun setKeepUnlocked(enable: Boolean): Boolean = synchronized(lock) {
    if (enable) {
      if (keepUnlocked) {
        return@synchronized true
      }
      val wakeOk = backend.setWakeLockHeld(true)
      val overlayOk = backend.setOverlayKeepScreenOn(true)
      val ok = wakeOk || overlayOk
      if (ok) {
        keepUnlocked = true
      }
      return@synchronized ok
    }

    backend.setOverlayKeepScreenOn(false)
    backend.setWakeLockHeld(false)
    keepUnlocked = false
    true
  }

  fun setDimmed(enable: Boolean): Boolean = synchronized(lock) {
    if (enable) {
      if (dimmed) {
        return@synchronized true
      }
      if (backend.canWriteSystemSettings()) {
        if (backend.loadBackup() == null) {
          val curBrightness = backend.readSystemBrightness().coerceAtLeast(0)
          val curMode = backend.readSystemBrightnessMode()
          backend.saveBackup(BrightnessBackupSnapshot(brightness = curBrightness, mode = curMode))
        }
        val modeOk = backend.writeSystemBrightnessMode(MODE_MANUAL)
        val valOk = backend.writeSystemBrightness(0)
        if (modeOk || valOk) {
          dimmed = true
          return@synchronized true
        }
      }
      val overlayOk = backend.setOverlayDimmed(true)
      if (overlayOk) {
        dimmed = true
      }
      return@synchronized overlayOk
    }

    backend.setOverlayDimmed(false)
    val backup = backend.loadBackup()
    if (backup != null && backend.canWriteSystemSettings()) {
      backend.writeSystemBrightness(backup.brightness.coerceAtLeast(0))
      backend.writeSystemBrightnessMode(backup.mode)
      backend.clearBackup()
    }
    dimmed = false
    true
  }

  fun restorePendingBackupIfNeeded() = synchronized(lock) {
    if (dimmed) return@synchronized
    val backup = backend.loadBackup() ?: return@synchronized
    if (!backend.canWriteSystemSettings()) return@synchronized
    backend.writeSystemBrightness(backup.brightness.coerceAtLeast(0))
    backend.writeSystemBrightnessMode(backup.mode)
    backend.clearBackup()
  }

  fun isScreenInteractive(): Boolean = backend.isScreenInteractive()

  fun wakeScreen(): Boolean {
    if (backend.isScreenInteractive()) {
      return true
    }
    return backend.wakeUpScreen()
  }

  companion object {
    const val MODE_MANUAL = 0
    const val MODE_AUTOMATIC = 1
  }
}

/**
 * Lowers Android host screen brightness to minimum during remote sessions via `WRITE_SETTINGS`
 * (with automatic persistence of original brightness & auto-brightness mode so crashes, disconnects,
 * and toggle-off cleanly restore prior user settings), falling back to a transparent minimal
 * brightness overlay when `SYSTEM_ALERT_WINDOW` is granted without `WRITE_SETTINGS`.
 */
class AndroidHostScreenDimmer(context: Context) {
  private val appContext = context.applicationContext
  private val backend = AndroidScreenDimBackend(appContext)
  private val controller = ScreenDimmerController(backend)

  fun setDimmed(dimmed: Boolean): Boolean = controller.setDimmed(dimmed)

  fun setKeepUnlocked(keepUnlocked: Boolean): Boolean = controller.setKeepUnlocked(keepUnlocked)

  fun isScreenInteractive(): Boolean = controller.isScreenInteractive()

  fun wakeScreen(): Boolean = controller.wakeScreen()

  fun release() {
    runCatching { controller.setKeepUnlocked(false) }
    runCatching { controller.setDimmed(false) }
    backend.releaseAll()
  }

  private class AndroidScreenDimBackend(
    private val appContext: Context,
  ) : ScreenDimBackend {
    private val prefs = appContext.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
    private val windowManager = appContext.getSystemService(Context.WINDOW_SERVICE) as WindowManager
    private val powerManager = appContext.getSystemService(Context.POWER_SERVICE) as PowerManager
    private val displayManager = appContext.getSystemService(Context.DISPLAY_SERVICE) as DisplayManager
    private val mainHandler = Handler(Looper.getMainLooper())
    private val overlayLock = Any()
    private val wakeLockMutex = Any()
    private var overlayView: View? = null
    private var keepScreenWakeLock: PowerManager.WakeLock? = null
    private var tapWakeLock: PowerManager.WakeLock? = null
    private var lastWakeActivityLaunchAtMs: Long = 0L
    @Volatile private var released: Boolean = false
    @Volatile private var desiredOverlayDimmed: Boolean = false
    @Volatile private var desiredKeepScreenOn: Boolean = false
    private val wakeFallbackRunnable = Runnable {
      if (!released && !isScreenInteractive()) {
        launchWakeActivityIfCooldownElapsed()
      }
    }

    override fun canWriteSystemSettings(): Boolean =
      runCatching { Settings.System.canWrite(appContext) }.getOrDefault(false)

    override fun readSystemBrightness(): Int =
      runCatching {
        Settings.System.getInt(appContext.contentResolver, Settings.System.SCREEN_BRIGHTNESS, 128)
      }.getOrDefault(128)

    override fun readSystemBrightnessMode(): Int =
      runCatching {
        Settings.System.getInt(
          appContext.contentResolver,
          Settings.System.SCREEN_BRIGHTNESS_MODE,
          Settings.System.SCREEN_BRIGHTNESS_MODE_MANUAL,
        )
      }.getOrDefault(Settings.System.SCREEN_BRIGHTNESS_MODE_MANUAL)

    override fun writeSystemBrightness(value: Int): Boolean =
      runCatching {
        Settings.System.putInt(
          appContext.contentResolver,
          Settings.System.SCREEN_BRIGHTNESS,
          value.coerceAtLeast(0),
        )
      }.getOrDefault(false)

    override fun writeSystemBrightnessMode(mode: Int): Boolean =
      runCatching {
        Settings.System.putInt(
          appContext.contentResolver,
          Settings.System.SCREEN_BRIGHTNESS_MODE,
          mode,
        )
      }.getOrDefault(false)

    override fun loadBackup(): BrightnessBackupSnapshot? {
      if (!prefs.getBoolean(KEY_DIM_BACKUP_ACTIVE, false)) return null
      val brightness = prefs.getInt(KEY_DIM_BACKUP_BRIGHTNESS, -1)
      if (brightness < 0) return null
      val mode = prefs.getInt(KEY_DIM_BACKUP_MODE, Settings.System.SCREEN_BRIGHTNESS_MODE_MANUAL)
      return BrightnessBackupSnapshot(brightness = brightness, mode = mode)
    }

    override fun saveBackup(snapshot: BrightnessBackupSnapshot) {
      prefs.edit()
        .putBoolean(KEY_DIM_BACKUP_ACTIVE, true)
        .putInt(KEY_DIM_BACKUP_BRIGHTNESS, snapshot.brightness.coerceAtLeast(0))
        .putInt(KEY_DIM_BACKUP_MODE, snapshot.mode)
        .apply()
    }

    override fun clearBackup() {
      prefs.edit()
        .remove(KEY_DIM_BACKUP_ACTIVE)
        .remove(KEY_DIM_BACKUP_BRIGHTNESS)
        .remove(KEY_DIM_BACKUP_MODE)
        .apply()
    }

    override fun setOverlayDimmed(dimmed: Boolean): Boolean {
      if (dimmed && !Settings.canDrawOverlays(appContext)) {
        return false
      }
      desiredOverlayDimmed = dimmed
      if (Looper.myLooper() == Looper.getMainLooper()) {
        syncOverlayOnMainThread()
      } else {
        mainHandler.post { syncOverlayOnMainThread() }
      }
      return true
    }

    override fun setOverlayKeepScreenOn(keepOn: Boolean): Boolean {
      if (keepOn && !Settings.canDrawOverlays(appContext)) {
        return false
      }
      desiredKeepScreenOn = keepOn
      if (Looper.myLooper() == Looper.getMainLooper()) {
        syncOverlayOnMainThread()
      } else {
        mainHandler.post { syncOverlayOnMainThread() }
      }
      return true
    }

    override fun setWakeLockHeld(held: Boolean): Boolean {
      synchronized(wakeLockMutex) {
        if (!held) {
          releaseWakeLockQuietly(keepScreenWakeLock)
          return true
        }
        val existing = keepScreenWakeLock
        if (existing != null && existing.isHeld) {
          return true
        }
        val acquired = acquireScreenWakeLock(existing, WAKE_LOCK_TAG, timeoutMs = null)
        if (acquired != null) {
          keepScreenWakeLock = acquired
          return true
        }
        return false
      }
    }

    override fun isScreenInteractive(): Boolean {
      val interactive = runCatching { powerManager.isInteractive }.getOrDefault(true)
      if (!interactive) return false
      val displayState = runCatching {
        displayManager.getDisplay(Display.DEFAULT_DISPLAY)?.state
      }.getOrNull()
      return displayState == null ||
        displayState == Display.STATE_ON ||
        displayState == Display.STATE_UNKNOWN
    }

    override fun wakeUpScreen(): Boolean {
      if (released) return false
      var acquiredWakeLock: PowerManager.WakeLock?
      synchronized(wakeLockMutex) {
        if (released) return false
        mainHandler.removeCallbacks(wakeFallbackRunnable)
        acquiredWakeLock = acquireScreenWakeLock(tapWakeLock, WAKE_TAP_TAG, timeoutMs = TAP_WAKE_HOLD_MS)
        if (acquiredWakeLock != null) {
          tapWakeLock = acquiredWakeLock
        }
      }
      if (acquiredWakeLock == null) {
        return launchWakeActivityIfCooldownElapsed()
      }
      mainHandler.postDelayed(wakeFallbackRunnable, WAKE_FALLBACK_CHECK_MS)
      return true
    }

    private fun acquireScreenWakeLock(
      existing: PowerManager.WakeLock?,
      tag: String,
      timeoutMs: Long?,
    ): PowerManager.WakeLock? {
      fun acquireWith(wl: PowerManager.WakeLock): PowerManager.WakeLock {
        if (timeoutMs != null) wl.acquire(timeoutMs) else wl.acquire()
        return wl
      }
      @Suppress("DEPRECATION")
      val primaryFlags = PowerManager.SCREEN_BRIGHT_WAKE_LOCK or
        PowerManager.ACQUIRE_CAUSES_WAKEUP or
        PowerManager.ON_AFTER_RELEASE
      @Suppress("DEPRECATION")
      val fallbackFlags = PowerManager.SCREEN_BRIGHT_WAKE_LOCK
      return runCatching {
        val wl = existing ?: powerManager.newWakeLock(primaryFlags, tag).apply {
          setReferenceCounted(false)
        }
        acquireWith(wl)
      }.recoverCatching { firstErr ->
        Log.w(TAG, "SCREEN_BRIGHT_WAKE_LOCK flags failed (${firstErr.message}), retrying base lock")
        val fallbackWl = powerManager.newWakeLock(fallbackFlags, tag).apply {
          setReferenceCounted(false)
        }
        acquireWith(fallbackWl)
      }.onFailure { err ->
        Log.w(TAG, "Failed acquiring wake lock [$tag]: ${err.message}")
      }.getOrNull()
    }

    private fun releaseWakeLockQuietly(wl: PowerManager.WakeLock?) {
      if (wl != null && wl.isHeld) {
        runCatching { wl.release() }.onFailure { err ->
          Log.w(TAG, "Failed releasing wakelock: ${err.message}")
        }
      }
    }

    private fun launchWakeActivityIfCooldownElapsed(): Boolean {
      val now = SystemClock.elapsedRealtime()
      synchronized(wakeLockMutex) {
        if (released || now - lastWakeActivityLaunchAtMs < WAKE_ACTIVITY_COOLDOWN_MS) {
          return false
        }
        lastWakeActivityLaunchAtMs = now
      }
      return AndroidHostWakeActivity.launch(appContext)
    }

    fun releaseAll() {
      released = true
      mainHandler.removeCallbacks(wakeFallbackRunnable)
      desiredOverlayDimmed = false
      desiredKeepScreenOn = false
      if (Looper.myLooper() == Looper.getMainLooper()) {
        syncOverlayOnMainThread()
      } else {
        mainHandler.post { syncOverlayOnMainThread() }
      }
      setWakeLockHeld(false)
      synchronized(wakeLockMutex) {
        releaseWakeLockQuietly(tapWakeLock)
        tapWakeLock = null
      }
    }

    private fun syncOverlayOnMainThread() {
      synchronized(overlayLock) {
        val needOverlay = desiredOverlayDimmed || desiredKeepScreenOn
        if (!needOverlay) {
          val view = overlayView ?: return
          overlayView = null
          runCatching { windowManager.removeViewImmediate(view) }
          return
        }
        if (!Settings.canDrawOverlays(appContext)) {
          val view = overlayView
          if (view != null) {
            overlayView = null
            runCatching { windowManager.removeViewImmediate(view) }
          }
          return
        }

        val type = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
          WindowManager.LayoutParams.TYPE_APPLICATION_OVERLAY
        } else {
          @Suppress("DEPRECATION")
          WindowManager.LayoutParams.TYPE_SYSTEM_OVERLAY
        }
        var flags = WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE or
          WindowManager.LayoutParams.FLAG_NOT_TOUCHABLE or
          WindowManager.LayoutParams.FLAG_LAYOUT_IN_SCREEN
        if (desiredKeepScreenOn) {
          flags = flags or WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON
        }
        val params = WindowManager.LayoutParams(
          1,
          1,
          type,
          flags,
          PixelFormat.TRANSLUCENT,
        ).apply {
          gravity = Gravity.TOP or Gravity.START
          screenBrightness = if (desiredOverlayDimmed) {
            0.001f
          } else {
            WindowManager.LayoutParams.BRIGHTNESS_OVERRIDE_NONE
          }
        }

        val existing = overlayView
        if (existing != null) {
          val updated = runCatching {
            windowManager.updateViewLayout(existing, params)
            true
          }.getOrDefault(false)
          if (updated) return
          overlayView = null
          runCatching { windowManager.removeViewImmediate(existing) }
        }

        val view = View(appContext).apply {
          setBackgroundColor(Color.TRANSPARENT)
        }
        runCatching {
          windowManager.addView(view, params)
          overlayView = view
        }.onFailure { err ->
          Log.w(TAG, "Failed adding host overlay window: ${err.message}")
        }
      }
    }
  }

  companion object {
    private const val TAG = "AndroidHostDimmer"
    private const val WAKE_LOCK_TAG = "ldq:android_host_keep_unlocked"
    private const val WAKE_TAP_TAG = "ldq:android_host_tap_wake"
    private const val TAP_WAKE_HOLD_MS = 1500L
    private const val WAKE_FALLBACK_CHECK_MS = 180L
    private const val WAKE_ACTIVITY_COOLDOWN_MS = 1500L
    private const val PREFS_NAME = "ldq_android_host_prefs"
    private const val KEY_DIM_BACKUP_ACTIVE = "dim_backup_active"
    private const val KEY_DIM_BACKUP_BRIGHTNESS = "dim_backup_brightness"
    private const val KEY_DIM_BACKUP_MODE = "dim_backup_mode"

    fun restorePendingBackupIfNeeded(context: Context) {
      val backend = AndroidScreenDimBackend(context.applicationContext)
      ScreenDimmerController(backend).restorePendingBackupIfNeeded()
    }
  }
}
