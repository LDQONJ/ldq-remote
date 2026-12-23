package com.ldq.rdp.host

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.app.WallpaperManager
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.util.Log
import android.widget.RemoteViews
import androidx.core.app.NotificationCompat
import com.ldq.rdp.R
import com.ldq.rdp.data.ProfileRepository
import com.ldq.rdp.model.DeviceDisplayResolver
import com.ldq.rdp.model.RelayServerEntry
import com.ldq.rdp.rdp.RemoteSessionCoordinator
import com.ldq.rdp.tunnel.HostPendingUnpair
import com.ldq.rdp.tunnel.HostStartResult
import com.ldq.rdp.tunnel.HostStreamConsentEvent
import com.ldq.rdp.tunnel.RemoteControllerInfo
import com.ldq.rdp.tunnel.TunnelClientManager
import com.ldq.rdp.ui.MainActivity
import java.io.File
import java.util.concurrent.atomic.AtomicBoolean
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch

/**
 * Coordinates the single shared native Go `HostService` lifecycle, adaptive low-power status
 * polling, wallpaper observation, notification updates, and on-demand stream consent polling
 * across [AndroidHostStandbyService] and [AndroidHostService].
 */
internal object AndroidHostTunnelController {
  private const val TAG = "AndroidHostTunnelCtrl"
    const val HOST_CHANNEL_ID = "ldq_android_host"
    const val HOST_NOTIFICATION_ID = 1043
    const val CONSENT_CHANNEL_ID = "ldq_android_host_consent"
    const val CONSENT_NOTIFICATION_ID = 1044
    const val WATCHING_ALERT_CHANNEL_ID = "ldq_android_host_watching_alert"
    const val WATCHING_ALERT_NOTIFICATION_ID = 1049
    private const val LDQ_BRAND_BLUE = 0xFF0078FF.toInt()
  private const val WATCHING_NOTIFICATION_RESTORE_DELAY_MS = 220L
  private const val WATCHING_ALERT_TIMEOUT_MS = 4500L
  private const val STANDBY_HEARTBEAT_INTERVAL_SEC = 25
  private const val ACTIVE_HEARTBEAT_INTERVAL_SEC = 12
  private const val ACTIVE_POLL_INTERVAL_MS = 1200L
  private const val IDLE_STANDBY_POLL_INTERVAL_MS = 15_000L

  private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
  private val mainHandler = Handler(Looper.getMainLooper())
  private val tunnelManager = TunnelClientManager()
  private val lock = Any()
  private val lifecycleCore = HostTunnelLifecycleCore(
    tunnelManager = tunnelManager,
    onPublishState = { transform -> AndroidHostCoordinator.publishState(transform) },
    onLogInfo = { msg -> Log.i(TAG, msg) },
    onLogWarn = { msg -> Log.w(TAG, msg) },
    onLogError = { msg, err -> Log.e(TAG, msg, err) },
  )

  @Volatile private var hostStateDirPath: String = ""
  @Volatile private var uiVisible: Boolean = false
  @Volatile private var lastNotifSignature: String = ""
  @Volatile private var currentNotifOwner: NotificationOwner? = null
  @Volatile private var lastActiveCallerName: String = ""
  @Volatile private var wasWatchingActive: Boolean = false
  @Volatile private var lastWatchingAlertText: String = ""

  private var statusPollJob: Job? = null
  private var consentPollJob: Job? = null
  private var wallpaperRefreshJob: Job? = null
  private var wallpaperColorsListener: WallpaperManager.OnColorsChangedListener? = null
  private var wallpaperChangedReceiver: BroadcastReceiver? = null
  private val pollWakeSignal = AtomicBoolean(false)
  private val lastSyncedPunchTsByFp = java.util.concurrent.ConcurrentHashMap<String, Long>()
  @Volatile var lastCancelledConsentReqId: Long = 0L
    private set

  fun isConsentRequestPending(reqId: Long): Boolean = lifecycleCore.isConsentRequestPending(reqId)

  enum class NotificationOwner {
    STANDBY,
    MEDIA_PROJECTION,
  }

  fun setUiScreenVisible(visible: Boolean) {
    uiVisible = visible
    if (visible) {
      triggerImmediateStatusRefresh()
    }
  }

  fun currentHandle(): Long = lifecycleCore.currentHandle()

  fun setNotificationOwner(owner: NotificationOwner?) {
    synchronized(lock) {
      currentNotifOwner = owner
      lastNotifSignature = ""
      if (owner == null) {
        wasWatchingActive = false
        lastWatchingAlertText = ""
      }
    }
  }

  private fun createHooks(appCtx: Context): HostLifecycleHooks = object : HostLifecycleHooks {
    override fun onHostStarted(started: HostStartResult) {
      synchronized(lock) {
        registerWallpaperObserverLocked(appCtx)
      }
      startStatusPollingLoop(appCtx, started.handle)
      startConsentPollingLoop(appCtx, started.handle)
    }

    override fun onBeforeStopHost() {
      synchronized(lock) {
        statusPollJob?.cancel()
        statusPollJob = null
        consentPollJob?.cancel()
        consentPollJob = null
        wallpaperRefreshJob?.cancel()
        wallpaperRefreshJob = null
        unregisterWallpaperObserverLocked(appCtx)
        lastNotifSignature = ""
        wasWatchingActive = false
        lastWatchingAlertText = ""
      }
      dismissWatchingAlertNotification(appCtx)
    }

    override fun onRefreshNotification(force: Boolean) {
      refreshNotificationIfNeeded(appCtx, force = force)
    }

    override fun onTriggerStatusRefresh() {
      triggerImmediateStatusRefresh()
    }

    override fun onDismissConsentNotification() {
      dismissConsentNotification(appCtx)
    }
  }

  private fun buildLifecycleEnvironment(
    appCtx: Context,
    settings: AndroidHostSettings,
    dispW: Int? = null,
    dispH: Int? = null,
  ): HostLifecycleEnvironment {
    val hostStateDirFile = File(appCtx.filesDir, "ldq-host")
    val stateDir = hostStateDirFile.absolutePath
    val clientIdDir = File(appCtx.filesDir, "ldq-tunnel").absolutePath
    hostStateDirPath = stateDir
    val (resolvedW, resolvedH) = if (dispW != null && dispH != null) {
      dispW to dispH
    } else {
      DeviceDisplayResolver.detectRawPhysicalResolution(appCtx)
    }
    return HostLifecycleEnvironment(
      stateDir = stateDir,
      clientIdentityDir = clientIdDir,
      hostName = settings.deviceName,
      relayServers = resolveSelectedHostRelays(appCtx, settings.relayPoolIds),
      screenWidth = resolvedW,
      screenHeight = resolvedH,
      standbyHeartbeatSec = STANDBY_HEARTBEAT_INTERVAL_SEC,
      activeHeartbeatSec = ACTIVE_HEARTBEAT_INTERVAL_SEC,
      prepareBeforeStart = {
        runCatching { AndroidHostWallpaperProvider.captureAndPersist(appCtx, hostStateDirFile) }
      },
    )
  }

