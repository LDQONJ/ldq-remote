package com.ldq.rdp.host

import android.app.Activity
import android.app.Service
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.ServiceInfo
import android.media.projection.MediaProjection
import android.media.projection.MediaProjectionManager
import android.os.Build
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import android.util.Log
import androidx.core.content.ContextCompat
import com.ldq.rdp.input.RdpAccessibilityService
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.launch

/**
 * Foreground [Service] managing Android host lifetime:
 * - Holds the [MediaProjection] session behind `FOREGROUND_SERVICE_TYPE_MEDIA_PROJECTION`
 * - Coordinates [AndroidHostMediaEngine], [AndroidHostStreamerServer], [AndroidHostGuideOverlay],
 *   and attaches into [AndroidHostTunnelController].
 */
class AndroidHostService : Service() {
  private val serviceScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
  private val mainHandler = Handler(Looper.getMainLooper())

  private var guideOverlay: AndroidHostGuideOverlay? = null
  private var screenDimmer: AndroidHostScreenDimmer? = null
  private var clipboardBridge: AndroidHostClipboardBridge? = null
  private var inputTranslator: HostInputTranslator? = null
  private var mediaEngine: AndroidHostMediaEngine? = null
  private var streamerServer: AndroidHostStreamerServer? = null
  private var screenOnReceiver: BroadcastReceiver? = null
  private val screenOnIdrRunnable = Runnable {
    mediaEngine?.requestIdr()
  }

  @Volatile private var projectionAttachedToTunnel: Boolean = false
  @Volatile private var hadActiveStreamBeforeDisconnect: Boolean = false
  @Volatile private var stopping: Boolean = false

  override fun onBind(intent: Intent?): IBinder? = null

  override fun onCreate() {
    super.onCreate()
    AndroidHostCoordinator.initialize(applicationContext)
    AndroidHostCoordinator.bindService(this)
  }

  override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
    if (intent?.action == ACTION_STOP) {
      shutdownSelf()
      return START_NOT_STICKY
    }

