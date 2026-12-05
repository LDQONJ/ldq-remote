package com.ldq.rdp.rdp

import android.content.Context
import android.graphics.Bitmap
import android.media.AudioManager
import android.os.Handler
import android.os.Looper
import android.provider.Settings
import com.ldq.rdp.data.ProfileRepository
import com.ldq.rdp.input.PointerCaptureController
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.RelayServerEntry
import com.ldq.rdp.model.SessionProtocol
import com.ldq.rdp.model.normalizeHostOs
import com.ldq.rdp.ui.session.FloatingSessionOverlay
import com.ldq.rdp.ui.session.FloatingSessionService
import com.ldq.rdp.ui.session.FullscreenTransitionBridgeOverlay
import com.ldq.rdp.ui.session.RemoteSessionActivity
import java.util.concurrent.atomic.AtomicLong
import kotlin.math.roundToInt
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch

/**
 * Pure sizing and boundary math for the draggable / double-tap-resizable floating session window.
 */
object FloatingWindowGeometry {
  enum class DockEdge {
    NONE,
    LEFT,
    RIGHT,
  }

  data class DockReleaseDecision(
    val targetX: Int,
    val targetY: Int,
    val dockEdge: DockEdge,
  )

  fun defaultPeekWidthPx(density: Float): Int = (28f * density.coerceAtLeast(1f)).roundToInt()

  fun dockedX(
    edge: DockEdge,
    winWidth: Int,
    screenWidth: Int,
    peekWidthPx: Int,
  ): Int {
    val safePeek = peekWidthPx.coerceIn(16, (winWidth / 2).coerceAtLeast(16))
    return when (edge) {
      DockEdge.LEFT -> -(winWidth - safePeek)
      DockEdge.RIGHT -> screenWidth - safePeek
      DockEdge.NONE -> 0
    }
  }

  fun computeWindowSize(
    screenWidthPx: Int,
    screenHeightPx: Int,
    density: Float,
    remoteWidth: Int,
    remoteHeight: Int,
    large: Boolean,
  ): Pair<Int, Int> {
    val safeScreenW = screenWidthPx.coerceAtLeast(320)
    val safeScreenH = screenHeightPx.coerceAtLeast(320)
    val safeDensity = density.coerceAtLeast(1f)
    val isLandscape = safeScreenW >= safeScreenH

    val minW = ((if (large) 260f else 180f) * safeDensity).roundToInt()
    val maxW = if (isLandscape) {
      ((if (large) 660f else 420f) * safeDensity).roundToInt()
        .coerceAtMost((safeScreenW * if (large) 0.72f else 0.50f).roundToInt())
    } else {
      (safeScreenW * if (large) 0.92f else 0.74f).roundToInt()
    }
    val ratio = if (isLandscape) {
      if (large) 0.54f else 0.34f
    } else {
      if (large) 0.86f else 0.58f
    }

    var width = (safeScreenW * ratio).roundToInt().coerceIn(minW.coerceAtMost(maxW), maxW)
    val aspect = remoteWidth.coerceAtLeast(1).toFloat() / remoteHeight.coerceAtLeast(1).toFloat()
    var height = (width / aspect).roundToInt().coerceAtLeast(1)

    val maxH = (safeScreenH * if (large) 0.78f else 0.52f).roundToInt().coerceAtLeast(120)
    if (height > maxH) {
      height = maxH
      width = (height * aspect).roundToInt().coerceIn(120, safeScreenW)
    }
    return width.coerceAtLeast(120) to height.coerceAtLeast(80)
  }

  fun clampPosition(
    x: Int,
    y: Int,
    winWidth: Int,
    winHeight: Int,
    screenWidth: Int,
    screenHeight: Int,
    marginPx: Int = 0,
  ): Pair<Int, Int> {
    val safeMargin = marginPx.coerceAtLeast(0)
    val maxX = (screenWidth - winWidth - safeMargin).coerceAtLeast(safeMargin)
    val maxY = (screenHeight - winHeight - safeMargin).coerceAtLeast(safeMargin)
    return x.coerceIn(safeMargin, maxX) to y.coerceIn(safeMargin, maxY)
  }