  fun startOrAttachStandby(context: Context): Boolean {
    val appCtx = context.applicationContext
    val settings = AndroidHostCoordinator.settings.value
    return lifecycleCore.startOrAttachStandby(
      envProvider = { buildLifecycleEnvironment(appCtx, settings) },
      hooks = createHooks(appCtx),
    )
  }

  fun attachMediaProjection(
    context: Context,
    streamTargetAddr: String,
    streamAuthToken: String,
    consentReqId: Long,
    dispW: Int,
    dispH: Int,
  ): Boolean {
    val appCtx = context.applicationContext
    val settings = AndroidHostCoordinator.settings.value
    return lifecycleCore.attachMediaProjection(
      streamTargetAddr = streamTargetAddr,
      streamAuthToken = streamAuthToken,
      consentReqId = consentReqId,
      dispW = dispW,
      dispH = dispH,
      markStandbyActiveWhenStarting = AndroidHostStandbyService.isRunning(),
      envProvider = { buildLifecycleEnvironment(appCtx, settings, dispW = dispW, dispH = dispH) },
      hooks = createHooks(appCtx),
    )
  }

  fun detachMediaProjection(
    context: Context,
    keepStandbyOnline: Boolean,
    expectedTargetAddr: String? = null,
  ) {
    val appCtx = context.applicationContext
    lifecycleCore.detachMediaProjection(
      keepStandbyOnline = keepStandbyOnline,
      expectedTargetAddr = expectedTargetAddr,
      hooks = createHooks(appCtx),
    )
  }

  fun stopForScreenLock(context: Context) {
    stopTunnelHost(context.applicationContext, pausedLocked = true)
  }

  fun stopTunnelHost(context: Context, pausedLocked: Boolean = false) {
    val appCtx = context.applicationContext
    lifecycleCore.stopTunnelHost(
      pausedLocked = pausedLocked,
      hooks = createHooks(appCtx),
    )
  }

  fun respondConsent(
    context: Context,
    reqId: Long,
    accept: Boolean,
    reason: String = "",
    streamTargetAddr: String = "",
    streamAuthToken: String = "",
  ) {
    val appCtx = context.applicationContext
    dismissConsentNotification(appCtx)
    lifecycleCore.clearConsentRequestIfMatching(reqId)
    AndroidHostCoordinator.publishState { it.copy(awaitingConsentFrom = "") }
    val h = currentHandle()
    if (h > 0L) {
      scope.launch {
        tunnelManager.respondHostStreamRequest(
          handle = h,
          reqId = reqId,
          accept = accept,
          reason = reason,
          streamTargetAddr = streamTargetAddr,
          streamAuthToken = streamAuthToken,
        )
      }
    }
  }

  fun updateScreenSize(width: Int, height: Int) {
    val h = currentHandle()
    if (h > 0L && width > 0 && height > 0) {
      tunnelManager.hostUpdateScreenSize(h, width, height)
    }
  }

  fun scheduleWallpaperRefresh(context: Context, debounceMs: Long) {
    val dirPath = hostStateDirPath
    if (dirPath.isBlank() || currentHandle() <= 0L) return
    val appCtx = context.applicationContext
    wallpaperRefreshJob?.cancel()
    wallpaperRefreshJob = scope.launch {
      if (debounceMs > 0L) {
        delay(debounceMs)
      }
      val h = currentHandle()
      if (h <= 0L) return@launch
      val outcome = runCatching {
        AndroidHostWallpaperProvider.captureAndPersist(appCtx, File(dirPath))
      }.getOrNull()
      if (
        outcome == AndroidHostWallpaperProvider.CaptureOutcome.UPDATED ||
        outcome == AndroidHostWallpaperProvider.CaptureOutcome.PERMISSION_DENIED
      ) {
        if (currentHandle() == h) {
          runCatching { tunnelManager.hostInvalidateWallpaper(h) }
        }
      }
    }
  }

  fun startPairingNow() {
    val h = currentHandle()
    if (h <= 0L) return
    val res = tunnelManager.hostStartPairing(h)
    res.onSuccess { pairing ->
      AndroidHostCoordinator.publishState { it.copy(pairing = pairing, lastError = "") }
      triggerImmediateStatusRefresh()
    }.onFailure { err ->
      AndroidHostCoordinator.publishState { it.copy(lastError = err.message ?: "生成配对码失败") }
    }
  }

  fun cancelPairingNow() {
    val h = currentHandle()
    if (h <= 0L) return
    tunnelManager.hostCancelPairing(h).onSuccess { pairing ->
      AndroidHostCoordinator.publishState { it.copy(pairing = pairing) }
    }
  }

  fun unpinTrustedClientNow(context: Context?, fp: String, passive: Boolean = false) {
    executeTrustedClientMutation(
      context = context,
      errFallback = "移除授权设备失败",
      onlineCall = { h -> tunnelManager.hostUnpinClient(h, fp, passive = passive) },
      offlineCall = { dir -> tunnelManager.hostUnpinClientOffline(dir, fp, passive = passive) },
    )
  }

  fun renameTrustedClientNow(context: Context?, fp: String, newName: String) {
    executeTrustedClientMutation(
      context = context,
      errFallback = "重命名授权设备失败",
      onlineCall = { h -> tunnelManager.hostRenameClient(h, fp, newName) },
      offlineCall = { dir -> tunnelManager.hostRenameClientOffline(dir, fp, newName) },
    )
  }

  fun setClientControlAllowedNow(context: Context?, fp: String, allowed: Boolean) {
    executeTrustedClientMutation(
      context = context,
      errFallback = "设置控制权限失败",
      onlineCall = { h -> tunnelManager.hostSetClientControl(h, fp, allowed) },
      offlineCall = { dir -> tunnelManager.hostSetClientControlOffline(dir, fp, allowed) },
    )
  }

