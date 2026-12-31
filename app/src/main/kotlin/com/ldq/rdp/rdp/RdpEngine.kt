package com.ldq.rdp.rdp

import android.view.Surface
import com.ldq.rdp.input.RdpScancode
import com.ldq.rdp.model.CodecMode
import com.ldq.rdp.model.ConnectionProfile
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asSharedFlow

enum class RdpMouseButton {
  LEFT,
  RIGHT,
  MIDDLE,
  X1,
  X2,
}

sealed interface RdpSessionState {
  data object Idle : RdpSessionState
  data class Connecting(
    val hostLabel: String,
    val detail: String = "正在建立安全连接",
    val isReconnecting: Boolean = false,
  ) : RdpSessionState
  data class Connected(
    val width: Int,
    val height: Int,
    val label: String,
    val captureWidth: Int = 0,
    val captureHeight: Int = 0,
  ) : RdpSessionState
  data class Disconnected(
    val reason: String? = null,
    val isTakeoverOrKick: Boolean = false,
    val operatorName: String = "",
    val endKind: String = "",
  ) : RdpSessionState
  data class HostUpdating(
    val hostLabel: String,
    val waitSeconds: Int = 0,
    val detail: String = "更新完成后将自动重连",
  ) : RdpSessionState
  data class Error(val message: String) : RdpSessionState
}

data class CaretFocusState(
  val valid: Boolean = false,
  val x: Int = 0,
  val y: Int = 0,
  val height: Int = 0,
  val desktopHeight: Int = 1080,
)

data class DirectCertPrompt(
  val host: String,
  val port: Int,
  val fingerprint: String,
  val previousFingerprint: String = "",
  val isChanged: Boolean = false,
)

data class ExtendSessionOptions(
  val enabled: Boolean = false,
  val sessionId: String = "",
  val placement: Int = DirectStreamProtocol.EXTEND_PLACEMENT_RIGHT,
  val orientation: String = "landscape",
  val scalePercent: Int = 125,
  val fps: Int = 60,
  val bitrateMbps: Int = 14,
  val width: Int = 1920,
  val height: Int = 1080,
  val adaptiveCutout: Boolean = false,
  val nativeMode: Boolean = true,
  val preferredRoute: String = "",
  val preferredAddr: String = "",
)

interface RdpEngine {
  val sessionState: StateFlow<RdpSessionState>
  val connectionStats: StateFlow<ConnectionStats>
  val caretState: StateFlow<CaretFocusState>
  val remoteImeState: StateFlow<DirectStreamProtocol.HostImeState>
    get() = EMPTY_IME_STATE
  val pendingCertPrompt: StateFlow<DirectCertPrompt?>
    get() = EMPTY_CERT_PROMPT
  val extendControlEvents: SharedFlow<DirectStreamProtocol.ExtendControlEvent>
    get() = EMPTY_EXTEND_EVENTS

  fun attachSurface(surface: Surface?, width: Int, height: Int)

  fun detachSurface(ownerSurface: Surface)

  /** Registers a callback invoked once a frame renders onto the active attached [Surface]. */
  fun setSurfaceFrameRenderedListener(listener: ((Surface) -> Unit)?) = Unit

  /** Requests a recovery keyframe (e.g. after switching between fullscreen and floating surfaces). */
  fun requestKeyFrame() = Unit

  fun setCursorListener(listener: ((CursorVisualState) -> Unit)?)

  fun setForeground(foreground: Boolean)

  fun connect(profile: ConnectionProfile)

  fun disconnect()

  fun disconnect(lockRemoteIfEnabled: Boolean) = disconnect()

  fun updateBitrateCap(targetBitrateMbps: Int, codecMode: CodecMode)

  fun sendKey(key: RdpScancode, isDown: Boolean)

  fun sendKeyWithNumLock(key: RdpScancode, isDown: Boolean, numLockOn: Boolean?) {
    sendKey(key, isDown)
  }

  fun sendText(text: String)

  fun sendPointerMove(x: Int, y: Int)

  fun sendPointerButton(button: RdpMouseButton, isDown: Boolean, x: Int, y: Int)

  fun sendPointerScroll(deltaX: Float, deltaY: Float, x: Int, y: Int)

  fun syncClipboardToRemote()

  fun forceSyncClipboardToRemote() = syncClipboardToRemote()

  fun sendCtrlAltDel()

  fun sendWinKeyTap()

  fun sendSpecialAction(action: Int) = Unit

  fun sendToggleRemoteIme(targetMode: DirectStreamProtocol.HostImeInputMode) = Unit

  fun setClientAudioMuted(muted: Boolean) = Unit

  fun setClientAudioVolume(volumePercent: Int) = Unit

  /** Updates whether this session owns user window focus for clipboard/local-side effects. */
  fun setHostFocusActive(focused: Boolean) = Unit

  fun setRedirectClipboard(enabled: Boolean) = Unit

  fun setAutoSwitchRelay(enabled: Boolean) = Unit

  fun setAggressivePunch(enabled: Boolean) = Unit

  fun setPunchStrength(strength: com.ldq.rdp.model.PunchStrength, updatedAtMs: Long) = Unit

  fun setPortForwards(
    rules: List<com.ldq.rdp.model.PortForwardRule>,
    onResult: (Result<List<com.ldq.rdp.model.PortForwardStatus>>) -> Unit = {},
  ) = Unit

  fun currentTunnelStatus(): com.ldq.rdp.tunnel.TunnelStatusSnapshot? = null

  fun activeTunnelHandle(): Long = 0L

  fun setDebugNetem(spec: String) = Unit

  fun respondToDirectCertPrompt(trust: Boolean) = Unit

  fun sendTouchFrame(contacts: List<DirectStreamProtocol.TouchContact>) = Unit

  fun sendPenEvent(event: DirectStreamProtocol.PenInputEvent) = Unit

  fun disconnectExtendDisplay() = disconnect(lockRemoteIfEnabled = false)

  companion object {
    private val EMPTY_CERT_PROMPT = MutableStateFlow<DirectCertPrompt?>(null)
    private val EMPTY_EXTEND_EVENTS = MutableSharedFlow<DirectStreamProtocol.ExtendControlEvent>().asSharedFlow()
    private val EMPTY_IME_STATE = MutableStateFlow(DirectStreamProtocol.HostImeState())
  }
}