  fun clampDragPosition(
    x: Int,
    y: Int,
    winWidth: Int,
    winHeight: Int,
    screenWidth: Int,
    screenHeight: Int,
    peekWidthPx: Int,
    topInsetPx: Int = 0,
    bottomInsetPx: Int = 0,
  ): Pair<Int, Int> {
    val safePeek = peekWidthPx.coerceIn(16, (winWidth / 2).coerceAtLeast(16))
    val minX = -(winWidth - safePeek)
    val maxX = (screenWidth - safePeek).coerceAtLeast(minX)
    val minY = topInsetPx.coerceAtLeast(0)
    val maxY = (screenHeight - winHeight - bottomInsetPx.coerceAtLeast(0)).coerceAtLeast(minY)
    return x.coerceIn(minX, maxX) to y.coerceIn(minY, maxY)
  }

  fun decideReleaseTarget(
    currentX: Int,
    currentY: Int,
    velocityX: Float,
    wasDocked: DockEdge,
    winWidth: Int,
    winHeight: Int,
    screenWidth: Int,
    screenHeight: Int,
    peekWidthPx: Int,
    marginPx: Int,
    topInsetPx: Int,
    bottomInsetPx: Int,
    density: Float,
  ): DockReleaseDecision {
    val safeDensity = density.coerceAtLeast(1f)
    val safePeek = peekWidthPx.coerceIn(16, (winWidth / 2).coerceAtLeast(16))
    val minY = topInsetPx.coerceAtLeast(marginPx)
    val maxY = (screenHeight - winHeight - bottomInsetPx.coerceAtLeast(marginPx)).coerceAtLeast(minY)
    val clampedY = currentY.coerceIn(minY, maxY)

    val minInsideX = marginPx.coerceAtLeast(0)
    val maxInsideX = (screenWidth - winWidth - minInsideX).coerceAtLeast(minInsideX)
    val restLeftX = dockedX(DockEdge.LEFT, winWidth, screenWidth, safePeek)
    val restRightX = dockedX(DockEdge.RIGHT, winWidth, screenWidth, safePeek)
    val pullOutDist = (winWidth * 0.22f).roundToInt().coerceAtMost((56f * safeDensity).roundToInt())
    val popOutVelocity = 450f * safeDensity

    when (wasDocked) {
      DockEdge.LEFT -> {
        val pulledInward = currentX >= restLeftX + pullOutDist
        val flickedInward = velocityX >= popOutVelocity && currentX > restLeftX + (8f * safeDensity)
        if (pulledInward || flickedInward) {
          val targetX = currentX.coerceIn(minInsideX, maxInsideX)
          return DockReleaseDecision(targetX, clampedY, DockEdge.NONE)
        }
        return DockReleaseDecision(restLeftX, clampedY, DockEdge.LEFT)
      }
      DockEdge.RIGHT -> {
        val pulledInward = currentX <= restRightX - pullOutDist
        val flickedInward = velocityX <= -popOutVelocity && currentX < restRightX - (8f * safeDensity)
        if (pulledInward || flickedInward) {
          val targetX = currentX.coerceIn(minInsideX, maxInsideX)
          return DockReleaseDecision(targetX, clampedY, DockEdge.NONE)
        }
        return DockReleaseDecision(restRightX, clampedY, DockEdge.RIGHT)
      }
      DockEdge.NONE -> {
        val hideOverlap = (winWidth * 0.26f).roundToInt()
        val flickDockVel = 680f * safeDensity
        val dockLeft = currentX <= -hideOverlap || (velocityX <= -flickDockVel && currentX <= (screenWidth * 0.18f).roundToInt())
        if (dockLeft) {
          return DockReleaseDecision(restLeftX, clampedY, DockEdge.LEFT)
        }
        val dockRight = (currentX + winWidth) >= (screenWidth + hideOverlap) ||
          (velocityX >= flickDockVel && (currentX + winWidth) >= (screenWidth * 0.82f).roundToInt())
        if (dockRight) {
          return DockReleaseDecision(restRightX, clampedY, DockEdge.RIGHT)
        }

        // Subtle magnetic bezel snap when parked close to left or right screen edges.
        val snapThreshold = (24f * safeDensity).roundToInt()
        var targetX = currentX.coerceIn(minInsideX, maxInsideX)
        if (targetX - minInsideX <= snapThreshold) {
          targetX = minInsideX
        } else if (maxInsideX - targetX <= snapThreshold) {
          targetX = maxInsideX
        }
        return DockReleaseDecision(targetX, clampedY, DockEdge.NONE)
      }
    }
  }
}