  fun setClientIdleAccessAllowedNow(context: Context?, fp: String, allowed: Boolean) {
    executeTrustedClientMutation(
      context = context,
      errFallback = "设置文件与端口权限失败",
      onlineCall = { h -> tunnelManager.hostSetClientIdleAccess(h, fp, allowed) },
      offlineCall = { dir -> tunnelManager.hostSetClientIdleAccessOffline(dir, fp, allowed) },
    )
  }

  fun setClientIdleTerminalAllowedNow(context: Context?, fp: String, allowed: Boolean) {
    executeTrustedClientMutation(
      context = context,
      errFallback = "设置远程终端权限失败",
      onlineCall = { h -> tunnelManager.hostSetClientIdleTerminal(h, fp, allowed) },
      offlineCall = { dir -> tunnelManager.hostSetClientIdleTerminalOffline(dir, fp, allowed) },
    )
  }

  fun refreshTrustedClientsNow(context: Context) {
    val h = currentHandle()
    if (h > 0L) return
    val stateDir = resolveHostStateDirPath(context)
    tunnelManager.hostListTrustedClients(stateDir).onSuccess { action ->
      consumePendingUnpairsIfNeeded(context.applicationContext, action.pendingUnpairs, handle = 0L)
      AndroidHostCoordinator.publishState { it.copy(trustedClients = action.trustedClients) }
    }
  }

  fun refreshHostConfigNow(context: Context, hostName: String) {
    val stateDir = resolveHostStateDirPath(context)
    if (stateDir.isBlank()) return
    tunnelManager.getHostConfig(stateDir, hostName).onSuccess { cfg ->
      AndroidHostCoordinator.publishState { prev ->
        prev.copy(
          fingerprint = cfg.fingerprint.ifBlank { prev.fingerprint },
          room = cfg.room.ifBlank { prev.room },
          hostToken = cfg.token.ifBlank { prev.hostToken },
        )
      }
    }
  }

  fun saveHostConfigNow(
    context: Context,
    hostName: String,
    room: String,
    token: String,
  ): Result<com.ldq.rdp.tunnel.HostIdentityConfig> {
    val appCtx = context.applicationContext
    val stateDir = resolveHostStateDirPath(appCtx)
    if (stateDir.isBlank()) {
      return Result.failure(IllegalStateException("被控配置目录不可用"))
    }
    return tunnelManager.saveHostConfig(stateDir, hostName, room, token).onSuccess { saved ->
      AndroidHostCoordinator.publishState { prev ->
        prev.copy(
          fingerprint = saved.fingerprint.ifBlank { prev.fingerprint },
          room = saved.room,
          hostToken = saved.token,
          hostName = hostName.ifBlank { prev.hostName },
          lastError = "",
        )
      }
      if (currentHandle() > 0L && !AndroidHostCoordinator.uiState.value.hasMediaProjection) {
        if (AndroidHostStandbyService.isRunning() && AndroidHostCoordinator.shouldRemainOnlineInStandby(appCtx)) {
          stopTunnelHost(appCtx, pausedLocked = false)
          AndroidHostStandbyService.requestSync(appCtx)
        }
      }
    }
  }

  internal fun resolveHostStateDirPath(context: Context?): String {
    val cached = hostStateDirPath.trim()
    if (cached.isNotEmpty()) return cached
    return context?.let { File(it.applicationContext.filesDir, "ldq-host").absolutePath }.orEmpty()
  }

  private inline fun executeTrustedClientMutation(
    context: Context?,
    errFallback: String,
    onlineCall: (Long) -> Result<com.ldq.rdp.tunnel.HostClientActionResult>,
    offlineCall: (String) -> Result<com.ldq.rdp.tunnel.HostClientActionResult>,
  ) {
    val h = currentHandle()
    val res = if (h > 0L) {
      onlineCall(h)
    } else {
      val dir = resolveHostStateDirPath(context)
      if (dir.isBlank()) return
      offlineCall(dir)
    }
    res.onSuccess { action ->
      AndroidHostCoordinator.publishState { it.copy(trustedClients = action.trustedClients, lastError = "") }
    }.onFailure { err ->
      AndroidHostCoordinator.publishState { it.copy(lastError = err.message ?: errFallback) }
    }
  }

  fun kickControllerNow(context: Context, sessionId: String) {
    val h = currentHandle()
    if (h <= 0L) return
    tunnelManager.hostKickController(h, sessionId).onSuccess { kicked ->
      AndroidHostCoordinator.publishState { it.copy(controllers = kicked.controllers, lastError = "") }
      refreshNotificationIfNeeded(context.applicationContext, force = true)
    }.onFailure { err ->
      AndroidHostCoordinator.publishState { it.copy(lastError = err.message ?: "断开控制端失败") }
    }
  }

  fun disconnectAllControllersNow(context: Context) {
    val h = currentHandle()
    lastActiveCallerName = ""
    if (h > 0L) {
      val currentControllers = AndroidHostCoordinator.uiState.value.controllers
        .ifEmpty { tunnelManager.getHostStatus(h).getOrNull()?.controllers.orEmpty() }
      currentControllers.forEach { ctrl ->
        if (ctrl.sessionId.isNotBlank()) {
          tunnelManager.hostKickController(h, ctrl.sessionId)
        }
      }
    }
    AndroidHostCoordinator.publishState {
      it.copy(controllers = emptyList(), awaitingConsentFrom = "", streaming = false, lastError = "")
    }
    refreshNotificationIfNeeded(context.applicationContext, force = true)
  }

