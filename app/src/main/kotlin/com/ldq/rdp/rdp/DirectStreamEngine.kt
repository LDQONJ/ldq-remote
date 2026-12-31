package com.ldq.rdp.rdp

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.graphics.Bitmap
import android.media.MediaCodec
import android.media.MediaCodecInfo
import android.media.MediaCodecList
import android.media.MediaFormat
import android.net.wifi.WifiManager
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.util.Log
import android.util.LruCache
import android.view.Surface
import androidx.core.graphics.createBitmap
import com.ldq.rdp.input.RdpScancode
import com.ldq.rdp.input.WindowsScancodeMap
import com.ldq.rdp.model.AndroidResolutionPolicy
import com.ldq.rdp.model.CodecMode
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.DeviceDisplayResolver
import com.ldq.rdp.model.RelayServerEntry
import com.ldq.rdp.model.TransportMode
import com.ldq.rdp.tunnel.RouteSwitchTarget
import com.ldq.rdp.tunnel.TunnelClientManager
import com.ldq.rdp.tunnel.TunnelStartResult
import com.ldq.rdp.tunnel.TunnelStatusSnapshot
import java.io.BufferedInputStream
import java.io.BufferedOutputStream
import java.io.File
import java.net.InetSocketAddress
import java.net.Socket
import java.net.SocketTimeoutException
import java.nio.ByteBuffer
import java.util.concurrent.Executors
import java.util.concurrent.ScheduledFuture
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicLong
import kotlin.math.abs
import kotlin.math.roundToInt
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asSharedFlow
import kotlinx.coroutines.flow.asStateFlow

/**
 * Low-latency desktop streaming backend powered by DXGI + NVENC/QSV (`ldq-streamer.exe`),
 * multiplexed over `ldq-tunnel` QUIC P2P/Relay, and decoded directly onto [Surface] via Android
 * [MediaCodec] using Moonlight-inspired Qualcomm low-latency flags and latest-frame queue drain.
 */