/**
 * Application-scoped holder that keeps an active [SwitchableRdpEngine] alive when
 * [RemoteSessionActivity] transitions into the floating overlay mini-window and seamlessly
 * hands surfaces back and forth without dropping the PC connection.
 */
object RemoteSessionCoordinator {
  data class ActiveSession(
    var profile: ConnectionProfile,
    val engine: SwitchableRdpEngine,
    val pointerController: PointerCaptureController,
    val desktopSizeFlow: MutableStateFlow<Pair<Int, Int>>,
    val scope: CoroutineScope,
    val isExtendMode: Boolean = false,
  )

  data class TransitionSnapshot(
    val id: Long,
    val bitmap: Bitmap,
  )

  private val mainHandler = Handler(Looper.getMainLooper())
  private val lock = Any()

  @Volatile private var currentSession: ActiveSession? = null
  @Volatile private var overlay: FloatingSessionOverlay? = null
  @Volatile private var pendingHandoffOverlay: FloatingSessionOverlay? = null
  @Volatile private var fullscreenBridgeOverlay: FullscreenTransitionBridgeOverlay? = null
  @Volatile private var handoffSurfaceAttached = false
  @Volatile private var activityFinishCallback: (() -> Unit)? = null
  @Volatile private var stateForwardJob: Job? = null
  @Volatile private var mutedBySession = false
  private val transitionSnapshotSeq = AtomicLong(0L)
  private val handoffTimeoutRunnable = Runnable {
    forceFinalizeFloatingHandoff()
  }
  private val launchWatchdogRunnable = Runnable {
    if (_isFloatingMode.value) {
      dismissFullscreenTransitionBridge()
      overlay?.cancelFullscreenLaunch()
    }
  }

  private val _hasActiveSession = MutableStateFlow(false)
  val hasActiveSession: StateFlow<Boolean> = _hasActiveSession.asStateFlow()

  private val _activeProfile = MutableStateFlow<ConnectionProfile?>(null)
  val activeProfile: StateFlow<ConnectionProfile?> = _activeProfile.asStateFlow()

  private val _isFloatingMode = MutableStateFlow(false)
  val isFloatingMode: StateFlow<Boolean> = _isFloatingMode.asStateFlow()

  private val _isMuted = MutableStateFlow(false)
  val isMuted: StateFlow<Boolean> = _isMuted.asStateFlow()

  private val _isViewOnly = MutableStateFlow(false)
  val isViewOnly: StateFlow<Boolean> = _isViewOnly.asStateFlow()

  private val _fullscreenTransitionSnapshot = MutableStateFlow<TransitionSnapshot?>(null)
  val fullscreenTransitionSnapshot: StateFlow<TransitionSnapshot?> =
    _fullscreenTransitionSnapshot.asStateFlow()

  private val _pausedSessionBackdrop = MutableStateFlow<TransitionSnapshot?>(null)
  val pausedSessionBackdrop: StateFlow<TransitionSnapshot?> =
    _pausedSessionBackdrop.asStateFlow()

  fun setPausedSessionBackdrop(snapshot: Bitmap?) {
    if (snapshot != null && !snapshot.isRecycled) {
      _pausedSessionBackdrop.value = TransitionSnapshot(
        id = transitionSnapshotSeq.incrementAndGet(),
        bitmap = snapshot,
      )
    } else if (snapshot == null) {
      _pausedSessionBackdrop.value = null
    }
  }

  fun setDebugNetem(spec: String) {
    val normalized = spec.trim().ifBlank { "off" }
    currentSession?.engine?.setDebugNetem(normalized)
  }

  fun getActiveSession(): ActiveSession? = currentSession