  fun buildHostNotification(context: Context, detailOverride: String? = null): Notification {
    val appCtx = context.applicationContext
    val nm = appCtx.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
    ensureHostNotificationChannels(nm)
    val state = AndroidHostCoordinator.uiState.value
    val isWatching = detailOverride == null && isHostWatchingActive(state)
    val openPi = createHostOpenPendingIntent(appCtx)
    val builder = NotificationCompat.Builder(appCtx, HOST_CHANNEL_ID)
      .setSmallIcon(R.drawable.ic_stat_ldq_logo)
      .setColor(LDQ_BRAND_BLUE)
      .setOngoing(true)
      .setOnlyAlertOnce(true)
      .setSilent(true)
      .setContentIntent(openPi)

    if (isWatching) {
      val watchingText = formatHostWatchingNotificationText(
        controllers = state.controllers,
        streaming = state.streaming,
        fallbackCaller = state.awaitingConsentFrom.ifBlank { lastActiveCallerName },
      )
      val disconnectPi = createHostDisconnectPendingIntent(appCtx)
      val restoreIntent = Intent(appCtx, AndroidHostNotificationReceiver::class.java).apply {
        action = AndroidHostNotificationReceiver.ACTION_RESTORE_HOST_NOTIFICATION
      }
      val restorePi = PendingIntent.getBroadcast(
        appCtx,
        1048,
        restoreIntent,
        PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
      )
      val watchingViews = createHostWatchingRemoteViews(appCtx, watchingText, disconnectPi)
      builder
        .setContentTitle(watchingText)
        .setContentText("打开被控设置")
        .setDeleteIntent(restorePi)
        .setStyle(NotificationCompat.DecoratedCustomViewStyle())
        .setCustomContentView(watchingViews)
        .setCustomBigContentView(watchingViews)
      return builder.build()
    }

    val detail = detailOverride ?: computeNotificationText(state)
    builder
      .setContentTitle(
        when {
          state.hasMediaProjection -> "LDQ远程 · 已获录屏授权"
          state.standbyPausedLocked -> "LDQ远程 · 锁屏休眠中"
          state.standbyLockedWithActiveConnections -> "LDQ远程 · 锁屏连接保活中"
          else -> "LDQ远程 · 在线"
        },
      )
      .setContentText(detail)

    if (state.hasMediaProjection) {
      val stopIntent = Intent(appCtx, AndroidHostService::class.java).apply {
        action = AndroidHostService.ACTION_STOP
      }
      val stopPi = PendingIntent.getService(
        appCtx,
        1045,
        stopIntent,
        PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
      )
      builder.addAction(0, "关闭授权", stopPi)
    } else {
      val stopStandbyIntent = Intent(appCtx, AndroidHostStandbyService::class.java).apply {
        action = AndroidHostStandbyService.ACTION_USER_STOP_STANDBY
      }
      val stopStandbyPi = PendingIntent.getService(
        appCtx,
        1046,
        stopStandbyIntent,
        PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
      )
      builder.addAction(0, "关闭在线", stopStandbyPi)
    }
    return builder.build()
  }

  fun refreshNotificationIfNeeded(context: Context, force: Boolean = false) {
    val appCtx = context.applicationContext
    var state = AndroidHostCoordinator.uiState.value
    val owner = currentNotifOwner ?: return
    val watchingActive = isHostWatchingActive(state)
    if (shouldHydrateControllersForWatchingNotification(watchingActive, state, currentHandle())) {
      state = hydrateControllersForWatchingNotification(state)
    }
    val text = if (watchingActive) {
      formatHostWatchingNotificationText(
        controllers = state.controllers,
        streaming = state.streaming,
        fallbackCaller = state.awaitingConsentFrom.ifBlank { lastActiveCallerName },
      )
    } else {
      computeNotificationText(state)
    }
    val sig = "${owner.name}|${state.hasMediaProjection}|${state.standbyPausedLocked}|${state.standbyLockedWithActiveConnections}|${state.activeServiceConnCount}|${state.streaming}|$watchingActive|$text"
    val sigChanged: Boolean
    val prevWatching: Boolean
    val prevAlertText: String
    synchronized(lock) {
      prevWatching = wasWatchingActive
      prevAlertText = lastWatchingAlertText
      wasWatchingActive = watchingActive
      lastWatchingAlertText = if (watchingActive) text else ""
      sigChanged = if (sig == lastNotifSignature) {
        false
      } else {
        lastNotifSignature = sig
        true
      }
    }
    val nm = appCtx.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
    ensureHostNotificationChannels(nm)
    updateWatchingAlertIfNeeded(
      appCtx = appCtx,
      nm = nm,
      wasWatching = prevWatching,
      nowWatching = watchingActive,
      previousText = prevAlertText,
      currentText = text,
    )
    val needRestoreFromPoll = if (!force && !sigChanged && watchingActive) {
      val notificationsEnabled = AndroidHostCoordinator.areNotificationsEnabled(appCtx)
      val channelEnabled = isHostChannelEnabled(nm)
      val activePresent = if (notificationsEnabled && channelEnabled) {
        isHostNotificationActive(nm)
      } else {
        null
      }
      shouldRefreshHostNotification(
        force = false,
        sigChanged = false,
        hasOwner = true,
        state = state,
        notificationsEnabled = notificationsEnabled,
        channelEnabled = channelEnabled,
        activeHostNotifPresent = activePresent,
      )
    } else {
      false
    }
    if (!force && !sigChanged && !needRestoreFromPoll) {
      return
    }
    if (needRestoreFromPoll) {
      Log.i(TAG, "Restoring dismissed watching notification via status poll fallback")
    }
    nm.notify(HOST_NOTIFICATION_ID, buildHostNotification(appCtx))
  }

  private fun hydrateControllersForWatchingNotification(initialState: AndroidHostUiState): AndroidHostUiState {
    val handle = currentHandle()
    if (handle <= 0L) return initialState
    val status = tunnelManager.getHostStatus(handle).getOrNull() ?: return initialState
    val firstControllerName = status.controllers.firstOrNull()?.deviceName?.trim().orEmpty()
    if (firstControllerName.isNotEmpty()) {
      lastActiveCallerName = firstControllerName
    }
    var updatedState = initialState
    AndroidHostCoordinator.publishState { prev ->
      val next = prev.copy(
        controllers = status.controllers,
        trustedClients = status.trustedClients.ifEmpty { prev.trustedClients },
      )
      updatedState = next
      next
    }
    return updatedState
  }

  private fun updateWatchingAlertIfNeeded(
    appCtx: Context,
    nm: NotificationManager,
    wasWatching: Boolean,
    nowWatching: Boolean,
    previousText: String,
    currentText: String,
  ) {
    val alertActive = if (!nowWatching || (wasWatching && currentText != previousText)) {
      isNotificationIdActive(nm, WATCHING_ALERT_NOTIFICATION_ID) == true
    } else {
      false
    }
    when (
      resolveWatchingAlertAction(
        wasWatching = wasWatching,
        nowWatching = nowWatching,
        previousText = previousText,
        currentText = currentText,
        alertNotificationCurrentlyActive = alertActive,
      )
    ) {
      WatchingAlertAction.NONE -> Unit
      WatchingAlertAction.DISMISS -> nm.cancel(WATCHING_ALERT_NOTIFICATION_ID)
      WatchingAlertAction.POPUP_ALERT -> {
        if (AndroidHostCoordinator.areNotificationsEnabled(appCtx)) {
          nm.notify(
            WATCHING_ALERT_NOTIFICATION_ID,
            buildWatchingAlertNotification(appCtx, currentText, silentUpdate = false),
          )
        }
      }
      WatchingAlertAction.UPDATE_ACTIVE_SILENTLY -> {
        if (AndroidHostCoordinator.areNotificationsEnabled(appCtx)) {
          nm.notify(
            WATCHING_ALERT_NOTIFICATION_ID,
            buildWatchingAlertNotification(appCtx, currentText, silentUpdate = true),
          )
        }
      }
    }
  }

