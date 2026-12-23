package com.ldq.rdp.host

import android.Manifest
import android.app.Activity
import android.app.NotificationManager
import android.content.Context
import android.content.ContextWrapper
import android.content.Intent
import android.content.pm.PackageManager
import android.media.projection.MediaProjectionConfig
import android.media.projection.MediaProjectionManager
import android.net.Uri
import android.os.Build
import android.os.Environment
import android.os.PowerManager
import android.provider.Settings
import com.ldq.rdp.input.RdpAccessibilityService
import com.ldq.rdp.model.AndroidDeviceNameResolver
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asSharedFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

/**
 * In-process singleton coordinator connecting [AndroidHostService] with Compose UI screens
 * (`HomeScreen`, `SettingsScreen`, `AndroidHostScreen`).
 */
object AndroidHostCoordinator {
  private val ioScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)

  private val _settings = MutableStateFlow(AndroidHostSettings())
  val settings: StateFlow<AndroidHostSettings> = _settings.asStateFlow()

  private val _uiState = MutableStateFlow(AndroidHostUiState())
  val uiState: StateFlow<AndroidHostUiState> = _uiState.asStateFlow()

  private val _cancelledConsentReqIds = MutableSharedFlow<Long>(extraBufferCapacity = 32)
  val cancelledConsentReqIds: SharedFlow<Long> = _cancelledConsentReqIds.asSharedFlow()

  private val _peerUnpairedEvents = MutableSharedFlow<List<String>>(extraBufferCapacity = 16)
  val peerUnpairedEvents: SharedFlow<List<String>> = _peerUnpairedEvents.asSharedFlow()

  private val _profileSyncSeq = MutableStateFlow(0L)
  val profileSyncSeq: StateFlow<Long> = _profileSyncSeq.asStateFlow()

  @Volatile private var appContext: Context? = null
  @Volatile private var initialized = false
  @Volatile private var activeService: AndroidHostService? = null

  private fun ensureSettingsLoaded(appCtx: Context) {
    appContext = appCtx
    AndroidDeviceNameResolver.warmUp(appCtx)
    if (!initialized) {
      initialized = true
      val loaded = AndroidHostPreferences.load(appCtx)
      _settings.value = loaded
    }
  }

  fun initialize(context: Context) {
    val appCtx = context.applicationContext
    ensureSettingsLoaded(appCtx)
    if (activeService == null) {
      runCatching { AndroidHostScreenDimmer.restorePendingBackupIfNeeded(appCtx) }
    }
    refreshCapabilities(appCtx)
    refreshTrustedClients(appCtx)
    refreshHostConfig(appCtx)
  }

  fun isBatteryOptimizationIgnored(context: Context): Boolean {
    if (Build.VERSION.SDK_INT < Build.VERSION_CODES.M) return true
    val pm = context.applicationContext.getSystemService(Context.POWER_SERVICE) as? PowerManager ?: return true
    return runCatching { pm.isIgnoringBatteryOptimizations(context.applicationContext.packageName) }.getOrDefault(true)
  }

  fun areNotificationsEnabled(context: Context): Boolean {
    val appCtx = context.applicationContext
    val nm = appCtx.getSystemService(Context.NOTIFICATION_SERVICE) as? NotificationManager
    val sysEnabled = runCatching { nm?.areNotificationsEnabled() ?: true }.getOrDefault(true)
    if (!sysEnabled) return false
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
      return appCtx.checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED
    }
    return true
  }

  fun needsPostNotificationsRuntimePermission(context: Context): Boolean {
    if (Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU) return false
    return context.applicationContext.checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) !=
      PackageManager.PERMISSION_GRANTED
  }

  fun findHostActivity(context: Context?): Activity? {
    var cur = context
    while (cur is ContextWrapper) {
      if (cur is Activity) return cur
      cur = cur.baseContext
    }
    return cur as? Activity
  }

  fun canAutoPromptNotificationPermission(context: Context): Boolean {
    if (!needsPostNotificationsRuntimePermission(context)) return false
    if (!AndroidHostPreferences.hasPromptedNotificationPermission(context)) return true
    val activity = findHostActivity(context) ?: return false
    return Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU &&
      activity.shouldShowRequestPermissionRationale(Manifest.permission.POST_NOTIFICATIONS)
  }

  fun onNotificationPermissionResult(context: Context) {
    val appCtx = context.applicationContext
    refreshCapabilities(appCtx)
    if (areNotificationsEnabled(appCtx)) {
      AndroidHostTunnelController.refreshNotificationIfNeeded(appCtx, force = true)
    }
  }

  fun openAppNotificationSettings(context: Context, fallback: () -> Unit) {
    val intent = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
      Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).apply {
        putExtra(Settings.EXTRA_APP_PACKAGE, context.packageName)
      }
    } else {
      Intent(
        Settings.ACTION_APPLICATION_DETAILS_SETTINGS,
        Uri.parse("package:${context.packageName}"),
      )
    }
    runCatching {
      context.startActivity(intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
    }.onFailure { fallback() }
  }

  internal fun shouldUseDefaultDisplayCaptureConfig(sdkInt: Int = Build.VERSION.SDK_INT): Boolean =
    sdkInt >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE

  fun createEntireScreenCaptureIntent(context: Context): Intent {
    val mpm = context.applicationContext.getSystemService(Context.MEDIA_PROJECTION_SERVICE) as MediaProjectionManager
    return if (shouldUseDefaultDisplayCaptureConfig()) {
      runCatching {
        mpm.createScreenCaptureIntent(MediaProjectionConfig.createConfigForDefaultDisplay())
      }.getOrElse {
        mpm.createScreenCaptureIntent()
      }
    } else {
      mpm.createScreenCaptureIntent()
    }
  }

  fun refreshCapabilities(context: Context) {
    val appCtx = context.applicationContext
    AndroidHostImeService.recordCurrentNonLdqImeIfApplicable(appCtx)
    val a11ySettingEnabled = RdpAccessibilityService.isServiceEnabledInSettings(appCtx)
    val a11yEnabled = a11ySettingEnabled && RdpAccessibilityService.isGestureControlReady()
    val batteryIgnored = isBatteryOptimizationIgnored(appCtx)
    val imeEnabled = AndroidHostImeService.isImeEnabled(appCtx)
    val imeSelected = AndroidHostImeService.isImeSelected(appCtx)
    val overlayReady = Settings.canDrawOverlays(appCtx)
    val notificationsEnabled = areNotificationsEnabled(appCtx)
    val writeSettings = runCatching { Settings.System.canWrite(appCtx) }.getOrDefault(false)
    val storageAllFiles = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
      runCatching { Environment.isExternalStorageManager() }.getOrDefault(false)
    } else {
      true
    }
    val audioGranted = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
      appCtx.checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED
    } else {
      false
    }
    val curSettings = _settings.value
    val effectiveMode = resolveEffectiveMode(curSettings.mode, a11yEnabled)
    val autoDegraded = curSettings.mode == AndroidHostMode.REMOTE_CONTROL && !a11yEnabled
    _uiState.update {
      it.copy(
        configuredMode = curSettings.mode,
        effectiveMode = effectiveMode,
        autoDegradedFromControl = autoDegraded,
        accessibilityReady = a11yEnabled,
        accessibilitySettingEnabled = a11ySettingEnabled,
        batteryOptimizationIgnored = batteryIgnored,
        imeEnabled = imeEnabled,
        imeSelected = imeSelected,
        overlayReady = overlayReady,
        notificationsEnabled = notificationsEnabled,
        writeSettingsGranted = writeSettings,
        storageAllFilesGranted = storageAllFiles,
        audioPermissionGranted = audioGranted,
      )
    }
    activeService?.onCapabilitiesOrSettingsChanged(curSettings, a11yEnabled)
    if (activeService == null && AndroidHostTunnelController.currentHandle() > 0L) {
      AndroidHostTunnelController.refreshNotificationIfNeeded(appCtx)
    }
  }

  fun resolveEffectiveMode(configured: AndroidHostMode, accessibilityEnabled: Boolean): AndroidHostMode =
    if (configured == AndroidHostMode.REMOTE_CONTROL && accessibilityEnabled) {
      AndroidHostMode.REMOTE_CONTROL
    } else {
      AndroidHostMode.VIEW_AND_GUIDE
    }

  fun updateSettings(context: Context, transform: (AndroidHostSettings) -> AndroidHostSettings) {
    val appCtx = context.applicationContext
    val next = transform(_settings.value)
    _settings.value = next
    AndroidHostPreferences.save(appCtx, next)
    refreshCapabilities(appCtx)
  }

  fun setUiScreenVisible(visible: Boolean) {
    AndroidHostTunnelController.setUiScreenVisible(visible)
  }

  fun startStandby(context: Context, explicit: Boolean = false) {
    val appCtx = context.applicationContext
    initialize(appCtx)
    if (explicit) {
      updateSettings(appCtx) {
        it.copy(standbyWhenUnlocked = true, standbyExplicitlyEnabled = true)
      }
    }
    AndroidHostStandbyService.start(appCtx)
  }

  fun stopStandby(context: Context) {
    AndroidHostStandbyService.stop(context.applicationContext)
  }

  fun disableStandby(context: Context) {
    val appCtx = context.applicationContext
    initialize(appCtx)
    updateSettings(appCtx) {
      it.copy(standbyWhenUnlocked = false, standbyExplicitlyEnabled = false)
    }
    AndroidHostStandbyService.stop(appCtx)
  }

  internal enum class ForegroundStandbyAction {
    NONE,
    START_SERVICE,
    SYNC_EXISTING,
  }

  internal fun resolveForegroundStandbyAction(
    settings: AndroidHostSettings,
    hasActiveProjectionService: Boolean,
    hasTrustedClientsOnDisk: Boolean,
    standbyServiceRunning: Boolean,
    uiState: AndroidHostUiState,
  ): ForegroundStandbyAction {
    if (!settings.standbyWhenUnlocked || hasActiveProjectionService) {
      return ForegroundStandbyAction.NONE
    }
    if (!settings.standbyExplicitlyEnabled && !hasTrustedClientsOnDisk) {
      return ForegroundStandbyAction.NONE
    }
    if (!standbyServiceRunning) {
      return ForegroundStandbyAction.START_SERVICE
    }
    if (uiState.standbyPausedLocked || !uiState.running) {
      return ForegroundStandbyAction.SYNC_EXISTING
    }
    return ForegroundStandbyAction.NONE
  }

  fun syncStandbyOnForeground(context: Context) {
    val appCtx = context.applicationContext
    initialize(appCtx)
    when (
      resolveForegroundStandbyAction(
        settings = _settings.value,
        hasActiveProjectionService = activeService != null,
        hasTrustedClientsOnDisk = AndroidHostPreferences.hasTrustedClientsOnDisk(appCtx),
        standbyServiceRunning = AndroidHostStandbyService.isRunning(),
        uiState = _uiState.value,
      )
    ) {
      ForegroundStandbyAction.START_SERVICE -> AndroidHostStandbyService.start(appCtx)
      ForegroundStandbyAction.SYNC_EXISTING -> AndroidHostStandbyService.requestSync(appCtx)
      ForegroundStandbyAction.NONE -> Unit
    }
  }

  fun shouldRemainOnlineInStandby(context: Context): Boolean {
    val appCtx = context.applicationContext
    val st = _uiState.value
    return _settings.value.standbyWhenUnlocked &&
      AndroidHostStandbyService.isRunning() &&
      (AndroidHostStandbyService.isScreenUnlockedAndInteractive(appCtx) ||
        st.activeServiceConnCount > 0 ||
        st.controllers.isNotEmpty())
  }

  fun startWithMediaProjection(
    context: Context,
    resultCode: Int,
    data: Intent,
    consentReqId: Long = 0L,
  ) {
    val appCtx = context.applicationContext
    initialize(appCtx)
    _uiState.update { it.copy(starting = true, lastError = "", awaitingConsentFrom = "") }
    AndroidHostService.start(appCtx, resultCode, data, consentReqId)
  }

  fun stopHost(context: Context) {
    AndroidHostService.stop(context.applicationContext)
  }

  fun clearError() {
    _uiState.update { it.copy(lastError = "") }
  }

  fun startPairing() {
    ioScope.launch { AndroidHostTunnelController.startPairingNow() }
  }

  fun cancelPairing() {
    ioScope.launch { AndroidHostTunnelController.cancelPairingNow() }
  }

  fun unpinTrustedClient(fp: String, passive: Boolean = false, context: Context? = null) {
    val ctx = context?.applicationContext ?: appContext
    ioScope.launch { AndroidHostTunnelController.unpinTrustedClientNow(ctx, fp, passive = passive) }
  }

  fun renameTrustedClient(fp: String, newName: String) {
    val ctx = appContext
    ioScope.launch { AndroidHostTunnelController.renameTrustedClientNow(ctx, fp, newName) }
  }

  fun setClientControlAllowed(context: Context, fp: String, allowed: Boolean) {
    val appCtx = context.applicationContext
    initialize(appCtx)
    ioScope.launch { AndroidHostTunnelController.setClientControlAllowedNow(appCtx, fp, allowed) }
  }

  fun setClientIdleAccessAllowed(context: Context, fp: String, allowed: Boolean) {
    val appCtx = context.applicationContext
    initialize(appCtx)
    ioScope.launch { AndroidHostTunnelController.setClientIdleAccessAllowedNow(appCtx, fp, allowed) }
  }

  fun setClientIdleTerminalAllowed(context: Context, fp: String, allowed: Boolean) {
    val appCtx = context.applicationContext
    initialize(appCtx)
    ioScope.launch { AndroidHostTunnelController.setClientIdleTerminalAllowedNow(appCtx, fp, allowed) }
  }

  fun refreshTrustedClients(context: Context) {
    val appCtx = context.applicationContext
    ioScope.launch { AndroidHostTunnelController.refreshTrustedClientsNow(appCtx) }
  }

  fun refreshHostConfig(context: Context) {
    val appCtx = context.applicationContext
    ensureSettingsLoaded(appCtx)
    val hostName = _settings.value.deviceName
    ioScope.launch { AndroidHostTunnelController.refreshHostConfigNow(appCtx, hostName) }
  }

  fun saveHostConfig(
    context: Context,
    deviceName: String,
    room: String,
    token: String,
    onResult: (Result<com.ldq.rdp.tunnel.HostIdentityConfig>) -> Unit,
  ) {
    val appCtx = context.applicationContext
    ensureSettingsLoaded(appCtx)
    val cleanName = deviceName.trim().ifBlank { defaultAndroidHostDeviceName(appCtx) }.take(48)
    updateSettings(appCtx) { it.copy(deviceName = cleanName) }
    ioScope.launch {
      val res = AndroidHostTunnelController.saveHostConfigNow(appCtx, cleanName, room, token)
      withContext(Dispatchers.Main) {
        onResult(res)
      }
    }
  }

  fun startStandbyForPairingIfIdle(context: Context) {
    val appCtx = context.applicationContext
    if (AndroidHostTunnelController.currentHandle() <= 0L) {
      startStandby(appCtx, explicit = true)
    }
  }

  internal fun notifyProfilesUpdated() {
    _profileSyncSeq.update { it + 1L }
  }

  internal fun emitPeerUnpaired(names: List<String>) {
    val clean = names.map { it.trim() }.filter { it.isNotEmpty() }.distinct()
    if (clean.isNotEmpty()) {
      _peerUnpairedEvents.tryEmit(clean)
    }
  }

  fun applySyncedHostRelayPoolIds(
    context: Context,
    syncedHostIds: List<String>,
    forceReloadRelays: Boolean = false,
  ) {
    val appCtx = context.applicationContext
    ensureSettingsLoaded(appCtx)
    val cleanIds = syncedHostIds.map { it.trim() }.filter { it.isNotEmpty() }.distinct()
    val prevIds = _settings.value.relayPoolIds
    val idsChanged = prevIds != cleanIds
    if (!idsChanged && !forceReloadRelays) return
    if (idsChanged) {
      updateSettings(appCtx) { prev ->
        prev.copy(relayPoolIds = cleanIds)
      }
    }
    if (AndroidHostTunnelController.currentHandle() > 0L) {
      AndroidHostTunnelController.hotUpdateRelayServersAsync(
        context = appCtx,
        poolIds = cleanIds,
        onFallbackRestart = {
          if (AndroidHostStandbyService.isRunning() &&
            shouldRemainOnlineInStandby(appCtx) &&
            !_uiState.value.hasMediaProjection &&
            AndroidHostTunnelController.currentHandle() > 0L
          ) {
            AndroidHostTunnelController.stopTunnelHost(appCtx, pausedLocked = false)
            AndroidHostStandbyService.requestSync(appCtx)
          }
        },
      )
    }
  }

  fun pruneDeletedHostRelayId(context: Context, deletedId: String) {
    val appCtx = context.applicationContext
    ensureSettingsLoaded(appCtx)
    val target = deletedId.trim()
    if (target.isEmpty()) return
    val prevIds = _settings.value.relayPoolIds
    val nextIds = if (target == com.ldq.rdp.model.FREE_P2P_GROUP_ID) {
      val remaining = com.ldq.rdp.data.ProfileRepository(appCtx).loadRelayPoolState().entries.mapTo(hashSetOf()) { it.id }
      prevIds.filter { remaining.contains(it) }
    } else {
      prevIds.filterNot { it == target }
    }
    if (nextIds == prevIds) return
    applySyncedHostRelayPoolIds(appCtx, nextIds)
  }

  fun kickController(sessionId: String) {
    val ctx = appContext ?: return
    ioScope.launch { AndroidHostTunnelController.kickControllerNow(ctx, sessionId) }
  }

  fun disconnectAllFromNotification(context: Context, onComplete: () -> Unit = {}) {
    val appCtx = context.applicationContext
    initialize(appCtx)
    ioScope.launch {
      try {
        AndroidHostTunnelController.disconnectAllControllersNow(appCtx)
        activeService?.requestStopFromNotification()
        AndroidHostTunnelController.refreshNotificationIfNeeded(appCtx, force = true)
      } finally {
        onComplete()
      }
    }
  }

  internal fun bindService(svc: AndroidHostService) {
    activeService = svc
  }

  internal fun unbindService(svc: AndroidHostService) {
    if (activeService === svc) {
      activeService = null
    }
    val hasTunnel = AndroidHostTunnelController.currentHandle() > 0L
    _uiState.update {
      it.copy(
        running = hasTunnel,
        starting = false,
        hasMediaProjection = false,
        streaming = false,
        audioCapturing = false,
        controllers = if (hasTunnel) it.controllers else emptyList(),
        pairing = if (hasTunnel) it.pairing else null,
      )
    }
  }

  internal fun notifyConsentCancelled(reqId: Long) {
    if (reqId > 0L) {
      _cancelledConsentReqIds.tryEmit(reqId)
    }
  }

  internal fun publishState(transform: (AndroidHostUiState) -> AndroidHostUiState) {
    _uiState.update(transform)
  }
}