  fun startOrAttach(
    context: Context,
    requestedProfile: ConnectionProfile,
    resumeExistingOnly: Boolean = false,
    extendOptions: ExtendSessionOptions? = null,
  ): ActiveSession {
    val appCtx = context.applicationContext
    val activeExtend = extendOptions?.takeIf { it.enabled }
    val extendEnabled = activeExtend != null
    synchronized(lock) {
      val existing = currentSession
      if (!extendEnabled &&
        existing != null &&
        !existing.isExtendMode && (
          resumeExistingOnly ||
            (existing.profile.id == requestedProfile.id &&
              existing.engine.sessionState.value !is RdpSessionState.Error &&
              existing.engine.sessionState.value !is RdpSessionState.Disconnected)
        )
      ) {
        return existing
      }
      releaseSessionLocked(appCtx)

      val initW = activeExtend?.width ?: requestedProfile.width
      val initH = activeExtend?.height ?: requestedProfile.height
      val effectiveProto = if (extendEnabled) SessionProtocol.DIRECT_STREAM else requestedProfile.sessionProtocol
      val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
      val repository = ProfileRepository(appCtx)
      val desktopSizeFlow = MutableStateFlow(
        initW.coerceAtLeast(1) to initH.coerceAtLeast(1)
      )
      val pointerController = PointerCaptureController(
        desktopWidth = initW,
        desktopHeight = initH,
        sensitivity = requestedProfile.mouseSensitivity,
      )

      lateinit var sessionRef: ActiveSession
      val onPinFingerprint: (String) -> Unit = { pinnedFp ->
        mainHandler.post {
          val current = sessionRef.profile
          if (current.peerCertFingerprint.isBlank()) {
            val updated = current.copy(peerCertFingerprint = pinnedFp)
            sessionRef.profile = updated
            _activeProfile.value = updated
            repository.upsertProfile(updated)
          }
        }
      }
      val onDirectCertFingerprintTrusted: (String) -> Unit = { trustedFp ->
        mainHandler.post {
          val current = sessionRef.profile
          if (!current.directCertFingerprint.equals(trustedFp, ignoreCase = true)) {
            val updated = current.copy(directCertFingerprint = trustedFp)
            sessionRef.profile = updated
            _activeProfile.value = updated
            repository.upsertProfile(updated)
          }
        }
      }
      val onDesktopResize: (Int, Int) -> Unit = { width, height ->
        pointerController.updateDesktopSize(width, height)
        mainHandler.post {
          val size = width.coerceAtLeast(1) to height.coerceAtLeast(1)
          desktopSizeFlow.value = size
          overlay?.updateRemoteAspect(size.first, size.second)
        }
      }

      val onTunnelHandleReady: (Long) -> Unit = { handle ->
        scope.launch(Dispatchers.IO) {
          val curProfile = sessionRef.profile
          val tunnelMgr = com.ldq.rdp.tunnel.TunnelClientManager()
          val discoveredHostOs = normalizeHostOs(tunnelMgr.getStatus(handle)?.peerHostOs)
          if (discoveredHostOs.isNotBlank() && discoveredHostOs != normalizeHostOs(curProfile.hostOs)) {
            repository.updateHostOs(curProfile.id, discoveredHostOs)
            val isMac = discoveredHostOs == "darwin"
            mainHandler.post {
              val latest = sessionRef.profile
              val updated = latest.copy(
                hostOs = discoveredHostOs,
                sessionProtocol = if (isMac) SessionProtocol.DIRECT_STREAM else latest.sessionProtocol,
              )
              sessionRef.profile = updated
              _activeProfile.value = updated
            }
          }
          val hasCachedThumb = repository.loadWallpaperBytes(curProfile.id)?.isNotEmpty() == true
          val knownHash = if (hasCachedThumb) curProfile.wallpaperHash else ""
          val wp = tunnelMgr
            .fetchSessionWallpaper(handle, knownHash)
            .getOrNull() ?: return@launch
          if (wp.unchanged) {
            if (wp.hash.isNotBlank() && wp.hash != curProfile.wallpaperHash) {
              repository.updateWallpaperHash(curProfile.id, wp.hash)
              mainHandler.post {
                val updated = sessionRef.profile.copy(wallpaperHash = wp.hash)
                sessionRef.profile = updated
                _activeProfile.value = updated
              }
            }
          } else if (wp.jpegBytes.isNotEmpty()) {
            if (repository.saveWallpaperBytes(curProfile.id, wp.hash, wp.jpegBytes)) {
              mainHandler.post {
                val updated = sessionRef.profile.copy(wallpaperHash = wp.hash)
                sessionRef.profile = updated
                _activeProfile.value = updated
              }
            }
          }
        }
      }

      val engine = SwitchableRdpEngine(
        scope = scope,
        freeRdpEngine = FreeRdpEngine(
          context = appCtx,
          onPeerFingerprintPinned = onPinFingerprint,
          onDirectCertFingerprintTrusted = onDirectCertFingerprintTrusted,
          onTunnelHandleReady = onTunnelHandleReady,
          onRemoteDesktopResized = onDesktopResize,
        ),
        directStreamEngine = DirectStreamEngine(
          context = appCtx,
          onPeerFingerprintPinned = onPinFingerprint,
          onTunnelHandleReady = onTunnelHandleReady,
          onRemoteDesktopResized = onDesktopResize,
        ),
        initialProtocol = effectiveProto,
      )

      sessionRef = ActiveSession(
        profile = requestedProfile,
        engine = engine,
        pointerController = pointerController,
        desktopSizeFlow = desktopSizeFlow,
        scope = scope,
        isExtendMode = extendEnabled,
      )
      currentSession = sessionRef
      _hasActiveSession.value = true
      _activeProfile.value = requestedProfile
      if (effectiveProto == SessionProtocol.DIRECT_STREAM) {
        _isMuted.value = false
        mutedBySession = false
        engine.setClientAudioMuted(false)
      } else {
        syncMuteStateFromSystem(appCtx)
      }

      stateForwardJob?.cancel()
      stateForwardJob = scope.launch {
        engine.sessionState.collect { st ->
          if (_isFloatingMode.value) {
            when (st) {
              is RdpSessionState.Connecting -> overlay?.updateHostLabel(if (st.isReconnecting) "自动重连中" else "正在连接")
              is RdpSessionState.HostUpdating -> overlay?.updateHostLabel("被控端更新中 (${st.waitSeconds}s)")
              is RdpSessionState.Error -> overlay?.updateHostLabel("连接已中断")
              is RdpSessionState.Disconnected -> overlay?.updateHostLabel(
                if (st.isTakeoverOrKick) {
                  if (st.endKind == "taken_over") "连接已被接管" else "连接已被断开"
                } else {
                  "会话已断开"
                }
              )
              is RdpSessionState.Connected -> overlay?.updateHostLabel(requestedProfile.name)
              else -> Unit
            }
          }
        }
      }

      if (activeExtend != null) {
        engine.connectExtend(requestedProfile, activeExtend)
      } else {
        engine.connect(requestedProfile)
      }
      return sessionRef
    }
  }