  private fun ensureHostNotificationChannels(nm: NotificationManager) {
    if (nm.getNotificationChannel(HOST_CHANNEL_ID) == null) {
      nm.createNotificationChannel(
        NotificationChannel(
          HOST_CHANNEL_ID,
          "Android 被控端在线与共享",
          NotificationManager.IMPORTANCE_LOW,
        ).apply {
          setShowBadge(false)
          setSound(null, null)
          enableVibration(false)
        },
      )
    }
    if (nm.getNotificationChannel(WATCHING_ALERT_CHANNEL_ID) == null) {
      nm.createNotificationChannel(
        NotificationChannel(
          WATCHING_ALERT_CHANNEL_ID,
          "被控接入横幅提醒",
          NotificationManager.IMPORTANCE_HIGH,
        ).apply {
          description = "有控制端开始查看或控制本机屏幕时，伴随默认提示音弹出横幅提醒"
          setShowBadge(false)
        },
      )
    }
  }

  private fun buildWatchingAlertNotification(
    appCtx: Context,
    watchingText: String,
    silentUpdate: Boolean,
  ): Notification {
    val openPi = createHostOpenPendingIntent(appCtx)
    val disconnectPi = createHostDisconnectPendingIntent(appCtx)
    val watchingViews = createHostWatchingRemoteViews(appCtx, watchingText, disconnectPi)
    val builder = NotificationCompat.Builder(appCtx, WATCHING_ALERT_CHANNEL_ID)
      .setSmallIcon(R.drawable.ic_stat_ldq_logo)
      .setColor(LDQ_BRAND_BLUE)
      .setContentTitle(watchingText)
      .setContentText("打开被控设置")
      .setPriority(NotificationCompat.PRIORITY_HIGH)
      .setCategory(NotificationCompat.CATEGORY_STATUS)
      .setAutoCancel(true)
      .setOnlyAlertOnce(true)
      .setTimeoutAfter(WATCHING_ALERT_TIMEOUT_MS)
      .setContentIntent(openPi)
      .setStyle(NotificationCompat.DecoratedCustomViewStyle())
      .setCustomContentView(watchingViews)
      .setCustomBigContentView(watchingViews)
    if (silentUpdate) {
      builder.setSilent(true)
    } else {
      builder.setDefaults(NotificationCompat.DEFAULT_SOUND)
    }
    return builder.build()
  }

  private fun dismissWatchingAlertNotification(context: Context) {
    val nm = context.applicationContext.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
    nm.cancel(WATCHING_ALERT_NOTIFICATION_ID)
  }

