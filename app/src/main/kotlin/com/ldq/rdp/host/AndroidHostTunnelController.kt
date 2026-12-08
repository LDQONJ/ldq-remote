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
import androidx.core.app.NotificationCompat
import com.ldq.rdp.R
import com.ldq.rdp.data.ProfileRepository
import com.ldq.rdp.model.DeviceDisplayResolver
import com.ldq.rdp.model.RelayServerEntry
import com.ldq.rdp.tunnel.HostStartConfig
import com.ldq.rdp.tunnel.HostStreamConsentEvent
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
  private const val STANDBY_HEARTBEAT_INTERVAL_SEC = 25
  private const val ACTIVE_HEARTBEAT_INTERVAL_SEC = 12
  private const val ACTIVE_POLL_INTERVAL_MS = 1200L
  private const val IDLE_STANDBY_POLL_INTERVAL_MS = 15_000L

  private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
  private val mainHandler = Handler(Looper.getMainLooper())
  private val tunnelManager = TunnelClientManager()
  private val lock = Any()
  private val lifecycleLock = Any()

  @Volatile private var hostHandle: Long = 0L
  @Volatile private var hostStateDirPath: String = ""
  @Volatile private var uiVisible: Boolean = false
  @Volatile private var activeConsentReqId: Long = 0L
  @Volatile private var lastNotifSignature: String = ""
  @Volatile private var currentNotifOwner: NotificationOwner? = null

  private var statusPollJob: Job? = null
  private var consentPollJob: Job? = null
  private var wallpaperRefreshJob: Job? = null
  private var wallpaperColorsListener: WallpaperManager.OnColorsChangedListener? = null
  private var wallpaperChangedReceiver: BroadcastReceiver? = null
  private val pollWakeSignal = AtomicBoolean(false)
  @Volatile var lastCancelledConsentReqId: Long = 0L
    private set

  fun isConsentRequestPending(reqId: Long): Boolean = reqId > 0L && activeConsentReqId == reqId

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

  fun currentHandle(): Long = hostHandle

  fun setNotificationOwner(owner: NotificationOwner?) {
    synchronized(lock) {
      currentNotifOwner = owner
      lastNotifSignature = ""
    }
  }

  fun startOrAttachStandby(context: Context): Boolean = synchronized(lifecycleLock) {
    val appCtx = context.applicationContext
    val settings = AndroidHostCoordinator.settings.value
    synchronized(lock) {
      if (hostHandle > 0L) {
        AndroidHostCoordinator.publishState {
          it.copy(running = true, standbyActive = true, standbyPausedLocked = false)
        }
        return@synchronized true
      }
    }
    val (dispW, dispH) = DeviceDisplayResolver.detectRawPhysicalResolution(appCtx)
    return@synchronized startTunnelHostLockedSafe(
      appCtx = appCtx,
      settings = settings,
      streamTargetAddr = "pending",
      streamAuthToken = "",
      onDemandStream = true,
      dispW = dispW,
      dispH = dispH,
      markStandbyActive = true,
    )
  }

  fun attachMediaProjection(
    context: Context,
    streamTargetAddr: String,
    streamAuthToken: String,
    consentReqId: Long,
    dispW: Int,
    dispH: Int,
  ): Boolean = synchronized(lifecycleLock) {
    val appCtx = context.applicationContext
    val settings = AndroidHostCoordinator.settings.value
    dismissConsentNotification(appCtx)
    val existingHandle = hostHandle
    if (existingHandle > 0L) {
      activeConsentReqId = 0L
      AndroidHostCoordinator.publishState { it.copy(awaitingConsentFrom = "") }
      if (consentReqId > 0L) {
        val responded = tunnelManager.respondHostStreamRequest(
          handle = existingHandle,
          reqId = consentReqId,
          accept = true,
          streamTargetAddr = streamTargetAddr,
          streamAuthToken = streamAuthToken,
        ).getOrDefault(false)
        if (!responded) {
          tunnelManager.hostSetStreamTarget(existingHandle, streamTargetAddr, streamAuthToken)
        }
      } else {
        tunnelManager.hostSetStreamTarget(existingHandle, streamTargetAddr, streamAuthToken)
      }
      if (dispW > 0 && dispH > 0) {
        tunnelManager.hostUpdateScreenSize(existingHandle, dispW, dispH)
      }
      AndroidHostCoordinator.publishState {
        it.copy(
          running = true,
          starting = false,
          hasMediaProjection = true,
          standbyPausedLocked = false,
          lastError = "",
        )
      }
      refreshNotificationIfNeeded(appCtx, force = true)
      triggerImmediateStatusRefresh()
      return@synchronized true
    }

    return@synchronized startTunnelHostLockedSafe(
      appCtx = appCtx,
      settings = settings,
      streamTargetAddr = streamTargetAddr,
      streamAuthToken = streamAuthToken,
      onDemandStream = true,
      dispW = dispW,
      dispH = dispH,
      markStandbyActive = AndroidHostStandbyService.isRunning(),
    )
  }

  fun detachMediaProjection(context: Context, keepStandbyOnline: Boolean) = synchronized(lifecycleLock) {
    val appCtx = context.applicationContext
    if (keepStandbyOnline) {
      val h = hostHandle
      if (h > 0L) {
        tunnelManager.hostSetStreamTarget(h, "pending", "")
      }
      AndroidHostCoordinator.publishState {
        it.copy(
          hasMediaProjection = false,
          streaming = false,
          audioCapturing = false,
          videoCodecLabel = "",
          streamWidth = 0,
          streamHeight = 0,
          streamFps = 0,
          awaitingConsentFrom = "",
          standbyActive = true,
          running = h > 0L,
        )
      }
      refreshNotificationIfNeeded(appCtx, force = true)
      triggerImmediateStatusRefresh()
    } else {
      stopTunnelHost(appCtx, pausedLocked = false)
    }
  }

  fun stopForScreenLock(context: Context) {
    stopTunnelHost(context.applicationContext, pausedLocked = true)
  }

  fun stopTunnelHost(context: Context, pausedLocked: Boolean = false) = synchronized(lifecycleLock) {
    val appCtx = context.applicationContext
    val handleToStop: Long
    synchronized(lock) {
      statusPollJob?.cancel()
      statusPollJob = null
      consentPollJob?.cancel()
      consentPollJob = null
      wallpaperRefreshJob?.cancel()
      wallpaperRefreshJob = null
      unregisterWallpaperObserverLocked(appCtx)
      handleToStop = hostHandle
      hostHandle = 0L
      activeConsentReqId = 0L
      lastNotifSignature = ""
    }
    dismissConsentNotification(appCtx)
    if (handleToStop > 0L) {
      runCatching { tunnelManager.stopHost(handleToStop) }
    }
    AndroidHostCoordinator.publishState {
      it.copy(
        running = false,
        starting = false,
        streaming = false,
        audioCapturing = false,
        hasMediaProjection = false,
        standbyPausedLocked = pausedLocked,
        awaitingConsentFrom = "",
        controllers = emptyList(),
        pairing = null,
      )
    }
    if (pausedLocked) {
      refreshNotificationIfNeeded(appCtx, force = true)
    }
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
    if (activeConsentReqId == reqId) {
      activeConsentReqId = 0L
    }
    AndroidHostCoordinator.publishState { it.copy(awaitingConsentFrom = "") }
    val h = hostHandle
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
    val h = hostHandle
    if (h > 0L && width > 0 && height > 0) {
      tunnelManager.hostUpdateScreenSize(h, width, height)
    }
  }

  fun scheduleWallpaperRefresh(context: Context, debounceMs: Long) {
    val dirPath = hostStateDirPath
    if (dirPath.isBlank() || hostHandle <= 0L) return
    val appCtx = context.applicationContext
    wallpaperRefreshJob?.cancel()
    wallpaperRefreshJob = scope.launch {
      if (debounceMs > 0L) {
        delay(debounceMs)
      }
      val h = hostHandle
      if (h <= 0L) return@launch
      val outcome = runCatching {
        AndroidHostWallpaperProvider.captureAndPersist(appCtx, File(dirPath))
      }.getOrNull()
      if (
        outcome == AndroidHostWallpaperProvider.CaptureOutcome.UPDATED ||
        outcome == AndroidHostWallpaperProvider.CaptureOutcome.PERMISSION_DENIED
      ) {
        if (hostHandle == h) {
          runCatching { tunnelManager.hostInvalidateWallpaper(h) }
        }
      }
    }
  }

  fun startPairingNow() {
    val h = hostHandle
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
    val h = hostHandle
    if (h <= 0L) return
    tunnelManager.hostCancelPairing(h).onSuccess { pairing ->
      AndroidHostCoordinator.publishState { it.copy(pairing = pairing) }
    }
  }

  fun unpinTrustedClientNow(context: Context?, fp: String) {
    executeTrustedClientMutation(
      context = context,
      errFallback = "移除授权设备失败",
      onlineCall = { h -> tunnelManager.hostUnpinClient(h, fp) },
      offlineCall = { dir -> tunnelManager.hostUnpinClientOffline(dir, fp) },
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

  fun refreshTrustedClientsNow(context: Context) {
    val h = hostHandle
    if (h > 0L) return
    val stateDir = resolveHostStateDirPath(context)
    tunnelManager.hostListTrustedClients(stateDir).onSuccess { action ->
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
      if (hostHandle > 0L && !AndroidHostCoordinator.uiState.value.hasMediaProjection) {
        if (AndroidHostStandbyService.isRunning() && AndroidHostCoordinator.shouldRemainOnlineInStandby(appCtx)) {
          stopTunnelHost(appCtx, pausedLocked = false)
          AndroidHostStandbyService.requestSync(appCtx)
        }
      }
    }
  }

  private fun resolveHostStateDirPath(context: Context?): String {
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
    val h = hostHandle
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
    val h = hostHandle
    if (h <= 0L) return
    tunnelManager.hostKickController(h, sessionId).onSuccess { kicked ->
      AndroidHostCoordinator.publishState { it.copy(controllers = kicked.controllers, lastError = "") }
      refreshNotificationIfNeeded(context.applicationContext, force = true)
    }.onFailure { err ->
      AndroidHostCoordinator.publishState { it.copy(lastError = err.message ?: "断开控制端失败") }
    }
  }

  fun buildHostNotification(context: Context, detailOverride: String? = null): Notification {
    val appCtx = context.applicationContext
    val nm = appCtx.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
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
    val state = AndroidHostCoordinator.uiState.value
    val detail = detailOverride ?: computeNotificationText(state)
    val openIntent = Intent(appCtx, MainActivity::class.java).apply {
      putExtra(MainActivity.EXTRA_OPEN_ANDROID_HOST, true)
      addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP)
    }
    val openPi = PendingIntent.getActivity(
      appCtx,
      1043,
      openIntent,
      PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
    )
    val builder = NotificationCompat.Builder(appCtx, HOST_CHANNEL_ID)
      .setSmallIcon(R.drawable.ic_launcher_foreground)
      .setContentTitle(
        when {
          state.hasMediaProjection -> "LDQ 远程 · 屏幕共享已就绪"
          state.standbyPausedLocked -> "LDQ 远程 · 锁屏休眠中"
          else -> "LDQ 远程 · 在线待机中"
        },
      )
      .setContentText(detail)
      .setOngoing(true)
      .setOnlyAlertOnce(true)
      .setSilent(true)
      .setContentIntent(openPi)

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
      builder.addAction(0, "停止共享", stopPi)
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
      builder.addAction(0, "下线待机", stopStandbyPi)
    }
    return builder.build()
  }

  fun refreshNotificationIfNeeded(context: Context, force: Boolean = false) {
    val appCtx = context.applicationContext
    val state = AndroidHostCoordinator.uiState.value
    val owner = currentNotifOwner ?: return
    val text = computeNotificationText(state)
    val sig = "${owner.name}|${state.hasMediaProjection}|${state.standbyPausedLocked}|${state.streaming}|$text"
    synchronized(lock) {
      if (!force && sig == lastNotifSignature) {
        return
      }
      lastNotifSignature = sig
    }
    val nm = appCtx.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
    nm.notify(HOST_NOTIFICATION_ID, buildHostNotification(appCtx, text))
  }

  private fun computeNotificationText(state: AndroidHostUiState): String {
    val modeLabel = when {
      state.accessibilityNeedsRestart && state.configuredMode == AndroidHostMode.REMOTE_CONTROL -> "仅共享(无障碍掉线)"
      else -> state.effectiveMode.label
    }
    return when {
      state.controllers.isNotEmpty() -> {
        val names = state.controllers.joinToString("、") { it.deviceName.ifBlank { "未知控制端" } }
        "[$modeLabel] 已连接：$names"
      }
      state.streaming -> "[$modeLabel] 正在共享本机屏幕"
      state.hasMediaProjection -> "[$modeLabel] 共享待机中 · 下次重连免弹窗"
      state.standbyPausedLocked -> "已锁屏暂停在线（解锁自动恢复）"
      else -> "[$modeLabel] 轻待机在线 · 连入时再申请录屏"
    }
  }

  private fun startTunnelHostLockedSafe(
    appCtx: Context,
    settings: AndroidHostSettings,
    streamTargetAddr: String,
    streamAuthToken: String,
    onDemandStream: Boolean,
    dispW: Int,
    dispH: Int,
    markStandbyActive: Boolean,
  ): Boolean {
    val hostStateDirFile = File(appCtx.filesDir, "ldq-host")
    val stateDir = hostStateDirFile.absolutePath
    val clientIdDir = File(appCtx.filesDir, "ldq-tunnel").absolutePath
    hostStateDirPath = stateDir
    runCatching { AndroidHostWallpaperProvider.captureAndPersist(appCtx, hostStateDirFile) }
    val selectedRelays = resolveSelectedHostRelays(appCtx, settings.relayPoolIds)
    val res = tunnelManager.startHost(
      HostStartConfig(
        stateDir = stateDir,
        hostName = settings.deviceName,
        relayServers = selectedRelays,
        streamTargetAddr = streamTargetAddr,
        streamAuthToken = streamAuthToken,
        lanPairPort = 0,
        screenWidth = dispW,
        screenHeight = dispH,
        onDemandStream = onDemandStream,
        registerIntervalSec = ACTIVE_HEARTBEAT_INTERVAL_SEC,
        standbyRegisterIntervalSec = STANDBY_HEARTBEAT_INTERVAL_SEC,
        clientIdentityDir = clientIdDir,
      ),
    )
    return res.fold(
      onSuccess = { started ->
        synchronized(lock) {
          hostHandle = started.handle
          registerWallpaperObserverLocked(appCtx)
        }
        AndroidHostCoordinator.publishState {
          it.copy(
            running = true,
            starting = false,
            standbyActive = markStandbyActive,
            standbyPausedLocked = false,
            hasMediaProjection = streamTargetAddr != "pending",
            room = started.room,
            hostName = started.hostName,
            fingerprint = started.fingerprint,
            localPort = started.localPort,
            localPort6 = started.localPort6,
            lanPairPort = started.lanPairPort,
            lastError = "",
          )
        }
        refreshNotificationIfNeeded(appCtx, force = true)
        startStatusPollingLoop(appCtx, started.handle)
        startConsentPollingLoop(appCtx, started.handle)
        true
      },
      onFailure = { err ->
        Log.e(TAG, "Go HostService start failed: ${err.message}", err)
        AndroidHostCoordinator.publishState {
          it.copy(
            running = false,
            starting = false,
            lastError = err.message ?: "启动被控端通道失败",
          )
        }
        false
      },
    )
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
        )
        repo.saveCachedHostStatuses(cached, fp)
      }
      AndroidHostCoordinator.notifyProfilesUpdated()
    }
  }

  private fun startStatusPollingLoop(appCtx: Context, handle: Long) {
    statusPollJob?.cancel()
    statusPollJob = scope.launch {
      while (isActive && hostHandle == handle) {
        val statusRes = tunnelManager.getHostStatus(handle)
        statusRes.onSuccess { st ->
          consumeBidirectionalPairingIfNeeded(appCtx, st.pairing)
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
              pairing = st.pairing,
              trustedClients = st.trustedClients,
            )
          }
          refreshNotificationIfNeeded(appCtx)
        }
        val state = AndroidHostCoordinator.uiState.value
        val fastPoll = uiVisible ||
          state.streaming ||
          state.hasMediaProjection ||
          state.pairing?.active == true ||
          state.controllers.isNotEmpty() ||
          state.awaitingConsentFrom.isNotBlank()
        val intervalMs = if (fastPoll) ACTIVE_POLL_INTERVAL_MS else IDLE_STANDBY_POLL_INTERVAL_MS
        val stepMs = 400L
        var waited = 0L
        while (waited < intervalMs && isActive && hostHandle == handle) {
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
      while (isActive && hostHandle == handle) {
        val res = tunnelManager.pollHostStreamRequest(handle, timeoutMs = 1500)
        val ev = res.getOrNull()
        if (ev != null) {
          handleConsentEvent(appCtx, handle, ev)
        } else if (res.isFailure) {
          delay(350L)
        }
      }
    }
  }

  private fun handleConsentEvent(appCtx: Context, handle: Long, ev: HostStreamConsentEvent) {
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
        activeConsentReqId = ev.reqId
        val caller = ev.clientName.ifBlank { "已配对控制端" }
        AndroidHostCoordinator.publishState { it.copy(awaitingConsentFrom = caller) }
        showConsentPromptNotification(appCtx, ev.reqId, caller)
        AndroidHostProjectionPromptActivity.launch(appCtx, ev.reqId, caller)
      }
      "cancelled" -> {
        dismissConsentNotification(appCtx)
        if (activeConsentReqId == ev.reqId || ev.reqId == 0L) {
          activeConsentReqId = 0L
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
      .setSmallIcon(R.drawable.ic_launcher_foreground)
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

  private fun triggerImmediateStatusRefresh() {
    pollWakeSignal.set(true)
  }

  private fun resolveSelectedHostRelays(appCtx: Context, poolIds: List<String>): List<RelayServerEntry> {
    if (poolIds.isEmpty()) return emptyList()
    val poolState = ProfileRepository(appCtx).loadRelayPoolState()
    val byId = poolState.entries.associateBy { it.id }
    return poolIds.mapNotNull { id ->
      byId[id]?.let { entry ->
        RelayServerEntry(
          addr = entry.addr.trim(),
          token = entry.token,
          name = entry.name.trim(),
        )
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