  fun updateProfile(updated: ConnectionProfile) {
    currentSession?.let {
      it.profile = updated
      _activeProfile.value = updated
      it.engine.setClientAudioMuted(_isMuted.value)
      it.engine.setAutoSwitchRelay(updated.autoSwitchRelay)
      it.engine.setAggressivePunch(updated.aggressivePunch)
    }
  }

  fun attachActivityFinishCallback(callback: () -> Unit) {
    activityFinishCallback = callback
  }

  fun detachActivityFinishCallback(callback: () -> Unit) {
    if (activityFinishCallback === callback) {
      activityFinishCallback = null
    }
  }

  fun enterFloatingWindow(
    context: Context,
    initialSnapshot: Bitmap? = null,
  ): Boolean {
    val appCtx = context.applicationContext
    if (!Settings.canDrawOverlays(appCtx)) {
      return false
    }
    val session = currentSession ?: return false
    if (_isFloatingMode.value && overlay?.isShowing == true) {
      return true
    }

    mainHandler.removeCallbacks(launchWatchdogRunnable)
    dismissFullscreenTransitionBridge()
    forceFinalizeFloatingHandoff()
    _fullscreenTransitionSnapshot.value = null
    _isFloatingMode.value = true
    val hostTitle = session.profile.name.ifBlank {
      session.profile.tunnelRoom.ifBlank { session.profile.host }
    }

    val createdOverlay = overlay ?: FloatingSessionOverlay(
      context = appCtx,
      onCloseSession = { disconnectAndClose(appCtx) },
      onToggleMute = { toggleMute(appCtx) },
      onReturnFullscreen = { launchFullscreenFromFloating(appCtx) },
    ).also { overlay = it }

    val (rw, rh) = session.desktopSizeFlow.value
    createdOverlay.show(
      engine = session.engine,
      hostTitle = hostTitle,
      remoteWidth = rw,
      remoteHeight = rh,
      muted = _isMuted.value,
      initialSnapshot = initialSnapshot,
    )
    FloatingSessionService.start(appCtx, hostTitle)
    return true
  }