  private fun createHostOpenPendingIntent(appCtx: Context): PendingIntent {
    val openIntent = Intent(appCtx, MainActivity::class.java).apply {
      putExtra(MainActivity.EXTRA_OPEN_ANDROID_HOST, true)
      addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP)
    }
    return PendingIntent.getActivity(
      appCtx,
      1043,
      openIntent,
      PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
    )
  }

  private fun createHostDisconnectPendingIntent(appCtx: Context): PendingIntent {
    val disconnectIntent = Intent(appCtx, AndroidHostNotificationReceiver::class.java).apply {
      action = AndroidHostNotificationReceiver.ACTION_DISCONNECT_ACTIVE_CONTROLLERS
    }
    return PendingIntent.getBroadcast(
      appCtx,
      1047,
      disconnectIntent,
      PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
    )
  }

  private fun createHostWatchingRemoteViews(
    appCtx: Context,
    watchingText: String,
    disconnectPi: PendingIntent,
  ): RemoteViews = RemoteViews(appCtx.packageName, R.layout.notif_host_watching).apply {
    setTextViewText(R.id.notif_watching_text, watchingText)
    setOnClickPendingIntent(R.id.notif_disconnect_btn, disconnectPi)
  }

  fun restoreWatchingNotificationAfterDismiss(
    context: Context,
    onComplete: () -> Unit = {},
  ) {
    val appCtx = context.applicationContext
    scope.launch {
      try {
        delay(WATCHING_NOTIFICATION_RESTORE_DELAY_MS)
        val ownerPresent = currentNotifOwner != null
        val state = AndroidHostCoordinator.uiState.value
        val nm = appCtx.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        val notificationsEnabled = AndroidHostCoordinator.areNotificationsEnabled(appCtx)
        val channelEnabled = isHostChannelEnabled(nm)
        val activePresent = if (ownerPresent && notificationsEnabled && channelEnabled) {
          isHostNotificationActive(nm)
        } else {
          null
        }
        if (
          shouldRestoreDismissedWatchingNotification(
            hasOwner = ownerPresent,
            state = state,
            notificationsEnabled = notificationsEnabled,
            channelEnabled = channelEnabled,
            activeHostNotifPresent = activePresent,
          )
        ) {
          Log.i(TAG, "Restoring dismissed watching notification via deleteIntent")
          refreshNotificationIfNeeded(appCtx, force = true)
        }
      } catch (t: Throwable) {
        Log.w(TAG, "Failed to restore dismissed watching notification: ${t.message}")
      } finally {
        onComplete()
      }
    }
  }

  private fun isHostNotificationActive(nm: NotificationManager): Boolean? =
    isNotificationIdActive(nm, HOST_NOTIFICATION_ID)

  private fun isNotificationIdActive(nm: NotificationManager, notifId: Int): Boolean? =
    runCatching {
      nm.activeNotifications.any { it.id == notifId }
    }.getOrNull()

  private fun isHostChannelEnabled(nm: NotificationManager): Boolean =
    runCatching {
      val channel = nm.getNotificationChannel(HOST_CHANNEL_ID) ?: return true
      channel.importance != NotificationManager.IMPORTANCE_NONE
    }.getOrDefault(true)

  private fun computeNotificationText(state: AndroidHostUiState): String {
    val modeLabel = when {
      state.accessibilityNeedsRestart && state.configuredMode == AndroidHostMode.REMOTE_CONTROL -> "仅共享(无障碍失效)"
      else -> state.effectiveMode.label
    }
    return when {
      state.hasMediaProjection -> "[$modeLabel] 已提前授权录屏 · 下次连接免弹窗"
      state.standbyPausedLocked -> "已锁屏暂停在线（解锁自动恢复）"
      state.standbyLockedWithActiveConnections -> {
        val connCount = maxOf(state.activeServiceConnCount, state.controllers.size, 1)
        "锁屏保活中 · ${connCount} 个活跃连接（断开后自动休眠）"
      }
      else -> "[$modeLabel] 亮屏在线中 · 收到连接时将请求录屏授权"
    }
  }

  private val consumedPairKeys = HashSet<String>()

  private fun consumeBidirectionalPairingIfNeeded(
    appCtx: Context,
    pairing: com.ldq.rdp.tunnel.HostPairingStatus?,
  ) {
    if (pairing == null || !pairing.consumed) return
    val peerHost = pairing.pairedPeerHost ?: return
    val key = "${peerHost.hostFingerprint.uppercase()}|${pairing.pairedPeerClientFingerprint.uppercase()}|${pairing.expiresAtUnixMs}"
    val firstSeen = synchronized(consumedPairKeys) { consumedPairKeys.add(key) }
    if (!firstSeen) return
    runCatching {
      val repo = ProfileRepository(appCtx)
      repo.upsertFromBidirectionalPeer(peerHost, pairing.pairedPeerClientFingerprint)
      val hostFpNorm = peerHost.hostFingerprint.trim()
      val updated = repo.loadProfiles().firstOrNull {
        it.peerCertFingerprint.equals(hostFpNorm, ignoreCase = true)
      }
      if (updated != null && !pairing.pairedPeerAllowControl) {
        val fp = repo.readCachedClientFingerprint()
        val cached = repo.loadCachedHostStatuses(setOf(updated.id), fp).toMutableMap()
        val cur = cached[updated.id] ?: com.ldq.rdp.tunnel.HostProbeStatus(profileId = updated.id)
        cached[updated.id] = cur.copy(
          hostOs = peerHost.hostOs,
          screenWidth = peerHost.screenWidth,
          screenHeight = peerHost.screenHeight,
          wallpaperHash = peerHost.wallpaperHash.ifBlank { cur.wallpaperHash },
          controlDenied = true,
          idleAccessDenied = true,
        )
        repo.saveCachedHostStatuses(cached, fp)
      }
      AndroidHostCoordinator.notifyProfilesUpdated()
    }
  }

  private fun consumePendingUnpairsIfNeeded(
    appCtx: Context,
    pendingUnpairs: List<HostPendingUnpair>,
    handle: Long,
  ) {
    if (pendingUnpairs.isEmpty()) return
    runCatching {
      val repo = ProfileRepository(appCtx)
      val ackFps = linkedSetOf<String>()
      var maxUnpairedAtMs = 0L
      val removedProfiles = mutableListOf<com.ldq.rdp.model.ConnectionProfile>()
      for (item in pendingUnpairs) {
        val cliFp = item.clientFingerprint.trim().uppercase()
        if (cliFp.isNotEmpty()) {
          ackFps.add(cliFp)
        }
        if (item.unpairedAtMs > maxUnpairedAtMs) {
          maxUnpairedAtMs = item.unpairedAtMs
        }
        val removed = repo.removeProfilesByPeerFingerprints(
          peerClientFp = item.clientFingerprint,
          peerHostFp = item.hostFingerprint,
          unpairedAtMs = item.unpairedAtMs,
        )
        removedProfiles.addAll(removed)
      }
      val distinctRemoved = removedProfiles.distinctBy { it.id }
      if (distinctRemoved.isNotEmpty()) {
        Handler(Looper.getMainLooper()).post {
          for (p in distinctRemoved) {
            runCatching { RemoteSessionCoordinator.disconnectAndClose(appCtx, p.id) }
          }
        }
      }
      if (ackFps.isNotEmpty()) {
        val stateDir = resolveHostStateDirPath(appCtx)
        tunnelManager.hostAckPendingUnpairs(
          handle = handle,
          stateDir = stateDir,
          fingerprints = ackFps.toList(),
          maxUnpairedAtMs = maxUnpairedAtMs,
        )
      }
      if (distinctRemoved.isNotEmpty()) {
        AndroidHostCoordinator.notifyProfilesUpdated()
        AndroidHostCoordinator.emitPeerUnpaired(
          distinctRemoved.map { it.name.ifBlank { "已配对设备" } },
        )
      }
    }.onFailure {
      Log.w(TAG, "consumePendingUnpairs failed: ${it.message}")
    }
  }

  internal fun hasActiveServiceConnections(context: Context): Boolean {
    val handle = currentHandle()
    if (handle <= 0L) return false
    val appCtx = context.applicationContext
    val st = tunnelManager.getHostStatus(handle).getOrNull()
    if (st != null) {
      applyHostStatusSnapshot(appCtx, handle, st, refreshNotification = false)
      return st.activeServiceConnCount > 0 || st.controllers.isNotEmpty()
    }
    val cur = AndroidHostCoordinator.uiState.value
    return cur.activeServiceConnCount > 0 || cur.controllers.isNotEmpty()
  }

  private fun consumePeerPunchStrengthsIfNeeded(
    appCtx: Context,
    clients: List<com.ldq.rdp.tunnel.HostTrustedClient>,
  ) {
    val candidates = clients.filter {
      it.punchStrengthUpdatedAtMs > 0L && it.punchStrength.isNotBlank()
    }
    if (candidates.isEmpty()) return
    val repo by lazy { ProfileRepository(appCtx) }
    for (tc in candidates) {
      val key = tc.fingerprint.trim().uppercase()
      if (key.length != 64) continue
      val prev = lastSyncedPunchTsByFp[key] ?: 0L
      if (tc.punchStrengthUpdatedAtMs <= prev) continue
      lastSyncedPunchTsByFp[key] = tc.punchStrengthUpdatedAtMs
      runCatching {
        repo.applySyncedPunchStrengthByPeer(
          peerClientFp = tc.fingerprint,
          peerHostFp = tc.peerHostFingerprint,
          strengthWire = tc.punchStrength,
          updatedAtMs = tc.punchStrengthUpdatedAtMs,
        )
      }.onFailure {
        lastSyncedPunchTsByFp.remove(key, tc.punchStrengthUpdatedAtMs)
        Log.w(TAG, "consumePeerPunchStrengths failed: ${it.message}")
      }
    }
  }

  private fun applyHostStatusSnapshot(
    appCtx: Context,
    handle: Long,
    st: com.ldq.rdp.tunnel.HostStatusSnapshot,
    refreshNotification: Boolean = true,
  ) {
    consumeBidirectionalPairingIfNeeded(appCtx, st.pairing)
    consumePendingUnpairsIfNeeded(appCtx, st.pendingUnpairs, handle)
    consumePeerPunchStrengthsIfNeeded(appCtx, st.trustedClients)
    val firstControllerName = st.controllers.firstOrNull()?.deviceName?.trim().orEmpty()
    if (firstControllerName.isNotEmpty()) {
      lastActiveCallerName = firstControllerName
    } else if (st.controllers.isEmpty() && !AndroidHostCoordinator.uiState.value.streaming) {
      lastActiveCallerName = ""
    }
    AndroidHostCoordinator.publishState { prev ->
      prev.copy(
        running = st.running,
        room = st.room.ifBlank { prev.room },
        hostName = st.hostName.ifBlank { prev.hostName },
        fingerprint = st.fingerprint.ifBlank { prev.fingerprint },
        localPort = if (st.localPort > 0) st.localPort else prev.localPort,
        localPort6 = if (st.localPort6 > 0) st.localPort6 else prev.localPort6,
        lanPairPort = if (st.lanPairPort > 0) st.lanPairPort else prev.lanPairPort,
        controllers = st.controllers,
        activeServiceConnCount = st.activeServiceConnCount,
        pairing = st.pairing,
        trustedClients = st.trustedClients,
      )
    }
    if (refreshNotification) {
      refreshNotificationIfNeeded(appCtx)
    }
  }

  private fun startStatusPollingLoop(appCtx: Context, handle: Long) {
    statusPollJob?.cancel()
    statusPollJob = scope.launch {
      while (isActive && currentHandle() == handle) {
        val statusRes = tunnelManager.getHostStatus(handle)
        statusRes.onSuccess { st ->
          applyHostStatusSnapshot(appCtx, handle, st, refreshNotification = true)
          val latestState = AndroidHostCoordinator.uiState.value
          val hasActiveNow = st.activeServiceConnCount > 0 || st.controllers.isNotEmpty()
          if (
            AndroidHostStandbyService.isRunning() &&
            !AndroidHostStandbyService.isScreenUnlockedAndInteractive(appCtx) &&
            hasActiveNow != latestState.standbyLockedWithActiveConnections
          ) {
            AndroidHostStandbyService.requestSync(appCtx)
          }
        }
        val state = AndroidHostCoordinator.uiState.value
        val fastPoll = uiVisible ||
          state.streaming ||
          state.hasMediaProjection ||
          state.activeServiceConnCount > 0 ||
          state.pairing?.active == true ||
          state.controllers.isNotEmpty() ||
          state.awaitingConsentFrom.isNotBlank()
        val intervalMs = if (fastPoll) ACTIVE_POLL_INTERVAL_MS else IDLE_STANDBY_POLL_INTERVAL_MS
        val stepMs = 400L
        var waited = 0L
        while (waited < intervalMs && isActive && currentHandle() == handle) {
          if (pollWakeSignal.compareAndSet(true, false)) {
            break
          }
          delay(stepMs)
          waited += stepMs
        }
      }
    }
  }

  private fun startConsentPollingLoop(appCtx: Context, handle: Long) {
    consentPollJob?.cancel()
    consentPollJob = scope.launch {
      Log.i(TAG, "Consent poll loop started handle=$handle")
      while (isActive && currentHandle() == handle) {
        val res = tunnelManager.pollHostStreamRequest(handle, timeoutMs = 1500)
        val ev = res.getOrNull()
        if (ev != null) {
          handleConsentEvent(appCtx, handle, ev)
        } else if (res.isFailure) {
          Log.w(TAG, "Consent poll error handle=$handle: ${res.exceptionOrNull()?.message}")
          delay(350L)
        }
      }
      Log.i(TAG, "Consent poll loop exited handle=$handle currentHostHandle=${currentHandle()} active=$isActive")
    }
  }

  private fun handleConsentEvent(appCtx: Context, handle: Long, ev: HostStreamConsentEvent) {
    Log.i(TAG, "Consent event handle=$handle type=${ev.type} reqId=${ev.reqId} reason=${ev.reason} caller=${ev.clientName}")
    when (ev.type) {
      "request" -> {
        if (!AndroidHostStandbyService.isScreenUnlockedAndInteractive(appCtx)) {
          Log.i(TAG, "Rejecting incoming stream consent reqId=${ev.reqId} because screen is locked")
          tunnelManager.respondHostStreamRequest(
            handle = handle,
            reqId = ev.reqId,
            accept = false,
            reason = "host_locked",
          )
          return
        }
        lifecycleCore.setActiveConsentRequest(ev.reqId)
        val caller = ev.clientName.ifBlank { "已配对控制端" }
        lastActiveCallerName = caller
        AndroidHostCoordinator.publishState { it.copy(awaitingConsentFrom = caller) }
        showConsentPromptNotification(appCtx, ev.reqId, caller)
        AndroidHostProjectionPromptActivity.launch(appCtx, ev.reqId, caller)
      }
      "cancelled" -> {
        dismissConsentNotification(appCtx)
        if (lifecycleCore.clearConsentRequestIfMatching(ev.reqId, clearAll = ev.reqId == 0L)) {
          AndroidHostCoordinator.publishState { it.copy(awaitingConsentFrom = "") }
        }
        if (ev.reqId > 0L) {
          lastCancelledConsentReqId = ev.reqId
          AndroidHostCoordinator.notifyConsentCancelled(ev.reqId)
        }
      }
    }
  }

  private fun showConsentPromptNotification(appCtx: Context, reqId: Long, callerName: String) {
    val nm = appCtx.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
    if (nm.getNotificationChannel(CONSENT_CHANNEL_ID) == null) {
      nm.createNotificationChannel(
        NotificationChannel(
          CONSENT_CHANNEL_ID,
          "远控录屏确认提醒",
          NotificationManager.IMPORTANCE_HIGH,
        ).apply {
          description = "控制端请求接入本机屏幕时提醒确认系统录屏授权"
        },
      )
    }
    val openPromptIntent = AndroidHostProjectionPromptActivity.createLaunchIntent(appCtx, reqId, callerName)
    val openPi = PendingIntent.getActivity(
      appCtx,
      1044,
      openPromptIntent,
      PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
    )
    val notif = NotificationCompat.Builder(appCtx, CONSENT_CHANNEL_ID)
      .setSmallIcon(R.drawable.ic_stat_ldq_logo)
      .setColor(LDQ_BRAND_BLUE)
      .setContentTitle("$callerName 请求查看本机屏幕")
      .setContentText("点击弹出系统屏幕共享授权窗口")
      .setPriority(NotificationCompat.PRIORITY_HIGH)
      .setCategory(NotificationCompat.CATEGORY_CALL)
      .setAutoCancel(true)
      .setTimeoutAfter(45_000L)
      .setContentIntent(openPi)
      .build()
    nm.notify(CONSENT_NOTIFICATION_ID, notif)
  }

  fun dismissConsentNotification(context: Context) {
    val nm = context.applicationContext.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
    nm.cancel(CONSENT_NOTIFICATION_ID)
  }

  fun triggerStatusRefreshNow() {
    pollWakeSignal.set(true)
  }

  private fun triggerImmediateStatusRefresh() {
    pollWakeSignal.set(true)
  }

  private fun resolveSelectedHostRelays(appCtx: Context, poolIds: List<String>): List<RelayServerEntry> {
    if (poolIds.isEmpty()) return emptyList()
    val poolState = ProfileRepository(appCtx).loadRelayPoolState()
    return com.ldq.rdp.model.expandRelayPoolIds(poolState.entries, poolIds)
  }

  fun hotUpdateRelayServersAsync(
    context: Context,
    poolIds: List<String>,
    onFallbackRestart: (() -> Unit)? = null,
  ) {
    val appCtx = context.applicationContext
    val handle = currentHandle()
    if (handle <= 0L) return
    scope.launch {
      val relays = runCatching { resolveSelectedHostRelays(appCtx, poolIds) }.getOrDefault(emptyList())
      if (relays.isEmpty()) {
        onFallbackRestart?.invoke()
        return@launch
      }
      val curHandle = currentHandle()
      if (curHandle <= 0L) return@launch
      val res = tunnelManager.hostUpdateRelayServers(curHandle, relays)
      res.onSuccess { changed ->
        if (changed) {
          Log.i(TAG, "Hot-updated Android host relay servers without dropping active sessions (count=${relays.size})")
        }
      }.onFailure { err ->
        Log.w(TAG, "Hot-update Android host relay servers failed: ${err.message}", err)
        onFallbackRestart?.invoke()
      }
    }
  }

  private fun registerWallpaperObserverLocked(appCtx: Context) {
    unregisterWallpaperObserverLocked(appCtx)
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O_MR1) {
      val wm = runCatching { WallpaperManager.getInstance(appCtx) }.getOrNull() ?: return
      val listener = WallpaperManager.OnColorsChangedListener { _, which ->
        if ((which and WallpaperManager.FLAG_SYSTEM) != 0) {
          scheduleWallpaperRefresh(appCtx, debounceMs = 500L)
        }
      }
      wallpaperColorsListener = listener
      runCatching { wm.addOnColorsChangedListener(listener, mainHandler) }
      return
    }
    @Suppress("DEPRECATION")
    val receiver = object : BroadcastReceiver() {
      override fun onReceive(context: Context?, intent: Intent?) {
        scheduleWallpaperRefresh(appCtx, debounceMs = 500L)
      }
    }
    wallpaperChangedReceiver = receiver
    @Suppress("DEPRECATION")
    runCatching {
      appCtx.registerReceiver(receiver, IntentFilter(Intent.ACTION_WALLPAPER_CHANGED))
    }
  }

  private fun unregisterWallpaperObserverLocked(appCtx: Context) {
    wallpaperColorsListener?.let { listener ->
      if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O_MR1) {
        runCatching {
          WallpaperManager.getInstance(appCtx).removeOnColorsChangedListener(listener)
        }
      }
    }
    wallpaperColorsListener = null
    wallpaperChangedReceiver?.let { receiver ->
      runCatching { appCtx.unregisterReceiver(receiver) }
    }
    wallpaperChangedReceiver = null
  }
}