class DirectStreamEngine(
  context: Context,
  private val onPeerFingerprintPinned: ((String) -> Unit)? = null,
  private val onTunnelHandleReady: ((Long) -> Unit)? = null,
  private val onRemoteDesktopResized: (Int, Int) -> Unit,
) : RdpEngine {

  private val appContext = context.applicationContext
  private val mainHandler = Handler(Looper.getMainLooper())
  private val clipboardManager =
    appContext.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager
  private val clipboardLock = Any()
  private var lastRemoteClipboardKey: String? = null
  private var lastSyncedLocalKey: String? = null
  private var initialClipboardHandled: Boolean = false
  @Volatile private var foregroundActive: Boolean = false
  @Volatile private var hostFocusActive: Boolean = true
  @Volatile private var redirectClipboardEnabled: Boolean = true
  private var clipListenerRegistered: Boolean = false
  private val primaryClipChangedListener = ClipboardManager.OnPrimaryClipChangedListener {
    if (redirectClipboardEnabled && hostFocusActive && socket?.isConnected == true && videoInfoReceived) {
      syncClipboardToRemoteInternal(force = false)
    }
  }

  private val _sessionState = MutableStateFlow<RdpSessionState>(RdpSessionState.Idle)
  override val sessionState: StateFlow<RdpSessionState> = _sessionState.asStateFlow()

  private val _connectionStats = MutableStateFlow(ConnectionStats())
  override val connectionStats: StateFlow<ConnectionStats> = _connectionStats.asStateFlow()

  private val _caretState = MutableStateFlow(CaretFocusState())
  override val caretState: StateFlow<CaretFocusState> = _caretState.asStateFlow()

  private val _remoteImeState = MutableStateFlow(DirectStreamProtocol.HostImeState())
  override val remoteImeState: StateFlow<DirectStreamProtocol.HostImeState> = _remoteImeState.asStateFlow()

  private val _extendControlEvents = MutableSharedFlow<DirectStreamProtocol.ExtendControlEvent>(extraBufferCapacity = 16)
  override val extendControlEvents: SharedFlow<DirectStreamProtocol.ExtendControlEvent> =
    _extendControlEvents.asSharedFlow()

  private val _displayList = MutableStateFlow(DirectStreamProtocol.HostDisplayListState())
  val displayList: StateFlow<DirectStreamProtocol.HostDisplayListState> = _displayList.asStateFlow()

  private val _encoderList = MutableStateFlow(DirectStreamProtocol.HostEncoderListState())
  val encoderList: StateFlow<DirectStreamProtocol.HostEncoderListState> = _encoderList.asStateFlow()

  @Volatile private var extendDisplayEnabled: Boolean = false
  @Volatile private var extendPlacementCode: Int = DirectStreamProtocol.EXTEND_PLACEMENT_RIGHT

  @Volatile private var cursorListener: ((CursorVisualState) -> Unit)? = null
  @Volatile private var activeProfile: ConnectionProfile? = null
  @Volatile private var activeTunnelHandle: Long = 0L
  @Volatile private var activeTunnelStartResult: TunnelStartResult? = null
  @Volatile private var recoveryStreamRetries: Int = 0
  @Volatile private var sessionEstablished: Boolean = false
  @Volatile private var transientReconnectAttempts: Int = 0
  @Volatile private var sessionEndedReason: String = ""
  @Volatile private var sessionEndedBy: String = ""
  @Volatile private var latestTunnelStatus: TunnelStatusSnapshot? = null
  @Volatile private var preferredTunnelRoute: String = ""
  @Volatile private var preferredTunnelAddr: String = ""
  @Volatile private var lastAutoRouteSwitchMs: Long = 0L
  @Volatile private var routeSwitchInFlight: Boolean = false
  @Volatile private var activeDebugNetemSpec: String = "off"
  @Volatile private var hostMetricsLossPct: Double = 0.0
  @Volatile private var hostMetricsCwndKB: Int = 0
  @Volatile private var hostMetricsRttMs: Int = 0
  @Volatile private var hostMetricsCapKbps: Long = 0L
  @Volatile private var hostMetricsRetransTotal: Long = -1L
  @Volatile private var hostMetricsUpdatedMs: Long = 0L
  @Volatile private var lastRxPacketNs: Long = 0L
  @Volatile private var rxSpikeMs: Double = 0.0
  @Volatile private var rxSpikeUpdatedNs: Long = 0L
  @Volatile private var socket: Socket? = null
  @Volatile private var outStream: BufferedOutputStream? = null

  @Volatile private var surface: Surface? = null
  @Volatile private var boundCodecSurface: Surface? = null
  @Volatile private var surfaceFrameRenderedListener: ((Surface) -> Unit)? = null
  @Volatile private var lastNotifiedRenderedSurface: Surface? = null
  @Volatile private var streamWidth: Int = 1920
  @Volatile private var streamHeight: Int = 1080
  @Volatile private var captureWidth: Int = 1920
  @Volatile private var captureHeight: Int = 1080
  @Volatile private var viewportWidth: Int = 0
  @Volatile private var viewportHeight: Int = 0
  @Volatile private var lastAutoSentViewportW: Int = 0
  @Volatile private var lastAutoSentViewportH: Int = 0
  @Volatile private var activeIsHevc: Boolean = true
  @Volatile private var needIdrAfterConfig: Boolean = true
  @Volatile private var videoSeqGate = VideoSequenceGateState()
  @Volatile private var lastIdrRequestElapsedMs: Long = 0L
  @Volatile private var surfaceSwapRecoveryFuture: ScheduledFuture<*>? = null
  @Volatile private var videoInfoReceived: Boolean = false
  @Volatile private var clientAudioMuted: Boolean = false
  @Volatile private var clientAudioVolume: Int = 100

  private val audioPlayer = RemoteAudioPlayer()

  private val tunnelManager = TunnelClientManager()
  private val hostUpdateRecovery = HostUpdateRecoveryCoordinator(tunnelManager)
  private val ioGeneration = AtomicLong(0L)
  private val recoveryTransitionLock = Any()
  @Volatile private var manualDisconnect: Boolean = false
  private var lowLatencyWifiLock: WifiManager.WifiLock? = null
  private val decoderLock = Any()
  @Volatile private var mediaCodec: MediaCodec? = null
  @Volatile private var decoderConfiguredHevc: Boolean = false
  @Volatile private var decoderRunning = AtomicBoolean(false)
  private val decoderNeedsReset = AtomicBoolean(false)
  private var readerThread: Thread? = null
  private var renderThread: Thread? = null

  private val connectExecutor = Executors.newCachedThreadPool()
  private val sendExecutor = Executors.newSingleThreadExecutor()
  private val microphone = StreamMicrophone(sendExecutor)
  internal val microphoneState = microphone.state
  internal val microphoneLevel = microphone.level
  private val statsScheduler = Executors.newSingleThreadScheduledExecutor()
  private var statsFuture: ScheduledFuture<*>? = null
  private var viewportSyncFuture: ScheduledFuture<*>? = null

  private val rxBytesCounter = AtomicLong(0L)
  private val txBytesCounter = AtomicLong(0L)
  private val rxVideoFramesCounter = AtomicLong(0L)
  private val decodedFramesCounter = AtomicLong(0L)
  private val droppedRenderFramesCounter = AtomicLong(0L)
  private val droppedInputFramesCounter = AtomicLong(0L)
  private val feedTimeNsCounter = AtomicLong(0L)
  private val seqGapsCounter = AtomicLong(0L)
  private val idrReqsCounter = AtomicLong(0L)
  private val maxRenderGapMsWindow = AtomicLong(0L)
  private val freezeMsWindow = AtomicLong(0L)
  @Volatile private var lastRenderElapsedMs: Long = 0L
  private var lastStatsMs: Long = 0L
  private var lastRxBytes: Long = 0L
  private var lastTxBytes: Long = 0L
  private var lastRxVideoFrames: Long = 0L
  private var lastDecodedFrames: Long = 0L
  private var lastDroppedRenderFrames: Long = 0L
  private var lastDroppedInputFrames: Long = 0L
  private var lastFeedTimeNs: Long = 0L
  private var lastSeqGaps: Long = 0L
  private var lastIdrReqs: Long = 0L
  private var consecutiveZeroVideoSecs: Int = 0
  private var consecutiveWaitingIdrSecs: Int = 0
  private var lastStallIdrReqMs: Long = 0L

  private data class CachedCursorShape(
    val bitmap: Bitmap,
    val hotX: Int,
    val hotY: Int,
  )

  private val cursorLock = Any()
  private val cursorShapeCache = LruCache<Int, CachedCursorShape>(32)
  private var cursorBitmap: Bitmap? = null
  private var cursorHotX: Int = 0
  private var cursorHotY: Int = 0
  private var cursorVisible: Boolean = true
  private var cursorX: Int = 0
  private var cursorY: Int = 0
  private var hasCursorUpdate: Boolean = false
  private var latestCursorShapeSeq: Int = -1
  private var pendingMissingShapeHash: Int = 0
  private var cursorSyncState = RemoteCursorSyncState()
  private var lastDispatchedCursorState: CursorVisualState? = null
  @Volatile private var lastMoveSentNs: Long = 0L
  private val pendingMovePacked = AtomicLong(-1L)
  private val moveDrainScheduled = AtomicBoolean(false)

  fun updateViewportSize(width: Int, height: Int) {
    if (width <= 0 || height <= 0) return
    val changed = width != viewportWidth || height != viewportHeight
    viewportWidth = width
    viewportHeight = height
    if (!changed) return
    val cur = activeProfile ?: return
    if (!cur.isAndroidHost || extendDisplayEnabled) return
    if (AndroidResolutionPolicy.normalizeMode(cur.androidResolutionMode) != AndroidResolutionPolicy.MODE_AUTO) return
    if (!videoInfoReceived || socket?.isConnected != true) return
    if (abs(width - lastAutoSentViewportW) < 16 && abs(height - lastAutoSentViewportH) < 16) return
    viewportSyncFuture?.cancel(false)
    viewportSyncFuture = statsScheduler.schedule({
      syncAndroidAutoViewport()
    }, 260L, TimeUnit.MILLISECONDS)
  }

  private fun syncAndroidAutoViewport() {
    val cur = activeProfile ?: return
    if (!cur.isAndroidHost || extendDisplayEnabled) return
    if (AndroidResolutionPolicy.normalizeMode(cur.androidResolutionMode) != AndroidResolutionPolicy.MODE_AUTO) return
    if (!videoInfoReceived || socket?.isConnected != true) return
    val vw = viewportWidth
    val vh = viewportHeight
    if (vw <= 0 || vh <= 0) return
    if (abs(vw - lastAutoSentViewportW) < 16 && abs(vh - lastAutoSentViewportH) < 16) return
    lastAutoSentViewportW = vw
    lastAutoSentViewportH = vh
    val (reqW, reqH, wireMode) = AndroidResolutionPolicy.resolveWireRequest(
      mode = AndroidResolutionPolicy.MODE_AUTO,
      hostScreenWidth = cur.hostScreenWidth,
      hostScreenHeight = cur.hostScreenHeight,
      viewportWidth = vw,
      viewportHeight = vh,
    )
    val payload = DirectStreamProtocol.encodeVideoConfig(
      width = reqW,
      height = reqH,
      fps = cur.streamFps.coerceIn(15, 120),
      bitrateMbps = effectiveBitrateMbps(cur.targetBitrateMbps),
      preferHevc = resolvePreferHevcFlag(cur.preferHevc, supportsHardwareHevc()),
      useVirtualDisplay = false,
      privacyScreen = false,
      enableCursorCache = true,
      redirectAudio = cur.redirectAudio,
      lockOnDisconnect = false,
      streamScalePercent = cur.streamScalePercent,
      extendDisplay = false,
      extendPlacement = extendPlacementCode,
      blockHostInput = cur.blockHostInput,
      androidResolutionMode = wireMode,
    )
    sendExecutor.execute {
      if (socket?.isConnected == true) {
        sendPacketSync(DirectStreamProtocol.MSG_SET_VIDEO_CONFIG, payload)
      }
    }
  }

  override fun attachSurface(surface: Surface?, width: Int, height: Int) {
    if (surface != null && width > 0 && height > 0) {
      updateViewportSize(width, height)
    }
    synchronized(decoderLock) {
      val prevBound = boundCodecSurface
      this.surface = surface
      if (surface == null) {
        surfaceSwapRecoveryFuture?.cancel(false)
        surfaceSwapRecoveryFuture = null
        lastNotifiedRenderedSurface = null
        releaseDecoder()
        return
      }
      if (prevBound !== surface) {
        lastNotifiedRenderedSurface = null
      }
      val infoW = streamWidth
      val infoH = streamHeight
      val isHevc = activeIsHevc
      val codec = mediaCodec
      if (videoInfoReceived && socket?.isConnected == true && (codec == null || boundCodecSurface !== surface)) {
        // Cross-Surface transitions (TextureView <-> SurfaceView) on Qualcomm C2 low-latency
        // decoders can stall or stay black after setOutputSurface() due to consumer gralloc/pool
        // mismatch or stale pre-swap output buffers. Request an IDR upfront so network RTT
        // overlaps with a clean decoder rebind directly onto the target Surface.
        requestIdr()
        initOrResetDecoder(infoW, infoH, isHevc)
        surfaceSwapRecoveryFuture?.cancel(false)
        surfaceSwapRecoveryFuture = runCatching {
          statsScheduler.schedule({
            if (this.surface === surface && boundCodecSurface === surface &&
              lastNotifiedRenderedSurface !== surface && socket?.isConnected == true
            ) {
              requestIdrThrottled(450L)
            }
          }, SURFACE_SWAP_IDR_CHECK_MS, TimeUnit.MILLISECONDS)
        }.getOrNull()
      }
    }
  }

  override fun detachSurface(ownerSurface: Surface) {
    synchronized(decoderLock) {
      if (this.surface === ownerSurface || this.boundCodecSurface === ownerSurface) {
        attachSurface(null, 0, 0)
      }
    }
  }

  override fun setSurfaceFrameRenderedListener(listener: ((Surface) -> Unit)?) {
    surfaceFrameRenderedListener = listener
  }

  override fun requestKeyFrame() {
    if (videoInfoReceived && socket?.isConnected == true) {
      requestIdrThrottled(450L)
    }
  }

  override fun setCursorListener(listener: ((CursorVisualState) -> Unit)?) {
    this.cursorListener = listener
    val snapshot: CursorVisualState? = synchronized(cursorLock) {
      lastDispatchedCursorState = null
      if (!hasCursorUpdate) {
        null
      } else {
        CursorVisualState(
          x = cursorX,
          y = cursorY,
          desktopWidth = streamWidth,
          desktopHeight = streamHeight,
          captureWidth = captureWidth,
          captureHeight = captureHeight,
          bitmap = cursorBitmap,
          hotX = cursorHotX,
          hotY = cursorHotY,
          visible = cursorVisible,
        ).also { lastDispatchedCursorState = it }
      }
    }
    if (snapshot != null) {
      dispatchCursorState(snapshot)
    }
  }

  internal fun setMicrophoneEnabled(enabled: Boolean) {
    if (!enabled) return microphone.stop()
    if (!foregroundActive || extendDisplayEnabled || !videoInfoReceived || activeProfile?.supportsStreamMicrophone != true) return
    val output = outStream ?: return
    val codec = DirectStreamProtocol.micCodecWireCode(activeProfile?.microphoneCodec)
    microphone.start(codec) { type, payload ->
      // Keep delayed writes bound to this connection across reconnects.
      if (output === outStream) sendPacketSync(type, payload, output)
    }
  }

  internal fun setMicrophoneCodec(codecName: String) {
    val norm = com.ldq.rdp.model.normalizeMicrophoneCodec(codecName)
    val prev = com.ldq.rdp.model.normalizeMicrophoneCodec(activeProfile?.microphoneCodec)
    activeProfile = activeProfile?.copy(microphoneCodec = norm)
    if (norm == prev) return
    if (!foregroundActive || extendDisplayEnabled || !videoInfoReceived || activeProfile?.supportsStreamMicrophone != true) return
    val output = outStream ?: return
    microphone.restartIfActive(DirectStreamProtocol.micCodecWireCode(norm)) { type, payload ->
      if (output === outStream) sendPacketSync(type, payload, output)
    }
  }

  override fun setForeground(foreground: Boolean) {
    if (!foreground) microphone.stop()
    foregroundActive = foreground
    updateClipboardListenerRegistration(
      register = redirectClipboardEnabled && foreground && hostFocusActive && socket?.isConnected == true && videoInfoReceived,
    )
    // Only force a CBR IDR keyframe when the decoder actually reset or stopped; hot-swapped live
    // decoders preserve sharp reference buffers across floating <-> fullscreen transitions.
    if (foreground && socket?.isConnected == true && (mediaCodec == null || decoderNeedsReset.get())) {
      requestIdr()
    }
  }

  override fun setHostFocusActive(focused: Boolean) {
    hostFocusActive = focused
    updateClipboardListenerRegistration(
      register = redirectClipboardEnabled && foregroundActive && focused && socket?.isConnected == true && videoInfoReceived,
    )
  }

  override fun setRedirectClipboard(enabled: Boolean) {
    val wasEnabled = redirectClipboardEnabled
    redirectClipboardEnabled = enabled
    if (enabled && !wasEnabled) {
      // Seed baseline on false -> true so text copied while disabled is not pushed immediately.
      val curKey = readLocalClipboardText()?.let { DirectStreamProtocol.normalizeClipboardLf(it) }.orEmpty()
      synchronized(clipboardLock) {
        if (curKey.isNotEmpty()) {
          lastSyncedLocalKey = curKey
        }
        initialClipboardHandled = true
      }
    }
    updateClipboardListenerRegistration(
      register = enabled && foregroundActive && hostFocusActive && socket?.isConnected == true && videoInfoReceived,
    )
  }

  override fun connect(profile: ConnectionProfile) {
    manualDisconnect = false
    recoveryStreamRetries = 0
    sessionEstablished = false
    transientReconnectAttempts = 0
    extendDisplayEnabled = false
    extendPlacementCode = DirectStreamProtocol.EXTEND_PLACEMENT_RIGHT
    connectInternal(profile, isAutoFailover = false)
  }

  fun connectExtend(profile: ConnectionProfile, options: ExtendSessionOptions) {
    manualDisconnect = false
    recoveryStreamRetries = 0
    sessionEstablished = false
    transientReconnectAttempts = 0
    extendDisplayEnabled = options.enabled
    extendPlacementCode = options.placement.coerceIn(
      DirectStreamProtocol.EXTEND_PLACEMENT_RIGHT,
      DirectStreamProtocol.EXTEND_PLACEMENT_BOTTOM,
    )
    val sessionProfile = profile.copy(
      sessionProtocol = com.ldq.rdp.model.SessionProtocol.DIRECT_STREAM,
      width = options.width,
      height = options.height,
      streamFps = options.fps.coerceIn(15, 120),
      targetBitrateMbps = options.bitrateMbps.coerceIn(1, com.ldq.rdp.model.ConnectionProfile.MAX_STREAM_BITRATE_MBPS),
      streamScalePercent = options.scalePercent,
      useVirtualDisplay = true,
      privacyScreen = false,
      redirectAudio = false,
      lockOnDisconnect = false,
    )
    connectInternal(
      profile = sessionProfile,
      isAutoFailover = false,
      preferredRouteOverride = options.preferredRoute,
      preferredAddrOverride = options.preferredAddr,
    )
  }

  private fun connectInternal(
    profile: ConnectionProfile,
    isAutoFailover: Boolean,
    prestartedTunnel: TunnelStartResult? = null,
    preferredRouteOverride: String = "",
    preferredAddrOverride: String = "",
  ) {
    if (prestartedTunnel != null && (manualDisconnect || !hostUpdateRecovery.isActive())) {
      tunnelManager.stop(prestartedTunnel.handle)
      return
    }
    if (prestartedTunnel == null && !isAutoFailover) {
      manualDisconnect = false
      recoveryStreamRetries = 0
      sessionEstablished = false
      transientReconnectAttempts = 0
      sessionEndedReason = ""
      sessionEndedBy = ""
      hostUpdateRecovery.cancel()
    }
    val inHostUpdateRecovery = hostUpdateRecovery.isActive()
    disconnectInternal(resetAutoFailover = !isAutoFailover)
    redirectClipboardEnabled = profile.redirectClipboard
    synchronized(clipboardLock) {
      lastRemoteClipboardKey = null
      lastSyncedLocalKey = null
      initialClipboardHandled = false
    }
    if (!isAutoFailover || prestartedTunnel != null) {
      preferredTunnelRoute = preferredRouteOverride.trim()
      preferredTunnelAddr = preferredAddrOverride.trim()
      lastAutoRouteSwitchMs = 0L
      routeSwitchInFlight = false
    } else {
      routeSwitchInFlight = false
    }
    val gen = ioGeneration.incrementAndGet()
    activeProfile = profile
    clientAudioVolume = com.ldq.rdp.model.clampAudioVolume(profile.audioVolume)
    audioPlayer.setVolume(clientAudioVolume)
    val (initW, initH) = FloatingWindowGeometry.resolveInitialRemoteSize(profile)
    streamWidth = initW
    streamHeight = initH
    captureWidth = initW
    captureHeight = initH
    val isAutoSwitch = isAutoFailover && preferredTunnelRoute.isNotBlank()
    _connectionStats.value = ConnectionStats(
      targetBitrateMbps = profile.targetBitrateMbps,
      transportLabel = if (isAutoSwitch) "${profile.transportMode.shortLabel} (自动)" else profile.transportMode.shortLabel,
      activeTunnelMode = when {
        profile.transportMode == TransportMode.RELAY_ONLY -> "relay"
        profile.transportMode == TransportMode.DIRECT_TCP -> "tcp"
        else -> ""
      },
    )
    val hostName = profile.name.ifBlank { profile.tunnelRoom.ifBlank { profile.host } }
    if (!inHostUpdateRecovery) {
      _sessionState.value = RdpSessionState.Connecting(
        hostLabel = hostName,
        detail = if (isAutoFailover) "网络波动，正在尝试恢复" else "正在建立加密通道",
        isReconnecting = isAutoFailover,
      )
    }

    connectExecutor.execute {
      try {
        if (gen != ioGeneration.get()) {
          if (prestartedTunnel != null && activeTunnelHandle != prestartedTunnel.handle) {
            tunnelManager.stop(prestartedTunnel.handle)
          }
          return@execute
        }

        if (profile.transportMode == TransportMode.DIRECT_TCP) {
          hostUpdateRecovery.cancel()
          _sessionState.value = RdpSessionState.Error("串流仅支持 P2P 或中继模式")
          return@execute
        }

        val targetPort = run {
          val identityDir = File(appContext.filesDir, "ldq-tunnel").apply { mkdirs() }.absolutePath
          val started = prestartedTunnel ?: tunnelManager.start(
            profile = profile,
            identityDir = identityDir,
            preferredRoute = preferredTunnelRoute,
            preferredAddr = preferredTunnelAddr,
            includePortForwards = !com.ldq.rdp.tunnel.StandalonePortForwardManager.isEnabled(profile.id),
          ).getOrElse { err ->
            if (gen == ioGeneration.get()) {
              handleConnectionLossOrRecovery(
                gen = gen,
                tunnelUpdating = false,
                recoveryDetail = "",
                errorMessage = err.message ?: "无法连接被控端",
              )
            }
            return@execute
          }
          if (gen != ioGeneration.get()) {
            tunnelManager.stop(started.handle)
            return@execute
          }
          activeTunnelHandle = started.handle
          activeTunnelStartResult = started
          latestTunnelStatus = TunnelStatusSnapshot(
            connected = true,
            mode = started.mode,
            modeLabel = started.modeLabel,
            activeRoute = started.activeRoute,
            activeAddr = started.activeAddr.ifBlank { started.remoteAddr },
            activeFamily = started.activeFamily,
            localPort = started.localPort,
            localStreamPort = started.localStreamPort,
            remoteAddr = started.remoteAddr,
            observedPublic = started.observedPublic,
            peerPublic = started.peerPublic,
            localFingerprint = started.localFingerprint,
            peerFingerprint = started.peerFingerprint,
            serverAddrs = started.serverAddrs,
            relayServers = started.relayServers,
            relayDisabled = started.relayDisabled,
          )
          _connectionStats.value = _connectionStats.value.copy(
            transportLabel = started.modeLabel.ifBlank { _connectionStats.value.transportLabel },
            activeTunnelMode = started.mode.ifBlank { _connectionStats.value.activeTunnelMode },
            activeRoute = started.activeRoute.ifBlank { _connectionStats.value.activeRoute },
            activeAddr = started.activeAddr.ifBlank { started.remoteAddr },
            activeFamily = started.activeFamily,
            tunnelRemoteAddr = started.remoteAddr,
            relayDisabled = started.relayDisabled,
          )
          if (started.peerFingerprint.isNotBlank() &&
            !started.peerFingerprint.equals(profile.peerCertFingerprint, ignoreCase = true)
          ) {
            onPeerFingerprintPinned?.invoke(started.peerFingerprint)
          }
          if (started.localStreamPort <= 0) {
            tunnelManager.stop(started.handle)
            activeTunnelHandle = 0L
            if (hostUpdateRecovery.isActive()) {
              cleanupConnection()
              hostUpdateRecovery.notifyAttemptFailed(HostUpdateRecoveryCoordinator.DEFAULT_STAGE2_DETAIL)
            } else {
              _sessionState.value = RdpSessionState.Error("串流通道未就绪，请更新客户端")
            }
            return@execute
          }
          onTunnelHandleReady?.invoke(started.handle)
          val spec = activeDebugNetemSpec
          if (spec.isNotBlank() && !spec.equals("off", ignoreCase = true)) {
            tunnelManager.setDebugNetem(started.handle, spec)
              .onFailure { Log.w(TAG, "Failed to re-apply debug netem '$spec': ${it.message}") }
          }
          started.localStreamPort
        }

        val targetHost = "127.0.0.1"

        if (gen == ioGeneration.get() && !hostUpdateRecovery.isActive()) {
          _sessionState.value = RdpSessionState.Connecting(
            hostLabel = hostName,
            detail = "正在加载桌面画面",
            isReconnecting = isAutoFailover,
          )
        }

        val handshakeTimeoutMs = if (inHostUpdateRecovery || hostUpdateRecovery.isActive()) {
          RECOVERY_HANDSHAKE_TIMEOUT_MS
        } else {
          INITIAL_HANDSHAKE_TIMEOUT_MS
        }
        val connectTimeoutMs = if (inHostUpdateRecovery || hostUpdateRecovery.isActive()) 5000 else 6000
        val sock = Socket()
        sock.tcpNoDelay = true
        sock.receiveBufferSize = 2 * 1024 * 1024
        sock.soTimeout = handshakeTimeoutMs
        sock.connect(InetSocketAddress(targetHost, targetPort), connectTimeoutMs)
        if (gen != ioGeneration.get()) {
          runCatching { sock.close() }
          return@execute
        }

        acquireLowLatencyWifiLock()
        socket = sock
        outStream = BufferedOutputStream(sock.getOutputStream(), 8192)
        val effAndroidHost = profile.isAndroidHost && !extendDisplayEnabled
        val (resolvedW, resolvedH, androidWireMode) = if (effAndroidHost) {
          val vw = if (viewportWidth > 0 && viewportHeight > 0) {
            viewportWidth
          } else {
            DeviceDisplayResolver.detectRawPhysicalResolution(appContext).first
          }
          val vh = if (viewportWidth > 0 && viewportHeight > 0) {
            viewportHeight
          } else {
            DeviceDisplayResolver.detectRawPhysicalResolution(appContext).second
          }
          if (AndroidResolutionPolicy.normalizeMode(profile.androidResolutionMode) == AndroidResolutionPolicy.MODE_AUTO) {
            lastAutoSentViewportW = vw
            lastAutoSentViewportH = vh
          }
          AndroidResolutionPolicy.resolveWireRequest(
            mode = profile.androidResolutionMode,
            hostScreenWidth = profile.hostScreenWidth,
            hostScreenHeight = profile.hostScreenHeight,
            viewportWidth = vw,
            viewportHeight = vh,
          )
        } else {
          val (nw, nh) = DeviceDisplayResolver.normalizeStreamDimensions(
            width = profile.width,
            height = profile.height,
            extendDisplay = extendDisplayEnabled,
          )
          Triple(nw, nh, AndroidResolutionPolicy.WIRE_NONE)
        }
        streamWidth = resolvedW
        streamHeight = resolvedH
        needIdrAfterConfig = true
        videoSeqGate = VideoSequenceGateState(needIdr = true, lastFedSeq = -1L)
        lastIdrRequestElapsedMs = 0L
        videoInfoReceived = false

        val helloPayload = DirectStreamProtocol.encodeVideoConfig(
          width = streamWidth,
          height = streamHeight,
          fps = profile.streamFps.coerceIn(15, 120),
          bitrateMbps = effectiveBitrateMbps(profile.targetBitrateMbps),
          preferHevc = resolvePreferHevcFlag(profile.preferHevc, supportsHardwareHevc()),
          useVirtualDisplay = profile.useVirtualDisplay || extendDisplayEnabled,
          privacyScreen = profile.privacyScreen && !extendDisplayEnabled,
          enableCursorCache = true,
          redirectAudio = profile.redirectAudio && !extendDisplayEnabled,
          lockOnDisconnect = profile.lockOnDisconnect && !extendDisplayEnabled,
          streamScalePercent = profile.streamScalePercent,
          extendDisplay = extendDisplayEnabled,
          extendPlacement = extendPlacementCode,
          blockHostInput = profile.blockHostInput && !extendDisplayEnabled,
          androidResolutionMode = androidWireMode,
          linuxScaleMode = if (profile.isLinuxHost && !extendDisplayEnabled) {
            DirectStreamProtocol.wireCodeForLinuxScaleMode(profile.linuxScaleMode)
          } else {
            DirectStreamProtocol.LINUX_SCALE_MODE_WIRE_NONE
          },
        )
        sendPacketSync(DirectStreamProtocol.MSG_HELLO, helloPayload)

        if (!profile.isAndroidHost && !extendDisplayEnabled) {
          val initDisplayId = when {
            profile.useVirtualDisplay && profile.privacyScreen -> "vdd"
            !profile.useVirtualDisplay && profile.selectedDisplayId == "vdd" -> ""
            else -> profile.selectedDisplayId.trim()
          }
          val targetsVirtual = profile.useVirtualDisplay && (initDisplayId.isEmpty() || initDisplayId == "vdd")
          val (selW, selH, selScale) = if (targetsVirtual) {
            Triple(streamWidth, streamHeight, profile.streamScalePercent)
          } else {
            val ov = profile.overrideForDisplay(initDisplayId)
            Triple(ov.width, ov.height, ov.scalePercent)
          }
          val selPayload = DirectStreamProtocol.encodeSelectDisplay(
            displayId = initDisplayId,
            width = selW,
            height = selH,
            scalePercent = selScale,
          )
          sendPacketSync(DirectStreamProtocol.MSG_SELECT_DISPLAY, selPayload)
        }
        if (profile.supportsHostVideoEncoderSelection && !extendDisplayEnabled) {
          val normEnc = com.ldq.rdp.model.normalizeVideoEncoderPreference(profile.videoEncoder)
          if (normEnc.isNotEmpty()) {
            sendPacketSync(
              DirectStreamProtocol.MSG_SET_VIDEO_ENCODER,
              DirectStreamProtocol.encodeSetVideoEncoder(normEnc),
            )
          }
        }

        if (profile.autoUnlockWindows && profile.unlockPassword.isNotBlank()) {
          val unlockPayload = DirectStreamProtocol.encodeUnlockSessionPayload(profile.unlockPassword)
          if (unlockPayload.isNotEmpty()) {
            sendPacketSync(DirectStreamProtocol.MSG_UNLOCK_SESSION, unlockPayload)
          }
        }

        startStatsLoop(gen)
        readerThread = Thread({ readLoop(gen, sock, handshakeTimeoutMs) }, "ldq-stream-rx").apply { start() }
      } catch (t: Throwable) {
        Log.e(TAG, "DirectStream connect failed", t)
        handleConnectionLossOrRecovery(
          gen = gen,
          tunnelUpdating = false,
          recoveryDetail = HostUpdateRecoveryCoordinator.DEFAULT_STAGE2_DETAIL,
          errorMessage = "连接串流失败",
        )
      }
    }
  }

  override fun disconnect() {
    disconnect(lockRemoteIfEnabled = false)
  }

  override fun disconnectExtendDisplay() {
    manualDisconnect = true
    sessionEstablished = false
    transientReconnectAttempts = 0
    extendDisplayEnabled = false
    hostUpdateRecovery.cancel()
    val pendingSock = socket
    val pendingOut = outStream
    val pendingTunnel = activeTunnelHandle
    if (pendingSock != null && pendingOut != null) {
      socket = null
      outStream = null
      activeTunnelHandle = 0L
      Thread({
        runCatching {
          DirectStreamProtocol.writePacket(
            pendingOut,
            DirectStreamProtocol.MSG_SPECIAL_ACTION,
            byteArrayOf(DirectStreamProtocol.SPECIAL_EXTEND_DISCONNECT.toByte()),
          )
        }
        runCatching { Thread.sleep(60) }
        runCatching { pendingSock.close() }
        if (pendingTunnel > 0L) {
          runCatching { tunnelManager.stop(pendingTunnel) }
        }
      }, "ldq-extend-disc").apply { isDaemon = true }.start()
    }
    disconnectInternal(resetAutoFailover = true)
    _sessionState.value = RdpSessionState.Disconnected("无线副屏已断开")
  }

  override fun disconnect(lockRemoteIfEnabled: Boolean) {
    manualDisconnect = true
    sessionEstablished = false
    transientReconnectAttempts = 0
    hostUpdateRecovery.cancel()
    val shouldLock = lockRemoteIfEnabled && activeProfile?.lockOnDisconnect == true
    val pendingSock = socket
    val pendingOut = outStream
    val pendingTunnel = activeTunnelHandle
    if (shouldLock && pendingSock != null && pendingOut != null) {
      socket = null
      outStream = null
      activeTunnelHandle = 0L
      Thread({
        runCatching {
          DirectStreamProtocol.writePacket(
            pendingOut,
            DirectStreamProtocol.MSG_SPECIAL_ACTION,
            byteArrayOf(DirectStreamProtocol.SPECIAL_DISCONNECT_LOCK.toByte()),
          )
        }
        runCatching { Thread.sleep(60) }
        runCatching { pendingSock.close() }
        if (pendingTunnel > 0L) {
          runCatching { tunnelManager.stop(pendingTunnel) }
        }
      }, "ldq-disc-lock").apply { isDaemon = true }.start()
    }
    disconnectInternal(resetAutoFailover = true)
    _sessionState.value = RdpSessionState.Disconnected("会话已断开")
  }

  private fun disconnectInternal(resetAutoFailover: Boolean) {
    if (resetAutoFailover) {
      preferredTunnelRoute = ""
      preferredTunnelAddr = ""
      lastAutoRouteSwitchMs = 0L
      routeSwitchInFlight = false
      activeDebugNetemSpec = "off"
    }
    ioGeneration.incrementAndGet()
    cleanupConnection()
  }

  private fun cleanupConnection(stopTunnel: Boolean = true) {
    microphone.stop()
    updateClipboardListenerRegistration(register = false)
    synchronized(clipboardLock) {
      lastRemoteClipboardKey = null
      lastSyncedLocalKey = null
      initialClipboardHandled = false
    }
    audioPlayer.reset()
    releaseLowLatencyWifiLock()
    statsFuture?.cancel(true)
    statsFuture = null
    viewportSyncFuture?.cancel(true)
    viewportSyncFuture = null
    surfaceSwapRecoveryFuture?.cancel(true)
    surfaceSwapRecoveryFuture = null
    runCatching { socket?.close() }
    socket = null
    outStream = null
    releaseDecoder()

    if (stopTunnel) {
      val h = activeTunnelHandle
      activeTunnelHandle = 0L
      activeTunnelStartResult = null
      if (h > 0L) {
        tunnelManager.closeControlStreams(h)
        tunnelManager.stop(h)
      }
      latestTunnelStatus = null
    }
    hostMetricsLossPct = 0.0
    hostMetricsCwndKB = 0
    hostMetricsRttMs = 0
    hostMetricsCapKbps = 0L
    hostMetricsRetransTotal = -1L
    hostMetricsUpdatedMs = 0L
    lastRxPacketNs = 0L
    rxSpikeMs = 0.0
    rxSpikeUpdatedNs = 0L
    lastMoveSentNs = 0L
    pendingMovePacked.set(-1L)
    moveDrainScheduled.set(false)
    videoInfoReceived = false
    needIdrAfterConfig = true
    videoSeqGate = VideoSequenceGateState(needIdr = true, lastFedSeq = -1L)
    lastIdrRequestElapsedMs = 0L
    rxBytesCounter.set(0L)
    txBytesCounter.set(0L)
    rxVideoFramesCounter.set(0L)
    decodedFramesCounter.set(0L)
    droppedRenderFramesCounter.set(0L)
    droppedInputFramesCounter.set(0L)
    feedTimeNsCounter.set(0L)
    lastStatsMs = 0L
    lastRxBytes = 0L
    lastTxBytes = 0L
    lastRxVideoFrames = 0L
    lastDecodedFrames = 0L
    lastDroppedRenderFrames = 0L
    lastDroppedInputFrames = 0L
    lastFeedTimeNs = 0L
    lastSeqGaps = seqGapsCounter.get()
    lastIdrReqs = idrReqsCounter.get()
    maxRenderGapMsWindow.set(0L)
    freezeMsWindow.set(0L)
    lastRenderElapsedMs = 0L
    decoderNeedsReset.set(false)
    _caretState.value = CaretFocusState()
    _remoteImeState.value = DirectStreamProtocol.HostImeState()
    consecutiveZeroVideoSecs = 0
    consecutiveWaitingIdrSecs = 0
    lastStallIdrReqMs = 0L
    synchronized(cursorLock) {
      cursorShapeCache.evictAll()
      cursorBitmap = null
      cursorHotX = 0
      cursorHotY = 0
      cursorVisible = true
      cursorX = 0
      cursorY = 0
      hasCursorUpdate = false
      latestCursorShapeSeq = -1
      pendingMissingShapeHash = 0
      cursorSyncState = RemoteCursorSyncState()
      lastDispatchedCursorState = null
    }
  }

  fun updateStreamConfig(
    width: Int,
    height: Int,
    fps: Int,
    bitrateMbps: Int,
    useVirtualDisplay: Boolean = activeProfile?.useVirtualDisplay ?: true,
    privacyScreen: Boolean = activeProfile?.privacyScreen ?: true,
    redirectAudio: Boolean = activeProfile?.redirectAudio ?: true,
    lockOnDisconnect: Boolean = activeProfile?.lockOnDisconnect ?: false,
    streamScalePercent: Int = activeProfile?.streamScalePercent ?: 0,
    extendDisplay: Boolean = extendDisplayEnabled,
    extendPlacement: Int = extendPlacementCode,
    blockHostInput: Boolean = activeProfile?.blockHostInput ?: false,
    androidResolutionMode: String = activeProfile?.androidResolutionMode ?: AndroidResolutionPolicy.MODE_AUTO,
    linuxScaleMode: String = activeProfile?.linuxScaleMode ?: com.ldq.rdp.model.LINUX_SCALE_MODE_PROPORTIONAL,
    hostScreenWidth: Int = activeProfile?.hostScreenWidth ?: 0,
    hostScreenHeight: Int = activeProfile?.hostScreenHeight ?: 0,
    preferHevc: Boolean? = null,
  ) {
    extendDisplayEnabled = extendDisplay
    extendPlacementCode = extendPlacement.coerceIn(
      DirectStreamProtocol.EXTEND_PLACEMENT_RIGHT,
      DirectStreamProtocol.EXTEND_PLACEMENT_BOTTOM,
    )
    val cur = activeProfile ?: return
    val normAndroidMode = AndroidResolutionPolicy.normalizeMode(androidResolutionMode)
    val normLinuxScaleMode = com.ldq.rdp.model.normalizeLinuxScaleMode(linuxScaleMode)
    val effSW = if (hostScreenWidth > 0) hostScreenWidth else cur.hostScreenWidth
    val effSH = if (hostScreenHeight > 0) hostScreenHeight else cur.hostScreenHeight
    val effPreferHevc = preferHevc ?: cur.preferHevc
    val nextProfile = cur.copy(
      width = width,
      height = height,
      hostScreenWidth = effSW,
      hostScreenHeight = effSH,
      androidResolutionMode = normAndroidMode,
      linuxScaleMode = normLinuxScaleMode,
      streamFps = fps,
      preferHevc = effPreferHevc,
      targetBitrateMbps = bitrateMbps,
      streamScalePercent = streamScalePercent,
      useVirtualDisplay = useVirtualDisplay || extendDisplay,
      privacyScreen = privacyScreen && !extendDisplay,
      redirectAudio = redirectAudio && !extendDisplay,
      lockOnDisconnect = lockOnDisconnect && !extendDisplay,
      blockHostInput = blockHostInput && !extendDisplay,
    )
    activeProfile = nextProfile
    if (!redirectAudio || extendDisplay) {
      audioPlayer.reset()
    }
    if (socket?.isConnected != true) return

    val (wireW, wireH, wireAndroidMode) = if (cur.isAndroidHost && !extendDisplay) {
      val vw = if (viewportWidth > 0 && viewportHeight > 0) {
        viewportWidth
      } else {
        DeviceDisplayResolver.detectRawPhysicalResolution(appContext).first
      }
      val vh = if (viewportWidth > 0 && viewportHeight > 0) {
        viewportHeight
      } else {
        DeviceDisplayResolver.detectRawPhysicalResolution(appContext).second
      }
      if (normAndroidMode == AndroidResolutionPolicy.MODE_AUTO) {
        lastAutoSentViewportW = vw
        lastAutoSentViewportH = vh
      }
      AndroidResolutionPolicy.resolveWireRequest(
        mode = normAndroidMode,
        hostScreenWidth = effSW,
        hostScreenHeight = effSH,
        viewportWidth = vw,
        viewportHeight = vh,
      )
    } else {
      Triple(width, height, AndroidResolutionPolicy.WIRE_NONE)
    }

    val payload = DirectStreamProtocol.encodeVideoConfig(
      width = wireW,
      height = wireH,
      fps = fps,
      bitrateMbps = effectiveBitrateMbps(bitrateMbps),
      preferHevc = resolvePreferHevcFlag(effPreferHevc, supportsHardwareHevc()),
      useVirtualDisplay = useVirtualDisplay || extendDisplay,
      privacyScreen = privacyScreen && !extendDisplay,
      enableCursorCache = true,
      redirectAudio = redirectAudio && !extendDisplay,
      lockOnDisconnect = lockOnDisconnect && !extendDisplay,
      streamScalePercent = streamScalePercent,
      extendDisplay = extendDisplay,
      extendPlacement = extendPlacementCode,
      blockHostInput = blockHostInput && !extendDisplay,
      androidResolutionMode = wireAndroidMode,
      linuxScaleMode = if (cur.isLinuxHost && !extendDisplay) {
        DirectStreamProtocol.wireCodeForLinuxScaleMode(normLinuxScaleMode)
      } else {
        DirectStreamProtocol.LINUX_SCALE_MODE_WIRE_NONE
      },
    )
    sendExecutor.execute {
      sendPacketSync(DirectStreamProtocol.MSG_SET_VIDEO_CONFIG, payload)
    }
  }

  fun selectDisplay(
    displayId: String,
    width: Int = 0,
    height: Int = 0,
    scalePercent: Int = 0,
  ) {
    val cur = activeProfile ?: return
    if (cur.isAndroidHost || extendDisplayEnabled) return
    val cleanId = displayId.trim().take(256)
    val updated = cur
      .copy(selectedDisplayId = cleanId)
      .withDisplayOverride(cleanId, width, height, scalePercent)
    activeProfile = updated
    if (socket?.isConnected != true) return
    val payload = DirectStreamProtocol.encodeSelectDisplay(
      displayId = cleanId,
      width = width,
      height = height,
      scalePercent = scalePercent,
    )
    sendExecutor.execute {
      sendPacketSync(DirectStreamProtocol.MSG_SELECT_DISPLAY, payload)
    }
  }

  fun setVideoEncoder(encoderPref: String) {
    val cur = activeProfile ?: return
    if (!cur.supportsHostVideoEncoderSelection || extendDisplayEnabled) return
    val normEnc = com.ldq.rdp.model.normalizeVideoEncoderPreference(encoderPref)
    activeProfile = cur.copy(videoEncoder = normEnc)
    if (socket?.isConnected != true) return
    val payload = DirectStreamProtocol.encodeSetVideoEncoder(normEnc)
    sendExecutor.execute {
      sendPacketSync(DirectStreamProtocol.MSG_SET_VIDEO_ENCODER, payload)
    }
  }

  override fun updateBitrateCap(targetBitrateMbps: Int, codecMode: CodecMode) {
    val cur = activeProfile ?: return
    updateStreamConfig(
      width = cur.width,
      height = cur.height,
      fps = cur.streamFps,
      bitrateMbps = targetBitrateMbps,
      useVirtualDisplay = cur.useVirtualDisplay,
      privacyScreen = cur.privacyScreen,
      redirectAudio = cur.redirectAudio,
      lockOnDisconnect = cur.lockOnDisconnect,
      blockHostInput = cur.blockHostInput,
      androidResolutionMode = cur.androidResolutionMode,
      linuxScaleMode = cur.linuxScaleMode,
      hostScreenWidth = cur.hostScreenWidth,
      hostScreenHeight = cur.hostScreenHeight,
    )
  }

  override fun sendKey(key: RdpScancode, isDown: Boolean) {
    val payload = DirectStreamProtocol.encodeKeyEvent(key.code, isDown, key.extended)
    sendExecutor.execute { sendPacketSync(DirectStreamProtocol.MSG_KEY_EVENT, payload) }
  }

  override fun sendKeyWithNumLock(key: RdpScancode, isDown: Boolean, numLockOn: Boolean?) {
    val hasNumLock = isDown && numLockOn != null && WindowsScancodeMap.isNumpadDigitOrDecimal(key)
    val payload = DirectStreamProtocol.encodeKeyEvent(
      scancode = key.code,
      isDown = isDown,
      extended = key.extended,
      hasNumLock = hasNumLock,
      numLockOn = numLockOn == true,
    )
    sendExecutor.execute { sendPacketSync(DirectStreamProtocol.MSG_KEY_EVENT, payload) }
  }

  override fun sendText(text: String) {
    if (text.isEmpty()) return
    val payload = DirectStreamProtocol.encodeTextInput(text)
    if (payload.isNotEmpty()) {
      sendExecutor.execute { sendPacketSync(DirectStreamProtocol.MSG_TEXT_INPUT, payload) }
    }
  }

  override fun sendTouchFrame(contacts: List<DirectStreamProtocol.TouchContact>) {
    if (contacts.isEmpty()) return
    val payload = DirectStreamProtocol.encodeTouchFrame(contacts)
    if (payload.isNotEmpty()) {
      sendExecutor.execute { sendPacketSync(DirectStreamProtocol.MSG_TOUCH_INPUT, payload) }
    }
  }

  override fun sendPenEvent(event: DirectStreamProtocol.PenInputEvent) {
    val payload = DirectStreamProtocol.encodePenInput(event)
    if (payload.isNotEmpty()) {
      sendExecutor.execute { sendPacketSync(DirectStreamProtocol.MSG_PEN_INPUT, payload) }
    }
  }

  override fun sendPointerMove(x: Int, y: Int) {
    emitLocalCursorPosition(x, y)
    pendingMovePacked.set(packMoveCoords(x, y))
    scheduleMoveDrainIfNeeded()
  }

  private fun scheduleMoveDrainIfNeeded() {
    if (pendingMovePacked.get() < 0L) return
    if (!moveDrainScheduled.compareAndSet(false, true)) return
    val nowNs = System.nanoTime()
    val minIntervalNs = computeMouseMoveMinIntervalNs(effectiveCursorRttMs(nowNs))
    val sinceLastNs = if (lastMoveSentNs == 0L) minIntervalNs else (nowNs - lastMoveSentNs).coerceAtLeast(0L)
    if (sinceLastNs >= minIntervalNs) {
      runCatching { sendExecutor.execute { drainPendingMoves() } }
        .onFailure { moveDrainScheduled.set(false) }
    } else {
      val delayMs = ((minIntervalNs - sinceLastNs + 999_999L) / 1_000_000L).coerceAtLeast(1L)
      runCatching {
        statsScheduler.schedule(
          {
            runCatching { sendExecutor.execute { drainPendingMoves() } }
              .onFailure { moveDrainScheduled.set(false) }
          },
          delayMs,
          TimeUnit.MILLISECONDS,
        )
      }.onFailure { moveDrainScheduled.set(false) }
    }
  }

  private fun drainPendingMoves() {
    try {
      val packed = pendingMovePacked.getAndSet(-1L)
      if (packed >= 0L) {
        val mx = unpackMoveX(packed)
        val my = unpackMoveY(packed)
        lastMoveSentNs = System.nanoTime()
        sendPacketSync(DirectStreamProtocol.MSG_MOUSE_MOVE, DirectStreamProtocol.encodeMouseMove(mx, my))
      }
    } finally {
      moveDrainScheduled.set(false)
    }
    if (pendingMovePacked.get() >= 0L && socket?.isConnected == true) {
      scheduleMoveDrainIfNeeded()
    }
  }

  override fun sendPointerButton(button: RdpMouseButton, isDown: Boolean, x: Int, y: Int) {
    emitLocalCursorPosition(x, y)
    pendingMovePacked.set(-1L)
    lastMoveSentNs = System.nanoTime()
    val btnCode = when (button) {
      RdpMouseButton.LEFT -> 1
      RdpMouseButton.RIGHT -> 2
      RdpMouseButton.MIDDLE -> 3
      RdpMouseButton.X1 -> 4
      RdpMouseButton.X2 -> 5
    }
    val payload = DirectStreamProtocol.encodeMouseButton(btnCode, isDown, x, y)
    sendExecutor.execute { sendPacketSync(DirectStreamProtocol.MSG_MOUSE_BUTTON, payload) }
  }

  private fun emitLocalCursorPosition(x: Int, y: Int) {
    val state: CursorVisualState?
    val nowNs = System.nanoTime()
    synchronized(cursorLock) {
      cursorX = x
      cursorY = y
      cursorVisible = resolveLocalMoveCursorVisible(hasCursorUpdate, cursorVisible)
      hasCursorUpdate = true
      cursorSyncState = cursorSyncState.copy(
        hasLocalMove = true,
        awaitingLocalEchoSync = true,
        lastLocalTargetX = x,
        lastLocalTargetY = y,
        lastLocalMoveNs = nowNs,
        lastFastCursorPosNs = nowNs,
      )
      val nextState = CursorVisualState(
        x = cursorX,
        y = cursorY,
        desktopWidth = streamWidth,
        desktopHeight = streamHeight,
        captureWidth = captureWidth,
        captureHeight = captureHeight,
        bitmap = cursorBitmap,
        hotX = cursorHotX,
        hotY = cursorHotY,
        visible = cursorVisible,
      )
      if (nextState == lastDispatchedCursorState) {
        state = null
      } else {
        lastDispatchedCursorState = nextState
        state = nextState
      }
    }
    if (state != null) {
      dispatchCursorState(state)
    }
  }

  private fun dispatchCursorState(state: CursorVisualState) {
    val listener = cursorListener ?: return
    if (Looper.myLooper() == Looper.getMainLooper()) {
      listener(state)
    } else {
      mainHandler.post { listener(state) }
    }
  }

  override fun sendPointerScroll(deltaX: Float, deltaY: Float, x: Int, y: Int) {
    val dx = scaleWheelDelta(deltaX)
    val dy = scaleWheelDelta(deltaY)
    if (dx == 0 && dy == 0) return
    val payload = DirectStreamProtocol.encodeMouseScroll(dx, dy)
    sendExecutor.execute { sendPacketSync(DirectStreamProtocol.MSG_MOUSE_SCROLL, payload) }
  }

  override fun syncClipboardToRemote() {
    syncClipboardToRemoteInternal(force = false)
  }

  override fun forceSyncClipboardToRemote() {
    syncClipboardToRemoteInternal(force = true)
  }

  private fun updateClipboardListenerRegistration(register: Boolean) {
    val mgr = clipboardManager ?: return
    mainHandler.post {
      synchronized(clipboardLock) {
        if (register && !clipListenerRegistered) {
          runCatching { mgr.addPrimaryClipChangedListener(primaryClipChangedListener) }
          clipListenerRegistered = true
        } else if (!register && clipListenerRegistered) {
          runCatching { mgr.removePrimaryClipChangedListener(primaryClipChangedListener) }
          clipListenerRegistered = false
        }
      }
    }
  }

  private fun readLocalClipboardText(): String? {
    val clip = runCatching { clipboardManager?.primaryClip }.getOrNull() ?: return null
    if (clip.itemCount <= 0) return null
    return runCatching { clip.getItemAt(0).coerceToText(appContext)?.toString() }.getOrNull()
  }

  private fun handleInitialConnectClipboard() {
    if (!redirectClipboardEnabled) {
      synchronized(clipboardLock) { initialClipboardHandled = true }
      return
    }
    if (!hostFocusActive || socket?.isConnected != true || !videoInfoReceived) return
    val clip = runCatching { clipboardManager?.primaryClip }.getOrNull() ?: run {
      synchronized(clipboardLock) { initialClipboardHandled = true }
      return
    }
    if (clip.itemCount <= 0) {
      synchronized(clipboardLock) { initialClipboardHandled = true }
      return
    }
    val text = runCatching { clip.getItemAt(0).coerceToText(appContext)?.toString() }.getOrNull() ?: run {
      synchronized(clipboardLock) { initialClipboardHandled = true }
      return
    }
    val key = DirectStreamProtocol.normalizeClipboardLf(text)
    if (key.isEmpty()) {
      synchronized(clipboardLock) { initialClipboardHandled = true }
      return
    }
    val clipLabel = clip.description?.label?.toString()
    val clipTimestamp = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
      clip.description?.timestamp ?: 0L
    } else {
      0L
    }
    val isRecentLocalCopy = shouldPushInitialLocalClipboard(
      clipLabel = clipLabel,
      timestampMs = clipTimestamp,
      nowMs = System.currentTimeMillis(),
    )
    synchronized(clipboardLock) {
      if (initialClipboardHandled) return
      initialClipboardHandled = true
      if (!isRecentLocalCopy) {
        // Keep pre-existing older local text (or prior LDQ remote-synced text) as baseline
        // so stale clips never echo back onto Windows after unlock/reconnect.
        lastSyncedLocalKey = key
        return
      }
      lastSyncedLocalKey = key
    }
    val payload = DirectStreamProtocol.encodeClipboardText(text)
    if (payload.isNotEmpty()) {
      sendExecutor.execute { sendPacketSync(DirectStreamProtocol.MSG_CLIPBOARD_TEXT, payload) }
    }
  }

  private fun syncClipboardToRemoteInternal(force: Boolean) {
    if (socket?.isConnected != true || !videoInfoReceived) return
    if (!force && !redirectClipboardEnabled) return
    if (!force && synchronized(clipboardLock) { !initialClipboardHandled }) {
      handleInitialConnectClipboard()
      return
    }
    val text = readLocalClipboardText() ?: return
    val key = DirectStreamProtocol.normalizeClipboardLf(text)
    if (key.isEmpty()) return
    synchronized(clipboardLock) {
      initialClipboardHandled = true
      if (!force && (key == lastRemoteClipboardKey || key == lastSyncedLocalKey)) {
        return
      }
      lastSyncedLocalKey = key
    }
    val payload = DirectStreamProtocol.encodeClipboardText(text)
    if (payload.isNotEmpty()) {
      sendExecutor.execute { sendPacketSync(DirectStreamProtocol.MSG_CLIPBOARD_TEXT, payload) }
    }
  }

  private fun handleRemoteClipboardPacket(payload: ByteArray) {
    if (!redirectClipboardEnabled) return
    val text = DirectStreamProtocol.parseClipboardText(payload) ?: return
    val key = DirectStreamProtocol.normalizeClipboardLf(text)
    if (key.isEmpty()) return
    if (!hostFocusActive) return
    synchronized(clipboardLock) {
      initialClipboardHandled = true
      if (key == lastRemoteClipboardKey) {
        return
      }
      lastRemoteClipboardKey = key
      lastSyncedLocalKey = key
    }
    mainHandler.post {
      runCatching {
        val currentLocalKey = readLocalClipboardText()?.let { DirectStreamProtocol.normalizeClipboardLf(it) }
        if (currentLocalKey != key) {
          clipboardManager?.setPrimaryClip(ClipData.newPlainText(CLIPBOARD_SYNC_LABEL, text))
        }
      }.onFailure { err ->
        Log.w(TAG, "Failed to update Android clipboard: ${err.message}")
      }
    }
  }

  override fun sendCtrlAltDel() {
    sendExecutor.execute {
      sendPacketSync(DirectStreamProtocol.MSG_SPECIAL_ACTION, byteArrayOf(DirectStreamProtocol.SPECIAL_CTRL_ALT_DEL.toByte()))
    }
  }

  override fun sendWinKeyTap() {
    sendSpecialAction(DirectStreamProtocol.SPECIAL_WIN_TAP)
  }

  override fun sendSpecialAction(action: Int) {
    sendExecutor.execute {
      sendPacketSync(DirectStreamProtocol.MSG_SPECIAL_ACTION, byteArrayOf(action.toByte()))
    }
  }

  override fun sendToggleRemoteIme(targetMode: DirectStreamProtocol.HostImeInputMode) {
    val payload = DirectStreamProtocol.encodeImeToggle(targetMode)
    sendExecutor.execute {
      sendPacketSync(DirectStreamProtocol.MSG_IME_TOGGLE, payload)
    }
  }

  override fun setClientAudioMuted(muted: Boolean) {
    clientAudioMuted = muted
    audioPlayer.setMuted(muted)
  }

  override fun setClientAudioVolume(volumePercent: Int) {
    val clamped = com.ldq.rdp.model.clampAudioVolume(volumePercent)
    clientAudioVolume = clamped
    activeProfile = activeProfile?.copy(audioVolume = clamped)
    audioPlayer.setVolume(clamped)
  }

  override fun setAutoSwitchRelay(enabled: Boolean) {
    activeProfile = activeProfile?.copy(autoSwitchRelay = enabled)
    val h = activeTunnelHandle
    if (h > 0L) {
      tunnelManager.setAutoSwitchRelay(h, enabled)
    }
  }

  override fun setAggressivePunch(enabled: Boolean) {
    activeProfile = activeProfile?.copy(aggressivePunch = enabled)
    val h = activeTunnelHandle
    if (h > 0L) {
      val allow = enabled && (activeProfile?.transportMode ?: TransportMode.P2P_FIRST) == TransportMode.P2P_FIRST
      tunnelManager.setAggressivePunch(h, allow)
    }
  }

  override fun setPunchStrength(strength: com.ldq.rdp.model.PunchStrength, updatedAtMs: Long) {
    val agg = strength != com.ldq.rdp.model.PunchStrength.GENTLE
    activeProfile = activeProfile?.copy(
      punchStrength = strength,
      aggressivePunch = agg,
      punchStrengthUpdatedAtMs = updatedAtMs,
    )
    val h = activeTunnelHandle
    if (h > 0L) {
      if ((activeProfile?.transportMode ?: TransportMode.P2P_FIRST) == TransportMode.P2P_FIRST) {
        tunnelManager.setPunchStrength(h, strength.wireValue, updatedAtMs)
      } else {
        tunnelManager.setAggressivePunch(h, false)
      }
    }
  }

  override fun setPortForwards(
    rules: List<com.ldq.rdp.model.PortForwardRule>,
    onResult: (Result<List<com.ldq.rdp.model.PortForwardStatus>>) -> Unit,
  ) {
    val norm = com.ldq.rdp.model.normalizePortForwardRules(rules)
    val updatedProf = activeProfile?.copy(portForwards = norm)
    activeProfile = updatedProf
    if (updatedProf != null &&
      com.ldq.rdp.tunnel.StandalonePortForwardManager.setRulesOnActive(appContext, updatedProf) { res ->
        res.onSuccess { statuses ->
          val revUnsupported = com.ldq.rdp.tunnel.StandalonePortForwardManager.statusesFor(updatedProf.id)?.second
            ?: _connectionStats.value.reverseForwardUnsupported
          _connectionStats.value = _connectionStats.value.copy(
            portForwardStatuses = statuses,
            reverseForwardUnsupported = revUnsupported,
          )
        }
        onResult(res)
      }
    ) {
      return
    }
    val h = activeTunnelHandle
    if (h <= 0L) {
      onResult(Result.success(emptyList()))
      return
    }
    if (connectExecutor.isShutdown) {
      onResult(Result.failure(IllegalStateException("会话已关闭")))
      return
    }
    connectExecutor.execute {
      val res = tunnelManager.setPortForwards(h, norm)
      res.onSuccess { statuses ->
        val nextSnap = (latestTunnelStatus ?: TunnelStatusSnapshot(connected = true)).copy(
          portForwardStatuses = statuses,
        )
        latestTunnelStatus = nextSnap
        _connectionStats.value = _connectionStats.value.copy(
          portForwardStatuses = statuses,
          reverseForwardUnsupported = nextSnap.reverseForwardUnsupported,
        )
      }
      onResult(res)
    }
  }

  override fun currentTunnelStatus(): TunnelStatusSnapshot? = latestTunnelStatus

  override fun activeTunnelHandle(): Long = activeTunnelHandle

  override fun setDebugNetem(spec: String) {
    val clean = spec.trim().ifBlank { "off" }
    activeDebugNetemSpec = clean
    consecutiveZeroVideoSecs = 0
    val h = activeTunnelHandle
    if (h > 0L) {
      sendExecutor.execute {
        tunnelManager.setDebugNetem(h, clean)
          .onSuccess { applied -> Log.i(TAG, "[weaknet-debug] applied preset=$applied") }
          .onFailure { err -> Log.w(TAG, "[weaknet-debug] failed to apply '$clean': ${err.message}") }
      }
    }
  }

  fun release() {
    updateClipboardListenerRegistration(register = false)
    disconnect()
    connectExecutor.shutdownNow()
    sendExecutor.shutdownNow()
    statsScheduler.shutdownNow()
  }

  private fun requestIdr() {
    needIdrAfterConfig = true
    val cur = videoSeqGate
    if (!cur.needIdr) {
      videoSeqGate = cur.copy(needIdr = true)
    }
    lastIdrRequestElapsedMs = SystemClock.elapsedRealtime()
    idrReqsCounter.incrementAndGet()
    sendExecutor.execute { sendPacketSync(DirectStreamProtocol.MSG_REQUEST_IDR, ByteArray(0)) }
  }

  private fun requestIdrThrottled(minIntervalMs: Long) {
    needIdrAfterConfig = true
    val cur = videoSeqGate
    if (!cur.needIdr) {
      videoSeqGate = cur.copy(needIdr = true)
    }
    val nowMs = SystemClock.elapsedRealtime()
    if (lastIdrRequestElapsedMs == 0L || (nowMs - lastIdrRequestElapsedMs) >= minIntervalMs) {
      lastIdrRequestElapsedMs = nowMs
      idrReqsCounter.incrementAndGet()
      sendExecutor.execute { sendPacketSync(DirectStreamProtocol.MSG_REQUEST_IDR, ByteArray(0)) }
    }
  }

  private fun sendPacketSync(msgType: Int, payload: ByteArray, output: BufferedOutputStream? = outStream) {
    val out = output ?: return
    try {
      DirectStreamProtocol.writePacket(out, msgType, payload)
      txBytesCounter.addAndGet(5L + payload.size)
    } catch (t: Throwable) {
      Log.w(TAG, "sendPacketSync($msgType) failed: ${t.message}")
    }
  }

  private fun decayedRxSpikeMs(nowNs: Long): Double {
    val base = rxSpikeMs
    val updatedAt = rxSpikeUpdatedNs
    if (base <= 0.0 || updatedAt <= 0L) return 0.0
    val ageMs = ((nowNs - updatedAt) / 1_000_000.0).coerceAtLeast(0.0)
    if (ageMs >= 4000.0) return 0.0
    return base * (1.0 - ageMs / 4000.0)
  }

  private fun effectiveCursorRttMs(nowNs: Long): Double {
    val snapRtt = latestTunnelStatus?.rttMs ?: 0.0
    val hostRtt = if (hostMetricsUpdatedMs > 0L && (System.currentTimeMillis() - hostMetricsUpdatedMs) < 4000L) {
      hostMetricsRttMs.toDouble()
    } else {
      0.0
    }
    return maxOf(snapRtt, hostRtt, decayedRxSpikeMs(nowNs))
  }

  private fun enterSessionEnded(reason: String, by: String) {
    synchronized(recoveryTransitionLock) {
      val kind = DirectStreamProtocol.normalizeSessionEndedReason(reason)
      val cleanBy = by.trim()
      sessionEndedReason = kind
      sessionEndedBy = cleanBy
      manualDisconnect = true
      sessionEstablished = false
      transientReconnectAttempts = 0
      hostUpdateRecovery.cancel()
      ioGeneration.incrementAndGet()
      cleanupConnection()
      _sessionState.value = RdpSessionState.Disconnected(
        reason = DirectStreamProtocol.formatSessionEndedMessage(kind, cleanBy),
        isTakeoverOrKick = true,
        operatorName = cleanBy,
        endKind = kind,
      )
    }
  }

  private fun checkSessionEndedFromTunnel(): Boolean {
    val curReason = sessionEndedReason
    if (curReason.isNotBlank()) {
      enterSessionEnded(curReason, sessionEndedBy)
      return true
    }
    val h = activeTunnelHandle
    val snap = if (h > 0L) tunnelManager.getStatus(h) else latestTunnelStatus
    if (snap != null && snap.sessionEndedReason.isNotBlank()) {
      latestTunnelStatus = snap
      enterSessionEnded(snap.sessionEndedReason, snap.sessionEndedBy)
      return true
    }
    return false
  }

  private fun enterHostUpdateWait(profile: ConnectionProfile) {
    ioGeneration.incrementAndGet()
    cleanupConnection()
    if (hostUpdateRecovery.isActive()) {
      hostUpdateRecovery.notifyAttemptFailed("")
      return
    }
    val identityDir = File(appContext.filesDir, "ldq-tunnel").apply { mkdirs() }.absolutePath
    hostUpdateRecovery.startWait(
      profile = profile,
      identityDir = identityDir,
      preferredRoute = preferredTunnelRoute,
      preferredAddr = preferredTunnelAddr,
      emitState = { _sessionState.value = it },
      onRecovered = { started ->
        if (!manualDisconnect) {
          connectInternal(profile, isAutoFailover = true, prestartedTunnel = started)
        } else {
          tunnelManager.stop(started.handle)
        }
      },
    )
  }

  private fun handleConnectionLossOrRecovery(
    gen: Long,
    tunnelUpdating: Boolean,
    recoveryDetail: String,
    errorMessage: String,
  ) {
    synchronized(recoveryTransitionLock) {
      if (gen != ioGeneration.get()) return
      if (checkSessionEndedFromTunnel()) return
      if (tunnelUpdating && !hostUpdateRecovery.isActive()) {
        activeProfile?.let { enterHostUpdateWait(it) }
        return
      }
      if (hostUpdateRecovery.isActive()) {
        val reuseTunnel = activeTunnelStartResult
        val curHandle = activeTunnelHandle
        val prof = activeProfile
        if (!tunnelUpdating &&
          !manualDisconnect &&
          prof != null &&
          reuseTunnel != null &&
          curHandle > 0L &&
          curHandle == reuseTunnel.handle &&
          recoveryStreamRetries < MAX_RECOVERY_SAME_TUNNEL_RETRIES
        ) {
          val snap = tunnelManager.getStatus(curHandle)
          if (snap != null && snap.connected && !snap.hostUpdating) {
            recoveryStreamRetries++
            val waitGen = ioGeneration.incrementAndGet()
            cleanupConnection(stopTunnel = false)
            runCatching {
              statsScheduler.schedule(
                {
                  val stillAlive = waitGen == ioGeneration.get() &&
                    hostUpdateRecovery.isActive() &&
                    !manualDisconnect &&
                    tunnelManager.getStatus(reuseTunnel.handle)?.let { it.connected && !it.hostUpdating } == true
                  if (stillAlive) {
                    activeTunnelHandle = 0L
                    activeTunnelStartResult = null
                    hostUpdateRecovery.refreshVerifyDeadline()
                    connectInternal(prof, isAutoFailover = true, prestartedTunnel = reuseTunnel)
                  } else {
                    cleanupConnection()
                    if (hostUpdateRecovery.isActive() && !manualDisconnect) {
                      recoveryStreamRetries = 0
                      hostUpdateRecovery.notifyAttemptFailed(HostUpdateRecoveryCoordinator.DEFAULT_STAGE2_DETAIL)
                    }
                  }
                },
                800L,
                TimeUnit.MILLISECONDS,
              )
            }.onFailure {
              cleanupConnection()
              hostUpdateRecovery.notifyAttemptFailed(recoveryDetail)
            }
            return
          }
        }
        recoveryStreamRetries = 0
        cleanupConnection()
        hostUpdateRecovery.notifyAttemptFailed(recoveryDetail)
        return
      }

      val prof = activeProfile
      val tunnelSnap = latestTunnelStatus
      val plan = evaluateTransientReconnectPlan(
        manualDisconnect = manualDisconnect,
        sessionEstablished = sessionEstablished,
        currentAttempts = transientReconnectAttempts,
        profile = prof,
        tunnelSnap = tunnelSnap,
        currentPreferredRoute = preferredTunnelRoute,
        currentPreferredAddr = preferredTunnelAddr,
        sessionEndedReason = sessionEndedReason,
      )
      if (!plan.shouldRetry || prof == null) {
        ioGeneration.incrementAndGet()
        sessionEstablished = false
        transientReconnectAttempts = 0
        cleanupConnection()
        if (!manualDisconnect) {
          _sessionState.value = RdpSessionState.Error(errorMessage)
        }
        return
      }

      transientReconnectAttempts = plan.nextAttempt
      preferredTunnelRoute = plan.nextPreferredRoute
      preferredTunnelAddr = plan.nextPreferredAddr
      routeSwitchInFlight = false
      val waitGen = ioGeneration.incrementAndGet()
      cleanupConnection()
      val hostName = prof.name.ifBlank { prof.tunnelRoom.ifBlank { prof.host } }
      _sessionState.value = RdpSessionState.Connecting(
        hostLabel = hostName,
        detail = "网络波动，正在尝试恢复",
        isReconnecting = true,
      )
      Log.w(
        TAG,
        "Connection lost on established session ($errorMessage), auto-reconnecting (attempt=${plan.nextAttempt}/$MAX_TRANSIENT_RECONNECT_ATTEMPTS, delayMs=${plan.delayMs}, route=${plan.nextPreferredRoute.ifBlank { "auto" }})",
      )
      runCatching {
        statsScheduler.schedule(
          {
            if (waitGen == ioGeneration.get() && !manualDisconnect && !hostUpdateRecovery.isActive()) {
              mainHandler.post {
                if (waitGen == ioGeneration.get() && !manualDisconnect && !hostUpdateRecovery.isActive()) {
                  connectInternal(prof, isAutoFailover = true)
                }
              }
            }
          },
          plan.delayMs,
          TimeUnit.MILLISECONDS,
        )
      }.onFailure { err ->
        Log.e(TAG, "Failed to schedule transient auto-reconnect", err)
        sessionEstablished = false
        transientReconnectAttempts = 0
        _sessionState.value = RdpSessionState.Error(errorMessage)
      }
    }
  }

  private fun readLoop(
    gen: Long,
    sock: Socket,
    handshakeTimeoutMs: Int = INITIAL_HANDSHAKE_TIMEOUT_MS,
  ) {
    var hostUpdatingSeen = false
    try {
      val inp = BufferedInputStream(sock.getInputStream(), 256 * 1024)
      var handshakeDeadlineMs = SystemClock.elapsedRealtime() + handshakeTimeoutMs
      while (gen == ioGeneration.get()) {
        if (!videoInfoReceived) {
          val remainingMs = computeRemainingHandshakeTimeoutMs(
            deadlineElapsedMs = handshakeDeadlineMs,
            nowElapsedMs = SystemClock.elapsedRealtime(),
          )
          if (remainingMs <= 0) {
            throw SocketTimeoutException("Timed out waiting for MSG_VIDEO_INFO")
          }
          sock.soTimeout = remainingMs
        }
        val pkt = DirectStreamProtocol.readPacket(inp) ?: break
        rxBytesCounter.addAndGet(5L + pkt.payload.size)
        val pktNowNs = System.nanoTime()
        if (videoInfoReceived) {
          val prevNs = lastRxPacketNs
          if (prevNs > 0L) {
            val gapMs = (pktNowNs - prevNs) / 1_000_000.0
            if (gapMs >= 260.0) {
              val curDecayed = decayedRxSpikeMs(pktNowNs)
              rxSpikeMs = maxOf(curDecayed, gapMs.coerceAtMost(2500.0))
              rxSpikeUpdatedNs = pktNowNs
            }
          }
          lastRxPacketNs = pktNowNs
        }
        when (pkt.msgType) {
          DirectStreamProtocol.MSG_VIDEO_INFO -> {
            val info = DirectStreamProtocol.parseVideoInfo(pkt.payload) ?: continue
            val isFirstVideoInfo = !videoInfoReceived
            videoInfoReceived = true
            sessionEstablished = true
            transientReconnectAttempts = 0
            runCatching { sock.soTimeout = 0 }
            streamWidth = info.streamWidth
            streamHeight = info.streamHeight
            captureWidth = info.captureWidth.coerceAtLeast(1)
            captureHeight = info.captureHeight.coerceAtLeast(1)
            _caretState.value = _caretState.value.copy(desktopHeight = info.streamHeight.coerceAtLeast(1))
            activeIsHevc = info.isHevc
            needIdrAfterConfig = true
            videoSeqGate = VideoSequenceGateState(needIdr = true, lastFedSeq = -1L)
            synchronized(cursorLock) {
              // Allow a migrated/rebound streamer process to restart shapeSeq from 0 cleanly.
              latestCursorShapeSeq = -1
              pendingMissingShapeHash = 0
            }
            mainHandler.post { onRemoteDesktopResized(info.streamWidth, info.streamHeight) }
            initOrResetDecoder(info.streamWidth, info.streamHeight, info.isHevc)
            val codecTag = if (info.isHevc) "HEVC" else "H.264"
            recoveryStreamRetries = 0
            hostUpdateRecovery.complete()
            val nextConnected = RdpSessionState.Connected(
              width = info.streamWidth,
              height = info.streamHeight,
              label = "串流 $codecTag",
              captureWidth = info.captureWidth,
              captureHeight = info.captureHeight,
            )
            if (_sessionState.value != nextConnected) {
              _sessionState.value = nextConnected
            }
            if (isFirstVideoInfo) {
              if (redirectClipboardEnabled && foregroundActive && hostFocusActive) {
                updateClipboardListenerRegistration(register = true)
              }
              mainHandler.post { handleInitialConnectClipboard() }
            }
          }

          DirectStreamProtocol.MSG_CURSOR_STATE -> {
            val cur = DirectStreamProtocol.parseCursorState(pkt.payload) ?: continue
            handleCursorPacket(cur)
          }

          DirectStreamProtocol.MSG_TUNNEL_METRICS -> {
            val tm = DirectStreamProtocol.parseTunnelMetrics(pkt.payload) ?: continue
            hostMetricsLossPct = tm.hostLossPercent
            hostMetricsCwndKB = tm.hostCwndKB
            hostMetricsRttMs = tm.hostRttMs
            hostMetricsCapKbps = tm.hostCapKbps
            if (tm.hostRetransTotal >= 0L) {
              hostMetricsRetransTotal = tm.hostRetransTotal
            }
            hostMetricsUpdatedMs = System.currentTimeMillis()
          }

          DirectStreamProtocol.MSG_VIDEO_FRAME -> {
            val frame = DirectStreamProtocol.parseVideoFrame(pkt.payload) ?: continue
            rxVideoFramesCounter.incrementAndGet()
            val t0 = System.nanoTime()
            feedDecoder(frame)
            feedTimeNsCounter.addAndGet(System.nanoTime() - t0)
          }

          DirectStreamProtocol.MSG_MIC_STATUS -> {
            if (gen == ioGeneration.get()) microphone.onStatus(pkt.payload)
          }

          DirectStreamProtocol.MSG_AUDIO_INFO -> {
            val info = DirectStreamProtocol.parseAudioInfo(pkt.payload) ?: continue
            audioPlayer.setVolume(clientAudioVolume)
            audioPlayer.setMuted(clientAudioMuted)
            audioPlayer.configure(info)
          }

          DirectStreamProtocol.MSG_AUDIO_FRAME -> {
            if (activeProfile?.redirectAudio != false) {
              val aFrame = DirectStreamProtocol.parseAudioFrame(pkt.payload) ?: continue
              audioPlayer.enqueue(aFrame)
            }
          }

          DirectStreamProtocol.MSG_CLIPBOARD_TEXT -> {
            handleRemoteClipboardPacket(pkt.payload)
          }

          DirectStreamProtocol.MSG_HOST_UPDATING -> {
            hostUpdatingSeen = true
            break
          }

          DirectStreamProtocol.MSG_HOST_AWAITING_CONSENT -> {
            val consentEv = DirectStreamProtocol.parseHostAwaitingConsent(pkt.payload)
            val extendUntil = SystemClock.elapsedRealtime() + consentEv.timeoutSec * 1000L + 5000L
            if (extendUntil > handshakeDeadlineMs) {
              handshakeDeadlineMs = extendUntil
            }
            if (!videoInfoReceived) {
              val targetLabel = consentEv.hostName.ifBlank { activeProfile?.name.orEmpty() }
              val detail = if (targetLabel.isNotBlank()) {
                "等待 $targetLabel 确认屏幕共享…"
              } else {
                "等待对方确认屏幕共享…"
              }
              _sessionState.value = RdpSessionState.Connecting(
                hostLabel = activeProfile?.name.orEmpty().ifBlank { targetLabel.ifBlank { "远程设备" } },
                detail = detail,
                isReconnecting = false,
              )
            }
          }

          DirectStreamProtocol.MSG_SESSION_ENDED -> {
            val ended = DirectStreamProtocol.parseSessionEnded(pkt.payload)
            enterSessionEnded(ended.reason, ended.by)
            return
          }

          DirectStreamProtocol.MSG_EXTEND_CONTROL -> {
            val ev = DirectStreamProtocol.parseExtendControl(pkt.payload) ?: continue
            _extendControlEvents.tryEmit(ev)
          }

          DirectStreamProtocol.MSG_DISPLAY_LIST -> {
            val list = DirectStreamProtocol.parseDisplayList(pkt.payload) ?: continue
            _displayList.value = list
          }

          DirectStreamProtocol.MSG_ENCODER_LIST -> {
            val encList = DirectStreamProtocol.parseEncoderList(pkt.payload) ?: continue
            _encoderList.value = encList
          }

          DirectStreamProtocol.MSG_CARET_POS -> {
            val caret = DirectStreamProtocol.parseCaretPos(pkt.payload) ?: continue
            val next = CaretFocusState(
              valid = caret.valid,
              x = caret.x,
              y = caret.y,
              height = caret.height,
              desktopHeight = streamHeight.coerceAtLeast(1),
            )
            if (next != _caretState.value) {
              Log.i(TAG, "Remote caret update: valid=${next.valid} pos=(${next.x},${next.y}) h=${next.height} streamH=${next.desktopHeight}")
              _caretState.value = next
            }
          }

          DirectStreamProtocol.MSG_IME_STATE -> {
            val next = DirectStreamProtocol.parseImeState(pkt.payload) ?: continue
            if (next != _remoteImeState.value) {
              _remoteImeState.value = next
            }
          }
        }
      }
      if (gen != ioGeneration.get()) return
      if (checkSessionEndedFromTunnel()) return
      val tunnelUpdating = hostUpdatingSeen ||
        (activeTunnelHandle > 0L && tunnelManager.getStatus(activeTunnelHandle)?.hostUpdating == true)
      val errMsg = if (!videoInfoReceived) {
        "被控端编码器未就绪"
      } else {
        "串流连接已中断"
      }
      val recDetail = HostUpdateRecoveryCoordinator.DEFAULT_STAGE2_DETAIL
      handleConnectionLossOrRecovery(
        gen = gen,
        tunnelUpdating = tunnelUpdating,
        recoveryDetail = recDetail,
        errorMessage = errMsg,
      )
    } catch (_: SocketTimeoutException) {
      if (checkSessionEndedFromTunnel()) return
      handleConnectionLossOrRecovery(
        gen = gen,
        tunnelUpdating = hostUpdatingSeen,
        recoveryDetail = HostUpdateRecoveryCoordinator.DEFAULT_STAGE2_DETAIL,
        errorMessage = "视频编码器响应超时",
      )
    } catch (t: Throwable) {
      if (gen != ioGeneration.get()) return
      if (checkSessionEndedFromTunnel()) return
      val tunnelUpdating = hostUpdatingSeen ||
        (activeTunnelHandle > 0L && tunnelManager.getStatus(activeTunnelHandle)?.hostUpdating == true)
      handleConnectionLossOrRecovery(
        gen = gen,
        tunnelUpdating = tunnelUpdating,
        recoveryDetail = HostUpdateRecoveryCoordinator.DEFAULT_STAGE2_DETAIL,
        errorMessage = "串流连接异常: ${t.message ?: t.javaClass.simpleName}",
      )
    }
  }

  private fun handleCursorPacket(cur: DirectStreamProtocol.CursorPacket) {
    val nowNs = System.nanoTime()
    val decodedBitmap: Bitmap? = if (
      cur.hasShape &&
      cur.shapeWidth > 0 &&
      cur.shapeHeight > 0 &&
      cur.rgba.size >= cur.shapeWidth * cur.shapeHeight * 4
    ) {
      createBitmap(cur.shapeWidth, cur.shapeHeight).apply {
        copyPixelsFromBuffer(ByteBuffer.wrap(cur.rgba, 0, cur.shapeWidth * cur.shapeHeight * 4))
      }
    } else {
      null
    }

    val state: CursorVisualState?
    val effRttMs = effectiveCursorRttMs(nowNs)
    val effJitterMs = latestTunnelStatus?.jitterMs ?: 0.0
    synchronized(cursorLock) {
      if (
        shouldIgnoreIdleOriginCursorPacket(
          packet = cur,
          hasDecodedShape = decodedBitmap != null,
          hadCursorUpdate = hasCursorUpdate,
          hasCachedBitmap = cursorBitmap != null,
          currentX = cursorX,
          currentY = cursorY,
        )
      ) {
        return
      }
      cursorVisible = cur.visible
      hasCursorUpdate = true
      val isFastPosPacket = !cur.hasShape
      if (cur.hasPosition) {
        val decision = evaluateRemoteCursorPosition(
          state = cursorSyncState,
          remoteX = cur.x,
          remoteY = cur.y,
          isFastPosPacket = isFastPosPacket,
          nowNs = nowNs,
          rttMs = effRttMs,
          jitterMs = effJitterMs,
        )
        cursorSyncState = decision.nextState
        if (decision.applyRemotePosition) {
          cursorX = cur.x
          cursorY = cur.y
        }
      }

      if (decodedBitmap != null || cur.shapeRef) {
        val isCachedProtocol = cur.shapeRef || cur.cacheStore
        if (!isCachedProtocol) {
          if (decodedBitmap != null) {
            cursorBitmap = decodedBitmap
            cursorHotX = cur.hotX
            cursorHotY = cur.hotY
          }
        } else {
          if (decodedBitmap != null && cur.cacheStore && cur.shapeHash != 0) {
            cursorShapeCache.put(cur.shapeHash, CachedCursorShape(decodedBitmap, cur.hotX, cur.hotY))
          }
          val seqNewer = latestCursorShapeSeq < 0 ||
            (((cur.shapeSeq - latestCursorShapeSeq) and 0xFF).let { if (it >= 128) it - 256 else it } > 0)
          if (seqNewer) {
            latestCursorShapeSeq = cur.shapeSeq
            if (decodedBitmap != null) {
              cursorBitmap = decodedBitmap
              cursorHotX = cur.hotX
              cursorHotY = cur.hotY
              pendingMissingShapeHash = 0
            } else if (cur.shapeRef && cur.shapeHash != 0) {
              val cached = cursorShapeCache.get(cur.shapeHash)
              if (cached != null) {
                cursorBitmap = cached.bitmap
                cursorHotX = cached.hotX
                cursorHotY = cached.hotY
                pendingMissingShapeHash = 0
              } else {
                pendingMissingShapeHash = cur.shapeHash
              }
            }
          } else if (decodedBitmap != null && pendingMissingShapeHash != 0 && cur.shapeHash == pendingMissingShapeHash) {
            cursorBitmap = decodedBitmap
            cursorHotX = cur.hotX
            cursorHotY = cur.hotY
            pendingMissingShapeHash = 0
          }
        }
      }

      val nextState = CursorVisualState(
        x = cursorX,
        y = cursorY,
        desktopWidth = streamWidth,
        desktopHeight = streamHeight,
        captureWidth = captureWidth,
        captureHeight = captureHeight,
        bitmap = cursorBitmap,
        hotX = cursorHotX,
        hotY = cursorHotY,
        visible = cursorVisible,
      )
      if (nextState == lastDispatchedCursorState) {
        state = null
      } else {
        lastDispatchedCursorState = nextState
        state = nextState
      }
    }
    if (state != null) {
      dispatchCursorState(state)
    }
  }

  private fun notifySurfaceRendered(targetSurface: Surface) {
    if (this.surface === targetSurface && boundCodecSurface === targetSurface &&
      lastNotifiedRenderedSurface !== targetSurface
    ) {
      lastNotifiedRenderedSurface = targetSurface
      surfaceFrameRenderedListener?.invoke(targetSurface)
    }
  }

  private fun initOrResetDecoder(width: Int, height: Int, isHevc: Boolean) {
    synchronized(decoderLock) {
      val targetSurface = surface ?: return
      if (!targetSurface.isValid) return

      needIdrAfterConfig = true
      videoSeqGate = VideoSequenceGateState(needIdr = true, lastFedSeq = -1L)
      decoderNeedsReset.set(false)
      releaseDecoder()

      val mime = if (isHevc) MediaFormat.MIMETYPE_VIDEO_HEVC else MediaFormat.MIMETYPE_VIDEO_AVC
      val preferredName = selectPreferredDecoderName(collectDecoderCandidates(), mime)
      var lastErr: Throwable? = null
      // Moonlight-style compatibility fallback ladder: explicitly instantiate hardware low-latency
      // decoder (e.g. c2.qti.hevc.decoder.low_latency) rather than default playback codec.
      for (tryNumber in 0..2) {
        var codec: MediaCodec? = null
        try {
          codec = if (preferredName != null) {
            MediaCodec.createByCodecName(preferredName)
          } else {
            MediaCodec.createDecoderByType(mime)
          }
          val format = MediaFormat.createVideoFormat(mime, width, height)
          applyMoonlightLowLatencyOptions(format, codec.codecInfo, tryNumber)
          codec.configure(format, targetSurface, null, 0)
          runCatching {
            codec.setOnFrameRenderedListener(
              { _, _, _ -> notifySurfaceRendered(targetSurface) },
              mainHandler,
            )
          }
          codec.start()

          mediaCodec = codec
          decoderConfiguredHevc = isHevc
          boundCodecSurface = targetSurface
          decoderRunning.set(true)
          renderThread = Thread({ renderOutputLoop(codec, targetSurface) }, "ldq-stream-render").apply { start() }
          val lowLatCaps = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
            runCatching {
              codec.codecInfo.getCapabilitiesForType(mime)
                .isFeatureSupported(MediaCodecInfo.CodecCapabilities.FEATURE_LowLatency)
            }.getOrDefault(false)
          } else {
            false
          }
          Log.i(
            TAG,
            "MediaCodec started ($mime ${width}x$height, profileTier=$tryNumber, codec=${codec.name}, lowLatency=$lowLatCaps)",
          )
          return
        } catch (t: Throwable) {
          lastErr = t
          runCatching { codec?.release() }
        }
      }
      Log.e(TAG, "Failed to start MediaCodec for $mime ${width}x$height", lastErr)
    }
  }

  private fun acquireLowLatencyWifiLock() {
    if (Build.VERSION.SDK_INT < Build.VERSION_CODES.Q) return
    runCatching {
      if (lowLatencyWifiLock == null) {
        val wifiMgr = appContext.getSystemService(Context.WIFI_SERVICE) as? WifiManager ?: return
        lowLatencyWifiLock = wifiMgr.createWifiLock(
          WifiManager.WIFI_MODE_FULL_LOW_LATENCY,
          "LdqRdpLowLatencyWifiLock",
        ).apply {
          setReferenceCounted(false)
        }
      }
      if (lowLatencyWifiLock?.isHeld == false) {
        lowLatencyWifiLock?.acquire()
      }
    }
  }

  private fun releaseLowLatencyWifiLock() {
    runCatching {
      if (lowLatencyWifiLock?.isHeld == true) {
        lowLatencyWifiLock?.release()
      }
    }
  }

  private fun releaseDecoder() {
    decoderRunning.set(false)
    renderThread?.interrupt()
    renderThread = null
    synchronized(decoderLock) {
      val oldCodec = mediaCodec
      mediaCodec = null
      decoderConfiguredHevc = false
      boundCodecSurface = null
      oldCodec?.let { codec ->
        runCatching { codec.setOnFrameRenderedListener(null, null) }
        runCatching { codec.stop() }
        runCatching { codec.release() }
      }
    }
  }

  private fun feedDecoder(frame: DirectStreamProtocol.VideoFramePacket) {
    var codec = mediaCodec
    val codecMismatch = codec != null && (decoderConfiguredHevc != frame.isHevc)
    if (decoderNeedsReset.compareAndSet(true, false) || codecMismatch) {
      if (surface == null) {
        needIdrAfterConfig = true
        videoSeqGate = VideoSequenceGateState(needIdr = true, lastFedSeq = -1L)
        return
      }
      if (codecMismatch) {
        Log.w(
          TAG,
          "Detected codec mismatch (decoderHevc=$decoderConfiguredHevc, frameHevc=${frame.isHevc}); resetting MediaCodec",
        )
        activeIsHevc = frame.isHevc
      }
      needIdrAfterConfig = true
      videoSeqGate = VideoSequenceGateState(needIdr = true, lastFedSeq = -1L)
      initOrResetDecoder(streamWidth, streamHeight, frame.isHevc)
      requestIdr()
      codec = mediaCodec ?: return
    } else if (codec == null) {
      if (surface == null) {
        needIdrAfterConfig = true
        videoSeqGate = VideoSequenceGateState(needIdr = true, lastFedSeq = -1L)
        return
      }
      synchronized(decoderLock) {
        if (mediaCodec == null && surface != null) {
          videoSeqGate = VideoSequenceGateState(needIdr = true, lastFedSeq = -1L)
          initOrResetDecoder(streamWidth, streamHeight, frame.isHevc)
        }
        codec = mediaCodec
      }
      if (codec == null) return
    }

    val curGate = videoSeqGate.let { if (needIdrAfterConfig && !it.needIdr) it.copy(needIdr = true) else it }
    val (nextGate, action) = evaluateVideoFrameGate(curGate, frame.seq, frame.isIdr)
    when (action) {
      VideoFrameGateAction.DROP_AND_REQUEST_IDR -> {
        seqGapsCounter.incrementAndGet()
        Log.w(
          TAG,
          "Detected video frame sequence gap (expected=${(curGate.lastFedSeq + 1L) and 0xFFFFFFFFL}, got=${frame.seq}), dropping P-frame and requesting IDR",
        )
        videoSeqGate = nextGate
        requestIdrThrottled(280L)
        return
      }
      VideoFrameGateAction.DROP_WAIT_IDR -> {
        videoSeqGate = nextGate
        requestIdrThrottled(600L)
        return
      }
      VideoFrameGateAction.FEED -> {
        videoSeqGate = nextGate
        needIdrAfterConfig = false
      }
    }

    try {
      val idx = codec.dequeueInputBuffer(60_000L)
      if (idx < 0) {
        // Input queue congested; drop delta tail cleanly and wait for the requested IDR.
        droppedInputFramesCounter.incrementAndGet()
        needIdrAfterConfig = true
        videoSeqGate = nextGate.copy(needIdr = true)
        requestIdr()
        return
      }
      val buf = codec.getInputBuffer(idx) ?: return
      buf.clear()
      if (buf.capacity() < frame.bitstream.size) {
        codec.queueInputBuffer(idx, 0, 0, frame.ptsUs, 0)
        needIdrAfterConfig = true
        videoSeqGate = nextGate.copy(needIdr = true)
        requestIdr()
        return
      }
      buf.put(frame.bitstream)
      val flags = if (frame.isIdr) {
        MediaCodec.BUFFER_FLAG_KEY_FRAME
      } else {
        0
      }
      codec.queueInputBuffer(idx, 0, frame.bitstream.size, frame.ptsUs, flags)
    } catch (t: Throwable) {
      if (mediaCodec === codec) {
        Log.w(TAG, "feedDecoder error: ${t.message}")
        needIdrAfterConfig = true
        videoSeqGate = nextGate.copy(needIdr = true)
        decoderNeedsReset.set(true)
        requestIdr()
      }
    }
  }

  private fun renderOutputLoop(codec: MediaCodec, targetSurface: Surface) {
    val info = MediaCodec.BufferInfo()
    var renderFallbackScheduled = false
    while (decoderRunning.get() && mediaCodec === codec) {
      try {
        var idx = codec.dequeueOutputBuffer(info, 16_000L)
        if (idx < 0) continue

        // Drain all queued decoded frames and render only the latest frame for minimum latency.
        var latestIdx = idx
        var dropped = 0
        while (true) {
          val next = codec.dequeueOutputBuffer(info, 0L)
          if (next >= 0) {
            codec.releaseOutputBuffer(latestIdx, false)
            latestIdx = next
            dropped++
          } else {
            break
          }
        }
        codec.releaseOutputBuffer(latestIdx, System.nanoTime())
        if (!renderFallbackScheduled && lastNotifiedRenderedSurface !== targetSurface) {
          renderFallbackScheduled = true
          // Primary notification comes from MediaCodec.OnFrameRenderedListener once SurfaceFlinger
          // latches the decoded frame; this brief fallback handles devices that omit that callback.
          mainHandler.postDelayed({ notifySurfaceRendered(targetSurface) }, 120L)
        }
        val renderNowMs = SystemClock.elapsedRealtime()
        val prevRenderMs = lastRenderElapsedMs
        if (prevRenderMs > 0L) {
          val gapMs = (renderNowMs - prevRenderMs).coerceAtLeast(0L)
          maxRenderGapMsWindow.accumulateAndGet(gapMs) { a, b -> maxOf(a, b) }
          if (gapMs > 150L) {
            freezeMsWindow.addAndGet(gapMs - 150L)
          }
        }
        lastRenderElapsedMs = renderNowMs
        decodedFramesCounter.addAndGet((1 + dropped).toLong())
        if (dropped > 0) {
          droppedRenderFramesCounter.addAndGet(dropped.toLong())
        }
      } catch (_: InterruptedException) {
        break
      } catch (t: Throwable) {
        if (decoderRunning.get() && mediaCodec === codec) {
          Log.w(TAG, "renderOutputLoop exception: ${t.message}")
          decoderNeedsReset.set(true)
        }
        break
      }
    }
  }

  private fun startStatsLoop(gen: Long) {
    lastStatsMs = System.currentTimeMillis()
    lastRxBytes = 0L
    lastTxBytes = 0L
    lastRxVideoFrames = 0L
    lastDecodedFrames = 0L
    lastDroppedRenderFrames = 0L
    lastDroppedInputFrames = 0L
    lastFeedTimeNs = 0L
    lastSeqGaps = seqGapsCounter.get()
    lastIdrReqs = idrReqsCounter.get()
    maxRenderGapMsWindow.set(0L)
    freezeMsWindow.set(0L)
    lastRenderElapsedMs = 0L
    decoderNeedsReset.set(false)
    _caretState.value = CaretFocusState()
    _remoteImeState.value = DirectStreamProtocol.HostImeState()
    consecutiveZeroVideoSecs = 0
    consecutiveWaitingIdrSecs = 0
    lastStallIdrReqMs = 0L
    statsFuture?.cancel(true)
    statsFuture = statsScheduler.scheduleWithFixedDelay(
      {
        if (gen != ioGeneration.get()) return@scheduleWithFixedDelay
        microphone.checkTimeout()
        val now = System.currentTimeMillis()
        val dtSec = ((now - lastStatsMs).coerceAtLeast(250L)) / 1000.0
        val rxNow = rxBytesCounter.get()
        val rxVidNow = rxVideoFramesCounter.get()
        val fpsNow = decodedFramesCounter.get()
        val dropOutNow = droppedRenderFramesCounter.get()
        val dropInNow = droppedInputFramesCounter.get()
        val feedNsNow = feedTimeNsCounter.get()
        val rxPerSec = ((rxNow - lastRxBytes) / dtSec).toLong().coerceAtLeast(0L)
        val dRxVid = (rxVidNow - lastRxVideoFrames).coerceAtLeast(0L)
        val dDecVid = (fpsNow - lastDecodedFrames).coerceAtLeast(0L)
        val rxFps = (dRxVid / dtSec).toInt().coerceAtLeast(0)
        val fps = (dDecVid / dtSec).toInt().coerceAtLeast(0)
        val dOut = (dropOutNow - lastDroppedRenderFrames).coerceAtLeast(0L)
        val dIn = (dropInNow - lastDroppedInputFrames).coerceAtLeast(0L)
        val dFeedMs = (feedNsNow - lastFeedTimeNs).coerceAtLeast(0L) / 1_000_000.0
        val seqGapsNow = seqGapsCounter.get()
        val idrReqsNow = idrReqsCounter.get()
        val dSeqGaps = (seqGapsNow - lastSeqGaps).coerceAtLeast(0L)
        val dIdrReqs = (idrReqsNow - lastIdrReqs).coerceAtLeast(0L)
        val maxGapMs = maxRenderGapMsWindow.getAndSet(0L)
        val freezeMs = freezeMsWindow.getAndSet(0L)
        lastStatsMs = now
        lastRxBytes = rxNow
        lastRxVideoFrames = rxVidNow
        lastDecodedFrames = fpsNow
        lastDroppedRenderFrames = dropOutNow
        lastDroppedInputFrames = dropInNow
        lastFeedTimeNs = feedNsNow
        lastSeqGaps = seqGapsNow
        lastIdrReqs = idrReqsNow

        if (socket?.isConnected == true && videoInfoReceived && surface?.isValid == true) {
          // Use raw frame deltas instead of truncated integer FPS so ~1fps static-desktop
          // keepalives (1 / 1.02s -> .toInt() == 0) never trigger bogus IDR storms or disconnects.
          if (dDecVid > 0L) {
            consecutiveZeroVideoSecs = 0
            consecutiveWaitingIdrSecs = 0
          } else {
            if (dRxVid == 0L) {
              consecutiveZeroVideoSecs++
              consecutiveWaitingIdrSecs = 0
            } else {
              consecutiveZeroVideoSecs = 0
              if (needIdrAfterConfig) {
                consecutiveWaitingIdrSecs++
              } else {
                consecutiveWaitingIdrSecs = 0
              }
            }
            if ((consecutiveZeroVideoSecs >= 2 || consecutiveWaitingIdrSecs >= 1) &&
              now - lastStallIdrReqMs >= 750L
            ) {
              lastStallIdrReqMs = now
              Log.w(
                TAG,
                "Video stall detected (rxFps=$rxFps decFps=$fps zeroSecs=$consecutiveZeroVideoSecs waitIdrSecs=$consecutiveWaitingIdrSecs), requesting IDR",
              )
              requestIdr()
            }
          }
        } else {
          consecutiveZeroVideoSecs = 0
          consecutiveWaitingIdrSecs = 0
        }

        val h = activeTunnelHandle
        if (h > 0L) {
          tunnelManager.getStatus(h)?.let { latestTunnelStatus = it }
        }

        val curProf = activeProfile
        val tunnelSnap = latestTunnelStatus
        if (sessionEndedReason.isNotBlank() || tunnelSnap?.sessionEndedReason?.isNotBlank() == true) {
          val reason = tunnelSnap?.sessionEndedReason?.ifBlank { sessionEndedReason } ?: sessionEndedReason
          val by = tunnelSnap?.sessionEndedBy?.ifBlank { sessionEndedBy } ?: sessionEndedBy
          enterSessionEnded(reason, by)
          return@scheduleWithFixedDelay
        }
        if (tunnelSnap?.hostUpdating == true && curProf != null) {
          enterHostUpdateWait(curProf)
          return@scheduleWithFixedDelay
        }
        val netemActive = !activeDebugNetemSpec.equals("off", ignoreCase = true) ||
          !tunnelSnap?.debugNetemPreset.isNullOrBlank()
        val tunnelDisconnected = tunnelSnap != null && !tunnelSnap.connected
        if (hostUpdateRecovery.isActive()) {
          if (tunnelDisconnected && gen == ioGeneration.get()) {
            recoveryStreamRetries = 0
            ioGeneration.incrementAndGet()
            cleanupConnection()
            hostUpdateRecovery.notifyAttemptFailed(HostUpdateRecoveryCoordinator.DEFAULT_STAGE2_DETAIL)
          }
          return@scheduleWithFixedDelay
        }
        if (!netemActive &&
          curProf != null && curProf.transportMode != TransportMode.DIRECT_TCP &&
          (tunnelDisconnected || (videoInfoReceived && consecutiveZeroVideoSecs >= 8)) &&
          !routeSwitchInFlight && (now - lastAutoRouteSwitchMs >= 15_000L)
        ) {
          val failoverTarget = selectFailoverRouteTarget(
            profile = curProf,
            tunnelSnap = tunnelSnap,
            currentPreferredRoute = preferredTunnelRoute,
            currentPreferredAddr = preferredTunnelAddr,
            forceSwitchAltRelay = curProf.autoSwitchRelay,
            clearPinnedWhenUnavailable = false,
          )
          routeSwitchInFlight = true
          lastAutoRouteSwitchMs = now
          preferredTunnelRoute = failoverTarget.route
          preferredTunnelAddr = failoverTarget.addr
          Log.w(
            TAG,
            "Stream blackout detected (zeroSecs=$consecutiveZeroVideoSecs tunnelConnected=${tunnelSnap?.connected}), auto-reconnecting via route=${failoverTarget.route.ifBlank { "auto" }} addr=${failoverTarget.addr}",
          )
          mainHandler.post {
            if (gen == ioGeneration.get() && !manualDisconnect && !hostUpdateRecovery.isActive()) {
              connectInternal(curProf, isAutoFailover = true)
            }
          }
          return@scheduleWithFixedDelay
        }
        val freshHostMetrics = hostMetricsUpdatedMs > 0L && (now - hostMetricsUpdatedMs) < 4000L
        val txNow = maxOf(txBytesCounter.get(), tunnelSnap?.bytesSent ?: 0L)
        val txDelta = if (txNow >= lastTxBytes) txNow - lastTxBytes else txNow
        val txPerSec = (txDelta / dtSec).toLong().coerceAtLeast(0L)
        lastTxBytes = txNow
        var base = ConnectionStats(
          rxBytesPerSec = rxPerSec,
          txBytesPerSec = txPerSec,
          totalRxBytes = rxNow,
          totalTxBytes = txNow,
          fps = fps,
          codecLabel = if (activeIsHevc) "HEVC" else "H.264",
          targetBitrateMbps = curProf?.targetBitrateMbps ?: 0,
          transportLabel = curProf?.transportMode?.shortLabel ?: "直连",
          activeTunnelMode = when (curProf?.transportMode) {
            TransportMode.RELAY_ONLY -> "relay"
            TransportMode.DIRECT_TCP -> "tcp"
            else -> ""
          },
          packetLossPercent = if (freshHostMetrics) hostMetricsLossPct else 0.0,
          retransTotal = if (hostMetricsRetransTotal >= 0L) hostMetricsRetransTotal else 0L,
          serverBandwidthKbps = if (freshHostMetrics) hostMetricsCapKbps else 0L,
        )
        tunnelSnap?.let { base = base.withTunnelStatus(it) }
        if (freshHostMetrics && hostMetricsLossPct > base.packetLossPercent) {
          base = base.copy(packetLossPercent = hostMetricsLossPct)
        }
        val activeLabel = when {
          preferredTunnelRoute.isNotBlank() && tunnelSnap != null &&
            tunnelSnap.modeLabel.isNotBlank() && !tunnelSnap.modeLabel.contains("自动") ->
            "${tunnelSnap.modeLabel} (自动)"
          else -> base.transportLabel
        }
        base = base.copy(transportLabel = activeLabel)
        val spfOverride = curProf?.id?.let { com.ldq.rdp.tunnel.StandalonePortForwardManager.statusesFor(it) }
        if (spfOverride != null) {
          base = base.copy(
            portForwardStatuses = spfOverride.first,
            reverseForwardUnsupported = spfOverride.second,
          )
        }
        _connectionStats.value = base
        if (rxVidNow > 0 || fpsNow > 0) {
          val avgFeedMs = if (rxFps > 0) dFeedMs / rxFps else 0.0
          val cwndLog = if (freshHostMetrics) hostMetricsCwndKB else (tunnelSnap?.hostCwndKB ?: 0)
          val capLog = if (freshHostMetrics) hostMetricsCapKbps else (tunnelSnap?.hostCapKbps ?: 0L)
          Log.i(
            TAG,
            "[rx-perf] route=${base.activeRoute.ifBlank { base.activeTunnelMode }} rxFps=$rxFps decFps=$fps dropIn=$dIn dropOut=$dOut avgFeed=${"%.2f".format(avgFeedMs)}ms rxMbps=${"%.2f".format(rxPerSec * 8.0 / 1_000_000.0)} rtt=${"%.1f".format(base.rttMs)} jit=${"%.1f".format(base.jitterMs)} loss=${"%.2f".format(base.packetLossPercent)}% cwndKB=$cwndLog capKbps=$capLog",
          )
        }
        if (netemActive && videoInfoReceived) {
          val simPreset = tunnelSnap?.debugNetemPreset?.takeIf { it.isNotBlank() } ?: activeDebugNetemSpec
          val capLog = if (freshHostMetrics) hostMetricsCapKbps else (tunnelSnap?.hostCapKbps ?: 0L)
          Log.i(
            TAG,
            "[weaknet-telemetry] preset=$simPreset decFps=$fps rxFps=$rxFps maxGapMs=$maxGapMs freezeMs=$freezeMs seqGaps=$dSeqGaps idrReqs=$dIdrReqs rttMs=${"%.1f".format(base.rttMs)} lossPct=${"%.2f".format(base.packetLossPercent)} kbps=$capLog",
          )
        }
        val nextTarget = if (!netemActive && tunnelSnap != null && curProf != null &&
          !routeSwitchInFlight && (now - lastAutoRouteSwitchMs >= 20_000L)
        ) {
          TunnelClientManager.resolveAutoSwitchRouteTarget(tunnelSnap, curProf)
        } else {
          null
        }
        if (nextTarget != null) {
          routeSwitchInFlight = true
          lastAutoRouteSwitchMs = now
          preferredTunnelRoute = nextTarget.route
          preferredTunnelAddr = nextTarget.addr
          Log.w(
            TAG,
            "Auto switching route ${tunnelSnap?.activeRoute}(${tunnelSnap?.activeAddr}) -> ${nextTarget.route}(${nextTarget.addr}) (${tunnelSnap?.switchReason.orEmpty().ifBlank { "quality" }})",
          )
          mainHandler.post {
            if (gen == ioGeneration.get() && !manualDisconnect && !hostUpdateRecovery.isActive()) {
              connectInternal(curProf!!, isAutoFailover = true)
            }
          }
        }
      },
      1000L,
      1000L,
      TimeUnit.MILLISECONDS,
    )
  }

  private fun effectiveBitrateMbps(configuredMbps: Int): Int =
    if (configuredMbps <= 0) DEFAULT_STREAM_BITRATE_MBPS
    else configuredMbps.coerceIn(1, com.ldq.rdp.model.ConnectionProfile.MAX_STREAM_BITRATE_MBPS)

  internal enum class VideoFrameGateAction {
    FEED,
    DROP_WAIT_IDR,
    DROP_AND_REQUEST_IDR,
  }

  internal data class VideoSequenceGateState(
    val needIdr: Boolean = true,
    val lastFedSeq: Long = -1L,
  )

  internal data class RemoteCursorSyncState(
    val hasLocalMove: Boolean = false,
    val awaitingLocalEchoSync: Boolean = false,
    val lastLocalTargetX: Int = 0,
    val lastLocalTargetY: Int = 0,
    val lastLocalMoveNs: Long = 0L,
    val lastFastCursorPosNs: Long = 0L,
  )

  internal data class RemoteCursorSyncDecision(
    val nextState: RemoteCursorSyncState,
    val applyRemotePosition: Boolean,
  )

  internal data class DecoderCandidate(
    val name: String,
    val isEncoder: Boolean,
    val isSoftwareOnly: Boolean,
    val isAlias: Boolean,
    val supportedTypes: List<String>,
    val lowLatencyTypes: List<String>,
  )

  internal data class TransientReconnectPlan(
    val shouldRetry: Boolean,
    val nextAttempt: Int = 0,
    val delayMs: Long = 0L,
    val nextPreferredRoute: String = "",
    val nextPreferredAddr: String = "",
  )

  companion object {
    private const val TAG = "DirectStreamEngine"
    private const val STREAM_DIRECT_TCP_PORT = 34890
    private const val INITIAL_HANDSHAKE_TIMEOUT_MS = 20000
    private const val RECOVERY_HANDSHAKE_TIMEOUT_MS = INITIAL_HANDSHAKE_TIMEOUT_MS
    private const val SURFACE_SWAP_IDR_CHECK_MS = 500L
    private const val MAX_RECOVERY_SAME_TUNNEL_RETRIES = 3
    internal const val MAX_TRANSIENT_RECONNECT_ATTEMPTS = 5
    private const val DEFAULT_STREAM_BITRATE_MBPS = 15
    private const val RECENT_CLIPBOARD_AGE_MS = 45_000L
    private const val CURSOR_ECHO_CONVERGE_TOLERANCE_PX = 4
    internal const val CLIPBOARD_SYNC_LABEL = "LDQ"

    internal fun computeTransientReconnectDelayMs(attempt: Int): Long =
      when {
        attempt <= 1 -> 250L
        attempt == 2 -> 800L
        attempt == 3 -> 1500L
        attempt == 4 -> 2500L
        else -> 4000L
      }

    internal fun selectFailoverRouteTarget(
      profile: ConnectionProfile,
      tunnelSnap: TunnelStatusSnapshot?,
      currentPreferredRoute: String,
      currentPreferredAddr: String,
      forceSwitchAltRelay: Boolean,
      clearPinnedWhenUnavailable: Boolean,
    ): RouteSwitchTarget {
      val canSelectAltRelay =
        forceSwitchAltRelay || profile.autoSwitchRelay || profile.transportMode == TransportMode.RELAY_ONLY
      val curActiveAddr = tunnelSnap?.activeAddr?.ifBlank { tunnelSnap.remoteAddr }.orEmpty()
      val isSameEndpoint = { kind: String, addr: String ->
        kind.equals(tunnelSnap?.activeRoute, ignoreCase = true) &&
          (addr.isBlank() || curActiveAddr.isBlank() || addr.equals(curActiveAddr, ignoreCase = true))
      }
      val recTarget = tunnelSnap?.recommendedRoute?.takeIf { recKind ->
        recKind.isNotBlank() &&
          !isSameEndpoint(recKind, tunnelSnap.recommendedAddr) &&
          (profile.transportMode != TransportMode.RELAY_ONLY || TunnelClientManager.isRelayRoute(recKind)) &&
          (canSelectAltRelay || !TunnelClientManager.isRelayRoute(recKind)) &&
          (!TunnelClientManager.isRelayRoute(recKind) || !TunnelClientManager.isRouteRelayDisabled(tunnelSnap, recKind, tunnelSnap.recommendedAddr))
      }?.let { RouteSwitchTarget(it, tunnelSnap.recommendedAddr) }

      val fallbackCand = tunnelSnap?.candidateStats?.firstOrNull { cand ->
        if (!cand.reachable || cand.relayDisabled || isSameEndpoint(cand.kind, cand.addr)) {
          false
        } else if (profile.transportMode == TransportMode.RELAY_ONLY && !TunnelClientManager.isRelayRoute(cand.kind)) {
          false
        } else if (!TunnelClientManager.isRelayRoute(cand.kind)) {
          true
        } else {
          canSelectAltRelay &&
            !TunnelClientManager.isRouteRelayDisabled(tunnelSnap, cand.kind, cand.addr) &&
            TunnelClientManager.isRelayRttAcceptableForAutoSwitch(tunnelSnap.rttMs, cand.rttMs)
        }
      }?.let { RouteSwitchTarget(it.kind, it.addr) }

      val target = recTarget ?: fallbackCand
      if (target != null && target.route.isNotBlank()) {
        return target
      }
      if (clearPinnedWhenUnavailable ||
        (TunnelClientManager.isRelayRoute(currentPreferredRoute) && !profile.autoSwitchRelay)
      ) {
        return RouteSwitchTarget("", "")
      }
      return RouteSwitchTarget(currentPreferredRoute, currentPreferredAddr)
    }

    internal fun evaluateTransientReconnectPlan(
      manualDisconnect: Boolean,
      sessionEstablished: Boolean,
      currentAttempts: Int,
      profile: ConnectionProfile?,
      tunnelSnap: TunnelStatusSnapshot?,
      currentPreferredRoute: String,
      currentPreferredAddr: String,
      sessionEndedReason: String = "",
    ): TransientReconnectPlan {
      if (manualDisconnect ||
        sessionEndedReason.isNotBlank() ||
        tunnelSnap?.sessionEndedReason?.isNotBlank() == true ||
        !sessionEstablished ||
        profile == null ||
        profile.transportMode == TransportMode.DIRECT_TCP ||
        currentAttempts >= MAX_TRANSIENT_RECONNECT_ATTEMPTS
      ) {
        return TransientReconnectPlan(shouldRetry = false)
      }
      val nextAttempt = currentAttempts + 1
      val target = if (nextAttempt == 1) {
        val cand = selectFailoverRouteTarget(
          profile = profile,
          tunnelSnap = tunnelSnap,
          currentPreferredRoute = currentPreferredRoute,
          currentPreferredAddr = currentPreferredAddr,
          forceSwitchAltRelay = profile.autoSwitchRelay,
          clearPinnedWhenUnavailable = true,
        )
        // In P2P_FIRST mode, avoid pinning onto a relay after disconnect so reconnect can re-punch P2P.
        if (profile.transportMode == TransportMode.RELAY_ONLY ||
          (cand.route.isNotBlank() && !TunnelClientManager.isRelayRoute(cand.route))
        ) {
          cand
        } else {
          RouteSwitchTarget("", "")
        }
      } else {
        // After the first retry also fails, always re-probe all P2P + relay routes from scratch.
        RouteSwitchTarget("", "")
      }
      return TransientReconnectPlan(
        shouldRetry = true,
        nextAttempt = nextAttempt,
        delayMs = computeTransientReconnectDelayMs(nextAttempt),
        nextPreferredRoute = target.route,
        nextPreferredAddr = target.addr,
      )
    }

    internal fun computeLocalCursorHoldNs(rttMs: Double, jitterMs: Double): Long {
      val safeRtt = rttMs.coerceAtLeast(0.0)
      val safeJitter = jitterMs.coerceAtLeast(0.0)
      val holdMs = (safeRtt * 2.0 + safeJitter * 4.0 + 400.0).coerceIn(1200.0, 3500.0)
      return (holdMs * 1_000_000.0).toLong()
    }

    internal fun computeMinEchoConfirmNs(rttMs: Double): Long {
      val confirmMs = (rttMs.coerceAtLeast(0.0) * 0.9).coerceIn(25.0, 1200.0)
      return (confirmMs * 1_000_000.0).toLong()
    }

    internal fun computeMouseMoveMinIntervalNs(rttMs: Double): Long =
      when {
        rttMs > 250.0 -> 25_000_000L
        rttMs > 80.0 -> 14_000_000L
        else -> 8_000_000L
      }

    internal fun evaluateRemoteCursorPosition(
      state: RemoteCursorSyncState,
      remoteX: Int,
      remoteY: Int,
      isFastPosPacket: Boolean,
      nowNs: Long,
      rttMs: Double,
      jitterMs: Double,
    ): RemoteCursorSyncDecision {
      val fastGuardMs = (rttMs.coerceAtLeast(0.0) * 1.5).coerceIn(250.0, 2000.0)
      val fastGuardNs = (fastGuardMs * 1_000_000.0).toLong()
      val nextFastNs = if (isFastPosPacket) nowNs else state.lastFastCursorPosNs

      if (!state.hasLocalMove) {
        return RemoteCursorSyncDecision(
          nextState = state.copy(lastFastCursorPosNs = nextFastNs),
          applyRemotePosition = true,
        )
      }

      if (state.awaitingLocalEchoSync) {
        val elapsedNs = (nowNs - state.lastLocalMoveNs).coerceAtLeast(0L)
        val converged = abs(remoteX - state.lastLocalTargetX) <= CURSOR_ECHO_CONVERGE_TOLERANCE_PX &&
          abs(remoteY - state.lastLocalTargetY) <= CURSOR_ECHO_CONVERGE_TOLERANCE_PX
        if (converged && elapsedNs >= computeMinEchoConfirmNs(rttMs)) {
          return RemoteCursorSyncDecision(
            nextState = state.copy(
              awaitingLocalEchoSync = false,
              lastFastCursorPosNs = nextFastNs,
            ),
            applyRemotePosition = false,
          )
        }
        if (elapsedNs < computeLocalCursorHoldNs(rttMs, jitterMs)) {
          return RemoteCursorSyncDecision(
            nextState = state.copy(lastFastCursorPosNs = nextFastNs),
            applyRemotePosition = false,
          )
        }
        // Exceeded maximum RTT-scaled convergence window; fall through to allow host authority.
        val apply = isFastPosPacket || (nowNs - state.lastFastCursorPosNs) >= fastGuardNs
        return RemoteCursorSyncDecision(
          nextState = state.copy(
            awaitingLocalEchoSync = false,
            lastFastCursorPosNs = nextFastNs,
          ),
          applyRemotePosition = apply,
        )
      }

      val apply = isFastPosPacket || (nowNs - state.lastFastCursorPosNs) >= fastGuardNs
      return RemoteCursorSyncDecision(
        nextState = state.copy(lastFastCursorPosNs = nextFastNs),
        applyRemotePosition = apply,
      )
    }

    internal fun evaluateVideoFrameGate(
      state: VideoSequenceGateState,
      frameSeq: Long,
      isIdr: Boolean,
    ): Pair<VideoSequenceGateState, VideoFrameGateAction> {
      val normSeq = frameSeq and 0xFFFFFFFFL
      if (isIdr) {
        return VideoSequenceGateState(needIdr = false, lastFedSeq = normSeq) to VideoFrameGateAction.FEED
      }
      if (state.needIdr) {
        return state to VideoFrameGateAction.DROP_WAIT_IDR
      }
      if (state.lastFedSeq >= 0L) {
        val expectedNext = (state.lastFedSeq + 1L) and 0xFFFFFFFFL
        if (normSeq != expectedNext) {
          return state.copy(needIdr = true) to VideoFrameGateAction.DROP_AND_REQUEST_IDR
        }
      }
      return state.copy(lastFedSeq = normSeq) to VideoFrameGateAction.FEED
    }

    internal fun computeRemainingHandshakeTimeoutMs(
      deadlineElapsedMs: Long,
      nowElapsedMs: Long,
    ): Int {
      val rem = deadlineElapsedMs - nowElapsedMs
      return if (rem <= 0L) 0 else rem.coerceAtMost(Int.MAX_VALUE.toLong()).toInt()
    }

    internal fun shouldPushInitialLocalClipboard(
      clipLabel: String?,
      timestampMs: Long,
      nowMs: Long,
    ): Boolean {
      if (clipLabel == CLIPBOARD_SYNC_LABEL || timestampMs <= 0L) return false
      val ageMs = nowMs - timestampMs
      return ageMs in 0L..RECENT_CLIPBOARD_AGE_MS
    }

    internal fun packMoveCoords(x: Int, y: Int): Long =
      ((x.toLong() and 0xFFFFL) shl 16) or (y.toLong() and 0xFFFFL)

    internal fun unpackMoveX(packed: Long): Int = ((packed ushr 16) and 0xFFFFL).toInt()

    internal fun unpackMoveY(packed: Long): Int = (packed and 0xFFFFL).toInt()

    /**
     * Converts Android [android.view.MotionEvent.AXIS_HSCROLL] / [android.view.MotionEvent.AXIS_VSCROLL]
     * values into signed Windows `WHEEL_DELTA` increments without inverting vertical polarity.
     */
    internal fun scaleWheelDelta(delta: Float): Int =
      (delta * 120f).roundToInt().coerceIn(Short.MIN_VALUE.toInt(), Short.MAX_VALUE.toInt())

    /**
     * Selects the best non-alias hardware decoder for [mime], preferring components that
     * explicitly advertise `FEATURE_LowLatency` (such as `c2.qti.hevc.decoder.low_latency`) over
     * standard playback codecs listed earlier in `MediaCodecList`.
     */
    internal fun selectPreferredDecoderName(
      candidates: List<DecoderCandidate>,
      mime: String,
    ): String? {
      val hardware = candidates.filter { cand ->
        !cand.isEncoder &&
          !cand.isSoftwareOnly &&
          !cand.isAlias &&
          cand.supportedTypes.any { it.equals(mime, ignoreCase = true) }
      }
      return hardware.firstOrNull { cand ->
        cand.lowLatencyTypes.any { it.equals(mime, ignoreCase = true) }
      }?.name ?: hardware.firstOrNull()?.name
    }

    private fun collectDecoderCandidates(): List<DecoderCandidate> =
      runCatching {
        MediaCodecList(MediaCodecList.REGULAR_CODECS).codecInfos.map { info ->
          val softwareOnly = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            info.isSoftwareOnly
          } else {
            info.name.startsWith("OMX.google.", ignoreCase = true) ||
              info.name.startsWith("c2.android.", ignoreCase = true)
          }
          val isAlias = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) info.isAlias else false
          val types = info.supportedTypes.toList()
          val lowLatTypes = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
            types.filter { type ->
              runCatching {
                info.getCapabilitiesForType(type)
                  .isFeatureSupported(MediaCodecInfo.CodecCapabilities.FEATURE_LowLatency)
              }.getOrDefault(false)
            }
          } else if (info.name.contains("low_latency", ignoreCase = true)) {
            types
          } else {
            emptyList()
          }
          DecoderCandidate(
            name = info.name,
            isEncoder = info.isEncoder,
            isSoftwareOnly = softwareOnly,
            isAlias = isAlias,
            supportedTypes = types,
            lowLatencyTypes = lowLatTypes,
          )
        }
      }.getOrDefault(emptyList())

    fun supportsHardwareHevc(): Boolean {
      return runCatching {
        MediaCodecList(MediaCodecList.REGULAR_CODECS).codecInfos.any { info ->
          !info.isEncoder && info.supportedTypes.any { it.equals(MediaFormat.MIMETYPE_VIDEO_HEVC, ignoreCase = true) }
        }
      }.getOrDefault(false)
    }

    fun resolvePreferHevcFlag(preferHevcSetting: Boolean, decoderSupportsHevc: Boolean): Boolean =
      preferHevcSetting && decoderSupportsHevc

    /**
     * Applies Moonlight's low-latency MediaCodec options tailored for Qualcomm Snapdragon and
     * standard Android 11+ hardware decoders with progressive compatibility fallback.
     */
    fun applyMoonlightLowLatencyOptions(
      format: MediaFormat,
      codecInfo: MediaCodecInfo,
      tryNumber: Int,
    ) {
      if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
        val caps = codecInfo.getCapabilitiesForType(format.getString(MediaFormat.KEY_MIME) ?: return)
        if (caps.isFeatureSupported(MediaCodecInfo.CodecCapabilities.FEATURE_LowLatency)) {
          format.setInteger(MediaFormat.KEY_LOW_LATENCY, 1)
        }
      }

      if (tryNumber <= 1) {
        format.setInteger(MediaFormat.KEY_OPERATING_RATE, Short.MAX_VALUE.toInt())
        format.setInteger(MediaFormat.KEY_PRIORITY, 0)
      }

      // Note: omit vendor.qti-ext-dec-picture-order.enable because Intel QSV HEVC emits slice_type=0 (GPB B-slices)
      // even when BPictureCount=0, which corrupts motion references under forced decode-order output on qti.
      if (tryNumber == 0 && codecInfo.name.contains("qti", ignoreCase = true)) {
        format.setInteger("vendor.qti-ext-dec-low-latency.enable", 1)
      }
    }

    /**
     * Suppresses DXGI's uninitialized (0, 0) pointer packet when no pointer shape,
     * cache reference, hide signal, or real cursor coordinate has been observed yet.
     */
    internal fun shouldIgnoreIdleOriginCursorPacket(
      packet: DirectStreamProtocol.CursorPacket,
      hasDecodedShape: Boolean,
      hadCursorUpdate: Boolean,
      hasCachedBitmap: Boolean,
      currentX: Int,
      currentY: Int,
    ): Boolean {
      return !hadCursorUpdate &&
        !hasCachedBitmap &&
        !hasDecodedShape &&
        !packet.shapeRef &&
        packet.visible &&
        packet.x == 0 &&
        packet.y == 0 &&
        currentX == 0 &&
        currentY == 0
    }

    /**
     * Keeps remote-hidden cursor visibility (`visible == false`, e.g. Windows DWM-baked SC_SIZE
     * border drags or FPS mouse-look) suppressed during local pointer moves/clicks so the overlay
     * cursor does not double-render on top of the video frame.
     */
    internal fun resolveLocalMoveCursorVisible(
      hasCursorUpdate: Boolean,
      currentVisible: Boolean,
    ): Boolean = if (hasCursorUpdate) currentVisible else true
  }
}