  fun launchFullscreenFromFloating(context: Context) {
    val appCtx = context.applicationContext
    val existingOverlay = overlay ?: pendingHandoffOverlay
    val captured = existingOverlay?.captureSnapshot()?.takeIf { !it.isRecycled }
      ?: _pausedSessionBackdrop.value?.bitmap?.takeIf { !it.isRecycled }
    if (captured != null) {
      _fullscreenTransitionSnapshot.value = TransitionSnapshot(
        id = transitionSnapshotSeq.incrementAndGet(),
        bitmap = captured,
      )
    }
    val session = currentSession
    if (captured != null && session != null && !session.isExtendMode && Settings.canDrawOverlays(appCtx)) {
      val (rw, rh) = session.desktopSizeFlow.value
      val targetPortrait = session.profile.height > session.profile.width
      val bridge = fullscreenBridgeOverlay ?: FullscreenTransitionBridgeOverlay(appCtx)
      if (bridge.show(captured, rw, rh, targetPortrait)) {
        fullscreenBridgeOverlay = bridge
      } else {
        fullscreenBridgeOverlay = null
      }
    }
    if (existingOverlay != null && existingOverlay === overlay) {
      existingOverlay.prepareForFullscreenLaunch()
      mainHandler.removeCallbacks(launchWatchdogRunnable)
      mainHandler.postDelayed(launchWatchdogRunnable, FULLSCREEN_LAUNCH_WATCHDOG_MS)
    }
    appCtx.startActivity(
      RemoteSessionActivity.createResumeIntent(appCtx),
      RemoteSessionActivity.createSmoothTransitionBundle(appCtx),
    )
  }

  fun updateFloatingTransitionCover(snapshot: Bitmap?) {
    if (_isFloatingMode.value) {
      overlay?.updateTransitionCover(snapshot)
    }
  }

  fun beginRestoreFromFloatingToFullscreen(context: Context) {
    val appCtx = context.applicationContext
    mainHandler.removeCallbacks(launchWatchdogRunnable)
    val existingOverlay = overlay ?: pendingHandoffOverlay
    val existingSnapshot = _fullscreenTransitionSnapshot.value?.takeIf { !it.bitmap.isRecycled }
    if (existingSnapshot == null) {
      val captured = existingOverlay?.captureSnapshot()?.takeIf { !it.isRecycled }
        ?: _pausedSessionBackdrop.value?.bitmap?.takeIf { !it.isRecycled }
      if (captured != null) {
        _fullscreenTransitionSnapshot.value = TransitionSnapshot(
          id = transitionSnapshotSeq.incrementAndGet(),
          bitmap = captured,
        )
      }
    }
    _pausedSessionBackdrop.value = null
    overlay = null
    _isFloatingMode.value = false
    FloatingSessionService.stop(appCtx)
    if (existingOverlay != null && existingOverlay !== pendingHandoffOverlay) {
      pendingHandoffOverlay = existingOverlay
      handoffSurfaceAttached = false
      mainHandler.removeCallbacks(handoffTimeoutRunnable)
      mainHandler.postDelayed(handoffTimeoutRunnable, FLOATING_HANDOFF_TIMEOUT_MS)
      existingOverlay.hideImmediatelyForFullscreenHandoff()
    } else if (pendingHandoffOverlay != null) {
      mainHandler.removeCallbacks(handoffTimeoutRunnable)
      mainHandler.postDelayed(handoffTimeoutRunnable, FLOATING_HANDOFF_TIMEOUT_MS)
      pendingHandoffOverlay?.hideImmediatelyForFullscreenHandoff()
    }
    currentSession?.engine?.setForeground(true)
  }

  fun completeFloatingOverlayHandoff() {
    handoffSurfaceAttached = true
    forceFinalizeFloatingHandoff()
  }

  fun exitFloatingOverlayToFullscreen(context: Context) {
    beginRestoreFromFloatingToFullscreen(context)
    forceFinalizeFloatingHandoff()
  }

  private fun forceFinalizeFloatingHandoff() {
    mainHandler.removeCallbacks(handoffTimeoutRunnable)
    val pending = pendingHandoffOverlay ?: return
    pendingHandoffOverlay = null
    handoffSurfaceAttached = false
    pending.dismiss()
  }

  private const val FLOATING_HANDOFF_TIMEOUT_MS = 600L
  private const val FULLSCREEN_LAUNCH_WATCHDOG_MS = 650L

  fun hasPendingFullscreenBridge(): Boolean = fullscreenBridgeOverlay?.isShowing == true