    val resultCode = intent?.getIntExtra(EXTRA_RESULT_CODE, Activity.RESULT_CANCELED)
      ?: Activity.RESULT_CANCELED
    val consentReqId = intent?.getLongExtra(EXTRA_CONSENT_REQ_ID, 0L) ?: 0L
    val projectionData: Intent? = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
      intent?.getParcelableExtra(EXTRA_RESULT_DATA, Intent::class.java)
    } else {
      @Suppress("DEPRECATION")
      intent?.getParcelableExtra(EXTRA_RESULT_DATA)
    }

    if (resultCode != Activity.RESULT_OK || projectionData == null) {
      Log.w(TAG, "Missing valid MediaProjection grant intent; stopping service")
      if (consentReqId > 0L) {
        AndroidHostTunnelController.respondConsent(
          context = applicationContext,
          reqId = consentReqId,
          accept = false,
          reason = "consent_rejected",
        )
      }
      AndroidHostCoordinator.publishState {
        it.copy(
          starting = false,
          running = AndroidHostTunnelController.currentHandle() > 0L,
          hasMediaProjection = false,
          lastError = "未获得屏幕共享授权",
        )
      }
      shutdownSelf()
      return START_NOT_STICKY
    }

    // Android 14+ requires calling startForeground(..., MEDIA_PROJECTION) AFTER user consent
    // and BEFORE calling MediaProjectionManager.getMediaProjection().
    AndroidHostTunnelController.setNotificationOwner(AndroidHostTunnelController.NotificationOwner.MEDIA_PROJECTION)
    val initialNotif = AndroidHostTunnelController.buildHostNotification(applicationContext, "屏幕共享启动中…")
    try {
      if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
        startForeground(
          AndroidHostTunnelController.HOST_NOTIFICATION_ID,
          initialNotif,
          ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PROJECTION,
        )
      } else {
        startForeground(AndroidHostTunnelController.HOST_NOTIFICATION_ID, initialNotif)
      }
    } catch (t: Throwable) {
      Log.e(TAG, "startForeground failed: ${t.message}", t)
      if (consentReqId > 0L) {
        AndroidHostTunnelController.respondConsent(
          context = applicationContext,
          reqId = consentReqId,
          accept = false,
          reason = "consent_rejected",
        )
      }
      AndroidHostCoordinator.publishState {
        it.copy(
          starting = false,
          running = AndroidHostTunnelController.currentHandle() > 0L,
          hasMediaProjection = false,
          lastError = "启动前台屏幕共享服务失败: ${t.message}",
        )
      }
      stopSelf()
      return START_NOT_STICKY
    }

    startHostRuntime(resultCode, projectionData, consentReqId)
    return START_NOT_STICKY
  }

  override fun onDestroy() {
    cleanupRuntime()
    AndroidHostCoordinator.unbindService(this)
    serviceScope.cancel()
    super.onDestroy()
  }

  fun onCapabilitiesOrSettingsChanged(settings: AndroidHostSettings, accessibilityEnabled: Boolean) {
    val effective = AndroidHostCoordinator.resolveEffectiveMode(settings.mode, accessibilityEnabled)
    inputTranslator?.setMode(effective)
    mediaEngine?.updateHostSettings(
      resolutionMode = settings.resolutionMode,
      maxLongEdge = settings.maxLongEdge,
      maxFps = settings.maxFps,
      audioEnabled = settings.audioEnabled,
    )
    AndroidHostTunnelController.refreshNotificationIfNeeded(applicationContext)
    if (AndroidHostTunnelController.currentHandle() > 0L) {
      AndroidHostTunnelController.scheduleWallpaperRefresh(applicationContext, debounceMs = 250L)
    }
  }

  private fun startHostRuntime(resultCode: Int, projectionData: Intent, consentReqId: Long) {
    cleanupRuntime()
    stopping = false
    hadActiveStreamBeforeDisconnect = false

    val mpm = getSystemService(Context.MEDIA_PROJECTION_SERVICE) as MediaProjectionManager
    val projection: MediaProjection = try {
      mpm.getMediaProjection(resultCode, projectionData)
        ?: throw IllegalStateException("系统返回空的 MediaProjection 实例")
    } catch (t: Throwable) {
      Log.e(TAG, "getMediaProjection failed: ${t.message}", t)
      if (consentReqId > 0L) {
        AndroidHostTunnelController.respondConsent(
          context = applicationContext,
          reqId = consentReqId,
          accept = false,
          reason = "consent_rejected",
        )
      }
      AndroidHostCoordinator.publishState {
        it.copy(
          starting = false,
          running = AndroidHostTunnelController.currentHandle() > 0L,
          hasMediaProjection = false,
          lastError = "获取屏幕捕获权限失败: ${t.message}",
        )
      }
      shutdownSelf()
      return
    }

    val overlay = AndroidHostGuideOverlay(this)
    guideOverlay = overlay

    val dimmer = AndroidHostScreenDimmer(this)
    screenDimmer = dimmer

    var clipBridgeRef: AndroidHostClipboardBridge? = null
    val executor = AndroidHostInputExecutor(
      guideOverlay = overlay,
      screenDimmer = dimmer,
      onClipboardFallbackWrite = { text -> clipBridgeRef?.markSuppressNextEcho(text) },
      onOpenInputMethodPicker = { openAndroidInputMethodPicker() },
    )
    val translator = HostInputTranslator(
      actions = executor,
      delayScheduler = HostDelayScheduler { delayMs, task ->
        mainHandler.postDelayed(task, delayMs)
        val cancel: () -> Unit = { mainHandler.removeCallbacks(task) }
        cancel
      },
    )
    val curSettings = AndroidHostCoordinator.settings.value
    val a11yEnabled = RdpAccessibilityService.isServiceEnabledInSettings(this) &&
      RdpAccessibilityService.isGestureControlReady()
    translator.setMode(AndroidHostCoordinator.resolveEffectiveMode(curSettings.mode, a11yEnabled))
    inputTranslator = translator
    AndroidHostCoordinator.refreshCapabilities(applicationContext)

    var serverRef: AndroidHostStreamerServer? = null
    val clipBridge = AndroidHostClipboardBridge(this) { text ->
      serverRef?.sendClipboardText(text)
    }
    clipBridgeRef = clipBridge
    clipboardBridge = clipBridge

    val engine = AndroidHostMediaEngine(
      context = this,
      mediaProjection = projection,
      onVideoInfo = { snap -> serverRef?.sendVideoInfo(snap) },
      onVideoFrame = { frame -> serverRef?.sendVideoFrame(frame) },
      onAudioInfo = { codec, rate, ch, bits, csd -> serverRef?.sendAudioInfo(codec, rate, ch, bits, csd) },
      onAudioFrame = { pts, seq, data -> serverRef?.sendAudioFrame(pts, seq, data) },
      onProjectionRevoked = {
        AndroidHostCoordinator.publishState {
          it.copy(hasMediaProjection = false, starting = false, streaming = false)
        }
        shutdownSelf()
      },
      onError = { errMsg ->
        AndroidHostCoordinator.publishState { it.copy(lastError = errMsg) }
      },
      onAudioCapturingChanged = { capturing ->
        AndroidHostCoordinator.publishState { it.copy(audioCapturing = capturing) }
      },
      onDisplayMetricsChanged = { dispW, dispH ->
        AndroidHostTunnelController.updateScreenSize(dispW, dispH)
      },
    )
    mediaEngine = engine

    val server = AndroidHostStreamerServer(
      mediaEngine = engine,
      inputTranslator = translator,
      clipboardBridge = clipBridge,
      settingsProvider = { AndroidHostCoordinator.settings.value },
      onSessionActiveChanged = { streaming, snap ->
        if (streaming) {
          AndroidHostImeService.recordCurrentNonLdqImeIfApplicable(this)
          hadActiveStreamBeforeDisconnect = true
          clipBridge.start()
          AndroidHostCoordinator.publishState {
            it.copy(
              streaming = true,
              audioCapturing = snap?.audioCapturing ?: false,
              videoCodecLabel = if (snap?.isHevc == true) "HEVC" else "H.264",
              streamWidth = snap?.streamWidth ?: 0,
              streamHeight = snap?.streamHeight ?: 0,
              streamFps = snap?.fps ?: 0,
            )
          }
          serverRef?.updateImeShown(currentCombinedImeShown())
          AndroidHostTunnelController.refreshNotificationIfNeeded(applicationContext)
          AndroidHostTunnelController.triggerStatusRefreshNow()
          val latestState = AndroidHostCoordinator.uiState.value
          if (latestState.configuredMode == AndroidHostMode.REMOTE_CONTROL && !latestState.accessibilityReady) {
            val warnMsg = if (latestState.accessibilityNeedsRestart) {
              "无障碍服务已失效，当前降级为仅共享（请在无障碍设置中关闭再重开）"
            } else {
              "无障碍服务未开启，当前降级为仅共享"
            }
            Log.w(TAG, warnMsg)
            mainHandler.post {
              android.widget.Toast.makeText(applicationContext, warnMsg, android.widget.Toast.LENGTH_LONG).show()
            }
          }
        } else {
          dimmer.setKeepUnlocked(false)
          dimmer.setDimmed(false)
          clipBridge.stop()
          overlay.clear()
          restorePreviousImeOnDisconnect()
          AndroidHostCoordinator.publishState {
            it.copy(streaming = false, audioCapturing = false)
          }
          serverRef?.updateImeShown(currentCombinedImeShown())
          AndroidHostTunnelController.refreshNotificationIfNeeded(applicationContext)
          AndroidHostTunnelController.triggerStatusRefreshNow()
          val latestSettings = AndroidHostCoordinator.settings.value
          if (hadActiveStreamBeforeDisconnect && !latestSettings.keepStandby && !stopping) {
            Log.i(TAG, "Keep-standby disabled; releasing MediaProjection session after disconnect")
            shutdownSelf()
          }
        }
      },
      onScreenDimChanged = { dimmed ->
        dimmer.setDimmed(dimmed)
      },
      onKeepUnlockedChanged = { keepUnlocked ->
        dimmer.setKeepUnlocked(keepUnlocked)
      },
    )
    serverRef = server
    streamerServer = server
    registerScreenOnObserver()
    AndroidHostImeService.setCaretListener { snap ->
      server.sendCaretPos(snap.valid, snap.x, snap.y, snap.height)
    }
    val onImeVisibilityChanged: (Boolean) -> Unit = { _ ->
      server.updateImeShown(currentCombinedImeShown())
    }
    AndroidHostImeService.setImeVisibilityListener(onImeVisibilityChanged)
    RdpAccessibilityService.setImeVisibilityListener(onImeVisibilityChanged)
    AndroidHostImeService.setImeToggleRequestListener { targetMode ->
      server.sendImeToggle(targetMode)
    }
    server.updateImeShown(currentCombinedImeShown())
    server.start()
    synchronized(this) {
      projectionAttachedToTunnel = true
    }

    serviceScope.launch {
      val stillValidBeforeMeasure = synchronized(this@AndroidHostService) {
        !stopping && projectionAttachedToTunnel
      }
      if (!stillValidBeforeMeasure) {
        return@launch
      }
      val (initDispW, initDispH) = engine.currentDisplayDimensions()
      val stillValidBeforeAttach = synchronized(this@AndroidHostService) {
        !stopping && projectionAttachedToTunnel
      }
      if (!stillValidBeforeAttach) {
        return@launch
      }
      val attached = AndroidHostTunnelController.attachMediaProjection(
        context = applicationContext,
        streamTargetAddr = server.listenAddr,
        streamAuthToken = server.authToken,
        consentReqId = consentReqId,
        dispW = initDispW,
        dispH = initDispH,
      )
      val mustAbortAttach = synchronized(this@AndroidHostService) {
        val abort = attached && (stopping || !projectionAttachedToTunnel)
        if (abort) {
          projectionAttachedToTunnel = false
        }
        abort
      }
      if (mustAbortAttach) {
        detachProjectionFromTunnel(expectedTargetAddr = server.listenAddr)
        return@launch
      }
      if (!attached && !stopping) {
        synchronized(this@AndroidHostService) {
          projectionAttachedToTunnel = false
        }
        shutdownSelf()
      }
    }
  }

  private fun registerScreenOnObserver() {
    unregisterScreenOnObserver()
    val receiver = object : BroadcastReceiver() {
      override fun onReceive(context: Context?, intent: Intent?) {
        if (intent?.action == Intent.ACTION_SCREEN_ON) {
          // Wait briefly for the lockscreen/app surface to render its first frame after wakeup.
          mainHandler.removeCallbacks(screenOnIdrRunnable)
          mainHandler.postDelayed(screenOnIdrRunnable, 150L)
        }
      }
    }
    screenOnReceiver = receiver
    runCatching {
      ContextCompat.registerReceiver(
        this,
        receiver,
        IntentFilter(Intent.ACTION_SCREEN_ON),
        ContextCompat.RECEIVER_NOT_EXPORTED,
      )
    }
  }

  private fun unregisterScreenOnObserver() {
    mainHandler.removeCallbacks(screenOnIdrRunnable)
    screenOnReceiver?.let { receiver ->
      runCatching { unregisterReceiver(receiver) }
    }
    screenOnReceiver = null
  }

  private fun currentCombinedImeShown(): Boolean =
    AndroidHostImeService.isInputViewShownNow() || RdpAccessibilityService.isImeWindowVisible()

  private fun openAndroidInputMethodPicker(): Boolean {
    if (AndroidHostImeService.showInputMethodPickerFromIme()) {
      return true
    }
    if (AndroidHostImePickerActivity.launch(applicationContext)) {
      return true
    }
    mainHandler.post {
      val imm = getSystemService(Context.INPUT_METHOD_SERVICE) as? android.view.inputmethod.InputMethodManager
      runCatching { imm?.showInputMethodPicker() }
    }
    return true
  }

  private fun restorePreviousImeOnDisconnect() {
    val restored = runCatching { AndroidHostImeService.restorePreviousInputMethod(this) }.getOrDefault(false)
    if (restored) {
      val appCtx = applicationContext
      mainHandler.postDelayed({ AndroidHostCoordinator.refreshCapabilities(appCtx) }, 350L)
    }
  }

  private fun detachProjectionFromTunnel(expectedTargetAddr: String? = null) {
    val keepStandby = AndroidHostCoordinator.shouldRemainOnlineInStandby(applicationContext)
    AndroidHostTunnelController.setNotificationOwner(
      if (keepStandby) AndroidHostTunnelController.NotificationOwner.STANDBY else null,
    )
    AndroidHostTunnelController.detachMediaProjection(
      context = applicationContext,
      keepStandbyOnline = keepStandby,
      expectedTargetAddr = expectedTargetAddr,
    )
  }

  private fun cleanupRuntime() {
    restorePreviousImeOnDisconnect()
    AndroidHostImeService.setCaretListener(null)
    AndroidHostImeService.setImeVisibilityListener(null)
    RdpAccessibilityService.setImeVisibilityListener(null)
    AndroidHostImeService.setImeToggleRequestListener(null)
    AndroidHostImeService.updateControllerImeState(com.ldq.rdp.rdp.DirectStreamProtocol.HostImeState())
    unregisterScreenOnObserver()

    val shouldDetach = synchronized(this) {
      val wasAttached = projectionAttachedToTunnel
      projectionAttachedToTunnel = false
      wasAttached
    }
    if (shouldDetach) {
      detachProjectionFromTunnel()
    }

    runCatching { clipboardBridge?.stop() }
    clipboardBridge = null

    runCatching { streamerServer?.stop() }
    streamerServer = null

    runCatching { mediaEngine?.release() }
    mediaEngine = null

    runCatching { guideOverlay?.release() }
    guideOverlay = null

    runCatching { screenDimmer?.release() }
    screenDimmer = null

    inputTranslator?.resetTransientState()
    inputTranslator = null
  }

  internal fun requestStopFromNotification() {
    mainHandler.post {
      shutdownSelf()
    }
  }

  private fun shutdownSelf() {
    if (stopping) return
    stopping = true
    cleanupRuntime()
    if (AndroidHostCoordinator.shouldRemainOnlineInStandby(applicationContext)) {
      stopForeground(STOP_FOREGROUND_DETACH)
      AndroidHostTunnelController.refreshNotificationIfNeeded(applicationContext, force = true)
      if (!AndroidHostStandbyService.isScreenUnlockedAndInteractive(applicationContext)) {
        AndroidHostStandbyService.requestSync(applicationContext)
      }
    } else {
      stopForeground(STOP_FOREGROUND_REMOVE)
    }
    stopSelf()
  }

  companion object {
    private const val TAG = "AndroidHostService"
    private const val ACTION_START = "com.ldq.rdp.action.HOST_START"
    const val ACTION_STOP = "com.ldq.rdp.action.HOST_STOP"
    private const val EXTRA_RESULT_CODE = "extra_result_code"
    private const val EXTRA_RESULT_DATA = "extra_result_data"
    private const val EXTRA_CONSENT_REQ_ID = "extra_consent_req_id"

    fun start(context: Context, resultCode: Int, data: Intent, consentReqId: Long = 0L) {
      val intent = Intent(context, AndroidHostService::class.java).apply {
        action = ACTION_START
        putExtra(EXTRA_RESULT_CODE, resultCode)
        putExtra(EXTRA_RESULT_DATA, data)
        if (consentReqId > 0L) {
          putExtra(EXTRA_CONSENT_REQ_ID, consentReqId)
        }
      }
      ContextCompat.startForegroundService(context, intent)
    }

    fun stop(context: Context) {
      context.stopService(Intent(context, AndroidHostService::class.java))
    }
  }
}
