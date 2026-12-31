package com.ldq.rdp.rdp

import android.view.Surface
import com.ldq.rdp.input.RdpScancode
import com.ldq.rdp.model.AndroidResolutionPolicy
import com.ldq.rdp.model.CodecMode
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.SessionProtocol
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch

/**
 * Delegates [RdpEngine] calls cleanly between [FreeRdpEngine] (RDP) and [DirectStreamEngine]
 * (non-RDP low-latency video streaming) so the user can toggle session protocols seamlessly
 * without leaving [RemoteSessionActivity].
 */
class SwitchableRdpEngine(
  scope: CoroutineScope,
  private val freeRdpEngine: FreeRdpEngine,
  private val directStreamEngine: DirectStreamEngine,
  initialProtocol: SessionProtocol,
) : RdpEngine {

  private val _sessionState = MutableStateFlow<RdpSessionState>(RdpSessionState.Idle)
  override val sessionState: StateFlow<RdpSessionState> = _sessionState.asStateFlow()

  private val _connectionStats = MutableStateFlow(ConnectionStats())
  override val connectionStats: StateFlow<ConnectionStats> = _connectionStats.asStateFlow()

  private val _caretState = MutableStateFlow(CaretFocusState())
  override val caretState: StateFlow<CaretFocusState> = _caretState.asStateFlow()

  private val _remoteImeState = MutableStateFlow(DirectStreamProtocol.HostImeState())
  override val remoteImeState: StateFlow<DirectStreamProtocol.HostImeState> = _remoteImeState.asStateFlow()

  private val _pendingCertPrompt = MutableStateFlow<DirectCertPrompt?>(null)
  override val pendingCertPrompt: StateFlow<DirectCertPrompt?> = _pendingCertPrompt.asStateFlow()

  override val extendControlEvents: SharedFlow<DirectStreamProtocol.ExtendControlEvent> =
    directStreamEngine.extendControlEvents

  val displayList: StateFlow<DirectStreamProtocol.HostDisplayListState> =
    directStreamEngine.displayList

  val encoderList: StateFlow<DirectStreamProtocol.HostEncoderListState> =
    directStreamEngine.encoderList

  @Volatile private var activeProtocol: SessionProtocol = initialProtocol
  @Volatile private var lastSurface: Surface? = null
  @Volatile private var lastWidth: Int = 0
  @Volatile private var lastHeight: Int = 0
  @Volatile private var lastCursorListener: ((CursorVisualState) -> Unit)? = null
  @Volatile private var lastSurfaceFrameRenderedListener: ((Surface) -> Unit)? = null

  init {
    scope.launch {
      freeRdpEngine.sessionState.collect { st ->
        if (activeProtocol == SessionProtocol.RDP) {
          _sessionState.value = st
        }
      }
    }
    scope.launch {
      directStreamEngine.sessionState.collect { st ->
        if (activeProtocol == SessionProtocol.DIRECT_STREAM) {
          _sessionState.value = st
        }
      }
    }
    scope.launch {
      freeRdpEngine.connectionStats.collect { stats ->
        if (activeProtocol == SessionProtocol.RDP) {
          _connectionStats.value = stats
        }
      }
    }
    scope.launch {
      directStreamEngine.connectionStats.collect { stats ->
        if (activeProtocol == SessionProtocol.DIRECT_STREAM) {
          _connectionStats.value = stats
        }
      }
    }
    scope.launch {
      freeRdpEngine.caretState.collect { caret ->
        if (activeProtocol == SessionProtocol.RDP) {
          _caretState.value = caret
        }
      }
    }
    scope.launch {
      directStreamEngine.caretState.collect { caret ->
        if (activeProtocol == SessionProtocol.DIRECT_STREAM) {
          _caretState.value = caret
        }
      }
    }
    scope.launch {
      directStreamEngine.remoteImeState.collect { imeState ->
        if (activeProtocol == SessionProtocol.DIRECT_STREAM) {
          _remoteImeState.value = imeState
        }
      }
    }
    scope.launch {
      freeRdpEngine.pendingCertPrompt.collect { prompt ->
        if (activeProtocol == SessionProtocol.RDP) {
          _pendingCertPrompt.value = prompt
        } else if (prompt == null) {
          _pendingCertPrompt.value = null
        }
      }
    }
  }

  private fun currentEngine(): RdpEngine = when (activeProtocol) {
    SessionProtocol.DIRECT_STREAM -> directStreamEngine
    SessionProtocol.RDP -> freeRdpEngine
  }

  override fun attachSurface(surface: Surface?, width: Int, height: Int) {
    lastSurface = surface
    lastWidth = width
    lastHeight = height
    currentEngine().attachSurface(surface, width, height)
  }

  override fun detachSurface(ownerSurface: Surface) {
    if (lastSurface === ownerSurface) {
      lastSurface = null
      lastWidth = 0
      lastHeight = 0
    }
    currentEngine().detachSurface(ownerSurface)
  }

  override fun setSurfaceFrameRenderedListener(listener: ((Surface) -> Unit)?) {
    lastSurfaceFrameRenderedListener = listener
    freeRdpEngine.setSurfaceFrameRenderedListener(listener)
    directStreamEngine.setSurfaceFrameRenderedListener(listener)
  }

  override fun setCursorListener(listener: ((CursorVisualState) -> Unit)?) {
    lastCursorListener = listener
    currentEngine().setCursorListener(listener)
  }

  internal val microphoneState = directStreamEngine.microphoneState
  internal val microphoneLevel = directStreamEngine.microphoneLevel

  internal fun setMicrophoneEnabled(enabled: Boolean) {
    if (!enabled || activeProtocol == SessionProtocol.DIRECT_STREAM) {
      directStreamEngine.setMicrophoneEnabled(enabled)
    }
  }

  internal fun setMicrophoneCodec(codecName: String) {
    directStreamEngine.setMicrophoneCodec(codecName)
  }

  override fun setForeground(foreground: Boolean) {
    currentEngine().setForeground(foreground)
  }

  /**
   * Detaches and clears any cached [Surface] before tearing down/recreating the view surface on a
   * protocol transition so [DirectStreamEngine] never configures MediaCodec on a Surface previously
   * bound to CPU Canvas (`NATIVE_WINDOW_API_CPU`) by [FreeRdpEngine].
   */
  fun clearSurfaceForProtocolSwitch() {
    lastSurface = null
    lastWidth = 0
    lastHeight = 0
    currentEngine().attachSurface(null, 0, 0)
  }

  override fun connect(profile: ConnectionProfile) {
    if (profile.sessionProtocol != activeProtocol) {
      val prev = currentEngine()
      prev.setCursorListener(null)
      prev.attachSurface(null, 0, 0)
      prev.disconnect()
      lastSurface = null
      lastWidth = 0
      lastHeight = 0
      _pendingCertPrompt.value = null
      activeProtocol = profile.sessionProtocol
    }
    val target = currentEngine()
    _caretState.value = target.caretState.value
    _remoteImeState.value = target.remoteImeState.value
    target.setCursorListener(lastCursorListener)
    target.setSurfaceFrameRenderedListener(lastSurfaceFrameRenderedListener)
    val surfaceToAttach = lastSurface
    if (surfaceToAttach != null && surfaceToAttach.isValid) {
      target.attachSurface(surfaceToAttach, lastWidth, lastHeight)
    }
    target.connect(profile)
  }

  fun connectExtend(profile: ConnectionProfile, options: ExtendSessionOptions) {
    if (activeProtocol != SessionProtocol.DIRECT_STREAM) {
      val prev = currentEngine()
      prev.setCursorListener(null)
      prev.attachSurface(null, 0, 0)
      prev.disconnect()
      lastSurface = null
      lastWidth = 0
      lastHeight = 0
      _pendingCertPrompt.value = null
      activeProtocol = SessionProtocol.DIRECT_STREAM
    }
    _caretState.value = directStreamEngine.caretState.value
    _remoteImeState.value = directStreamEngine.remoteImeState.value
    directStreamEngine.setCursorListener(lastCursorListener)
    directStreamEngine.setSurfaceFrameRenderedListener(lastSurfaceFrameRenderedListener)
    val surfaceToAttach = lastSurface
    if (surfaceToAttach != null && surfaceToAttach.isValid) {
      directStreamEngine.attachSurface(surfaceToAttach, lastWidth, lastHeight)
    }
    directStreamEngine.connectExtend(profile, options)
  }

  override fun disconnect() {
    currentEngine().disconnect()
  }

  override fun disconnect(lockRemoteIfEnabled: Boolean) {
    currentEngine().disconnect(lockRemoteIfEnabled)
  }

  override fun disconnectExtendDisplay() {
    if (activeProtocol == SessionProtocol.DIRECT_STREAM) {
      directStreamEngine.disconnectExtendDisplay()
    } else {
      currentEngine().disconnect()
    }
  }

  override fun updateBitrateCap(targetBitrateMbps: Int, codecMode: CodecMode) {
    currentEngine().updateBitrateCap(targetBitrateMbps, codecMode)
  }

  /**
   * Sends a live RDP DisplayControl MonitorLayout update without tearing down the session.
   * Returns false when the disp virtual channel is not active so the caller can fall back to reconnect.
   */
  fun updateRdpDisplayLayout(width: Int, height: Int): Boolean {
    if (activeProtocol != SessionProtocol.RDP) return false
    return freeRdpEngine.updateDisplayLayout(width, height)
  }

  fun updateDirectStreamConfig(
    width: Int,
    height: Int,
    fps: Int,
    bitrateMbps: Int,
    useVirtualDisplay: Boolean,
    privacyScreen: Boolean,
    redirectAudio: Boolean,
    lockOnDisconnect: Boolean,
    streamScalePercent: Int = 0,
    extendDisplay: Boolean = false,
    extendPlacement: Int = 0,
    blockHostInput: Boolean = false,
    androidResolutionMode: String = AndroidResolutionPolicy.MODE_AUTO,
    linuxScaleMode: String = com.ldq.rdp.model.LINUX_SCALE_MODE_PROPORTIONAL,
    hostScreenWidth: Int = 0,
    hostScreenHeight: Int = 0,
    preferHevc: Boolean? = null,
  ) {
    if (activeProtocol == SessionProtocol.DIRECT_STREAM) {
      directStreamEngine.updateStreamConfig(
        width = width,
        height = height,
        fps = fps,
        bitrateMbps = bitrateMbps,
        useVirtualDisplay = useVirtualDisplay,
        privacyScreen = privacyScreen,
        redirectAudio = redirectAudio,
        lockOnDisconnect = lockOnDisconnect,
        streamScalePercent = streamScalePercent,
        extendDisplay = extendDisplay,
        extendPlacement = extendPlacement,
        blockHostInput = blockHostInput,
        androidResolutionMode = androidResolutionMode,
        linuxScaleMode = linuxScaleMode,
        hostScreenWidth = hostScreenWidth,
        hostScreenHeight = hostScreenHeight,
        preferHevc = preferHevc,
      )
    }
  }

  fun selectDirectStreamDisplay(
    displayId: String,
    width: Int = 0,
    height: Int = 0,
    scalePercent: Int = 0,
  ) {
    if (activeProtocol == SessionProtocol.DIRECT_STREAM) {
      directStreamEngine.selectDisplay(
        displayId = displayId,
        width = width,
        height = height,
        scalePercent = scalePercent,
      )
    }
  }

  fun setDirectStreamVideoEncoder(encoderPref: String) {
    if (activeProtocol == SessionProtocol.DIRECT_STREAM) {
      directStreamEngine.setVideoEncoder(encoderPref)
    }
  }

  override fun sendKey(key: RdpScancode, isDown: Boolean) {
    currentEngine().sendKey(key, isDown)
  }

  override fun sendKeyWithNumLock(key: RdpScancode, isDown: Boolean, numLockOn: Boolean?) {
    currentEngine().sendKeyWithNumLock(key, isDown, numLockOn)
  }

  override fun sendText(text: String) {
    currentEngine().sendText(text)
  }

  override fun sendTouchFrame(contacts: List<DirectStreamProtocol.TouchContact>) {
    currentEngine().sendTouchFrame(contacts)
  }

  override fun sendPenEvent(event: DirectStreamProtocol.PenInputEvent) {
    currentEngine().sendPenEvent(event)
  }

  override fun sendPointerMove(x: Int, y: Int) {
    currentEngine().sendPointerMove(x, y)
  }

  override fun sendPointerButton(button: RdpMouseButton, isDown: Boolean, x: Int, y: Int) {
    currentEngine().sendPointerButton(button, isDown, x, y)
  }

  override fun sendPointerScroll(deltaX: Float, deltaY: Float, x: Int, y: Int) {
    currentEngine().sendPointerScroll(deltaX, deltaY, x, y)
  }

  override fun syncClipboardToRemote() {
    currentEngine().syncClipboardToRemote()
  }

  override fun forceSyncClipboardToRemote() {
    currentEngine().forceSyncClipboardToRemote()
  }

  override fun sendCtrlAltDel() {
    currentEngine().sendCtrlAltDel()
  }

  override fun sendWinKeyTap() {
    currentEngine().sendWinKeyTap()
  }

  override fun sendSpecialAction(action: Int) {
    currentEngine().sendSpecialAction(action)
  }

  override fun sendToggleRemoteIme(targetMode: DirectStreamProtocol.HostImeInputMode) {
    currentEngine().sendToggleRemoteIme(targetMode)
  }

  override fun setClientAudioMuted(muted: Boolean) {
    currentEngine().setClientAudioMuted(muted)
  }

  override fun setClientAudioVolume(volumePercent: Int) {
    directStreamEngine.setClientAudioVolume(volumePercent)
  }

  override fun setHostFocusActive(focused: Boolean) {
    freeRdpEngine.setHostFocusActive(focused)
    directStreamEngine.setHostFocusActive(focused)
  }

  override fun setRedirectClipboard(enabled: Boolean) {
    freeRdpEngine.setRedirectClipboard(enabled)
    directStreamEngine.setRedirectClipboard(enabled)
  }

  override fun setAutoSwitchRelay(enabled: Boolean) {
    currentEngine().setAutoSwitchRelay(enabled)
  }

  override fun setAggressivePunch(enabled: Boolean) {
    currentEngine().setAggressivePunch(enabled)
  }

  override fun setPunchStrength(strength: com.ldq.rdp.model.PunchStrength, updatedAtMs: Long) {
    currentEngine().setPunchStrength(strength, updatedAtMs)
  }

  override fun setPortForwards(
    rules: List<com.ldq.rdp.model.PortForwardRule>,
    onResult: (Result<List<com.ldq.rdp.model.PortForwardStatus>>) -> Unit,
  ) {
    currentEngine().setPortForwards(rules, onResult)
  }

  override fun currentTunnelStatus(): com.ldq.rdp.tunnel.TunnelStatusSnapshot? = currentEngine().currentTunnelStatus()

  override fun activeTunnelHandle(): Long = currentEngine().activeTunnelHandle()

  override fun setDebugNetem(spec: String) {
    currentEngine().setDebugNetem(spec)
  }

  override fun respondToDirectCertPrompt(trust: Boolean) {
    freeRdpEngine.respondToDirectCertPrompt(trust)
  }

  fun release() {
    freeRdpEngine.release()
    directStreamEngine.release()
  }
}