  fun dismissFullscreenTransitionBridge() {
    val bridge = fullscreenBridgeOverlay ?: return
    fullscreenBridgeOverlay = null
    bridge.dismiss()
  }

  fun clearFullscreenTransitionSnapshot(expectedId: Long? = null) {
    val cur = _fullscreenTransitionSnapshot.value ?: return
    if (expectedId == null || cur.id == expectedId) {
      _fullscreenTransitionSnapshot.value = null
    }
  }

  fun toggleMute(context: Context): Boolean {
    val nextMuted = !_isMuted.value
    setMuted(context, nextMuted)
    return nextMuted
  }

  fun setViewOnly(enabled: Boolean) {
    _isViewOnly.value = enabled
  }

  fun toggleViewOnly(): Boolean {
    val next = !_isViewOnly.value
    _isViewOnly.value = next
    return next
  }

  fun setMuted(context: Context, muted: Boolean) {
    val appCtx = context.applicationContext
    val session = currentSession
    if (session?.profile?.sessionProtocol == SessionProtocol.DIRECT_STREAM) {
      session.engine.setClientAudioMuted(muted)
      mutedBySession = false
      _isMuted.value = muted
      overlay?.updateMuted(muted)
      return
    }
    val am = appCtx.getSystemService(Context.AUDIO_SERVICE) as? AudioManager
    if (am != null) {
      val currentlyMuted = am.isStreamMute(AudioManager.STREAM_MUSIC)
      if (muted && !currentlyMuted) {
        am.adjustStreamVolume(AudioManager.STREAM_MUSIC, AudioManager.ADJUST_MUTE, 0)
        mutedBySession = true
      } else if (!muted && currentlyMuted) {
        am.adjustStreamVolume(AudioManager.STREAM_MUSIC, AudioManager.ADJUST_UNMUTE, 0)
        mutedBySession = false
      } else if (!muted) {
        mutedBySession = false
      }
    }
    _isMuted.value = muted
    overlay?.updateMuted(muted)
  }

  private fun syncMuteStateFromSystem(context: Context) {
    val am = context.getSystemService(Context.AUDIO_SERVICE) as? AudioManager
    val muted = am?.isStreamMute(AudioManager.STREAM_MUSIC) == true
    _isMuted.value = muted
    mutedBySession = false
  }

  fun disconnectAndClose(context: Context) {
    val appCtx = context.applicationContext
    val finishCb = activityFinishCallback
    synchronized(lock) {
      releaseSessionLocked(appCtx)
    }
    finishCb?.invoke()
  }

  fun releaseSession(context: Context) {
    val appCtx = context.applicationContext
    synchronized(lock) {
      releaseSessionLocked(appCtx)
    }
  }

  private fun releaseSessionLocked(appCtx: Context) {
    mainHandler.removeCallbacks(launchWatchdogRunnable)
    mainHandler.removeCallbacks(handoffTimeoutRunnable)
    dismissFullscreenTransitionBridge()
    overlay?.dismiss()
    overlay = null
    pendingHandoffOverlay?.dismiss()
    pendingHandoffOverlay = null
    _fullscreenTransitionSnapshot.value = null
    _pausedSessionBackdrop.value = null
    _isFloatingMode.value = false
    FloatingSessionService.stop(appCtx)

    if (mutedBySession) {
      val am = appCtx.getSystemService(Context.AUDIO_SERVICE) as? AudioManager
      if (am?.isStreamMute(AudioManager.STREAM_MUSIC) == true) {
        am.adjustStreamVolume(AudioManager.STREAM_MUSIC, AudioManager.ADJUST_UNMUTE, 0)
      }
      mutedBySession = false
    }
    _isMuted.value = false
    _isViewOnly.value = false

    stateForwardJob?.cancel()
    stateForwardJob = null

    val session = currentSession
    currentSession = null
    _hasActiveSession.value = false
    _activeProfile.value = null

    if (session != null) {
      runCatching { session.engine.setCursorListener(null) }
      runCatching {
        if (session.isExtendMode) {
          session.engine.disconnectExtendDisplay()
        } else {
          session.engine.disconnect(lockRemoteIfEnabled = session.profile.lockOnDisconnect)
        }
      }
      runCatching { session.engine.release() }
      runCatching { session.scope.cancel() }
    }
  }
}