internal fun shouldHydrateControllersForWatchingNotification(
  watchingActive: Boolean,
  state: AndroidHostUiState,
  handle: Long,
): Boolean = watchingActive && state.controllers.isEmpty() && handle > 0L

internal fun isHostWatchingActive(state: AndroidHostUiState): Boolean =
  state.controllers.isNotEmpty() || state.streaming

internal enum class WatchingAlertAction {
  NONE,
  POPUP_ALERT,
  UPDATE_ACTIVE_SILENTLY,
  DISMISS,
}

internal fun resolveWatchingAlertAction(
  wasWatching: Boolean,
  nowWatching: Boolean,
  previousText: String,
  currentText: String,
  alertNotificationCurrentlyActive: Boolean,
): WatchingAlertAction = when {
  !nowWatching -> if (wasWatching || alertNotificationCurrentlyActive) {
    WatchingAlertAction.DISMISS
  } else {
    WatchingAlertAction.NONE
  }
  !wasWatching -> WatchingAlertAction.POPUP_ALERT
  currentText != previousText && alertNotificationCurrentlyActive -> WatchingAlertAction.UPDATE_ACTIVE_SILENTLY
  else -> WatchingAlertAction.NONE
}

internal fun shouldRestoreDismissedWatchingNotification(
  hasOwner: Boolean,
  state: AndroidHostUiState,
  notificationsEnabled: Boolean,
  channelEnabled: Boolean,
  activeHostNotifPresent: Boolean?,
): Boolean {
  if (!hasOwner || !notificationsEnabled || !channelEnabled) return false
  if (!isHostWatchingActive(state)) return false
  return activeHostNotifPresent != true
}

internal fun shouldRefreshHostNotification(
  force: Boolean,
  sigChanged: Boolean,
  hasOwner: Boolean,
  state: AndroidHostUiState,
  notificationsEnabled: Boolean,
  channelEnabled: Boolean,
  activeHostNotifPresent: Boolean?,
): Boolean {
  if (!hasOwner) return false
  if (force || sigChanged) return true
  return notificationsEnabled &&
    channelEnabled &&
    isHostWatchingActive(state) &&
    activeHostNotifPresent == false
}

internal fun formatHostWatchingNotificationText(
  controllers: List<RemoteControllerInfo>,
  streaming: Boolean,
  fallbackCaller: String = "",
): String {
  val names = controllers
    .map { it.deviceName.trim() }
    .filter { it.isNotEmpty() }
    .distinct()
  if (names.isNotEmpty()) {
    return "${names.joinToString("、")} 正在查看本机屏幕"
  }
  val caller = fallbackCaller.trim()
  if (caller.isNotEmpty()) {
    return "$caller 正在查看本机屏幕"
  }
  return if (streaming || controllers.isNotEmpty()) {
    "控制端 正在查看本机屏幕"
  } else {
    "正在查看本机屏幕"
  }
}
