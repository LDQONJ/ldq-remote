package com.ldq.rdp.tunnel

import android.content.Context
import com.ldq.rdp.model.AndroidDeviceNameResolver
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.HostVideoEncoderCapabilities
import com.ldq.rdp.model.HostVideoEncoderInfo
import com.ldq.rdp.model.PortForwardDirection
import com.ldq.rdp.model.PortForwardRule
import com.ldq.rdp.model.PortForwardStatus
import com.ldq.rdp.model.RelayServerEntry
import com.ldq.rdp.model.TransportMode
import com.ldq.rdp.model.formatRelayAddrWithDefaultPort
import com.ldq.rdp.model.normalizeHostOs
import com.ldq.rdp.model.normalizeOverlayHintIps
import com.ldq.rdp.model.normalizePortForwardRules
import com.ldq.rdp.model.normalizeRelayServerEntries
import com.ldq.rdp.model.normalizeVideoEncoderPreference
import com.ldq.rdp.model.validatePortForwardRules
import java.security.SecureRandom
import java.util.Base64
import java.util.Locale

data class RouteQualitySnapshot(
  val kind: String = "",
  val label: String = "",
  val addr: String = "",
  val reachable: Boolean = false,
  val relayDisabled: Boolean = false,
  val rttMs: Double = 0.0,
  val jitterMs: Double = 0.0,
  val lossPct: Double = 0.0,
  val score: Double = 0.0,
  val nodeName: String = "",
)

data class RouteSwitchTarget(
  val route: String,
  val addr: String = "",
)

data class TunnelEndpointConfig(
  val serverHost: String,
  val relayServers: List<RelayServerEntry> = emptyList(),
  val serverPort: Int,
  val room: String,
  val token: String,
  val serverToken: String = "",
  val mode: String,
  val allowRelayFallback: Boolean,
  val autoSwitchRelay: Boolean = true,
  val aggressivePunch: Boolean = true,
  val punchStrength: String = "auto",
  val punchStrengthUpdatedAtMs: Long = 0L,
  val idlePrewarmMode: String = "lan",
  val meteredNetwork: Boolean = false,
  val idleStandby: Boolean = false,
  val punchTimeoutMs: Int = 2800,
  val dialTimeoutMs: Int = 0,
  val maxTotalTimeoutMs: Int = 0,
  val skipUnreachableRelays: Boolean = false,
  val identityDir: String = "",
  val peerFingerprint: String = "",
  val preferredRoute: String = "",
  val preferredAddr: String = "",
  val deviceName: String = "",
  val deviceType: String = "android",
  val overlayHintIps: List<String> = emptyList(),
  val disableOverlayDiscovery: Boolean = false,
  val portForwards: List<PortForwardRule> = emptyList(),
)

data class PairedPeerHostDescriptor(
  val hostName: String = "",
  val hostFingerprint: String = "",
  val hostOs: String = "",
  val headless: Boolean = false,
  val deviceType: String = "",
  val serverAddr: String = "",
  val serverAddrs: List<String> = emptyList(),
  val relayServers: List<RelayServerEntry> = emptyList(),
  val room: String = "",
  val token: String = "",
  val serverToken: String = "",
  val targetPort: Int = 3389,
  val streamPort: Int = 34890,
  val wallpaperBase64: String = "",
  val wallpaperHash: String = "",
  val screenWidth: Int = 0,
  val screenHeight: Int = 0,
  val videoEncoders: HostVideoEncoderCapabilities? = null,
  val pairedAtMs: Long = 0L,
  val overlayIps: List<String> = emptyList(),
)

data class PairHostResult(
  val hostName: String,
  val hostFingerprint: String,
  val hostClientFingerprint: String = "",
  val allowPeerControlMe: Boolean = false,
  val localFingerprint: String,
  val serverHost: String,
  val serverPort: Int,
  val room: String,
  val token: String,
  val serverToken: String = "",
  val targetPort: Int = 3389,
  val streamPort: Int = 34882,
  val serverAddrs: List<String> = emptyList(),
  val relayServers: List<RelayServerEntry> = emptyList(),
  val wallpaperBase64: String = "",
  val wallpaperHash: String = "",
  val hostOs: String = "",
  val headless: Boolean = false,
  val screenWidth: Int = 0,
  val screenHeight: Int = 0,
  val videoEncoders: HostVideoEncoderCapabilities? = null,
  val pairedAtMs: Long = 0L,
  val overlayIps: List<String> = emptyList(),
)

data class RemoteControllerInfo(
  val sessionId: String,
  val clientFp: String,
  val deviceName: String,
  val deviceType: String = "",
  val hostOs: String = "",
  val protocol: String = "",
  val startedAtMs: Long = 0L,
)

data class KickRemoteSessionResult(
  val kickedCount: Int,
  val controllers: List<RemoteControllerInfo> = emptyList(),
)

data class HostPendingUnpair(
  val clientFingerprint: String,
  val hostFingerprint: String = "",
  val deviceName: String = "",
  val unpairedAtMs: Long = 0L,
)

data class UnpairRemotePeerResult(
  val acked: Boolean = false,
)

data class HostStartConfig(
  val stateDir: String,
  val hostName: String = "",
  val room: String = "",
  val token: String = "",
  val serverHost: String = "",
  val serverPort: Int = 34880,
  val relayServers: List<RelayServerEntry> = emptyList(),
  val serverToken: String = "",
  val streamTargetAddr: String,
  val streamAuthToken: String = "",
  val lanPairPort: Int = 0,
  val screenWidth: Int = 0,
  val screenHeight: Int = 0,
  val onDemandStream: Boolean = false,
  val registerIntervalSec: Int = 0,
  val standbyRegisterIntervalSec: Int = 0,
  val hostClientFingerprint: String = "",
  val clientIdentityDir: String = "",
  val disableOverlayDiscovery: Boolean = false,
)

data class HostStreamConsentEvent(
  val type: String = "",
  val reqId: Long = 0L,
  val clientFp: String = "",
  val clientName: String = "",
  val deviceType: String = "",
  val timeoutSec: Int = 45,
  val reason: String = "",
)

data class HostStartResult(
  val handle: Long,
  val room: String,
  val hostName: String,
  val fingerprint: String,
  val localPort: Int = 0,
  val localPort6: Int = 0,
  val lanPairPort: Int = 0,
)

data class HostPairingStatus(
  val active: Boolean = false,
  val consumed: Boolean = false,
  val expired: Boolean = false,
  val invalidReason: String = "",
  val pinCode: String = "",
  val formattedPinCode: String = "",
  val uri: String = "",
  val hostName: String = "",
  val serverAddr: String = "",
  val hostFingerprint: String = "",
  val expiresAtUnixMs: Long = 0L,
  val remainingSec: Int = 0,
  val failedAttempts: Int = 0,
  val maxAttempts: Int = 5,
  val pairedDeviceName: String = "",
  val pairedDeviceType: String = "",
  val pairedFingerprint: String = "",
  val pairedPeerHost: PairedPeerHostDescriptor? = null,
  val pairedPeerAllowControl: Boolean = false,
  val pairedPeerClientFingerprint: String = "",
)

data class HostTrustedClient(
  val fingerprint: String,
  val shortFingerprint: String = "",
  val name: String = "",
  val deviceType: String = "",
  val effectiveDeviceType: String = "",
  val pairedAtMs: Long = 0L,
  val lastSeenMs: Long = 0L,
  val source: String = "",
  val controlDenied: Boolean = false,
  val idleAccessDenied: Boolean = false,
  val idleTerminalAllowed: Boolean = false,
  val peerHostFingerprint: String = "",
  val punchStrength: String = "",
  val punchStrengthUpdatedAtMs: Long = 0L,
)

data class RemoteTerminalShellOption(
  val id: String = "",
  val label: String = "",
  val path: String = "",
)

data class RemoteTerminalSessionInfo(
  val sessionId: String = "",
  val title: String = "",
  val customTitle: Boolean = false,
  val shell: String = "",
  val shellLabel: String = "",
  val elevated: Boolean = true,
  val username: String = "",
  val pid: Long = 0L,
  val cols: Int = 80,
  val rows: Int = 24,
  val state: String = "running",
  val exitCode: Int = 0,
  val createdAtMs: Long = 0L,
  val lastActiveMs: Long = 0L,
  val attachedCount: Int = 0,
  val ownerFp: String = "",
  val ownerName: String = "",
  val seq: Long = 0L,
)

data class RemoteTerminalOpenResponse(
  val ok: Boolean = false,
  val hostOs: String = "",
  val error: String = "",
  val errorCode: String = "",
  val session: RemoteTerminalSessionInfo? = null,
  val sessions: List<RemoteTerminalSessionInfo> = emptyList(),
  val availableShells: List<RemoteTerminalShellOption> = emptyList(),
  val replayBaseSeq: Long = 0L,
  val currentSeq: Long = 0L,
  val needsLogon: Boolean = false,
  val defaultUser: String = "",
)

data class RemoteTerminalOpenResult(
  val ok: Boolean = false,
  val error: String = "",
  val termHandle: Long = 0L,
  val resp: RemoteTerminalOpenResponse = RemoteTerminalOpenResponse(),
)

data class RemoteTerminalEvent(
  val ok: Boolean = false,
  val hasEvent: Boolean = false,
  val kind: String = "", // "data" | "title" | "exit" | "closed"
  val dataBase64: String = "",
  val seq: Long = 0L,
  val title: String = "",
  val exitCode: Int = 0,
  val error: String = "",
)

data class RemoteTerminalStagePasteResult(
  val ok: Boolean = false,
  val stagedPath: String = "",
  val pasteText: String = "",
  val alreadyExists: Boolean = false,
  val error: String = "",
  val errorCode: String = "",
)

data class HostStatusSnapshot(
  val running: Boolean = false,
  val room: String = "",
  val hostName: String = "",
  val fingerprint: String = "",
  val localPort: Int = 0,
  val localPort6: Int = 0,
  val lanPairPort: Int = 0,
  val controllers: List<RemoteControllerInfo> = emptyList(),
  val activeServiceConnCount: Int = 0,
  val pairing: HostPairingStatus? = null,
  val trustedClients: List<HostTrustedClient> = emptyList(),
  val pendingUnpairs: List<HostPendingUnpair> = emptyList(),
  val error: String = "",
)

data class HostClientActionResult(
  val changed: Boolean = false,
  val trustedClients: List<HostTrustedClient> = emptyList(),
  val pendingUnpairs: List<HostPendingUnpair> = emptyList(),
)

data class HostIdentityConfig(
  val fingerprint: String = "",
  val room: String = "",
  val token: String = "",
)

data class ReadySharedRoomInfo(
  val room: String,
  val route: String = "",
  val modeLabel: String = "",
  val idleStandby: Boolean = false,
  val rttMs: Double = 0.0,
)

data class HostProbeStatus(
  val profileId: String,
  val online: Boolean = false,
  val probed: Boolean = false,
  val latencyMs: Long = 0L,
  val probeRoute: String = "",
  val hostLastSeenMs: Long = 0L,
  val hostName: String = "",
  val wallpaperHash: String = "",
  val peerFingerprint: String = "",
  val hostOs: String = "",
  val headless: Boolean = false,
  val screenWidth: Int = 0,
  val screenHeight: Int = 0,
  val videoEncoders: HostVideoEncoderCapabilities? = null,
  val activeControllers: List<RemoteControllerInfo> = emptyList(),
  val controlDenied: Boolean = false,
  val idleAccessDenied: Boolean = false,
  val idleTerminalAllowed: Boolean = false,
  val peerUnpaired: Boolean = false,
  val peerUnpairedAtMs: Long = 0L,
  val overlayIps: List<String> = emptyList(),
  val error: String = "",
)

data class WallpaperFetchResult(
  val unchanged: Boolean = false,
  val hash: String = "",
  val jpegBytes: ByteArray = ByteArray(0),
)

data class TunnelStartResult(
  val handle: Long,
  val localPort: Int,
  val localStreamPort: Int = 0,
  val mode: String,
  val modeLabel: String,
  val remoteAddr: String,
  val observedPublic: String,
  val peerPublic: String,
  val localFingerprint: String = "",
  val peerFingerprint: String = "",
  val peerHostOs: String = "",
  val peerHeadless: Boolean = false,
  val peerScreenWidth: Int = 0,
  val peerScreenHeight: Int = 0,
  val activeRoute: String = "",
  val activeAddr: String = "",
  val activeFamily: String = "",
  val serverAddrs: List<String> = emptyList(),
  val relayServers: List<RelayServerEntry> = emptyList(),
  val overlayIps: List<String> = emptyList(),
  val relayDisabled: Boolean = false,
)

data class TunnelStatusSnapshot(
  val connected: Boolean = false,
  val mode: String = "",
  val modeLabel: String = "",
  val localPort: Int = 0,
  val localStreamPort: Int = 0,
  val remoteAddr: String = "",
  val observedPublic: String = "",
  val peerPublic: String = "",
  val localFingerprint: String = "",
  val peerFingerprint: String = "",
  val peerHostOs: String = "",
  val peerHeadless: Boolean = false,
  val peerScreenWidth: Int = 0,
  val peerScreenHeight: Int = 0,
  val rttMs: Double = -1.0,
  val minRttMs: Double = -1.0,
  val jitterMs: Double = -1.0,
  val lossPercent: Double = 0.0,
  val hostLossPercent: Double = 0.0,
  val hostCwndKB: Int = 0,
  val hostCapKbps: Long = 0L,
  val suggestRelay: Boolean = false,
  val bytesSent: Long = 0L,
  val bytesReceived: Long = 0L,
  val error: String = "",
  val activeRoute: String = "",
  val activeAddr: String = "",
  val activeFamily: String = "",
  val serverAddrs: List<String> = emptyList(),
  val relayServers: List<RelayServerEntry> = emptyList(),
  val suggestSwitch: Boolean = false,
  val recommendedRoute: String = "",
  val recommendedAddr: String = "",
  val switchReason: String = "",
  val candidateStats: List<RouteQualitySnapshot> = emptyList(),
  val debugNetemPreset: String = "",
  val relayDisabled: Boolean = false,
  val punchStrength: String = "",
  val punchStrengthUpdatedAtMs: Long = 0L,
  val hostUpdating: Boolean = false,
  val hostUpdatingReason: String = "",
  val sessionEndedReason: String = "",
  val sessionEndedBy: String = "",
  val portForwardStatuses: List<PortForwardStatus> = emptyList(),
  val reverseForwardUnsupported: Boolean = false,
  val overlayIps: List<String> = emptyList(),
)

data class ExtendInvitePayload(
  val profileId: String,
  val room: String,
  val hostName: String,
  val hostFingerprint: String,
  val sessionId: String,
  val width: Int,
  val height: Int,
  val fps: Int,
  val bitrateMbps: Int,
  val scalePercent: Int,
  val orientation: String,
  val placement: String,
  val adaptiveCutout: Boolean,
  val nativeMode: Boolean,
  val transport: String,
  val preferredRoute: String,
  val preferredAddr: String,
  val receivedAtMs: Long,
)

interface TunnelBridge {
  fun isAvailable(): Boolean
  fun getLoadError(): String?
  fun getLocalFingerprintJson(identityDir: String): String
  fun pairHostJson(requestJson: String): String = """{"ok":false,"error":"bridge does not support pairing"}"""
  fun probeHostsJson(requestJson: String): String = """{"ok":false,"error":"bridge does not support host probing"}"""
  fun fetchWallpaperJson(requestJson: String): String = """{"ok":false,"error":"bridge does not support wallpaper fetch"}"""
  fun fetchSessionWallpaperJson(handle: Long, knownHash: String): String =
    """{"ok":false,"error":"bridge does not support wallpaper fetch"}"""
  fun startJson(configJson: String): String
  fun getStatusJson(handle: Long): String
  fun setAutoSwitchRelay(handle: Long, enabled: Boolean) = Unit
  fun setAggressivePunch(handle: Long, enabled: Boolean) = Unit
  fun setPunchStrength(handle: Long, strength: String, updatedAtMs: Long) = Unit
  fun setRoomPunchStrength(room: String, strength: String, updatedAtMs: Long) = Unit
  fun setIdleStandby(handle: Long, idle: Boolean) = Unit
  fun closeControlStreams(handle: Long) = Unit
  fun closeStandbyTunnels() = Unit
  fun closeSharedRoom(room: String) = Unit
  fun listReadySharedRoomsJson(): String = "{}"
  fun setDebugNetemJson(handle: Long, spec: String): String =
    """{"ok":false,"error":"bridge does not support netem debug"}"""
  fun setPortForwardsJson(handle: Long, rulesJson: String): String =
    """{"ok":false,"error":"bridge does not support port forwards"}"""
  fun stop(handle: Long)
  fun startExtendStandbyJson(cfgJson: String): String =
    """{"ok":false,"error":"bridge does not support extend standby"}"""
  fun pollExtendInviteJson(handle: Long, timeoutMs: Int): String =
    """{"ok":false,"error":"bridge does not support extend standby"}"""
  fun stopExtendStandby(handle: Long) = Unit
  fun setWifiNetworkHintJson(hintJson: String) = Unit
  fun setVpnNetworkHintJson(hintJson: String) = Unit
  fun setOverlayDiscoveryEnabled(enabled: Boolean) = Unit

  fun fileOpJson(handle: Long, requestJson: String): String =
    """{"ok":false,"error":"bridge does not support file transfer"}"""

  fun kickRemoteSessionJson(requestJson: String): String =
    """{"ok":false,"error":"bridge does not support remote session kick"}"""

  fun unpairRemotePeerJson(requestJson: String): String =
    """{"ok":false,"error":"bridge does not support unpair notification"}"""

  fun syncPunchStrengthJson(requestJson: String): String =
    """{"ok":false,"error":"bridge does not support signaling policy sync"}"""

  fun startHostJson(configJson: String): String =
    """{"ok":false,"error":"bridge does not support android host"}"""

  fun stopHost(handle: Long) = Unit

  fun getHostStatusJson(handle: Long): String =
    """{"ok":false,"running":false,"error":"bridge does not support android host"}"""

  fun hostStartPairingJson(handle: Long): String =
    """{"ok":false,"error":"bridge does not support android host pairing"}"""

  fun hostCancelPairingJson(handle: Long): String =
    """{"ok":false,"error":"bridge does not support android host pairing"}"""

  fun hostUnpinClientJson(handle: Long, fp: String): String =
    """{"ok":false,"error":"bridge does not support android host"}"""

  fun hostUnpinClientPassiveJson(handle: Long, fp: String): String =
    """{"ok":false,"error":"bridge does not support android host"}"""

  fun hostRenameClientJson(handle: Long, fp: String, name: String): String =
    """{"ok":false,"error":"bridge does not support android host"}"""

  fun hostSetClientControlJson(handle: Long, fp: String, allowed: Boolean): String =
    """{"ok":false,"error":"bridge does not support android host"}"""

  fun hostSetClientControlOfflineJson(stateDir: String, fp: String, allowed: Boolean): String =
    """{"ok":false,"error":"bridge does not support android host"}"""

  fun hostSetClientIdleAccessJson(handle: Long, fp: String, allowed: Boolean): String =
    """{"ok":false,"error":"bridge does not support android host"}"""

  fun hostSetClientIdleAccessOfflineJson(stateDir: String, fp: String, allowed: Boolean): String =
    """{"ok":false,"error":"bridge does not support android host"}"""

  fun hostSetClientIdleTerminalJson(handle: Long, fp: String, allowed: Boolean): String =
    """{"ok":false,"error":"bridge does not support android host"}"""

  fun hostSetClientIdleTerminalOfflineJson(stateDir: String, fp: String, allowed: Boolean): String =
    """{"ok":false,"error":"bridge does not support android host"}"""

  fun terminalListJson(handle: Long): String =
    """{"ok":false,"error":"bridge does not support terminal"}"""

  fun terminalKillJson(handle: Long, sessionId: String): String =
    """{"ok":false,"error":"bridge does not support terminal"}"""

  fun terminalRenameJson(handle: Long, sessionId: String, title: String): String =
    """{"ok":false,"error":"bridge does not support terminal"}"""

  fun terminalReorderJson(handle: Long, sessionIdsJson: String): String =
    """{"ok":false,"error":"bridge does not support terminal"}"""

  fun terminalOpenJson(handle: Long, requestJson: String): String =
    """{"ok":false,"error":"bridge does not support terminal"}"""

  fun terminalWriteBase64(termHandle: Long, dataBase64: String): Boolean = false

  fun terminalResize(termHandle: Long, cols: Int, rows: Int): Boolean = false

  fun terminalPollEventJson(termHandle: Long, timeoutMs: Int): String =
    """{"ok":false,"hasEvent":true,"kind":"closed","error":"bridge does not support terminal"}"""

  fun terminalClose(termHandle: Long, kill: Boolean) {}

  fun terminalStagePasteJson(handle: Long, sessionId: String, localPath: String, kind: String): String =
    """{"ok":false,"error":"bridge does not support terminal paste upload"}"""

  fun hostUnpinClientOfflineJson(stateDir: String, fp: String): String =
    """{"ok":false,"error":"bridge does not support android host"}"""

  fun hostUnpinClientPassiveOfflineJson(stateDir: String, fp: String): String =
    """{"ok":false,"error":"bridge does not support android host"}"""

  fun hostAckPendingUnpairsJson(handle: Long, stateDir: String, fpsJson: String, maxUnpairedAtMs: Long): String =
    """{"ok":false,"error":"bridge does not support android host"}"""

  fun hostRenameClientOfflineJson(stateDir: String, fp: String, name: String): String =
    """{"ok":false,"error":"bridge does not support android host"}"""

  fun hostListTrustedClientsJson(stateDir: String): String =
    """{"ok":false,"error":"bridge does not support android host"}"""

  fun hostKickControllerJson(handle: Long, sessionId: String): String =
    """{"ok":false,"error":"bridge does not support android host"}"""

  fun hostInvalidateWallpaper(handle: Long) = Unit

  fun hostUpdateScreenSize(handle: Long, width: Int, height: Int) = Unit

  fun hostUpdateRelayServersJson(handle: Long, relayServersJson: String): String =
    """{"ok":false,"error":"bridge does not support relay hot update"}"""

  fun pollHostStreamRequestJson(handle: Long, timeoutMs: Int): String =
    """{"ok":false,"error":"bridge does not support on-demand stream consent"}"""

  fun hostRespondStreamRequestJson(
    handle: Long,
    reqId: Long,
    accept: Boolean,
    reason: String,
    targetAddr: String,
    authToken: String,
  ): String = """{"ok":false,"error":"bridge does not support on-demand stream consent"}"""

  fun hostSetStreamTarget(handle: Long, targetAddr: String, authToken: String) = Unit

  fun hostGetConfigJson(stateDir: String, hostName: String): String =
    """{"ok":false,"error":"bridge does not support host config"}"""

  fun hostSaveConfigJson(requestJson: String): String =
    """{"ok":false,"error":"bridge does not support host config"}"""
}

object JniTunnelBridge : TunnelBridge {
  override fun isAvailable(): Boolean = NativeTunnel.isAvailable()
  override fun getLoadError(): String? = NativeTunnel.getLoadError()
  override fun getLocalFingerprintJson(identityDir: String): String =
    NativeTunnel.nativeGetLocalFingerprintJson(identityDir)
  override fun pairHostJson(requestJson: String): String =
    NativeTunnel.nativePairHostJson(requestJson)
  override fun probeHostsJson(requestJson: String): String =
    NativeTunnel.nativeProbeHostsJson(requestJson)
  override fun fetchWallpaperJson(requestJson: String): String =
    NativeTunnel.nativeFetchWallpaperJson(requestJson)
  override fun fetchSessionWallpaperJson(handle: Long, knownHash: String): String =
    NativeTunnel.nativeFetchSessionWallpaperJson(handle, knownHash)
  override fun startJson(configJson: String): String = NativeTunnel.nativeStartJson(configJson)
  override fun getStatusJson(handle: Long): String = NativeTunnel.nativeGetStatusJson(handle)
  override fun setAutoSwitchRelay(handle: Long, enabled: Boolean) =
    NativeTunnel.nativeSetAutoSwitchRelay(handle, enabled)
  override fun setAggressivePunch(handle: Long, enabled: Boolean) {
    runCatching { NativeTunnel.nativeSetAggressivePunch(handle, enabled) }
  }
  override fun setPunchStrength(handle: Long, strength: String, updatedAtMs: Long) {
    runCatching { NativeTunnel.nativeSetPunchStrength(handle, strength, updatedAtMs) }
  }
  override fun setRoomPunchStrength(room: String, strength: String, updatedAtMs: Long) {
    runCatching { NativeTunnel.nativeSetRoomPunchStrength(room, strength, updatedAtMs) }
  }
  override fun setIdleStandby(handle: Long, idle: Boolean) {
    runCatching { NativeTunnel.nativeSetIdleStandby(handle, idle) }
  }
  override fun closeControlStreams(handle: Long) {
    runCatching { NativeTunnel.nativeCloseControlStreams(handle) }
  }
  override fun closeStandbyTunnels() {
    runCatching { NativeTunnel.nativeCloseStandbyTunnels() }
  }
  override fun closeSharedRoom(room: String) {
    runCatching { NativeTunnel.nativeCloseSharedRoom(room) }
  }
  override fun listReadySharedRoomsJson(): String = runCatching {
    NativeTunnel.nativeListReadySharedRoomsJson()
  }.getOrDefault("{}")
  override fun setDebugNetemJson(handle: Long, spec: String): String =
    NativeTunnel.nativeSetDebugNetemJson(handle, spec)
  override fun setPortForwardsJson(handle: Long, rulesJson: String): String =
    NativeTunnel.nativeSetPortForwardsJson(handle, rulesJson)
  override fun stop(handle: Long) = NativeTunnel.nativeStop(handle)
  override fun startExtendStandbyJson(cfgJson: String): String =
    NativeTunnel.nativeStartExtendStandbyJson(cfgJson)
  override fun pollExtendInviteJson(handle: Long, timeoutMs: Int): String =
    NativeTunnel.nativePollExtendInviteJson(handle, timeoutMs)
  override fun stopExtendStandby(handle: Long) = NativeTunnel.nativeStopExtendStandby(handle)
  override fun setWifiNetworkHintJson(hintJson: String) =
    NativeTunnel.nativeSetWifiNetworkHintJson(hintJson)
  override fun setVpnNetworkHintJson(hintJson: String) =
    NativeTunnel.setVpnNetworkHintJson(hintJson)
  override fun setOverlayDiscoveryEnabled(enabled: Boolean) =
    NativeTunnel.setOverlayDiscoveryEnabled(enabled)

  override fun fileOpJson(handle: Long, requestJson: String): String =
    NativeTunnel.nativeFileOpJson(handle, requestJson)

  override fun kickRemoteSessionJson(requestJson: String): String = runCatching {
    NativeTunnel.nativeKickRemoteSessionJson(requestJson)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "断开远控失败")}}"""
  }

  override fun unpairRemotePeerJson(requestJson: String): String = runCatching {
    NativeTunnel.nativeUnpairRemotePeerJson(requestJson)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "通知对方解除配对失败")}}"""
  }

  override fun syncPunchStrengthJson(requestJson: String): String = runCatching {
    NativeTunnel.nativeSyncPunchStrengthJson(requestJson)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "通过信令同步打洞能力失败")}}"""
  }

  override fun startHostJson(configJson: String): String = runCatching {
    NativeTunnel.nativeStartHostJson(configJson)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "启动被控端隧道失败")}}"""
  }

  override fun stopHost(handle: Long) {
    runCatching { NativeTunnel.nativeStopHost(handle) }
  }

  override fun getHostStatusJson(handle: Long): String = runCatching {
    NativeTunnel.nativeGetHostStatusJson(handle)
  }.getOrElse { err ->
    """{"ok":false,"running":false,"error":${TunnelClientManager.quoteJson(err.message ?: "获取被控端状态失败")}}"""
  }

  override fun hostStartPairingJson(handle: Long): String = runCatching {
    NativeTunnel.nativeHostStartPairingJson(handle)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "开启配对失败")}}"""
  }

  override fun hostCancelPairingJson(handle: Long): String = runCatching {
    NativeTunnel.nativeHostCancelPairingJson(handle)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "取消配对失败")}}"""
  }

  override fun hostUnpinClientJson(handle: Long, fp: String): String = runCatching {
    NativeTunnel.nativeHostUnpinClientJson(handle, fp)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "移除信任设备失败")}}"""
  }

  override fun hostUnpinClientPassiveJson(handle: Long, fp: String): String = runCatching {
    NativeTunnel.nativeHostUnpinClientPassiveJson(handle, fp)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "移除信任设备失败")}}"""
  }

  override fun hostRenameClientJson(handle: Long, fp: String, name: String): String = runCatching {
    NativeTunnel.nativeHostRenameClientJson(handle, fp, name)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "重命名信任设备失败")}}"""
  }

  override fun hostSetClientControlJson(handle: Long, fp: String, allowed: Boolean): String = runCatching {
    NativeTunnel.nativeHostSetClientControlJson(handle, fp, allowed)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "修改设备权限失败")}}"""
  }

  override fun hostSetClientControlOfflineJson(stateDir: String, fp: String, allowed: Boolean): String = runCatching {
    NativeTunnel.nativeHostSetClientControlOfflineJson(stateDir, fp, allowed)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "修改设备权限失败")}}"""
  }

  override fun hostSetClientIdleAccessJson(handle: Long, fp: String, allowed: Boolean): String = runCatching {
    NativeTunnel.nativeHostSetClientIdleAccessJson(handle, fp, allowed)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "修改设备权限失败")}}"""
  }

  override fun hostSetClientIdleAccessOfflineJson(stateDir: String, fp: String, allowed: Boolean): String = runCatching {
    NativeTunnel.nativeHostSetClientIdleAccessOfflineJson(stateDir, fp, allowed)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "修改设备权限失败")}}"""
  }

  override fun hostSetClientIdleTerminalJson(handle: Long, fp: String, allowed: Boolean): String = runCatching {
    NativeTunnel.nativeHostSetClientIdleTerminalJson(handle, fp, allowed)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "修改终端权限失败")}}"""
  }

  override fun hostSetClientIdleTerminalOfflineJson(stateDir: String, fp: String, allowed: Boolean): String = runCatching {
    NativeTunnel.nativeHostSetClientIdleTerminalOfflineJson(stateDir, fp, allowed)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "修改终端权限失败")}}"""
  }

  override fun terminalListJson(handle: Long): String = runCatching {
    NativeTunnel.nativeTerminalListJson(handle)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "获取终端会话失败")}}"""
  }

  override fun terminalKillJson(handle: Long, sessionId: String): String = runCatching {
    NativeTunnel.nativeTerminalKillJson(handle, sessionId)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "结束终端会话失败")}}"""
  }

  override fun terminalRenameJson(handle: Long, sessionId: String, title: String): String = runCatching {
    NativeTunnel.nativeTerminalRenameJson(handle, sessionId, title)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "重命名终端失败")}}"""
  }

  override fun terminalReorderJson(handle: Long, sessionIdsJson: String): String = runCatching {
    NativeTunnel.nativeTerminalReorderJson(handle, sessionIdsJson)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "调整终端顺序失败")}}"""
  }

  override fun terminalOpenJson(handle: Long, requestJson: String): String = runCatching {
    NativeTunnel.nativeTerminalOpenJson(handle, requestJson)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "打开远程终端失败")}}"""
  }

  override fun terminalWriteBase64(termHandle: Long, dataBase64: String): Boolean = runCatching {
    NativeTunnel.nativeTerminalWriteBase64(termHandle, dataBase64)
  }.getOrDefault(false)

  override fun terminalResize(termHandle: Long, cols: Int, rows: Int): Boolean = runCatching {
    NativeTunnel.nativeTerminalResize(termHandle, cols, rows)
  }.getOrDefault(false)

  override fun terminalPollEventJson(termHandle: Long, timeoutMs: Int): String = runCatching {
    NativeTunnel.nativeTerminalPollEventJson(termHandle, timeoutMs)
  }.getOrElse { err ->
    """{"ok":false,"hasEvent":true,"kind":"closed","error":${TunnelClientManager.quoteJson(err.message ?: "终端连接中断")}}"""
  }

  override fun terminalClose(termHandle: Long, kill: Boolean) {
    runCatching { NativeTunnel.nativeTerminalClose(termHandle, kill) }
  }

  override fun terminalStagePasteJson(handle: Long, sessionId: String, localPath: String, kind: String): String = runCatching {
    NativeTunnel.nativeTerminalStagePasteJson(handle, sessionId, localPath, kind)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "上传终端粘贴图片失败")}}"""
  }

  override fun hostUnpinClientOfflineJson(stateDir: String, fp: String): String = runCatching {
    NativeTunnel.nativeHostUnpinClientOfflineJson(stateDir, fp)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "移除信任设备失败")}}"""
  }

  override fun hostUnpinClientPassiveOfflineJson(stateDir: String, fp: String): String = runCatching {
    NativeTunnel.nativeHostUnpinClientPassiveOfflineJson(stateDir, fp)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "移除信任设备失败")}}"""
  }

  override fun hostAckPendingUnpairsJson(handle: Long, stateDir: String, fpsJson: String, maxUnpairedAtMs: Long): String = runCatching {
    NativeTunnel.nativeHostAckPendingUnpairsJson(handle, stateDir, fpsJson, maxUnpairedAtMs)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "确认待同步解绑失败")}}"""
  }

  override fun hostRenameClientOfflineJson(stateDir: String, fp: String, name: String): String = runCatching {
    NativeTunnel.nativeHostRenameClientOfflineJson(stateDir, fp, name)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "重命名信任设备失败")}}"""
  }

  override fun hostListTrustedClientsJson(stateDir: String): String = runCatching {
    NativeTunnel.nativeHostListTrustedClientsJson(stateDir)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "读取授权列表失败")}}"""
  }

  override fun hostKickControllerJson(handle: Long, sessionId: String): String = runCatching {
    NativeTunnel.nativeHostKickControllerJson(handle, sessionId)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "断开控制端失败")}}"""
  }

  override fun hostInvalidateWallpaper(handle: Long) {
    runCatching { NativeTunnel.nativeHostInvalidateWallpaper(handle) }
  }

  override fun hostUpdateScreenSize(handle: Long, width: Int, height: Int) {
    runCatching { NativeTunnel.nativeHostUpdateScreenSize(handle, width, height) }
  }

  override fun hostUpdateRelayServersJson(handle: Long, relayServersJson: String): String = runCatching {
    NativeTunnel.nativeHostUpdateRelayServersJson(handle, relayServersJson)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "热更新节点列表失败")}}"""
  }

  override fun pollHostStreamRequestJson(handle: Long, timeoutMs: Int): String = runCatching {
    NativeTunnel.nativePollHostStreamRequestJson(handle, timeoutMs)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "轮询流授权请求失败")}}"""
  }

  override fun hostRespondStreamRequestJson(
    handle: Long,
    reqId: Long,
    accept: Boolean,
    reason: String,
    targetAddr: String,
    authToken: String,
  ): String = runCatching {
    NativeTunnel.nativeHostRespondStreamRequestJson(handle, reqId, accept, reason, targetAddr, authToken)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "响应流授权请求失败")}}"""
  }

  override fun hostSetStreamTarget(handle: Long, targetAddr: String, authToken: String) {
    runCatching { NativeTunnel.nativeHostSetStreamTarget(handle, targetAddr, authToken) }
  }

  override fun hostGetConfigJson(stateDir: String, hostName: String): String = runCatching {
    NativeTunnel.nativeHostGetConfigJson(stateDir, hostName)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "读取被控配置失败")}}"""
  }

  override fun hostSaveConfigJson(requestJson: String): String = runCatching {
    NativeTunnel.nativeHostSaveConfigJson(requestJson)
  }.getOrElse { err ->
    """{"ok":false,"error":${TunnelClientManager.quoteJson(err.message ?: "保存被控配置失败")}}"""
  }
}

class TunnelClientManager(
  private val bridge: TunnelBridge = JniTunnelBridge,
  private val wifiHintJsonProvider: () -> String = { AndroidWifiNetworkHelper.snapshotHintJson() },
  private val vpnHintJsonProvider: () -> String = { AndroidVpnNetworkHelper.snapshotHintJson() },
  private val overlayDiscoveryEnabledProvider: () -> Boolean = { AndroidVpnNetworkHelper.isOverlayDiscoveryEnabled() },
) {
  private fun syncWifiNetworkHint() {
    val ovEnabled = runCatching { overlayDiscoveryEnabledProvider() }.getOrDefault(true)
    bridge.setOverlayDiscoveryEnabled(ovEnabled)
    val hintJson = runCatching { wifiHintJsonProvider() }.getOrDefault("{}")
    bridge.setWifiNetworkHintJson(hintJson)
    val vpnHintJson = runCatching { vpnHintJsonProvider() }.getOrDefault("{}")
    bridge.setVpnNetworkHintJson(vpnHintJson)
  }
  fun getLocalFingerprint(identityDir: String): Result<String> {
    if (!bridge.isAvailable()) {
      return Result.failure(IllegalStateException(bridge.getLoadError() ?: "libldqtunnel.so 未加载"))
    }
    return parseFingerprintResponse(bridge.getLocalFingerprintJson(identityDir))
  }

  fun pairHost(
    identityDir: String,
    deviceName: String,
    qrUri: String = "",
    pinCode: String = "",
    serverHost: String = "",
    serverPort: Int = 34880,
    relayServers: List<RelayServerEntry> = emptyList(),
    serverToken: String = "",
    timeoutMs: Int = 20000,
    deviceType: String = "mobile",
    allowPeerControlMe: Boolean = false,
    hostStateDir: String = "",
    hostName: String = "",
    hostRoom: String = "",
    hostToken: String = "",
    hostServerHost: String = "",
    hostServerPort: Int = 34880,
    hostRelayServers: List<RelayServerEntry> = emptyList(),
    hostServerToken: String = "",
    hostScreenWidth: Int = 0,
    hostScreenHeight: Int = 0,
    peerHintIps: List<String> = emptyList(),
  ): Result<PairHostResult> {
    if (!bridge.isAvailable()) {
      return Result.failure(
        IllegalStateException("P2P 隧道原生库加载失败: ${bridge.getLoadError() ?: "未找到 libldqtunnel.so"}")
      )
    }
    val ovEnabled = runCatching { overlayDiscoveryEnabledProvider() }.getOrDefault(true)
    val reqJson = buildPairRequestJson(
      identityDir = identityDir,
      deviceName = deviceName,
      qrUri = qrUri,
      pinCode = pinCode,
      serverHost = serverHost,
      serverPort = serverPort,
      relayServers = relayServers,
      serverToken = serverToken,
      timeoutMs = timeoutMs,
      deviceType = deviceType,
      allowPeerControlMe = allowPeerControlMe,
      hostStateDir = hostStateDir,
      hostName = hostName,
      hostRoom = hostRoom,
      hostToken = hostToken,
      hostServerHost = hostServerHost,
      hostServerPort = hostServerPort,
      hostRelayServers = hostRelayServers,
      hostServerToken = hostServerToken,
      hostScreenWidth = hostScreenWidth,
      hostScreenHeight = hostScreenHeight,
      peerHintIps = peerHintIps,
      disableOverlayDiscovery = !ovEnabled,
    )
    syncWifiNetworkHint()
    return parsePairResponse(bridge.pairHostJson(reqJson))
  }

  fun start(
    profile: ConnectionProfile,
    identityDir: String = "",
    preferredRoute: String = "",
    preferredAddr: String = "",
    punchTimeoutMs: Int = 0,
    dialTimeoutMs: Int = 0,
    maxTotalTimeoutMs: Int = 0,
    skipUnreachableRelays: Boolean = false,
    includePortForwards: Boolean = true,
    idleStandby: Boolean = false,
  ): Result<TunnelStartResult> {
    if (!bridge.isAvailable()) {
      return Result.failure(
        IllegalStateException("P2P 隧道原生库加载失败: ${bridge.getLoadError() ?: "未找到 libldqtunnel.so"}")
      )
    }
    var endpoint = resolveEndpointConfig(
      profile = profile,
      identityDir = identityDir,
      preferredRoute = preferredRoute,
      preferredAddr = preferredAddr,
      includePortForwards = includePortForwards,
    )
    if (punchTimeoutMs > 0 || dialTimeoutMs > 0 || maxTotalTimeoutMs > 0 || skipUnreachableRelays || idleStandby) {
      endpoint = endpoint.copy(
        punchTimeoutMs = if (punchTimeoutMs > 0) punchTimeoutMs else endpoint.punchTimeoutMs,
        dialTimeoutMs = dialTimeoutMs,
        maxTotalTimeoutMs = maxTotalTimeoutMs,
        skipUnreachableRelays = skipUnreachableRelays,
        idleStandby = idleStandby,
      )
    }
    if (endpoint.serverHost.isBlank() && endpoint.relayServers.isEmpty() && (endpoint.mode.equals("relay", ignoreCase = true) || endpoint.token.isBlank())) {
      return Result.failure(IllegalStateException("请先在主机配置中填写中转服务器 IP 或完成局域网配对"))
    }
    syncWifiNetworkHint()
    val rawResp = bridge.startJson(buildStartConfigJson(endpoint))
    return parseStartResponse(rawResp)
  }

  fun getStatus(handle: Long): TunnelStatusSnapshot? {
    if (handle <= 0L || !bridge.isAvailable()) return null
    val raw = bridge.getStatusJson(handle)
    return parseStatusJson(raw)
  }

  fun setAutoSwitchRelay(handle: Long, enabled: Boolean) {
    if (handle > 0L && bridge.isAvailable()) {
      bridge.setAutoSwitchRelay(handle, enabled)
    }
  }

  fun setAggressivePunch(handle: Long, enabled: Boolean) {
    if (handle > 0L && bridge.isAvailable()) {
      bridge.setAggressivePunch(handle, enabled)
    }
  }

  fun setPunchStrength(handle: Long, strength: String, updatedAtMs: Long) {
    if (handle > 0L && bridge.isAvailable()) {
      bridge.setPunchStrength(handle, strength, updatedAtMs)
    }
  }

  fun setRoomPunchStrength(room: String, strength: String, updatedAtMs: Long) {
    val cleanRoom = room.trim()
    if (cleanRoom.isNotEmpty() && bridge.isAvailable()) {
      bridge.setRoomPunchStrength(cleanRoom, strength, updatedAtMs)
    }
  }

  fun setIdleStandby(handle: Long, idle: Boolean) {
    if (handle > 0L && bridge.isAvailable()) {
      bridge.setIdleStandby(handle, idle)
    }
  }

  fun closeControlStreams(handle: Long) {
    if (handle > 0L && bridge.isAvailable()) {
      bridge.closeControlStreams(handle)
    }
  }

  fun closeStandbyTunnels() {
    if (bridge.isAvailable()) {
      bridge.closeStandbyTunnels()
    }
  }

  fun closeSharedRoom(room: String) {
    val cleanRoom = room.trim()
    if (cleanRoom.isNotEmpty() && bridge.isAvailable()) {
      bridge.closeSharedRoom(cleanRoom)
    }
  }

  fun listReadySharedRooms(): Set<String> = listReadySharedRoomsDetailed().keys

  fun listReadySharedRoomsDetailed(): Map<String, ReadySharedRoomInfo> {
    if (!bridge.isAvailable()) return emptyMap()
    return parseReadySharedRoomsResponse(bridge.listReadySharedRoomsJson())
  }

  fun setDebugNetem(handle: Long, spec: String): Result<String> {
    if (handle <= 0L || !bridge.isAvailable()) {
      return Result.failure(IllegalStateException("当前隧道未连接"))
    }
    return runCatching {
      val map = parseFlatJsonObject(bridge.setDebugNetemJson(handle, spec))
      if (map["ok"] != "true") {
        throw IllegalStateException(map["error"]?.takeIf { it.isNotBlank() } ?: "设置弱网模拟失败")
      }
      map["preset"]?.takeIf { it.isNotBlank() } ?: "off"
    }
  }

  fun setPortForwards(handle: Long, rules: List<PortForwardRule>): Result<List<PortForwardStatus>> {
    val norm = normalizePortForwardRules(rules)
    validatePortForwardRules(norm)?.let { msg ->
      return Result.failure(IllegalArgumentException(msg))
    }
    if (handle <= 0L || !bridge.isAvailable()) {
      return Result.failure(IllegalStateException("当前隧道未连接"))
    }
    return runCatching {
      val rawObj = parseJsonObject(bridge.setPortForwardsJson(handle, encodePortForwardRulesJson(norm)))
      if (rawObj["ok"]?.toString() != "true") {
        throw IllegalStateException(rawObj["error"]?.toString()?.takeIf { it.isNotBlank() } ?: "更新端口映射失败")
      }
      parsePortForwardStatuses(rawObj["statuses"])
    }
  }

  fun stop(handle: Long) {
    if (handle > 0L && bridge.isAvailable()) {
      bridge.stop(handle)
    }
  }

  fun fileRoots(handle: Long): Result<com.ldq.rdp.model.FileRootsResult> = runFileOp(
    handle = handle,
    requestJson = """{"op":"roots"}""",
    parser = Companion::parseFileRootsResult,
  )

  fun fileList(handle: Long, path: String, showHidden: Boolean = false): Result<com.ldq.rdp.model.FileListResult> = runFileOp(
    handle = handle,
    requestJson = buildString {
      append("""{"op":"list","path":""").append(quoteJson(path))
      append(""","showHidden":""").append(showHidden).append('}')
    },
    parser = Companion::parseFileListResult,
  )

  fun fileMkdir(handle: Long, parentPath: String, name: String): Result<com.ldq.rdp.model.FileEntryItem> = runFileOp(
    handle = handle,
    requestJson = buildString {
      append("""{"op":"mkdir","parentPath":""").append(quoteJson(parentPath))
      append(""","name":""").append(quoteJson(name)).append('}')
    },
    parser = Companion::parseFileEntryResult,
  )

  fun fileRename(handle: Long, path: String, newName: String): Result<com.ldq.rdp.model.FileEntryItem> = runFileOp(
    handle = handle,
    requestJson = buildString {
      append("""{"op":"rename","path":""").append(quoteJson(path))
      append(""","newName":""").append(quoteJson(newName)).append('}')
    },
    parser = Companion::parseFileEntryResult,
  )

  fun fileDelete(handle: Long, paths: List<String>): Result<Int> = runFileOp(
    handle = handle,
    requestJson = buildString {
      append("""{"op":"delete","paths":""")
      appendStringArrayJson(this, paths)
      append('}')
    },
    parser = Companion::parseFileDeleteResult,
  )

  fun fileStartUpload(
    handle: Long,
    paths: List<String>,
    destDir: String,
    conflictPolicy: com.ldq.rdp.model.FileConflictPolicy = com.ldq.rdp.model.FileConflictPolicy.RENAME,
    peerId: String = "",
    peerName: String = "",
  ): Result<com.ldq.rdp.model.FileTransferTaskItem> = runFileOp(
    handle = handle,
    requestJson = buildFileTransferStartJson(
      op = "start_upload",
      peerId = peerId,
      peerName = peerName,
      paths = paths,
      destDir = destDir,
      conflictPolicy = conflictPolicy,
    ),
    parser = Companion::parseFileTaskResult,
  )

  fun fileStartDownload(
    handle: Long,
    paths: List<String>,
    destDir: String,
    conflictPolicy: com.ldq.rdp.model.FileConflictPolicy = com.ldq.rdp.model.FileConflictPolicy.RENAME,
    peerId: String = "",
    peerName: String = "",
  ): Result<com.ldq.rdp.model.FileTransferTaskItem> = runFileOp(
    handle = handle,
    requestJson = buildFileTransferStartJson(
      op = "start_download",
      peerId = peerId,
      peerName = peerName,
      paths = paths,
      destDir = destDir,
      conflictPolicy = conflictPolicy,
    ),
    parser = Companion::parseFileTaskResult,
  )

  fun fileCancelTransfer(handle: Long, taskId: String): Result<Unit> = runFileOp(
    handle = handle,
    requestJson = buildString {
      append("""{"op":"cancel_transfer","taskId":""").append(quoteJson(taskId)).append('}')
    },
    parser = { Unit },
  )

  fun fileRetryTransfer(handle: Long, taskId: String): Result<com.ldq.rdp.model.FileTransferTaskItem> = runFileOp(
    handle = handle,
    requestJson = buildString {
      append("""{"op":"retry_transfer","taskId":""").append(quoteJson(taskId)).append('}')
    },
    parser = Companion::parseFileTaskResult,
  )

  fun fileClearFinishedTransfers(handle: Long): Result<List<com.ldq.rdp.model.FileTransferTaskItem>> = runFileOp(
    handle = handle,
    requestJson = """{"op":"clear_transfers"}""",
    parser = Companion::parseFileTasksResult,
  )

  fun fileListTransfers(handle: Long): Result<List<com.ldq.rdp.model.FileTransferTaskItem>> = runFileOp(
    handle = handle,
    requestJson = """{"op":"list_transfers"}""",
    parser = Companion::parseFileTasksResult,
  )

  private fun <T> runFileOp(
    handle: Long,
    requestJson: String,
    parser: (Map<String, Any?>) -> T,
  ): Result<T> = runCatching {
    if (handle <= 0L) {
      throw IllegalStateException("P2P/中继隧道尚未连接")
    }
    if (!bridge.isAvailable()) {
      val detail = bridge.getLoadError()?.takeIf { it.isNotBlank() } ?: "native libldqtunnel.so unavailable"
      throw IllegalStateException(detail)
    }
    val rawJson = bridge.fileOpJson(handle, requestJson)
    val obj = parseJsonObject(rawJson)
    ensureFileOpSucceeded(obj)
    parser(obj)
  }

  fun startExtendStandby(
    identityDir: String,
    deviceName: String,
    screenWidth: Int,
    screenHeight: Int,
    profiles: List<ConnectionProfile>,
  ): Result<Long> {
    if (!bridge.isAvailable()) {
      return Result.failure(IllegalStateException(bridge.getLoadError() ?: "libldqtunnel.so 未加载"))
    }
    val targets = profiles.mapNotNull { profile ->
      val endpoint = resolveEndpointConfig(profile, identityDir)
      if (endpoint.room.isBlank() || endpoint.token.isBlank()) {
        null
      } else {
        profile to endpoint
      }
    }
    if (targets.isEmpty()) {
      return Result.failure(IllegalStateException("没有可用于副屏待机的已配对主机"))
    }
    val cfgJson = buildString {
      append('{')
      append("\"identityDir\":").append(quoteJson(identityDir)).append(',')
      append("\"deviceName\":").append(quoteJson(deviceName)).append(',')
      append("\"screenWidth\":").append(screenWidth.coerceIn(480, 3840)).append(',')
      append("\"screenHeight\":").append(screenHeight.coerceIn(480, 3840)).append(',')
      append("\"hosts\":[")
      targets.forEachIndexed { idx, (profile, ep) ->
        if (idx > 0) append(',')
        append('{')
        append("\"profileId\":").append(quoteJson(profile.id)).append(',')
        append("\"room\":").append(quoteJson(ep.room)).append(',')
        append("\"token\":").append(quoteJson(ep.token)).append(',')
        if (ep.serverToken.isNotBlank()) {
          append("\"serverToken\":").append(quoteJson(ep.serverToken)).append(',')
        }
        if (ep.relayServers.isNotEmpty()) {
          append("\"relayServers\":")
          appendRelayServersArrayJson(this, ep.relayServers)
          append(',')
        }
        if (ep.serverHost.isNotBlank()) {
          val srv = if (ep.serverHost.contains(',') || ep.serverHost.contains(':')) {
            ep.serverHost
          } else {
            "${ep.serverHost}:${ep.serverPort}"
          }
          append("\"serverAddr\":").append(quoteJson(srv)).append(',')
        }
        append("\"hostFingerprint\":").append(quoteJson(ep.peerFingerprint)).append(',')
        append("\"hostName\":").append(quoteJson(profile.name.ifBlank { ep.room }))
        append('}')
      }
      append(']')
      append('}')
    }
    syncWifiNetworkHint()
    return runCatching {
      val map = parseFlatJsonObject(bridge.startExtendStandbyJson(cfgJson))
      if (map["ok"] != "true") {
        throw IllegalStateException(map["error"]?.takeIf { it.isNotBlank() } ?: "启动无线副屏待机失败")
      }
      map["handle"]?.toLongOrNull()?.takeIf { it > 0L }
        ?: throw IllegalStateException("无效的副屏待机句柄")
    }
  }

  fun pollExtendInvite(handle: Long, timeoutMs: Int = 1500): Result<ExtendInvitePayload?> {
    if (handle <= 0L || !bridge.isAvailable()) {
      return Result.failure(IllegalStateException("副屏待机未启动"))
    }
    return runCatching {
      val root = parseJsonObject(bridge.pollExtendInviteJson(handle, timeoutMs.coerceIn(50, 5000)))
      if (root["ok"]?.toString() != "true") {
        throw IllegalStateException(root["error"]?.toString()?.takeIf { it.isNotBlank() } ?: "副屏待机状态异常")
      }
      if (root["hasInvite"]?.toString() != "true") {
        return@runCatching null
      }
      @Suppress("UNCHECKED_CAST")
      val inv = root["invite"] as? Map<String, Any?> ?: return@runCatching null
      @Suppress("UNCHECKED_CAST")
      val opts = inv["options"] as? Map<String, Any?>
      ExtendInvitePayload(
        profileId = inv["profileId"]?.toString().orEmpty(),
        room = inv["room"]?.toString().orEmpty(),
        hostName = inv["hostName"]?.toString().orEmpty(),
        hostFingerprint = inv["hostFingerprint"]?.toString().orEmpty(),
        sessionId = inv["sessionId"]?.toString().orEmpty(),
        width = opts?.get("width")?.toString()?.toIntOrNull() ?: 1920,
        height = opts?.get("height")?.toString()?.toIntOrNull() ?: 1080,
        fps = opts?.get("fps")?.toString()?.toIntOrNull() ?: 60,
        bitrateMbps = opts?.get("bitrateMbps")?.toString()?.toIntOrNull() ?: 14,
        scalePercent = opts?.get("scalePercent")?.toString()?.toIntOrNull() ?: 125,
        orientation = opts?.get("orientation")?.toString().orEmpty().ifBlank { "landscape" },
        placement = opts?.get("placement")?.toString().orEmpty().ifBlank { "right" },
        adaptiveCutout = opts?.get("adaptiveCutout")?.toString() == "true",
        nativeMode = opts?.get("nativeMode")?.toString() != "false",
        transport = inv["transport"]?.toString().orEmpty().ifBlank { "lan" },
        preferredRoute = inv["preferredRoute"]?.toString().orEmpty(),
        preferredAddr = inv["preferredAddr"]?.toString().orEmpty(),
        receivedAtMs = inv["receivedAtMs"]?.toString()?.toLongOrNull() ?: System.currentTimeMillis(),
      )
    }
  }

  fun stopExtendStandby(handle: Long) {
    if (handle > 0L && bridge.isAvailable()) {
      bridge.stopExtendStandby(handle)
    }
  }

  fun probeHosts(
    profiles: List<ConnectionProfile>,
    identityDir: String,
    timeoutMs: Int = 1600,
    forceOverlayScan: Boolean = false,
  ): Result<Map<String, HostProbeStatus>> {
    if (profiles.isEmpty()) return Result.success(emptyMap())
    if (!bridge.isAvailable()) {
      return Result.failure(
        IllegalStateException("P2P 隧道原生库加载失败: ${bridge.getLoadError() ?: "未找到 libldqtunnel.so"}")
      )
    }
    val ovEnabled = runCatching { overlayDiscoveryEnabledProvider() }.getOrDefault(true)
    val reqJson = buildProbeHostsJson(
      profiles = profiles,
      identityDir = identityDir,
      timeoutMs = timeoutMs,
      forceOverlayScan = forceOverlayScan,
      disableOverlayDiscovery = !ovEnabled,
    )
    syncWifiNetworkHint()
    return parseProbeResponse(bridge.probeHostsJson(reqJson))
  }

  fun kickRemoteSession(
    profile: ConnectionProfile,
    identityDir: String,
    sessionId: String = "",
    timeoutMs: Int = 2600,
  ): Result<KickRemoteSessionResult> {
    if (!bridge.isAvailable()) {
      return Result.failure(
        IllegalStateException("P2P 隧道原生库加载失败: ${bridge.getLoadError() ?: "未找到 libldqtunnel.so"}")
      )
    }
    val endpoint = resolveEndpointConfig(profile, identityDir)
    if (endpoint.serverHost.isBlank() && endpoint.relayServers.isEmpty()) {
      return Result.failure(IllegalStateException("未配置可用的中转服务器或房间信息"))
    }
    val reqJson = buildKickRemoteSessionJson(
      endpoint = endpoint,
      sessionId = sessionId,
      deviceName = defaultAndroidDeviceName(),
      timeoutMs = timeoutMs,
    )
    syncWifiNetworkHint()
    return parseKickRemoteSessionResponse(bridge.kickRemoteSessionJson(reqJson))
  }

  fun unpairRemotePeer(
    profile: ConnectionProfile,
    identityDir: String,
    localHostFingerprint: String = "",
    deviceName: String = defaultAndroidDeviceName(),
    unpairedAtMs: Long = System.currentTimeMillis(),
    timeoutMs: Int = 2200,
  ): Result<UnpairRemotePeerResult> {
    if (!bridge.isAvailable()) {
      return Result.failure(
        IllegalStateException("P2P 隧道原生库加载失败: ${bridge.getLoadError() ?: "未找到 libldqtunnel.so"}")
      )
    }
    val endpoint = resolveEndpointConfig(profile, identityDir)
    if (endpoint.token.isBlank() || endpoint.peerFingerprint.trim().length != 64) {
      return Result.failure(IllegalStateException("缺少对端证书指纹或密钥"))
    }
    val reqJson = buildUnpairRemotePeerJson(
      endpoint = endpoint,
      localHostFingerprint = localHostFingerprint,
      deviceName = deviceName,
      unpairedAtMs = unpairedAtMs,
      timeoutMs = timeoutMs,
    )
    syncWifiNetworkHint()
    return parseUnpairRemotePeerResponse(bridge.unpairRemotePeerJson(reqJson))
  }

  fun syncPunchStrengthViaSignaling(
    profile: ConnectionProfile,
    identityDir: String,
    strengthWire: String = profile.punchStrength.wireValue,
    updatedAtMs: Long = profile.punchStrengthUpdatedAtMs,
    timeoutMs: Int = 2600,
  ): Result<Pair<String, Long>> {
    if (!bridge.isAvailable()) {
      return Result.failure(
        IllegalStateException("P2P 隧道原生库加载失败: ${bridge.getLoadError() ?: "未找到 libldqtunnel.so"}")
      )
    }
    val endpoint = resolveEndpointConfig(profile, identityDir)
    if (endpoint.token.isBlank() || endpoint.peerFingerprint.trim().length != 64 || updatedAtMs <= 0L) {
      return Result.failure(IllegalStateException("缺少对端证书指纹、密钥或同步时间戳"))
    }
    val reqJson = buildSyncPunchStrengthJson(endpoint, strengthWire, updatedAtMs, timeoutMs)
    syncWifiNetworkHint()
    return parseSyncPunchStrengthResponse(bridge.syncPunchStrengthJson(reqJson))
  }

  fun fetchWallpaper(
    profile: ConnectionProfile,
    identityDir: String,
    knownHash: String = profile.wallpaperHash,
    timeoutMs: Int = 9000,
  ): Result<WallpaperFetchResult> {
    if (!bridge.isAvailable()) {
      return Result.failure(
        IllegalStateException("P2P 隧道原生库加载失败: ${bridge.getLoadError() ?: "未找到 libldqtunnel.so"}")
      )
    }
    val endpoint = resolveEndpointConfig(profile, identityDir)
    if (endpoint.serverHost.isBlank() && endpoint.relayServers.isEmpty() && (endpoint.mode.equals("relay", ignoreCase = true) || endpoint.token.isBlank())) {
      return Result.failure(IllegalStateException("未配置中转服务器地址"))
    }
    val reqJson = buildFetchWallpaperJson(endpoint, knownHash, timeoutMs)
    syncWifiNetworkHint()
    return parseWallpaperResponse(bridge.fetchWallpaperJson(reqJson))
  }

  fun fetchSessionWallpaper(
    handle: Long,
    knownHash: String = "",
  ): Result<WallpaperFetchResult> {
    if (handle <= 0L || !bridge.isAvailable()) {
      return Result.failure(IllegalStateException("当前会话句柄无效"))
    }
    return parseWallpaperResponse(bridge.fetchSessionWallpaperJson(handle, knownHash))
  }

  fun startHost(config: HostStartConfig): Result<HostStartResult> {
    if (!bridge.isAvailable()) {
      return Result.failure(
        IllegalStateException("P2P 隧道原生库加载失败: ${bridge.getLoadError() ?: "未找到 libldqtunnel.so"}")
      )
    }
    syncWifiNetworkHint()
    val ovEnabled = runCatching { overlayDiscoveryEnabledProvider() }.getOrDefault(true)
    val effCfg = if (!ovEnabled) config.copy(disableOverlayDiscovery = true) else config
    return parseStartHostResponse(bridge.startHostJson(buildStartHostJson(effCfg)))
  }

  fun stopHost(handle: Long) {
    if (handle > 0L && bridge.isAvailable()) {
      bridge.stopHost(handle)
    }
  }

  fun getHostStatus(handle: Long): Result<HostStatusSnapshot> {
    if (handle <= 0L || !bridge.isAvailable()) {
      return Result.failure(IllegalStateException("被控端未启动"))
    }
    return parseHostStatusResponse(bridge.getHostStatusJson(handle))
  }

  fun hostStartPairing(handle: Long): Result<HostPairingStatus> {
    if (handle <= 0L || !bridge.isAvailable()) {
      return Result.failure(IllegalStateException("请先启动被控端服务"))
    }
    return parseHostPairingResponse(bridge.hostStartPairingJson(handle), "开启配对失败")
  }

  fun hostCancelPairing(handle: Long): Result<HostPairingStatus> {
    if (handle <= 0L || !bridge.isAvailable()) {
      return Result.failure(IllegalStateException("请先启动被控端服务"))
    }
    return parseHostPairingResponse(bridge.hostCancelPairingJson(handle), "取消配对失败")
  }

  fun hostUnpinClient(handle: Long, fp: String, passive: Boolean = false): Result<HostClientActionResult> {
    if (handle <= 0L || !bridge.isAvailable()) {
      return Result.failure(IllegalStateException("请先启动被控端服务"))
    }
    val raw = if (passive) bridge.hostUnpinClientPassiveJson(handle, fp) else bridge.hostUnpinClientJson(handle, fp)
    return parseHostClientActionResponse(raw, "移除设备失败")
  }

  fun hostRenameClient(handle: Long, fp: String, name: String): Result<HostClientActionResult> {
    if (handle <= 0L || !bridge.isAvailable()) {
      return Result.failure(IllegalStateException("请先启动被控端服务"))
    }
    return parseHostClientActionResponse(bridge.hostRenameClientJson(handle, fp, name), "重命名设备失败")
  }

  fun hostSetClientControl(handle: Long, fp: String, allowed: Boolean): Result<HostClientActionResult> {
    if (handle <= 0L || !bridge.isAvailable()) {
      return Result.failure(IllegalStateException("请先启动被控端服务"))
    }
    return parseHostClientActionResponse(bridge.hostSetClientControlJson(handle, fp, allowed), "更新控制权限失败")
  }

  fun hostSetClientControlOffline(stateDir: String, fp: String, allowed: Boolean): Result<HostClientActionResult> {
    if (!bridge.isAvailable() || stateDir.isBlank()) {
      return Result.failure(IllegalStateException("原生隧道库不可用"))
    }
    return parseHostClientActionResponse(bridge.hostSetClientControlOfflineJson(stateDir, fp, allowed), "更新控制权限失败")
  }

  fun hostSetClientIdleAccess(handle: Long, fp: String, allowed: Boolean): Result<HostClientActionResult> {
    if (handle <= 0L || !bridge.isAvailable()) {
      return Result.failure(IllegalStateException("请先启动被控端服务"))
    }
    return parseHostClientActionResponse(bridge.hostSetClientIdleAccessJson(handle, fp, allowed), "更新文件与端口权限失败")
  }

  fun hostSetClientIdleAccessOffline(stateDir: String, fp: String, allowed: Boolean): Result<HostClientActionResult> {
    if (!bridge.isAvailable() || stateDir.isBlank()) {
      return Result.failure(IllegalStateException("原生隧道库不可用"))
    }
    return parseHostClientActionResponse(bridge.hostSetClientIdleAccessOfflineJson(stateDir, fp, allowed), "更新文件与端口权限失败")
  }

  fun hostSetClientIdleTerminal(handle: Long, fp: String, allowed: Boolean): Result<HostClientActionResult> {
    if (handle <= 0L || !bridge.isAvailable()) {
      return Result.failure(IllegalStateException("请先启动被控端服务"))
    }
    return parseHostClientActionResponse(bridge.hostSetClientIdleTerminalJson(handle, fp, allowed), "更新远程终端权限失败")
  }

  fun hostSetClientIdleTerminalOffline(stateDir: String, fp: String, allowed: Boolean): Result<HostClientActionResult> {
    if (!bridge.isAvailable() || stateDir.isBlank()) {
      return Result.failure(IllegalStateException("原生隧道库不可用"))
    }
    return parseHostClientActionResponse(bridge.hostSetClientIdleTerminalOfflineJson(stateDir, fp, allowed), "更新远程终端权限失败")
  }

  fun terminalList(tunnelHandle: Long): RemoteTerminalOpenResponse {
    if (tunnelHandle <= 0L || !bridge.isAvailable()) {
      return RemoteTerminalOpenResponse(ok = false, error = "隧道未连接")
    }
    return parseTerminalOpenResponse(bridge.terminalListJson(tunnelHandle))
  }

  fun terminalKill(tunnelHandle: Long, sessionId: String): RemoteTerminalOpenResponse {
    if (tunnelHandle <= 0L || !bridge.isAvailable()) {
      return RemoteTerminalOpenResponse(ok = false, error = "隧道未连接")
    }
    return parseTerminalOpenResponse(bridge.terminalKillJson(tunnelHandle, sessionId))
  }

  fun terminalRename(tunnelHandle: Long, sessionId: String, title: String): RemoteTerminalOpenResponse {
    if (tunnelHandle <= 0L || !bridge.isAvailable()) {
      return RemoteTerminalOpenResponse(ok = false, error = "隧道未连接")
    }
    return parseTerminalOpenResponse(bridge.terminalRenameJson(tunnelHandle, sessionId, title))
  }

  fun terminalReorder(tunnelHandle: Long, sessionIds: List<String>): RemoteTerminalOpenResponse {
    if (tunnelHandle <= 0L || !bridge.isAvailable() || sessionIds.isEmpty()) {
      return RemoteTerminalOpenResponse(ok = false, error = "隧道未连接")
    }
    val jsonArr = sessionIds.joinToString(prefix = "[", postfix = "]") { quoteJson(it) }
    return parseTerminalOpenResponse(bridge.terminalReorderJson(tunnelHandle, jsonArr))
  }

  fun terminalOpen(
    tunnelHandle: Long,
    action: String,
    sessionId: String = "",
    shell: String = "",
    cols: Int = 80,
    rows: Int = 24,
    elevated: Boolean = true,
    lastSeq: Long = 0L,
    username: String = "",
    password: String = "",
    domain: String = "",
    forceLogon: Boolean = false,
    clientName: String = "",
  ): RemoteTerminalOpenResult {
    if (tunnelHandle <= 0L || !bridge.isAvailable()) {
      return RemoteTerminalOpenResult(ok = false, error = "隧道未连接")
    }
    val reqJson = buildString {
      append('{')
      append("\"action\":").append(quoteJson(action)).append(',')
      if (sessionId.isNotBlank()) append("\"sessionId\":").append(quoteJson(sessionId)).append(',')
      if (shell.isNotBlank()) append("\"shell\":").append(quoteJson(shell)).append(',')
      append("\"cols\":").append(cols.coerceIn(20, 500)).append(',')
      append("\"rows\":").append(rows.coerceIn(5, 200)).append(',')
      append("\"elevated\":").append(elevated).append(',')
      if (lastSeq > 0L) append("\"lastSeq\":").append(lastSeq).append(',')
      if (username.isNotBlank()) append("\"username\":").append(quoteJson(username)).append(',')
      if (password.isNotEmpty()) append("\"password\":").append(quoteJson(password)).append(',')
      if (domain.isNotBlank()) append("\"domain\":").append(quoteJson(domain)).append(',')
      if (forceLogon) append("\"forceLogon\":true,")
      append("\"clientName\":").append(quoteJson(clientName))
      append('}')
    }
    return parseTerminalOpenResult(bridge.terminalOpenJson(tunnelHandle, reqJson))
  }

  fun terminalWriteBase64(termHandle: Long, dataBase64: String): Boolean {
    if (termHandle <= 0L || dataBase64.isEmpty() || !bridge.isAvailable()) return false
    return bridge.terminalWriteBase64(termHandle, dataBase64)
  }

  fun terminalWriteBytes(termHandle: Long, data: ByteArray): Boolean {
    if (termHandle <= 0L || data.isEmpty() || !bridge.isAvailable()) return false
    return bridge.terminalWriteBase64(termHandle, Base64.getEncoder().encodeToString(data))
  }

  fun terminalResize(termHandle: Long, cols: Int, rows: Int): Boolean {
    if (termHandle <= 0L || !bridge.isAvailable()) return false
    return bridge.terminalResize(termHandle, cols, rows)
  }

  fun terminalPollEvent(termHandle: Long, timeoutMs: Int = 250): RemoteTerminalEvent {
    if (termHandle <= 0L || !bridge.isAvailable()) {
      return RemoteTerminalEvent(ok = false, hasEvent = true, kind = "closed", error = "terminal closed")
    }
    return parseTerminalEvent(bridge.terminalPollEventJson(termHandle, timeoutMs))
  }

  fun terminalClose(termHandle: Long, kill: Boolean) {
    if (termHandle <= 0L || !bridge.isAvailable()) return
    bridge.terminalClose(termHandle, kill)
  }

  fun terminalStagePaste(
    tunnelHandle: Long,
    sessionId: String,
    localPath: String,
    kind: String = "image",
  ): RemoteTerminalStagePasteResult {
    if (tunnelHandle <= 0L || !bridge.isAvailable()) {
      return RemoteTerminalStagePasteResult(ok = false, error = "隧道未连接")
    }
    return parseTerminalStagePasteResult(bridge.terminalStagePasteJson(tunnelHandle, sessionId, localPath, kind))
  }

  fun hostUnpinClientOffline(stateDir: String, fp: String, passive: Boolean = false): Result<HostClientActionResult> {
    if (!bridge.isAvailable() || stateDir.isBlank()) {
      return Result.failure(IllegalStateException("原生隧道库不可用"))
    }
    val raw = if (passive) {
      bridge.hostUnpinClientPassiveOfflineJson(stateDir, fp)
    } else {
      bridge.hostUnpinClientOfflineJson(stateDir, fp)
    }
    return parseHostClientActionResponse(raw, "移除设备失败")
  }

  fun hostAckPendingUnpairs(
    handle: Long,
    stateDir: String,
    fingerprints: List<String>,
    maxUnpairedAtMs: Long,
  ): Result<HostClientActionResult> {
    if (!bridge.isAvailable() || fingerprints.isEmpty()) {
      return Result.failure(IllegalStateException("原生隧道库不可用"))
    }
    val fpsJson = buildString { appendStringArrayJson(this, fingerprints) }
    val raw = bridge.hostAckPendingUnpairsJson(handle, stateDir, fpsJson, maxUnpairedAtMs)
    return parseHostClientActionResponse(raw, "确认待同步解绑失败")
  }

  fun hostRenameClientOffline(stateDir: String, fp: String, name: String): Result<HostClientActionResult> {
    if (!bridge.isAvailable() || stateDir.isBlank()) {
      return Result.failure(IllegalStateException("原生隧道库不可用"))
    }
    return parseHostClientActionResponse(bridge.hostRenameClientOfflineJson(stateDir, fp, name), "重命名设备失败")
  }

  fun hostListTrustedClients(stateDir: String): Result<HostClientActionResult> {
    if (!bridge.isAvailable() || stateDir.isBlank()) {
      return Result.failure(IllegalStateException("原生隧道库不可用"))
    }
    return parseHostClientActionResponse(bridge.hostListTrustedClientsJson(stateDir), "读取已授权列表失败")
  }

  fun hostKickController(handle: Long, sessionId: String): Result<KickRemoteSessionResult> {
    if (handle <= 0L || !bridge.isAvailable()) {
      return Result.failure(IllegalStateException("请先启动被控端服务"))
    }
    return parseKickRemoteSessionResponse(bridge.hostKickControllerJson(handle, sessionId))
  }

  fun hostInvalidateWallpaper(handle: Long) {
    if (handle > 0L && bridge.isAvailable()) {
      bridge.hostInvalidateWallpaper(handle)
    }
  }

  fun hostUpdateScreenSize(handle: Long, width: Int, height: Int) {
    if (handle > 0L && width > 0 && height > 0 && bridge.isAvailable()) {
      bridge.hostUpdateScreenSize(handle, width, height)
    }
  }

  fun hostUpdateRelayServers(handle: Long, relayServers: List<RelayServerEntry>): Result<Boolean> {
    if (handle <= 0L || !bridge.isAvailable()) {
      return Result.failure(IllegalStateException("被控端未启动"))
    }
    val clean = normalizeRelayServerEntries(relayServers)
    if (clean.isEmpty()) {
      return Result.failure(IllegalArgumentException("中转节点列表不能为空"))
    }
    val payload = buildString {
      appendRelayServersArrayJson(this, clean)
    }
    val resp = parseJsonObject(bridge.hostUpdateRelayServersJson(handle, payload))
    val ok = resp["ok"] as? Boolean ?: false
    if (!ok) {
      val err = (resp["error"] as? String)?.ifBlank { "热更新节点列表失败" } ?: "热更新节点列表失败"
      return Result.failure(IllegalStateException(err))
    }
    val changed = resp["changed"] as? Boolean ?: false
    return Result.success(changed)
  }

  fun pollHostStreamRequest(handle: Long, timeoutMs: Int = 1500): Result<HostStreamConsentEvent?> {
    if (handle <= 0L || !bridge.isAvailable()) {
      return Result.failure(IllegalStateException("被控端未启动"))
    }
    return parseHostStreamConsentPollResponse(bridge.pollHostStreamRequestJson(handle, timeoutMs))
  }

  fun respondHostStreamRequest(
    handle: Long,
    reqId: Long,
    accept: Boolean,
    reason: String = "",
    streamTargetAddr: String = "",
    streamAuthToken: String = "",
  ): Result<Boolean> {
    if (handle <= 0L || !bridge.isAvailable()) {
      return Result.failure(IllegalStateException("被控端未启动"))
    }
    return parseHostStreamConsentRespondResponse(
      bridge.hostRespondStreamRequestJson(handle, reqId, accept, reason, streamTargetAddr, streamAuthToken),
    )
  }

  fun getHostConfig(stateDir: String, hostName: String): Result<HostIdentityConfig> {
    if (!bridge.isAvailable() || stateDir.isBlank()) {
      return Result.failure(IllegalStateException("原生隧道库不可用"))
    }
    return parseHostConfigResponse(bridge.hostGetConfigJson(stateDir, hostName), "读取本机被控配置失败")
  }

  fun saveHostConfig(
    stateDir: String,
    hostName: String,
    room: String,
    token: String,
  ): Result<HostIdentityConfig> {
    if (!bridge.isAvailable() || stateDir.isBlank()) {
      return Result.failure(IllegalStateException("原生隧道库不可用"))
    }
    val req = buildHostConfigSaveJson(stateDir = stateDir, hostName = hostName, room = room, token = token)
    return parseHostConfigResponse(bridge.hostSaveConfigJson(req), "保存本机被控配置失败")
  }

  fun hostSetStreamTarget(handle: Long, streamTargetAddr: String, streamAuthToken: String = "") {
    if (handle > 0L && bridge.isAvailable()) {
      bridge.hostSetStreamTarget(handle, streamTargetAddr, streamAuthToken)
    }
  }

  companion object {
    fun shortFingerprint(fp: String): String {
      val clean = fp.filter { it in '0'..'9' || it in 'a'..'f' || it in 'A'..'F' }.uppercase()
      return if (clean.length <= 12) clean else "${clean.take(6)}...${clean.takeLast(6)}"
    }

    fun canonicalizeRelaySpec(raw: String, defaultPort: Int = 34880): String {
      val port = defaultPort.coerceIn(1, 65535)
      val trimmed = raw.trim()
      if (trimmed.isBlank()) return ""
      if (trimmed.startsWith("[")) {
        val closeIdx = trimmed.indexOf(']')
        if (closeIdx > 0) {
          val hostPart = trimmed.substring(1, closeIdx)
          val rest = trimmed.substring(closeIdx + 1)
          val parsedPort = rest.removePrefix(":").toIntOrNull()?.takeIf { it in 1..65535 } ?: port
          return "[$hostPart]:$parsedPort"
        }
      }
      val firstColon = trimmed.indexOf(':')
      val lastColon = trimmed.lastIndexOf(':')
      if (firstColon >= 0 && firstColon == lastColon) {
        val hostPart = trimmed.substring(0, firstColon).trim()
        val parsedPort = trimmed.substring(firstColon + 1).toIntOrNull()?.takeIf { it in 1..65535 } ?: port
        return if (hostPart.isBlank()) "" else "$hostPart:$parsedPort"
      }
      if (firstColon >= 0) {
        return "[$trimmed]:$port"
      }
      return "$trimmed:$port"
    }

    fun appendRelayServersArrayJson(sb: StringBuilder, entries: List<RelayServerEntry>) {
      val clean = normalizeRelayServerEntries(entries)
      sb.append('[')
      clean.forEachIndexed { idx, entry ->
        if (idx > 0) sb.append(',')
        sb.append("{\"addr\":").append(quoteJson(entry.addr))
        sb.append(",\"token\":").append(quoteJson(entry.token))
        if (entry.name.isNotBlank()) {
          sb.append(",\"name\":").append(quoteJson(entry.name))
        }
        if (entry.presetKey.isNotBlank()) {
          sb.append(",\"presetKey\":").append(quoteJson(entry.presetKey))
        }
        if (entry.p2pOnly) {
          sb.append(",\"p2pOnly\":true")
        }
        sb.append('}')
      }
      sb.append(']')
    }

    fun parseRelayServerEntries(raw: Any?): List<RelayServerEntry> {
      val list = raw as? List<*> ?: return emptyList()
      val parsed = mutableListOf<RelayServerEntry>()
      for (item in list) {
        val obj = item as? Map<*, *> ?: continue
        val addr = (obj["addr"] as? String)?.trim().orEmpty()
        if (addr.isEmpty()) continue
        val token = (obj["token"] as? String)?.trim().orEmpty()
        val name = (obj["name"] as? String)?.trim().orEmpty()
        val presetKey = (obj["presetKey"] as? String)?.trim().orEmpty()
        val p2pOnly = (obj["p2pOnly"] as? Boolean) == true
        parsed.add(
          RelayServerEntry(
            addr = addr,
            token = token,
            name = name,
            presetKey = presetKey,
            p2pOnly = p2pOnly,
          ),
        )
      }
      return normalizeRelayServerEntries(parsed)
    }

    fun mergeRelayServerEntries(
      existing: List<RelayServerEntry>,
      discovered: List<String>,
      discoveredRelays: List<RelayServerEntry> = emptyList(),
      fallbackToken: String = "",
      defaultPort: Int = 34880,
    ): List<RelayServerEntry> {
      val seenKeys = linkedSetOf<String>()
      val merged = mutableListOf<RelayServerEntry>()
      for (entry in existing) {
        val cleanAddr = entry.addr.trim()
        val key = canonicalizeRelaySpec(cleanAddr, defaultPort).lowercase()
        if (key.isNotBlank() && seenKeys.add(key)) {
          merged.add(
            RelayServerEntry(
              addr = cleanAddr,
              token = entry.token.trim(),
              name = entry.name.trim(),
              presetKey = entry.presetKey.trim(),
              p2pOnly = entry.p2pOnly,
            ),
          )
        }
      }
      for (rel in discoveredRelays) {
        val cleanAddr = rel.addr.trim()
        val key = canonicalizeRelaySpec(cleanAddr, defaultPort).lowercase()
        if (key.isNotBlank() && seenKeys.add(key)) {
          merged.add(
            RelayServerEntry(
              addr = cleanAddr,
              token = rel.token.trim(),
              name = rel.name.trim(),
              presetKey = rel.presetKey.trim(),
              p2pOnly = rel.p2pOnly,
            ),
          )
        }
      }
      val inheritedToken = fallbackToken.trim()
      for (raw in discovered) {
        for (sub in raw.split(',', ';')) {
          val canon = canonicalizeRelaySpec(sub, defaultPort)
          val key = canon.lowercase()
          if (key.isNotBlank() && seenKeys.add(key)) {
            merged.add(RelayServerEntry(addr = canon, token = inheritedToken))
          }
        }
      }
      return merged
    }

    fun reconcileRelayServerEntriesFromAddressList(
      addressList: String,
      existing: List<RelayServerEntry>,
      legacyFallbackToken: String = "",
      defaultPort: Int = 34880,
    ): List<RelayServerEntry> {
      val tokenByKey = linkedMapOf<String, String>()
      val nameByKey = linkedMapOf<String, String>()
      val presetByKey = linkedMapOf<String, String>()
      val p2pOnlyByKey = linkedMapOf<String, Boolean>()
      for (entry in existing) {
        val key = canonicalizeRelaySpec(entry.addr, defaultPort).lowercase()
        if (key.isNotBlank()) {
          if (!tokenByKey.containsKey(key)) {
            tokenByKey[key] = entry.token.trim()
          }
          val cleanName = entry.name.trim()
          if (cleanName.isNotEmpty() && !nameByKey.containsKey(key)) {
            nameByKey[key] = cleanName
          }
          val cleanPreset = entry.presetKey.trim()
          if (cleanPreset.isNotEmpty() && !presetByKey.containsKey(key)) {
            presetByKey[key] = cleanPreset
          }
          if (entry.p2pOnly) {
            p2pOnlyByKey[key] = true
          }
        }
      }
      val seen = linkedSetOf<String>()
      val out = mutableListOf<RelayServerEntry>()
      val fallback = legacyFallbackToken.trim()
      for (part in addressList.split(',', ';')) {
        val clean = part.trim()
        val key = canonicalizeRelaySpec(clean, defaultPort).lowercase()
        if (key.isNotBlank() && seen.add(key)) {
          val tok = tokenByKey[key] ?: fallback
          val name = nameByKey[key].orEmpty()
          val presetKey = presetByKey[key].orEmpty()
          val p2pOnly = p2pOnlyByKey[key] == true
          out.add(RelayServerEntry(addr = clean, token = tok, name = name, presetKey = presetKey, p2pOnly = p2pOnly))
        }
      }
      return out
    }

    fun mergeServerAddrLists(
      existing: String,
      discovered: List<String>,
      defaultPort: Int = 34880,
    ): String {
      val existingParts = existing.split(',', ';').map { it.trim() }.filter { it.isNotBlank() }
      val seenKeys = linkedSetOf<String>()
      val mergedOut = mutableListOf<String>()
      for (part in existingParts) {
        val key = canonicalizeRelaySpec(part, defaultPort)
        if (key.isNotBlank() && seenKeys.add(key)) {
          mergedOut.add(part)
        }
      }
      for (raw in discovered) {
        for (sub in raw.split(',', ';')) {
          val clean = sub.trim()
          val key = canonicalizeRelaySpec(clean, defaultPort)
          if (key.isNotBlank() && seenKeys.add(key)) {
            mergedOut.add(key)
          }
        }
      }
      return mergedOut.joinToString(",")
    }

    fun isRelayRoute(routeKind: String): Boolean =
      routeKind.startsWith("relay", ignoreCase = true)

    const val ERR_RELAY_DISABLED_BY_SERVER = "当前节点仅提供P2P打洞直连远控，暂不提供中继服务"

    fun isSessionRelayDisabled(status: TunnelStatusSnapshot?): Boolean {
      if (status == null) return false
      if (status.relayDisabled) return true
      val relayRoutes = status.candidateStats.filter { isRelayRoute(it.kind) }
      return relayRoutes.isNotEmpty() && relayRoutes.all { it.relayDisabled }
    }

    fun isRouteRelayDisabled(status: TunnelStatusSnapshot?, routeKind: String, routeAddr: String): Boolean {
      if (status == null || !isRelayRoute(routeKind)) return false
      val cleanAddr = routeAddr.trim()
      if (cleanAddr.isNotBlank()) {
        val matching = status.candidateStats.filter {
          isRelayRoute(it.kind) && it.addr.trim().equals(cleanAddr, ignoreCase = true)
        }
        if (matching.isNotEmpty()) {
          return matching.all { it.relayDisabled }
        }
      }
      return isSessionRelayDisabled(status)
    }

    fun shouldBlockSwitchToRelay(status: TunnelStatusSnapshot?, isLiveSession: Boolean): Boolean =
      isLiveSession && isSessionRelayDisabled(status)

    fun isRelayRttAcceptableForAutoSwitch(p2pRttMs: Double, relayRttMs: Double): Boolean {
      if (relayRttMs <= 0.0) return false
      if (p2pRttMs <= 0.0) return relayRttMs <= 160.0
      if (p2pRttMs < 160.0) {
        if (relayRttMs >= 150.0 && relayRttMs > p2pRttMs + 35.0) return false
        if (relayRttMs > p2pRttMs + 45.0) return false
        return true
      }
      return relayRttMs <= p2pRttMs + 20.0
    }

    /**
     * Picks the validated auto-switch target route from [status] for [profile], enforcing both the
     * user's `autoSwitchRelay` preference and the anti-regression RTT guard from P2P -> Relay.
     */
    fun resolveAutoSwitchTarget(
      status: TunnelStatusSnapshot,
      profile: ConnectionProfile,
    ): String? = resolveAutoSwitchRouteTarget(status, profile)?.route

    /**
     * Picks the validated auto-switch target `(route, addr)` from [status] for [profile],
     * distinguishing multiple relay endpoints sharing the same family while enforcing
     * `autoSwitchRelay` and the Option B anti-regression RTT guard from P2P -> Relay.
     */
    fun resolveAutoSwitchRouteTarget(
      status: TunnelStatusSnapshot,
      profile: ConnectionProfile,
    ): RouteSwitchTarget? {
      if (profile.transportMode == TransportMode.DIRECT_TCP) return null
      if (!status.suggestSwitch && !status.suggestRelay) return null
      val nextRoute = status.recommendedRoute.ifBlank {
        if (status.suggestRelay) "relay-v4" else ""
      }
      if (nextRoute.isBlank()) return null
      if (profile.transportMode == TransportMode.RELAY_ONLY && !isRelayRoute(nextRoute)) {
        return null
      }
      val curAddr = status.activeAddr.ifBlank { status.remoteAddr }.trim()
      val nextAddr = status.recommendedAddr.trim()
      val sameKind = nextRoute.equals(status.activeRoute, ignoreCase = true)
      val sameEndpoint = sameKind && (nextAddr.isBlank() || curAddr.isBlank() || nextAddr.equals(curAddr, ignoreCase = true))
      if (sameEndpoint) {
        return null
      }
      val activeIsP2P = status.mode.equals("p2p", ignoreCase = true) && !isRelayRoute(status.activeRoute)
      if (isRelayRoute(nextRoute) && isRouteRelayDisabled(status, nextRoute, nextAddr)) {
        return null
      }
      if (activeIsP2P && isRelayRoute(nextRoute)) {
        if (!profile.autoSwitchRelay) return null
        val relayProbe = (if (nextAddr.isNotBlank()) {
          status.candidateStats.firstOrNull {
            it.kind.equals(nextRoute, ignoreCase = true) && it.addr.equals(nextAddr, ignoreCase = true)
          }
        } else null) ?: status.candidateStats.firstOrNull { it.kind.equals(nextRoute, ignoreCase = true) }
        if (relayProbe != null && status.rttMs > 0.0 && relayProbe.rttMs > 0.0 &&
          !isRelayRttAcceptableForAutoSwitch(status.rttMs, relayProbe.rttMs)
        ) {
          return null
        }
      }
      return RouteSwitchTarget(route = nextRoute, addr = nextAddr)
    }

    fun resolveEndpointConfig(
      profile: ConnectionProfile,
      identityDir: String = "",
      preferredRoute: String = "",
      preferredAddr: String = "",
      includePortForwards: Boolean = true,
    ): TunnelEndpointConfig {
      val explicitRelays = normalizeRelayServerEntries(profile.relayServers)
      val serverHost = profile.tunnelServer.trim()
        .ifBlank { explicitRelays.joinToString(",") { it.addr } }
        .ifBlank { profile.host.trim() }
      val serverPort = profile.tunnelPort.coerceIn(1, 65535)
      val room = profile.tunnelRoom.trim().ifBlank { "win-pc" }
      val isRelayOnly = profile.transportMode == TransportMode.RELAY_ONLY
      val isExplicitRelay = isRelayRoute(preferredRoute)
      val ovEnabled = runCatching { AndroidVpnNetworkHelper.isOverlayDiscoveryEnabled() }.getOrDefault(true)
      val disableAggressive = isRelayOnly || isExplicitRelay || (!profile.aggressivePunch && profile.punchStrength != com.ldq.rdp.model.PunchStrength.GENTLE)
      val effectivePunchStrengthWire = if (disableAggressive) "none" else profile.punchStrength.wireValue
      return TunnelEndpointConfig(
        serverHost = serverHost,
        serverPort = serverPort,
        room = room,
        token = profile.tunnelToken,
        relayServers = explicitRelays,
        serverToken = profile.tunnelServerToken,
        mode = if (isRelayOnly || isExplicitRelay) "relay" else "p2p",
        allowRelayFallback = if (isRelayOnly) false else (profile.autoSwitchRelay || isExplicitRelay),
        autoSwitchRelay = if (isRelayOnly) false else profile.autoSwitchRelay,
        aggressivePunch = !disableAggressive && profile.punchStrength != com.ldq.rdp.model.PunchStrength.GENTLE,
        punchStrength = effectivePunchStrengthWire,
        punchStrengthUpdatedAtMs = profile.punchStrengthUpdatedAtMs,
        idlePrewarmMode = profile.idlePrewarmMode.wireValue,
        meteredNetwork = runCatching { AndroidNetworkPolicy.isEffectiveMetered() }.getOrDefault(false),
        identityDir = identityDir,
        peerFingerprint = profile.peerCertFingerprint.trim(),
        preferredRoute = preferredRoute.trim(),
        preferredAddr = preferredAddr.trim(),
        deviceName = defaultAndroidDeviceName(),
        deviceType = "android",
        overlayHintIps = normalizeOverlayHintIps(profile.overlayHintIps),
        disableOverlayDiscovery = !ovEnabled,
        portForwards = if (includePortForwards) normalizePortForwardRules(profile.portForwards) else emptyList(),
      )
    }

    fun defaultAndroidDeviceName(context: Context? = null): String =
      if (context != null) {
        AndroidDeviceNameResolver.resolve(context)
      } else {
        AndroidDeviceNameResolver.cachedOrFallback()
      }

    fun buildStartConfigJson(cfg: TunnelEndpointConfig): String = buildString {
      append('{')
      append("\"serverHost\":").append(quoteJson(cfg.serverHost)).append(',')
      if (cfg.relayServers.isNotEmpty()) {
        append("\"relayServers\":")
        appendRelayServersArrayJson(this, cfg.relayServers)
        append(',')
      }
      if (cfg.portForwards.isNotEmpty()) {
        append("\"portForwards\":").append(encodePortForwardRulesJson(cfg.portForwards)).append(',')
      }
      append("\"serverPort\":").append(cfg.serverPort).append(',')
      append("\"room\":").append(quoteJson(cfg.room)).append(',')
      append("\"token\":").append(quoteJson(cfg.token)).append(',')
      if (cfg.serverToken.isNotBlank()) {
        append("\"serverToken\":").append(quoteJson(cfg.serverToken)).append(',')
      }
      append("\"mode\":").append(quoteJson(cfg.mode)).append(',')
      if (cfg.preferredRoute.isNotBlank()) {
        append("\"preferredRoute\":").append(quoteJson(cfg.preferredRoute)).append(',')
      }
      if (cfg.preferredAddr.isNotBlank()) {
        append("\"preferredAddr\":").append(quoteJson(cfg.preferredAddr)).append(',')
      }
      append("\"allowRelayFallback\":").append(cfg.allowRelayFallback).append(',')
      append("\"autoSwitchRelay\":").append(cfg.autoSwitchRelay).append(',')
      append("\"aggressivePunch\":").append(cfg.aggressivePunch).append(',')
      if (cfg.punchStrength.isNotBlank()) {
        append("\"punchStrength\":").append(quoteJson(cfg.punchStrength)).append(',')
      }
      if (cfg.punchStrengthUpdatedAtMs > 0L) {
        append("\"punchStrengthUpdatedAtMs\":").append(cfg.punchStrengthUpdatedAtMs).append(',')
      }
      if (cfg.idlePrewarmMode.isNotBlank()) {
        append("\"idlePrewarmMode\":").append(quoteJson(cfg.idlePrewarmMode)).append(',')
      }
      if (cfg.meteredNetwork) {
        append("\"meteredNetwork\":true,")
      }
      if (cfg.idleStandby) {
        append("\"idleStandby\":true,")
      }
      append("\"punchTimeoutMs\":").append(cfg.punchTimeoutMs).append(',')
      if (cfg.dialTimeoutMs > 0) {
        append("\"dialTimeoutMs\":").append(cfg.dialTimeoutMs).append(',')
      }
      if (cfg.maxTotalTimeoutMs > 0) {
        append("\"maxTotalTimeoutMs\":").append(cfg.maxTotalTimeoutMs).append(',')
      }
      if (cfg.skipUnreachableRelays) {
        append("\"skipUnreachableRelays\":true,")
      }
      val devName = cfg.deviceName.trim().ifBlank { defaultAndroidDeviceName() }
      val devType = cfg.deviceType.trim().ifBlank { "android" }
      append("\"deviceName\":").append(quoteJson(devName)).append(',')
      append("\"deviceType\":").append(quoteJson(devType)).append(',')
      val normOvHints = normalizeOverlayHintIps(cfg.overlayHintIps)
      if (normOvHints.isNotEmpty()) {
        append("\"overlayHintIps\":")
        appendStringArrayJson(this, normOvHints)
        append(',')
      }
      if (cfg.disableOverlayDiscovery) {
        append("\"disableOverlayDiscovery\":true,")
      }
      append("\"identityDir\":").append(quoteJson(cfg.identityDir)).append(',')
      append("\"peerFingerprint\":").append(quoteJson(cfg.peerFingerprint))
      append('}')
    }

    internal fun appendEndpointControlFields(
      sb: StringBuilder,
      endpoint: TunnelEndpointConfig,
      deviceName: String,
      timeoutMs: Int,
    ) {
      sb.append("\"serverHost\":").append(quoteJson(endpoint.serverHost)).append(',')
      if (endpoint.relayServers.isNotEmpty()) {
        sb.append("\"relayServers\":")
        appendRelayServersArrayJson(sb, endpoint.relayServers)
        sb.append(',')
      }
      sb.append("\"serverPort\":").append(endpoint.serverPort).append(',')
      sb.append("\"room\":").append(quoteJson(endpoint.room)).append(',')
      sb.append("\"token\":").append(quoteJson(endpoint.token)).append(',')
      if (endpoint.serverToken.isNotBlank()) {
        sb.append("\"serverToken\":").append(quoteJson(endpoint.serverToken)).append(',')
      }
      sb.append("\"peerFingerprint\":").append(quoteJson(endpoint.peerFingerprint)).append(',')
      sb.append("\"identityDir\":").append(quoteJson(endpoint.identityDir)).append(',')
      sb.append("\"deviceName\":").append(quoteJson(deviceName.trim().ifBlank { defaultAndroidDeviceName() })).append(',')
      sb.append("\"timeoutMs\":").append(timeoutMs.coerceIn(500, 10000))
    }

    fun buildKickRemoteSessionJson(
      endpoint: TunnelEndpointConfig,
      sessionId: String = "",
      deviceName: String = defaultAndroidDeviceName(),
      timeoutMs: Int = 2600,
    ): String = buildString {
      append('{')
      appendEndpointControlFields(this, endpoint, deviceName, timeoutMs)
      if (sessionId.isNotBlank()) {
        append(",\"sessionId\":").append(quoteJson(sessionId.trim()))
      }
      append('}')
    }

    fun buildUnpairRemotePeerJson(
      endpoint: TunnelEndpointConfig,
      localHostFingerprint: String = "",
      deviceName: String = defaultAndroidDeviceName(),
      unpairedAtMs: Long = System.currentTimeMillis(),
      timeoutMs: Int = 2200,
    ): String = buildString {
      append('{')
      appendEndpointControlFields(this, endpoint, deviceName, timeoutMs)
      val normHost = localHostFingerprint.trim()
      if (normHost.length == 64) {
        append(",\"localHostFingerprint\":").append(quoteJson(normHost))
      }
      if (unpairedAtMs > 0L) {
        append(",\"unpairedAtMs\":").append(unpairedAtMs)
      }
      append('}')
    }

    fun parseUnpairRemotePeerResponse(rawJson: String): Result<UnpairRemotePeerResult> = runCatching {
      val rawObj = parseJsonObject(rawJson)
      if (!asJsonBool(rawObj["ok"])) {
        throw IllegalStateException(asJsonString(rawObj["error"]).ifBlank { "通知对方解除配对失败" })
      }
      UnpairRemotePeerResult(acked = asJsonBool(rawObj["acked"]))
    }

    fun buildSyncPunchStrengthJson(
      endpoint: TunnelEndpointConfig,
      strengthWire: String,
      updatedAtMs: Long,
      timeoutMs: Int = 2600,
    ): String = buildString {
      append('{')
      appendEndpointControlFields(this, endpoint, defaultAndroidDeviceName(), timeoutMs)
      append(",\"punchStrength\":").append(quoteJson(strengthWire))
      append(",\"updatedAtMs\":").append(updatedAtMs)
      append('}')
    }

    fun parseSyncPunchStrengthResponse(rawJson: String): Result<Pair<String, Long>> = runCatching {
      val rawObj = parseJsonObject(rawJson)
      if (!asJsonBool(rawObj["ok"])) {
        throw IllegalStateException(asJsonString(rawObj["error"]).ifBlank { "通过信令同步打洞能力失败" })
      }
      asJsonString(rawObj["punchStrength"]).trim() to asJsonLong(rawObj["updatedAtMs"])
    }

    fun parseKickRemoteSessionResponse(rawJson: String): Result<KickRemoteSessionResult> = runCatching {
      val rawObj = parseJsonObject(rawJson)
      if (rawObj["ok"]?.toString() != "true") {
        throw IllegalStateException(rawObj["error"]?.toString()?.takeIf { it.isNotBlank() } ?: "断开远控会话失败")
      }
      KickRemoteSessionResult(
        kickedCount = rawObj["kickedCount"]?.toString()?.toIntOrNull() ?: 0,
        controllers = parseRemoteControllerList(rawObj["controllers"]),
      )
    }

    internal fun parseRemoteControllerList(raw: Any?): List<RemoteControllerInfo> {
      val list = raw as? List<*> ?: return emptyList()
      if (list.isEmpty()) return emptyList()
      val out = mutableListOf<RemoteControllerInfo>()
      for (entry in list) {
        val obj = entry as? Map<*, *> ?: continue
        val sid = obj["sessionId"]?.toString().orEmpty()
        val fp = obj["clientFp"]?.toString().orEmpty()
        val name = obj["deviceName"]?.toString().orEmpty().ifBlank { "未知设备" }
        if (sid.isBlank() && fp.isBlank()) continue
        out += RemoteControllerInfo(
          sessionId = sid,
          clientFp = fp,
          deviceName = name,
          deviceType = obj["deviceType"]?.toString().orEmpty(),
          hostOs = normalizeHostOs(obj["hostOs"]?.toString()),
          protocol = obj["protocol"]?.toString().orEmpty(),
          startedAtMs = obj["startedAtMs"]?.toString()?.toLongOrNull() ?: 0L,
        )
      }
      return out
    }

    fun buildPairRequestJson(
      identityDir: String,
      deviceName: String,
      qrUri: String = "",
      pinCode: String = "",
      serverHost: String = "",
      serverPort: Int = 34880,
      relayServers: List<RelayServerEntry> = emptyList(),
      serverToken: String = "",
      timeoutMs: Int = 20000,
      deviceType: String = "mobile",
      allowPeerControlMe: Boolean = false,
      hostStateDir: String = "",
      hostName: String = "",
      hostRoom: String = "",
      hostToken: String = "",
      hostServerHost: String = "",
      hostServerPort: Int = 34880,
      hostRelayServers: List<RelayServerEntry> = emptyList(),
      hostServerToken: String = "",
      hostScreenWidth: Int = 0,
      hostScreenHeight: Int = 0,
      peerHintIps: List<String> = emptyList(),
      disableOverlayDiscovery: Boolean = false,
    ): String = buildString {
      val normRelays = normalizeRelayServerEntries(relayServers)
      val effServerHost = serverHost.trim().ifBlank {
        normRelays.joinToString(",") { it.addr }
      }
      val normHostRelays = normalizeRelayServerEntries(hostRelayServers)
      val effHostServer = hostServerHost.trim().ifBlank {
        normHostRelays.joinToString(",") { it.addr }
      }
      append('{')
      append("\"identityDir\":").append(quoteJson(identityDir)).append(',')
      append("\"deviceName\":").append(quoteJson(deviceName))
      val cleanType = deviceType.trim().lowercase()
      if (cleanType == "pc" || cleanType == "tablet" || cleanType == "mobile") {
        append(",\"deviceType\":").append(quoteJson(cleanType))
      }
      if (qrUri.isNotBlank()) {
        append(",\"qrUri\":").append(quoteJson(qrUri.trim()))
      }
      if (pinCode.isNotBlank()) {
        append(",\"pinCode\":").append(quoteJson(pinCode.trim()))
      }
      if (normRelays.isNotEmpty()) {
        append(",\"relayServers\":")
        appendRelayServersArrayJson(this, normRelays)
      }
      if (serverToken.isNotBlank()) {
        append(",\"serverToken\":").append(quoteJson(serverToken))
      }
      if (effServerHost.isNotBlank()) {
        append(",\"serverHost\":").append(quoteJson(effServerHost))
        append(",\"serverPort\":").append(serverPort.coerceIn(1, 65535))
      }
      if (allowPeerControlMe) {
        append(",\"allowPeerControlMe\":true")
      }
      if (hostStateDir.isNotBlank()) {
        append(",\"hostStateDir\":").append(quoteJson(hostStateDir))
      }
      if (hostName.isNotBlank()) {
        append(",\"hostName\":").append(quoteJson(hostName.trim()))
      }
      if (hostRoom.isNotBlank()) {
        append(",\"hostRoom\":").append(quoteJson(hostRoom.trim()))
      }
      if (hostToken.isNotBlank()) {
        append(",\"hostToken\":").append(quoteJson(hostToken))
      }
      if (normHostRelays.isNotEmpty()) {
        append(",\"hostRelayServers\":")
        appendRelayServersArrayJson(this, normHostRelays)
      }
      if (hostServerToken.isNotBlank()) {
        append(",\"hostServerToken\":").append(quoteJson(hostServerToken))
      }
      if (effHostServer.isNotBlank()) {
        append(",\"hostServerHost\":").append(quoteJson(effHostServer))
        append(",\"hostServerPort\":").append(hostServerPort.coerceIn(1, 65535))
      }
      if (hostScreenWidth > 0 && hostScreenHeight > 0) {
        append(",\"hostScreenWidth\":").append(hostScreenWidth)
        append(",\"hostScreenHeight\":").append(hostScreenHeight)
      }
      val cleanPeerHints = peerHintIps.map { it.trim() }.filter { it.isNotEmpty() }.distinct().take(4)
      if (cleanPeerHints.isNotEmpty()) {
        append(",\"peerHintIps\":")
        appendStringArrayJson(this, cleanPeerHints)
      }
      if (disableOverlayDiscovery) {
        append(",\"disableOverlayDiscovery\":true")
      }
      append(",\"timeoutMs\":").append(timeoutMs.coerceIn(2000, 60000))
      append('}')
    }

    fun parsePairResponse(rawJson: String): Result<PairHostResult> = runCatching {
      val rawObj = parseJsonObject(rawJson)
      if (rawObj["ok"]?.toString() != "true") {
        throw IllegalStateException(rawObj["error"]?.toString()?.takeIf { it.isNotBlank() } ?: "配对失败")
      }
      val hostFingerprint = rawObj["hostFingerprint"]?.toString().orEmpty().trim()
      val room = rawObj["room"]?.toString().orEmpty().trim()
      val token = rawObj["token"]?.toString().orEmpty()
      if (hostFingerprint.length != 64 || room.isBlank() || token.isBlank()) {
        throw IllegalStateException("配对返回凭据不完整")
      }
      PairHostResult(
        hostName = rawObj["hostName"]?.toString().orEmpty().trim(),
        hostFingerprint = hostFingerprint,
        hostClientFingerprint = rawObj["hostClientFingerprint"]?.toString().orEmpty().trim(),
        allowPeerControlMe = asJsonBool(rawObj["allowPeerControlMe"]),
        localFingerprint = rawObj["localFingerprint"]?.toString().orEmpty().trim(),
        serverHost = rawObj["serverHost"]?.toString().orEmpty().trim(),
        serverPort = rawObj["serverPort"]?.toString()?.toIntOrNull()?.coerceIn(1, 65535) ?: 34880,
        room = room,
        token = token,
        serverToken = rawObj["serverToken"]?.toString().orEmpty(),
        targetPort = rawObj["targetPort"]?.toString()?.toIntOrNull()?.coerceIn(1, 65535) ?: 3389,
        streamPort = rawObj["streamPort"]?.toString()?.toIntOrNull()?.coerceIn(1, 65535) ?: 34882,
        serverAddrs = parseJsonStringList(rawObj["serverAddrs"]),
        relayServers = parseRelayServerEntries(rawObj["relayServers"]),
        wallpaperBase64 = rawObj["wallpaperBase64"]?.toString().orEmpty(),
        wallpaperHash = rawObj["wallpaperHash"]?.toString().orEmpty().trim(),
        hostOs = normalizeHostOs(rawObj["hostOs"]?.toString()),
        headless = asJsonBool(rawObj["headless"]),
        screenWidth = rawObj["screenWidth"]?.toString()?.toIntOrNull()?.coerceAtLeast(0) ?: 0,
        screenHeight = rawObj["screenHeight"]?.toString()?.toIntOrNull()?.coerceAtLeast(0) ?: 0,
        videoEncoders = parseVideoEncoderCapabilitiesMap(rawObj["videoEncoders"]),
        pairedAtMs = asJsonLong(rawObj["pairedAtMs"]).coerceAtLeast(0L),
        overlayIps = parseJsonStringList(rawObj["overlayIps"]),
      )
    }

    fun buildProbeHostsJson(
      profiles: List<ConnectionProfile>,
      identityDir: String,
      timeoutMs: Int = 1600,
      forceOverlayScan: Boolean = false,
      disableOverlayDiscovery: Boolean = false,
    ): String = buildString {
      append('{')
      append("\"timeoutMs\":").append(timeoutMs.coerceIn(400, 10000)).append(',')
      append("\"targets\":[")
      profiles.forEachIndexed { idx, p ->
        if (idx > 0) append(',')
        val serverSpec = mergeServerAddrLists(
          existing = p.tunnelServer.trim()
            .ifBlank { p.relayServers.joinToString(",") { it.addr } }
            .ifBlank { p.host.trim() },
          discovered = emptyList(),
          defaultPort = p.tunnelPort,
        )
        append('{')
        append("\"profileId\":").append(quoteJson(p.id)).append(',')
        append("\"transportMode\":").append(quoteJson(p.transportMode.name)).append(',')
        append("\"host\":").append(quoteJson(p.host.trim())).append(',')
        append("\"port\":").append(p.port.coerceIn(1, 65535)).append(',')
        append("\"serverAddr\":").append(quoteJson(serverSpec)).append(',')
        append("\"room\":").append(quoteJson(p.tunnelRoom.trim().ifBlank { "win-pc" })).append(',')
        append("\"token\":").append(quoteJson(p.tunnelToken))
        if (p.relayServers.isNotEmpty()) {
          append(",\"relayServers\":")
          appendRelayServersArrayJson(this, p.relayServers)
        }
        if (p.tunnelServerToken.isNotBlank()) {
          append(",\"serverToken\":").append(quoteJson(p.tunnelServerToken))
        }
        if (p.peerCertFingerprint.isNotBlank()) {
          append(",\"peerFingerprint\":").append(quoteJson(p.peerCertFingerprint.trim()))
        }
        if (p.peerPairedAtMs > 0L) {
          append(",\"peerPairedAtMs\":").append(p.peerPairedAtMs)
        }
        if (identityDir.isNotBlank()) {
          append(",\"identityDir\":").append(quoteJson(identityDir))
        }
        val normHints = normalizeOverlayHintIps(p.overlayHintIps)
        if (normHints.isNotEmpty()) {
          append(",\"overlayHintIps\":")
          appendStringArrayJson(this, normHints)
        }
        if (forceOverlayScan) {
          append(",\"forceOverlayScan\":true")
        }
        if (disableOverlayDiscovery) {
          append(",\"disableOverlayDiscovery\":true")
        }
        append('}')
      }
      append("]}")
    }

    fun parseProbeResponse(rawJson: String): Result<Map<String, HostProbeStatus>> = runCatching {
      val rawObj = parseJsonObject(rawJson)
      if (rawObj["ok"]?.toString() != "true") {
        throw IllegalStateException(rawObj["error"]?.toString()?.takeIf { it.isNotBlank() } ?: "主机在线检测失败")
      }
      val list = rawObj["results"] as? List<*> ?: emptyList<Any?>()
      val out = linkedMapOf<String, HostProbeStatus>()
      for (item in list) {
        val obj = item as? Map<*, *> ?: continue
        val pid = obj["profileId"]?.toString().orEmpty()
        if (pid.isBlank()) continue
        out[pid] = HostProbeStatus(
          profileId = pid,
          online = obj["online"]?.toString() == "true",
          probed = true,
          latencyMs = obj["latencyMs"]?.toString()?.toLongOrNull() ?: 0L,
          probeRoute = obj["probeRoute"]?.toString().orEmpty(),
          hostLastSeenMs = obj["hostLastSeenMs"]?.toString()?.toLongOrNull() ?: 0L,
          hostName = obj["hostName"]?.toString().orEmpty(),
          wallpaperHash = obj["wallpaperHash"]?.toString().orEmpty(),
          peerFingerprint = obj["peerFingerprint"]?.toString().orEmpty(),
          hostOs = normalizeHostOs(obj["hostOs"]?.toString()),
          headless = asJsonBool(obj["headless"]),
          screenWidth = obj["screenWidth"]?.toString()?.toIntOrNull()?.coerceAtLeast(0) ?: 0,
          screenHeight = obj["screenHeight"]?.toString()?.toIntOrNull()?.coerceAtLeast(0) ?: 0,
          videoEncoders = parseVideoEncoderCapabilitiesMap(obj["videoEncoders"]),
          activeControllers = parseRemoteControllerList(obj["activeControllers"]),
          controlDenied = asJsonBool(obj["controlDenied"]),
          idleAccessDenied = asJsonBool(obj["controlDenied"]) || asJsonBool(obj["idleAccessDenied"]),
          idleTerminalAllowed = !asJsonBool(obj["controlDenied"]) && asJsonBool(obj["idleTerminalAllowed"]),
          peerUnpaired = asJsonBool(obj["peerUnpaired"]),
          peerUnpairedAtMs = asJsonLong(obj["peerUnpairedAtMs"]).coerceAtLeast(0L),
          overlayIps = parseJsonStringList(obj["overlayIps"]),
          error = obj["error"]?.toString().orEmpty(),
        )
      }
      out
    }

    fun coarseProbeRoute(route: String): String {
      val lower = route.trim().lowercase()
      return when {
        lower.startsWith("lan") -> "lan"
        lower.startsWith("overlay") -> "overlay"
        lower == "relay" || lower.startsWith("relay-") -> "relay"
        lower == "direct" || lower.startsWith("p2p") -> "p2p"
        else -> ""
      }
    }

    fun parseReadySharedRoomsResponse(rawJson: String): Map<String, ReadySharedRoomInfo> = runCatching {
      val rawObj = parseJsonObject(rawJson)
      if (rawObj.isEmpty()) return@runCatching emptyMap()
      val out = linkedMapOf<String, ReadySharedRoomInfo>()
      rawObj.forEach { (rawRoom, rawVal) ->
        val room = rawRoom.trim()
        if (room.isEmpty()) return@forEach
        val info = rawVal as? Map<*, *>
        out[room] = ReadySharedRoomInfo(
          room = room,
          route = info?.get("route")?.toString()?.trim().orEmpty(),
          modeLabel = info?.get("modeLabel")?.toString()?.trim().orEmpty(),
          idleStandby = info?.get("idleStandby")?.toString()?.equals("true", ignoreCase = true) == true,
          rttMs = info?.get("rttMs")?.toString()?.toDoubleOrNull() ?: 0.0,
        )
      }
      out
    }.getOrDefault(emptyMap())

    fun mergeReadySharedRoomsIntoStatuses(
      statuses: Map<String, HostProbeStatus>,
      profiles: List<ConnectionProfile>,
      readyRooms: Map<String, ReadySharedRoomInfo>,
    ): Map<String, HostProbeStatus> {
      if (profiles.isEmpty() || readyRooms.isEmpty()) return statuses
      var changed = false
      val out = LinkedHashMap<String, HostProbeStatus>(statuses.size + profiles.size)
      out.putAll(statuses)
      for (p in profiles) {
        val room = p.tunnelRoom.trim()
        if (room.isEmpty()) continue
        val info = readyRooms[room] ?: continue
        val standbyLatMs = info.rttMs
          .takeIf { it > 0.0 && !it.isNaN() && !it.isInfinite() }
          ?.let { (it + 0.5).toLong().coerceAtLeast(1L) }
          ?: 0L
        val readyRoute = coarseProbeRoute(info.route)
        val readyIsDirect = readyRoute == "lan" || readyRoute == "overlay" || readyRoute == "p2p"
        val existing = out[p.id]
        val existingIsDirect = existing != null &&
          existing.online &&
          existing.latencyMs > 0L &&
          (existing.probeRoute.equals("lan", ignoreCase = true) ||
            existing.probeRoute.equals("overlay", ignoreCase = true) ||
            existing.probeRoute.equals("p2p", ignoreCase = true))
        val useReadyLatency = standbyLatMs > 0L &&
          (existing == null || !existing.online || existing.latencyMs <= 0L || readyIsDirect || !existingIsDirect)
        val mergedLatencyMs = if (useReadyLatency) standbyLatMs else (existing?.latencyMs ?: 0L)
        val mergedRoute = when {
          readyIsDirect -> readyRoute
          existing == null || !existing.online || existing.probeRoute.isBlank() -> readyRoute
          else -> existing.probeRoute
        }
        val merged = (existing ?: HostProbeStatus(profileId = p.id)).copy(
          online = true,
          probed = true,
          latencyMs = mergedLatencyMs,
          probeRoute = mergedRoute,
        )
        if (merged != existing) {
          out[p.id] = merged
          changed = true
        }
      }
      return if (changed) out else statuses
    }

    internal fun parseVideoEncoderCapabilitiesMap(raw: Any?): HostVideoEncoderCapabilities? {
      val obj = raw as? Map<*, *> ?: return null
      val detected = asJsonBool(obj["detected"])
      val supported = asJsonBool(obj["supported"])
      val cpuAvailable = if (obj.containsKey("cpuAvailable")) asJsonBool(obj["cpuAvailable"]) else true
      val rawHw = obj["hardwareEncoders"] as? List<*> ?: emptyList<Any?>()
      val seen = hashSetOf<String>()
      val hwList = buildList {
        for (item in rawHw) {
          val m = item as? Map<*, *> ?: continue
          val vendorRaw = asJsonString(m["vendor"]).trim().lowercase()
          val id = normalizeVideoEncoderPreference(asJsonString(m["id"]).ifBlank { if (vendorRaw.isNotEmpty()) "gpu:$vendorRaw" else "" })
          if (!id.startsWith("gpu:") || !seen.add(id)) continue
          add(
            HostVideoEncoderInfo(
              id = id,
              vendor = id.removePrefix("gpu:"),
              adapterName = asJsonString(m["adapterName"]).trim(),
              encoderName = asJsonString(m["encoderName"]).trim(),
              supportsHevc = if (m.containsKey("supportsHevc")) asJsonBool(m["supportsHevc"]) else true,
              supportsH264 = if (m.containsKey("supportsH264")) asJsonBool(m["supportsH264"]) else true,
            ),
          )
        }
      }
      if (!detected && !supported && hwList.isEmpty()) return null
      return HostVideoEncoderCapabilities(
        supported = supported,
        detected = detected,
        cpuAvailable = cpuAvailable,
        hardwareEncoders = hwList,
      )
    }

    fun buildFetchWallpaperJson(
      endpoint: TunnelEndpointConfig,
      knownHash: String,
      timeoutMs: Int = 9000,
    ): String = buildString {
      append('{')
      append("\"serverHost\":").append(quoteJson(endpoint.serverHost)).append(',')
      if (endpoint.relayServers.isNotEmpty()) {
        append("\"relayServers\":")
        appendRelayServersArrayJson(this, endpoint.relayServers)
        append(',')
      }
      append("\"serverPort\":").append(endpoint.serverPort).append(',')
      append("\"room\":").append(quoteJson(endpoint.room)).append(',')
      append("\"token\":").append(quoteJson(endpoint.token)).append(',')
      if (endpoint.serverToken.isNotBlank()) {
        append("\"serverToken\":").append(quoteJson(endpoint.serverToken)).append(',')
      }
      append("\"mode\":").append(quoteJson(endpoint.mode)).append(',')
      append("\"identityDir\":").append(quoteJson(endpoint.identityDir)).append(',')
      append("\"peerFingerprint\":").append(quoteJson(endpoint.peerFingerprint)).append(',')
      append("\"knownHash\":").append(quoteJson(knownHash.trim())).append(',')
      append("\"timeoutMs\":").append(timeoutMs.coerceIn(1500, 20000))
      append('}')
    }

    fun parseWallpaperResponse(rawJson: String): Result<WallpaperFetchResult> = runCatching {
      val rawObj = parseJsonObject(rawJson)
      if (rawObj["ok"]?.toString() != "true") {
        throw IllegalStateException(rawObj["error"]?.toString()?.takeIf { it.isNotBlank() } ?: "拉取桌面壁纸失败")
      }
      val unchanged = rawObj["unchanged"]?.toString() == "true"
      val hash = rawObj["hash"]?.toString().orEmpty().trim()
      val b64 = rawObj["wallpaperBase64"]?.toString().orEmpty().trim()
      val jpegBytes = if (!unchanged && b64.isNotBlank()) {
        Base64.getDecoder().decode(b64)
      } else {
        ByteArray(0)
      }
      WallpaperFetchResult(
        unchanged = unchanged,
        hash = hash,
        jpegBytes = jpegBytes,
      )
    }

    fun parseFingerprintResponse(rawJson: String): Result<String> = runCatching {
      val map = parseFlatJsonObject(rawJson)
      if (map["ok"] != "true") {
        throw IllegalStateException(map["error"]?.takeIf { it.isNotBlank() } ?: "读取本机证书指纹失败")
      }
      map["fingerprint"]?.takeIf { it.isNotBlank() } ?: throw IllegalStateException("指纹为空")
    }

    fun buildStartHostJson(cfg: HostStartConfig): String = buildString {
      val normRelays = normalizeRelayServerEntries(cfg.relayServers)
      val effServerHost = cfg.serverHost.trim().ifBlank { normRelays.joinToString(",") { it.addr } }
      append('{')
      append("\"stateDir\":").append(quoteJson(cfg.stateDir)).append(',')
      if (cfg.hostName.isNotBlank()) {
        append("\"hostName\":").append(quoteJson(cfg.hostName.trim())).append(',')
      }
      if (cfg.room.isNotBlank()) {
        append("\"room\":").append(quoteJson(cfg.room.trim())).append(',')
      }
      if (cfg.token.isNotBlank()) {
        append("\"token\":").append(quoteJson(cfg.token)).append(',')
      }
      if (effServerHost.isNotBlank()) {
        append("\"serverHost\":").append(quoteJson(effServerHost)).append(',')
        append("\"serverPort\":").append(cfg.serverPort.coerceIn(1, 65535)).append(',')
      }
      if (normRelays.isNotEmpty()) {
        append("\"relayServers\":")
        appendRelayServersArrayJson(this, normRelays)
        append(',')
      }
      if (cfg.serverToken.isNotBlank()) {
        append("\"serverToken\":").append(quoteJson(cfg.serverToken)).append(',')
      }
      if (cfg.streamAuthToken.isNotBlank()) {
        append("\"streamAuthToken\":").append(quoteJson(cfg.streamAuthToken)).append(',')
      }
      append("\"lanPairPort\":").append(cfg.lanPairPort).append(',')
      if (cfg.screenWidth > 0 && cfg.screenHeight > 0) {
        append("\"screenWidth\":").append(cfg.screenWidth).append(',')
        append("\"screenHeight\":").append(cfg.screenHeight).append(',')
      }
      if (cfg.onDemandStream) {
        append("\"onDemandStream\":true,")
      }
      if (cfg.registerIntervalSec > 0) {
        append("\"registerIntervalSec\":").append(cfg.registerIntervalSec).append(',')
      }
      if (cfg.standbyRegisterIntervalSec > 0) {
        append("\"standbyRegisterIntervalSec\":").append(cfg.standbyRegisterIntervalSec).append(',')
      }
      if (cfg.hostClientFingerprint.isNotBlank()) {
        append("\"hostClientFingerprint\":").append(quoteJson(cfg.hostClientFingerprint.trim())).append(',')
      }
      if (cfg.clientIdentityDir.isNotBlank()) {
        append("\"clientIdentityDir\":").append(quoteJson(cfg.clientIdentityDir)).append(',')
      }
      if (cfg.disableOverlayDiscovery) {
        append("\"disableOverlayDiscovery\":true,")
      }
      append("\"streamTargetAddr\":").append(quoteJson(cfg.streamTargetAddr))
      append('}')
    }

    fun parseStartHostResponse(rawJson: String): Result<HostStartResult> = runCatching {
      val obj = parseJsonObject(rawJson)
      if (!asJsonBool(obj["ok"])) {
        throw IllegalStateException(asJsonString(obj["error"]).ifBlank { "启动被控端失败" })
      }
      HostStartResult(
        handle = asJsonLong(obj["handle"]).takeIf { it > 0L } ?: throw IllegalStateException("无效被控端句柄"),
        room = asJsonString(obj["room"]),
        hostName = asJsonString(obj["hostName"]),
        fingerprint = asJsonString(obj["fingerprint"]),
        localPort = asJsonInt(obj["localPort"]),
        localPort6 = asJsonInt(obj["localPort6"]),
        lanPairPort = asJsonInt(obj["lanPairPort"]),
      )
    }

    @Suppress("UNCHECKED_CAST")
    internal fun parsePairedPeerHostDescriptor(raw: Any?): PairedPeerHostDescriptor? {
      val m = raw as? Map<String, Any?> ?: return null
      val hostFP = asJsonString(m["hostFingerprint"]).trim()
      val room = asJsonString(m["room"]).trim()
      val token = asJsonString(m["token"])
      if (hostFP.length != 64 || room.isBlank() || token.isBlank()) {
        return null
      }
      return PairedPeerHostDescriptor(
        hostName = asJsonString(m["hostName"]).trim(),
        hostFingerprint = hostFP,
        hostOs = normalizeHostOs(asJsonString(m["hostOs"])),
        headless = asJsonBool(m["headless"]),
        deviceType = asJsonString(m["deviceType"]).trim(),
        serverAddr = asJsonString(m["serverAddr"]).trim(),
        serverAddrs = parseJsonStringList(m["serverAddrs"]),
        relayServers = parseRelayServerEntries(m["relayServers"]),
        room = room,
        token = token,
        serverToken = asJsonString(m["serverToken"]),
        targetPort = asJsonInt(m["targetPort"]).takeIf { it in 1..65535 } ?: 3389,
        streamPort = asJsonInt(m["streamPort"]).takeIf { it in 1..65535 } ?: 34890,
        wallpaperBase64 = asJsonString(m["wallpaperBase64"]),
        wallpaperHash = asJsonString(m["wallpaperHash"]).trim(),
        screenWidth = asJsonInt(m["screenWidth"]).coerceAtLeast(0),
        screenHeight = asJsonInt(m["screenHeight"]).coerceAtLeast(0),
        pairedAtMs = asJsonLong(m["pairedAtMs"]).coerceAtLeast(0L),
      )
    }

    @Suppress("UNCHECKED_CAST")
    internal fun parseHostPairingStatus(raw: Any?): HostPairingStatus? {
      val m = raw as? Map<String, Any?> ?: return null
      return HostPairingStatus(
        active = asJsonBool(m["active"]),
        consumed = asJsonBool(m["consumed"]),
        expired = asJsonBool(m["expired"]),
        invalidReason = asJsonString(m["invalidReason"]),
        pinCode = asJsonString(m["pinCode"]),
        formattedPinCode = asJsonString(m["formattedPinCode"]),
        uri = asJsonString(m["uri"]),
        hostName = asJsonString(m["hostName"]),
        serverAddr = asJsonString(m["serverAddr"]),
        hostFingerprint = asJsonString(m["hostFingerprint"]),
        expiresAtUnixMs = asJsonLong(m["expiresAtUnixMs"]),
        remainingSec = asJsonInt(m["remainingSec"]),
        failedAttempts = asJsonInt(m["failedAttempts"]),
        maxAttempts = asJsonInt(m["maxAttempts"]).takeIf { it > 0 } ?: 5,
        pairedDeviceName = asJsonString(m["pairedDeviceName"]),
        pairedDeviceType = asJsonString(m["pairedDeviceType"]),
        pairedFingerprint = asJsonString(m["pairedFingerprint"]),
        pairedPeerHost = parsePairedPeerHostDescriptor(m["pairedPeerHost"]),
        pairedPeerAllowControl = asJsonBool(m["pairedPeerAllowControl"]),
        pairedPeerClientFingerprint = asJsonString(m["pairedPeerClientFingerprint"]).trim(),
      )
    }

    @Suppress("UNCHECKED_CAST")
    internal fun parseHostTrustedClients(raw: Any?): List<HostTrustedClient> {
      val list = raw as? List<*> ?: return emptyList()
      return list.mapNotNull { item ->
        val m = item as? Map<String, Any?> ?: return@mapNotNull null
        val fp = asJsonString(m["fingerprint"])
        if (fp.isBlank()) return@mapNotNull null
        HostTrustedClient(
          fingerprint = fp,
          shortFingerprint = asJsonString(m["shortFingerprint"]),
          name = asJsonString(m["name"]),
          deviceType = asJsonString(m["deviceType"]),
          effectiveDeviceType = asJsonString(m["effectiveDeviceType"]),
          pairedAtMs = asJsonLong(m["pairedAtMs"]),
          lastSeenMs = asJsonLong(m["lastSeenMs"]),
          source = asJsonString(m["source"]),
          controlDenied = asJsonBool(m["controlDenied"]),
          idleAccessDenied = asJsonBool(m["controlDenied"]) || asJsonBool(m["idleAccessDenied"]),
          idleTerminalAllowed = !asJsonBool(m["controlDenied"]) && asJsonBool(m["idleTerminalAllowed"]),
          peerHostFingerprint = asJsonString(m["peerHostFingerprint"]).trim(),
          punchStrength = asJsonString(m["punchStrength"]).trim(),
          punchStrengthUpdatedAtMs = asJsonLong(m["punchStrengthUpdatedAtMs"]),
        )
      }
    }

    @Suppress("UNCHECKED_CAST")
    internal fun parseTerminalSessionInfoMap(raw: Any?): RemoteTerminalSessionInfo? {
      val m = raw as? Map<String, Any?> ?: return null
      val sid = asJsonString(m["sessionId"]).trim()
      if (sid.isEmpty()) return null
      return RemoteTerminalSessionInfo(
        sessionId = sid,
        title = asJsonString(m["title"]),
        customTitle = asJsonBool(m["customTitle"]),
        shell = asJsonString(m["shell"]),
        shellLabel = asJsonString(m["shellLabel"]),
        elevated = asJsonBool(m["elevated"]),
        username = asJsonString(m["username"]),
        pid = asJsonLong(m["pid"]),
        cols = asJsonLong(m["cols"]).toInt().coerceAtLeast(20),
        rows = asJsonLong(m["rows"]).toInt().coerceAtLeast(5),
        state = asJsonString(m["state"]).ifBlank { "running" },
        exitCode = asJsonLong(m["exitCode"]).toInt(),
        createdAtMs = asJsonLong(m["createdAtMs"]),
        lastActiveMs = asJsonLong(m["lastActiveMs"]),
        attachedCount = asJsonLong(m["attachedCount"]).toInt(),
        ownerFp = asJsonString(m["ownerFp"]),
        ownerName = asJsonString(m["ownerName"]),
        seq = asJsonLong(m["seq"]),
      )
    }

    @Suppress("UNCHECKED_CAST")
    internal fun parseTerminalOpenResponseMap(m: Map<String, Any?>?): RemoteTerminalOpenResponse {
      if (m == null) return RemoteTerminalOpenResponse(ok = false, error = "响应为空")
      val shellsRaw = (m["availableShells"] as? List<*>) ?: emptyList<Any?>()
      val shells = shellsRaw.mapNotNull { item ->
        val sm = item as? Map<String, Any?> ?: return@mapNotNull null
        val id = asJsonString(sm["id"]).trim()
        if (id.isEmpty()) return@mapNotNull null
        RemoteTerminalShellOption(
          id = id,
          label = asJsonString(sm["label"]).ifBlank { id },
          path = asJsonString(sm["path"]),
        )
      }
      val sessionsRaw = (m["sessions"] as? List<*>) ?: emptyList<Any?>()
      val sessions = sessionsRaw.mapNotNull { parseTerminalSessionInfoMap(it) }
      return RemoteTerminalOpenResponse(
        ok = asJsonBool(m["ok"]),
        hostOs = asJsonString(m["hostOs"]),
        error = asJsonString(m["error"]),
        errorCode = asJsonString(m["errorCode"]),
        session = parseTerminalSessionInfoMap(m["session"]),
        sessions = sessions,
        availableShells = shells,
        replayBaseSeq = asJsonLong(m["replayBaseSeq"]),
        currentSeq = asJsonLong(m["currentSeq"]),
        needsLogon = asJsonBool(m["needsLogon"]),
        defaultUser = asJsonString(m["defaultUser"]),
      )
    }

    @Suppress("UNCHECKED_CAST")
    internal fun parseTerminalOpenResponse(raw: String): RemoteTerminalOpenResponse {
      val parsed = parseJsonObject(raw) as? Map<String, Any?>
        ?: return RemoteTerminalOpenResponse(ok = false, error = "解析终端响应失败")
      return parseTerminalOpenResponseMap(parsed)
    }

    @Suppress("UNCHECKED_CAST")
    internal fun parseTerminalOpenResult(raw: String): RemoteTerminalOpenResult {
      val parsed = parseJsonObject(raw) as? Map<String, Any?>
        ?: return RemoteTerminalOpenResult(ok = false, error = "解析终端打开结果失败")
      val resp = parseTerminalOpenResponseMap(parsed["resp"] as? Map<String, Any?>)
      return RemoteTerminalOpenResult(
        ok = asJsonBool(parsed["ok"]),
        error = asJsonString(parsed["error"]).ifBlank { resp.error },
        termHandle = asJsonLong(parsed["termHandle"]),
        resp = resp,
      )
    }

    @Suppress("UNCHECKED_CAST")
    internal fun parseTerminalStagePasteResult(raw: String): RemoteTerminalStagePasteResult {
      val m = parseJsonObject(raw) as? Map<String, Any?>
        ?: return RemoteTerminalStagePasteResult(ok = false, error = "解析粘贴上传响应失败")
      return RemoteTerminalStagePasteResult(
        ok = asJsonBool(m["ok"]),
        stagedPath = asJsonString(m["stagedPath"]),
        pasteText = asJsonString(m["pasteText"]),
        alreadyExists = asJsonBool(m["alreadyExists"]),
        error = asJsonString(m["error"]),
        errorCode = asJsonString(m["errorCode"]),
      )
    }

    @Suppress("UNCHECKED_CAST")
    internal fun parseTerminalEvent(raw: String): RemoteTerminalEvent {
      val parsed = parseJsonObject(raw) as? Map<String, Any?>
        ?: return RemoteTerminalEvent(ok = false, hasEvent = true, kind = "closed", error = "解析终端事件失败")
      return RemoteTerminalEvent(
        ok = asJsonBool(parsed["ok"]),
        hasEvent = asJsonBool(parsed["hasEvent"]),
        kind = asJsonString(parsed["kind"]),
        dataBase64 = asJsonString(parsed["dataBase64"]),
        seq = asJsonLong(parsed["seq"]),
        title = asJsonString(parsed["title"]),
        exitCode = asJsonLong(parsed["exitCode"]).toInt(),
        error = asJsonString(parsed["error"]),
      )
    }

    @Suppress("UNCHECKED_CAST")
    internal fun parseHostPendingUnpairs(raw: Any?): List<HostPendingUnpair> {
      val list = raw as? List<*> ?: return emptyList()
      return list.mapNotNull { item ->
        val m = item as? Map<String, Any?> ?: return@mapNotNull null
        val cliFp = asJsonString(m["clientFingerprint"]).trim()
        val hostFp = asJsonString(m["hostFingerprint"]).trim()
        if (cliFp.isEmpty() && hostFp.isEmpty()) return@mapNotNull null
        HostPendingUnpair(
          clientFingerprint = cliFp,
          hostFingerprint = hostFp,
          deviceName = asJsonString(m["deviceName"]).trim(),
          unpairedAtMs = asJsonLong(m["unpairedAtMs"]).coerceAtLeast(0L),
        )
      }
    }

    fun parseHostStatusResponse(rawJson: String): Result<HostStatusSnapshot> = runCatching {
      val obj = parseJsonObject(rawJson)
      if (!asJsonBool(obj["ok"])) {
        throw IllegalStateException(rawObjError(obj, "被控端状态异常"))
      }
      HostStatusSnapshot(
        running = asJsonBool(obj["running"]),
        room = asJsonString(obj["room"]),
        hostName = asJsonString(obj["hostName"]),
        fingerprint = asJsonString(obj["fingerprint"]),
        localPort = asJsonInt(obj["localPort"]),
        localPort6 = asJsonInt(obj["localPort6"]),
        lanPairPort = asJsonInt(obj["lanPairPort"]),
        controllers = parseRemoteControllerList(obj["controllers"]),
        activeServiceConnCount = asJsonInt(obj["activeServiceConnCount"]).coerceAtLeast(0),
        pairing = parseHostPairingStatus(obj["pairing"]),
        trustedClients = parseHostTrustedClients(obj["trustedClients"]),
        pendingUnpairs = parseHostPendingUnpairs(obj["pendingUnpairs"]),
        error = asJsonString(obj["error"]),
      )
    }

    private fun rawObjError(obj: Map<String, Any?>, fallback: String): String =
      asJsonString(obj["error"]).ifBlank { fallback }

    fun parseHostPairingResponse(rawJson: String, fallbackErr: String): Result<HostPairingStatus> = runCatching {
      val obj = parseJsonObject(rawJson)
      if (!asJsonBool(obj["ok"])) {
        throw IllegalStateException(asJsonString(obj["error"]).ifBlank { fallbackErr })
      }
      parseHostPairingStatus(obj["pairing"]) ?: throw IllegalStateException("未返回配对状态")
    }

    fun parseHostClientActionResponse(rawJson: String, fallbackErr: String): Result<HostClientActionResult> = runCatching {
      val obj = parseJsonObject(rawJson)
      if (!asJsonBool(obj["ok"])) {
        throw IllegalStateException(asJsonString(obj["error"]).ifBlank { fallbackErr })
      }
      HostClientActionResult(
        changed = asJsonBool(obj["changed"]),
        trustedClients = parseHostTrustedClients(obj["trustedClients"]),
        pendingUnpairs = parseHostPendingUnpairs(obj["pendingUnpairs"]),
      )
    }

    @Suppress("UNCHECKED_CAST")
    fun parseHostStreamConsentPollResponse(rawJson: String): Result<HostStreamConsentEvent?> = runCatching {
      val obj = parseJsonObject(rawJson)
      if (!asJsonBool(obj["ok"])) {
        throw IllegalStateException(asJsonString(obj["error"]).ifBlank { "轮询屏幕共享请求失败" })
      }
      if (!asJsonBool(obj["hasEvent"])) {
        return@runCatching null
      }
      val ev = obj["event"] as? Map<String, Any?> ?: return@runCatching null
      HostStreamConsentEvent(
        type = asJsonString(ev["type"]),
        reqId = asJsonLong(ev["reqId"]),
        clientFp = asJsonString(ev["clientFp"]),
        clientName = asJsonString(ev["clientName"]),
        deviceType = asJsonString(ev["deviceType"]),
        timeoutSec = asJsonInt(ev["timeoutSec"]).takeIf { it > 0 } ?: 45,
        reason = asJsonString(ev["reason"]),
      )
    }

    fun parseHostStreamConsentRespondResponse(rawJson: String): Result<Boolean> = runCatching {
      val obj = parseJsonObject(rawJson)
      if (!asJsonBool(obj["ok"])) {
        throw IllegalStateException(asJsonString(obj["error"]).ifBlank { "响应屏幕共享请求失败" })
      }
      asJsonBool(obj["resolved"])
    }

    fun generateRandomHostTokenHex(): String {
      val bytes = ByteArray(16)
      SecureRandom().nextBytes(bytes)
      return bytes.joinToString("") { String.format(Locale.US, "%02x", it.toInt() and 0xFF) }
    }

    fun buildHostConfigSaveJson(
      stateDir: String,
      hostName: String,
      room: String,
      token: String,
    ): String = buildString {
      append('{')
      append("\"stateDir\":").append(quoteJson(stateDir.trim())).append(',')
      append("\"hostName\":").append(quoteJson(hostName.trim())).append(',')
      append("\"room\":").append(quoteJson(room.trim())).append(',')
      append("\"token\":").append(quoteJson(token.trim()))
      append('}')
    }

    fun parseHostConfigResponse(rawJson: String, fallbackErr: String): Result<HostIdentityConfig> = runCatching {
      val obj = parseJsonObject(rawJson)
      if (!asJsonBool(obj["ok"])) {
        throw IllegalStateException(asJsonString(obj["error"]).ifBlank { fallbackErr })
      }
      HostIdentityConfig(
        fingerprint = asJsonString(obj["fingerprint"]).trim(),
        room = asJsonString(obj["room"]).trim(),
        token = asJsonString(obj["token"]).trim(),
      )
    }

    internal fun ensureFileOpSucceeded(obj: Map<String, Any?>) {
      if (asJsonBool(obj["ok"])) return
      val errMsg = asJsonString(obj["error"]).trim()
      if (asJsonBool(obj["unsupported"])) {
        throw com.ldq.rdp.model.FileTransferUnsupportedException(
          errMsg.ifBlank { "对端服务版本较旧，不支持文件传输，请先升级被控端服务" },
        )
      }
      if (asJsonBool(obj["permissionDenied"])) {
        val hint = asJsonString(obj["permissionHint"]).trim()
        throw com.ldq.rdp.model.FilePermissionDeniedException(
          hint = hint,
          message = errMsg.ifBlank { hint.ifBlank { "无权访问目标路径" } },
        )
      }
      throw IllegalStateException(errMsg.ifBlank { "文件操作失败" })
    }

    internal fun appendStringArrayJson(sb: StringBuilder, values: List<String>) {
      sb.append('[')
      values.forEachIndexed { idx, value ->
        if (idx > 0) sb.append(',')
        sb.append(quoteJson(value))
      }
      sb.append(']')
    }

    internal fun buildFileTransferStartJson(
      op: String,
      peerId: String,
      peerName: String,
      paths: List<String>,
      destDir: String,
      conflictPolicy: com.ldq.rdp.model.FileConflictPolicy,
    ): String = buildString {
      append('{')
      append("\"op\":").append(quoteJson(op)).append(',')
      if (peerId.isNotBlank()) {
        append("\"peerId\":").append(quoteJson(peerId)).append(',')
      }
      if (peerName.isNotBlank()) {
        append("\"peerName\":").append(quoteJson(peerName)).append(',')
      }
      append("\"paths\":")
      appendStringArrayJson(this, paths)
      append(',')
      append("\"destDir\":").append(quoteJson(destDir)).append(',')
      append("\"conflictPolicy\":").append(quoteJson(conflictPolicy.wireValue))
      append('}')
    }

    @Suppress("UNCHECKED_CAST")
    internal fun parseFileRootsResult(obj: Map<String, Any?>): com.ldq.rdp.model.FileRootsResult {
      val rootsObj = (obj["roots"] as? Map<String, Any?>) ?: emptyMap()
      val rawRoots = (rootsObj["roots"] as? List<*>) ?: emptyList<Any?>()
      val roots = rawRoots.mapNotNull { item ->
        val m = item as? Map<String, Any?> ?: return@mapNotNull null
        com.ldq.rdp.model.FileRootItem(
          name = asJsonString(m["name"]),
          path = asJsonString(m["path"]),
          kind = asJsonString(m["kind"]),
          totalBytes = asJsonLong(m["totalBytes"]),
          freeBytes = asJsonLong(m["freeBytes"]),
        )
      }
      return com.ldq.rdp.model.FileRootsResult(
        os = asJsonString(rootsObj["os"]),
        pathSep = asJsonString(rootsObj["pathSep"]).ifBlank { "/" },
        homeDir = asJsonString(rootsObj["homeDir"]),
        defaultDropDir = asJsonString(rootsObj["defaultDropDir"]),
        permissionDenied = asJsonBool(rootsObj["permissionDenied"]) || asJsonBool(obj["permissionDenied"]),
        permissionHint = asJsonString(rootsObj["permissionHint"]).ifBlank { asJsonString(obj["permissionHint"]) },
        roots = roots,
      )
    }

    @Suppress("UNCHECKED_CAST")
    internal fun parseFileEntry(m: Map<String, Any?>): com.ldq.rdp.model.FileEntryItem =
      com.ldq.rdp.model.FileEntryItem(
        name = asJsonString(m["name"]),
        path = asJsonString(m["path"]),
        isDir = asJsonBool(m["isDir"]),
        isDrive = asJsonBool(m["isDrive"]),
        size = asJsonLong(m["size"]),
        modTimeMs = asJsonLong(m["modTimeMs"]),
        hidden = asJsonBool(m["hidden"]),
        readOnly = asJsonBool(m["readOnly"]),
        totalBytes = asJsonLong(m["totalBytes"]),
        freeBytes = asJsonLong(m["freeBytes"]),
      )

    @Suppress("UNCHECKED_CAST")
    internal fun parseFileListResult(obj: Map<String, Any?>): com.ldq.rdp.model.FileListResult {
      val listObj = (obj["list"] as? Map<String, Any?>) ?: emptyMap()
      val rawEntries = (listObj["entries"] as? List<*>) ?: emptyList<Any?>()
      val entries = rawEntries.mapNotNull { item ->
        val m = item as? Map<String, Any?> ?: return@mapNotNull null
        parseFileEntry(m)
      }
      return com.ldq.rdp.model.FileListResult(
        currentPath = asJsonString(listObj["currentPath"]),
        parentPath = asJsonString(listObj["parentPath"]),
        pathSep = asJsonString(listObj["pathSep"]).ifBlank { "/" },
        permissionDenied = asJsonBool(listObj["permissionDenied"]) || asJsonBool(obj["permissionDenied"]),
        permissionHint = asJsonString(listObj["permissionHint"]).ifBlank { asJsonString(obj["permissionHint"]) },
        entries = entries,
      )
    }

    @Suppress("UNCHECKED_CAST")
    internal fun parseFileEntryResult(obj: Map<String, Any?>): com.ldq.rdp.model.FileEntryItem {
      val m = (obj["entry"] as? Map<String, Any?>)
        ?: throw IllegalStateException("文件操作未返回条目信息")
      return parseFileEntry(m)
    }

    internal fun parseFileDeleteResult(obj: Map<String, Any?>): Int = asJsonInt(obj["deleted"])

    @Suppress("UNCHECKED_CAST")
    internal fun parseFileTask(m: Map<String, Any?>): com.ldq.rdp.model.FileTransferTaskItem =
      com.ldq.rdp.model.FileTransferTaskItem(
        id = asJsonString(m["id"]),
        peerId = asJsonString(m["peerId"]),
        peerName = asJsonString(m["peerName"]),
        direction = asJsonString(m["direction"]),
        displayName = asJsonString(m["displayName"]),
        sourcePaths = parseJsonStringList(m["sourcePaths"]),
        destDir = asJsonString(m["destDir"]),
        conflictPolicy = asJsonString(m["conflictPolicy"]).ifBlank { com.ldq.rdp.model.FileConflictPolicy.RENAME.wireValue },
        status = asJsonString(m["status"]),
        totalFiles = asJsonInt(m["totalFiles"]),
        doneFiles = asJsonInt(m["doneFiles"]),
        skippedFiles = asJsonInt(m["skippedFiles"]),
        totalBytes = asJsonLong(m["totalBytes"]),
        transferredBytes = asJsonLong(m["transferredBytes"]),
        speedBytesPerSec = asJsonLong(m["speedBytesPerSec"]),
        currentFile = asJsonString(m["currentFile"]),
        finishedPaths = parseJsonStringList(m["finishedPaths"]),
        error = asJsonString(m["error"]),
        permissionDenied = asJsonBool(m["permissionDenied"]),
        createdAtMs = asJsonLong(m["createdAtMs"]),
        updatedAtMs = asJsonLong(m["updatedAtMs"]),
      )

    @Suppress("UNCHECKED_CAST")
    internal fun parseFileTaskResult(obj: Map<String, Any?>): com.ldq.rdp.model.FileTransferTaskItem {
      val m = (obj["task"] as? Map<String, Any?>)
        ?: throw IllegalStateException("未返回传输任务详情")
      return parseFileTask(m)
    }

    @Suppress("UNCHECKED_CAST")
    internal fun parseFileTasksResult(obj: Map<String, Any?>): List<com.ldq.rdp.model.FileTransferTaskItem> {
      val rawTasks = (obj["tasks"] as? List<*>) ?: return emptyList()
      return rawTasks.mapNotNull { item ->
        val m = item as? Map<String, Any?> ?: return@mapNotNull null
        parseFileTask(m)
      }
    }

    private fun asJsonString(raw: Any?): String = when (raw) {
      null, Unit -> ""
      else -> raw.toString()
    }

    private fun asJsonBool(raw: Any?): Boolean = when (raw) {
      is Boolean -> raw
      is Number -> raw.toInt() != 0
      is String -> raw.equals("true", ignoreCase = true)
      else -> false
    }

    private fun asJsonLong(raw: Any?): Long = when (raw) {
      is Number -> raw.toLong()
      is String -> raw.toLongOrNull() ?: raw.toDoubleOrNull()?.toLong() ?: 0L
      else -> 0L
    }

    private fun asJsonInt(raw: Any?): Int = when (raw) {
      is Number -> raw.toInt()
      is String -> raw.toIntOrNull() ?: raw.toDoubleOrNull()?.toInt() ?: 0
      else -> 0
    }

    fun parseStartResponse(rawJson: String): Result<TunnelStartResult> = runCatching {
      val rawObj = parseJsonObject(rawJson)
      val ok = rawObj["ok"]?.toString() == "true"
      if (!ok) {
        val msg = rawObj["error"]?.toString()?.takeIf { it.isNotBlank() } ?: "P2P/中继隧道建立失败"
        throw IllegalStateException(msg)
      }
      TunnelStartResult(
        handle = rawObj["handle"]?.toString()?.toLongOrNull() ?: throw IllegalStateException("无效隧道句柄"),
        localPort = rawObj["localPort"]?.toString()?.toIntOrNull() ?: throw IllegalStateException("无效本地映射端口"),
        localStreamPort = rawObj["localStreamPort"]?.toString()?.toIntOrNull() ?: 0,
        mode = rawObj["mode"]?.toString().orEmpty().ifBlank { "p2p" },
        modeLabel = rawObj["modeLabel"]?.toString().orEmpty().ifBlank { "UDP P2P" },
        remoteAddr = rawObj["remoteAddr"]?.toString().orEmpty(),
        observedPublic = rawObj["observedPublic"]?.toString().orEmpty(),
        peerPublic = rawObj["peerPublic"]?.toString().orEmpty(),
        localFingerprint = rawObj["localFingerprint"]?.toString().orEmpty(),
        peerFingerprint = rawObj["peerFingerprint"]?.toString().orEmpty(),
        peerHostOs = normalizeHostOs(rawObj["peerHostOs"]?.toString()),
        peerHeadless = asJsonBool(rawObj["peerHeadless"]),
        peerScreenWidth = rawObj["peerScreenWidth"]?.toString()?.toIntOrNull()?.coerceAtLeast(0) ?: 0,
        peerScreenHeight = rawObj["peerScreenHeight"]?.toString()?.toIntOrNull()?.coerceAtLeast(0) ?: 0,
        activeRoute = rawObj["activeRoute"]?.toString().orEmpty(),
        activeAddr = rawObj["activeAddr"]?.toString().orEmpty(),
        activeFamily = rawObj["activeFamily"]?.toString().orEmpty(),
        serverAddrs = parseJsonStringList(rawObj["serverAddrs"]),
        relayServers = parseRelayServerEntries(rawObj["relayServers"]),
        overlayIps = parseJsonStringList(rawObj["overlayIps"]),
        relayDisabled = rawObj["relayDisabled"]?.toString() == "true",
      )
    }

    fun parseStatusJson(rawJson: String): TunnelStatusSnapshot? = runCatching {
      val rawObj = parseJsonObject(rawJson)
      TunnelStatusSnapshot(
        connected = rawObj["connected"]?.toString() == "true",
        mode = rawObj["mode"]?.toString().orEmpty(),
        modeLabel = rawObj["modeLabel"]?.toString().orEmpty(),
        localPort = rawObj["localPort"]?.toString()?.toIntOrNull() ?: 0,
        localStreamPort = rawObj["localStreamPort"]?.toString()?.toIntOrNull() ?: 0,
        remoteAddr = rawObj["remoteAddr"]?.toString().orEmpty(),
        observedPublic = rawObj["observedPublic"]?.toString().orEmpty(),
        peerPublic = rawObj["peerPublic"]?.toString().orEmpty(),
        localFingerprint = rawObj["localFingerprint"]?.toString().orEmpty(),
        peerFingerprint = rawObj["peerFingerprint"]?.toString().orEmpty(),
        peerHostOs = normalizeHostOs(rawObj["peerHostOs"]?.toString()),
        peerHeadless = asJsonBool(rawObj["peerHeadless"]),
        peerScreenWidth = rawObj["peerScreenWidth"]?.toString()?.toIntOrNull()?.coerceAtLeast(0) ?: 0,
        peerScreenHeight = rawObj["peerScreenHeight"]?.toString()?.toIntOrNull()?.coerceAtLeast(0) ?: 0,
        rttMs = rawObj["rttMs"]?.toString()?.toDoubleOrNull() ?: -1.0,
        minRttMs = rawObj["minRttMs"]?.toString()?.toDoubleOrNull() ?: -1.0,
        jitterMs = rawObj["jitterMs"]?.toString()?.toDoubleOrNull() ?: -1.0,
        lossPercent = rawObj["lossPercent"]?.toString()?.toDoubleOrNull() ?: 0.0,
        hostLossPercent = rawObj["hostLossPercent"]?.toString()?.toDoubleOrNull() ?: 0.0,
        hostCwndKB = rawObj["hostCwndKB"]?.toString()?.toIntOrNull() ?: 0,
        hostCapKbps = rawObj["hostCapKbps"]?.toString()?.toLongOrNull() ?: 0L,
        suggestRelay = rawObj["suggestRelay"]?.toString() == "true",
        bytesSent = rawObj["bytesSent"]?.toString()?.toLongOrNull() ?: 0L,
        bytesReceived = rawObj["bytesReceived"]?.toString()?.toLongOrNull() ?: 0L,
        error = rawObj["error"]?.toString().orEmpty(),
        activeRoute = rawObj["activeRoute"]?.toString().orEmpty(),
        activeAddr = rawObj["activeAddr"]?.toString().orEmpty(),
        activeFamily = rawObj["activeFamily"]?.toString().orEmpty(),
        serverAddrs = parseJsonStringList(rawObj["serverAddrs"]),
        relayServers = parseRelayServerEntries(rawObj["relayServers"]),
        suggestSwitch = rawObj["suggestSwitch"]?.toString() == "true",
        recommendedRoute = rawObj["recommendedRoute"]?.toString().orEmpty(),
        recommendedAddr = rawObj["recommendedAddr"]?.toString().orEmpty(),
        switchReason = rawObj["switchReason"]?.toString().orEmpty(),
        candidateStats = parseRouteQualityList(rawObj["candidateStats"]),
        debugNetemPreset = rawObj["debugNetemPreset"]?.toString().orEmpty(),
        relayDisabled = rawObj["relayDisabled"]?.toString() == "true",
        punchStrength = rawObj["punchStrength"]?.toString().orEmpty(),
        punchStrengthUpdatedAtMs = rawObj["punchStrengthUpdatedAtMs"]?.toString()?.toLongOrNull() ?: 0L,
        hostUpdating = rawObj["hostUpdating"]?.toString() == "true",
        hostUpdatingReason = rawObj["hostUpdatingReason"]?.toString().orEmpty(),
        sessionEndedReason = rawObj["sessionEndedReason"]?.toString().orEmpty(),
        sessionEndedBy = rawObj["sessionEndedBy"]?.toString().orEmpty(),
        portForwardStatuses = parsePortForwardStatuses(rawObj["portForwardStatuses"]),
        reverseForwardUnsupported = rawObj["reverseForwardUnsupported"]?.toString() == "true",
        overlayIps = parseJsonStringList(rawObj["overlayIps"]),
      )
    }.getOrNull()

    fun encodePortForwardRulesJson(rules: List<PortForwardRule>): String = buildString {
      val norm = normalizePortForwardRules(rules)
      append('[')
      norm.forEachIndexed { idx, r ->
        if (idx > 0) append(',')
        append('{')
        append("\"id\":").append(quoteJson(r.id)).append(',')
        append("\"name\":").append(quoteJson(r.name)).append(',')
        append("\"direction\":").append(quoteJson(r.direction.wireName)).append(',')
        append("\"enabled\":").append(r.enabled).append(',')
        append("\"localPort\":").append(r.localPort).append(',')
        append("\"remotePort\":").append(r.remotePort).append(',')
        append("\"remoteHost\":").append(quoteJson(r.remoteHost)).append(',')
        append("\"localHost\":").append(quoteJson(r.localHost))
        append('}')
      }
      append(']')
    }

    internal fun parsePortForwardStatuses(raw: Any?): List<PortForwardStatus> =
      (raw as? List<*>)?.mapNotNull { item ->
        val obj = item as? Map<*, *> ?: return@mapNotNull null
        PortForwardStatus(
          ruleId = obj["ruleId"]?.toString().orEmpty(),
          direction = PortForwardDirection.fromWire(obj["direction"]?.toString()),
          enabled = obj["enabled"]?.toString()?.toBooleanStrictOrNull() ?: false,
          active = obj["active"]?.toString()?.toBooleanStrictOrNull() ?: false,
          localPort = obj["localPort"]?.toString()?.toIntOrNull() ?: 0,
          remotePort = obj["remotePort"]?.toString()?.toIntOrNull() ?: 0,
          activeConns = obj["activeConns"]?.toString()?.toIntOrNull() ?: 0,
          bytesTx = obj["bytesTx"]?.toString()?.toLongOrNull() ?: 0L,
          bytesRx = obj["bytesRx"]?.toString()?.toLongOrNull() ?: 0L,
          error = obj["error"]?.toString().orEmpty(),
        )
      }.orEmpty()

    internal fun quoteJson(value: String): String = buildString(value.length + 2) {
      append('"')
      for (ch in value) {
        when (ch) {
          '"' -> append("\\\"")
          '\\' -> append("\\\\")
          '\b' -> append("\\b")
          '\n' -> append("\\n")
          '\r' -> append("\\r")
          '\t' -> append("\\t")
          else -> if (ch.code < 0x20) {
            append("\\u").append(ch.code.toString(16).padStart(4, '0'))
          } else {
            append(ch)
          }
        }
      }
      append('"')
    }

    private fun parseFlatJsonObject(json: String): Map<String, String> {
      val out = linkedMapOf<String, String>()
      for ((k, v) in parseJsonObject(json)) {
        if (v != null) {
          out[k] = v.toString()
        }
      }
      return out
    }

    private fun parseJsonStringList(raw: Any?): List<String> =
      (raw as? List<*>)?.mapNotNull { it?.toString()?.trim()?.takeIf(String::isNotBlank) }.orEmpty()

    private fun parseRouteQualityList(raw: Any?): List<RouteQualitySnapshot> =
      (raw as? List<*>)?.mapNotNull { item ->
        val obj = item as? Map<*, *> ?: return@mapNotNull null
        RouteQualitySnapshot(
          kind = obj["kind"]?.toString().orEmpty(),
          label = obj["label"]?.toString().orEmpty(),
          addr = obj["addr"]?.toString().orEmpty(),
          reachable = obj["reachable"]?.toString()?.toBooleanStrictOrNull() ?: false,
          relayDisabled = obj["relayDisabled"]?.toString()?.toBooleanStrictOrNull() ?: false,
          rttMs = obj["rttMs"]?.toString()?.toDoubleOrNull() ?: 0.0,
          jitterMs = obj["jitterMs"]?.toString()?.toDoubleOrNull() ?: 0.0,
          lossPct = obj["lossPct"]?.toString()?.toDoubleOrNull() ?: 0.0,
          score = obj["score"]?.toString()?.toDoubleOrNull() ?: 0.0,
          nodeName = obj["nodeName"]?.toString().orEmpty().trim(),
        )
      }.orEmpty()

    internal fun parseJsonObject(json: String): Map<String, Any?> {
      var idx = 0
      val len = json.length

      fun skipWs() {
        while (idx < len && json[idx].isWhitespace()) idx++
      }

      fun readString(): String {
        if (idx >= len || json[idx] != '"') throw IllegalArgumentException("Expected string at $idx")
        idx++
        val sb = StringBuilder()
        while (idx < len) {
          val c = json[idx++]
          if (c == '"') return sb.toString()
          if (c == '\\' && idx < len) {
            when (val esc = json[idx++]) {
              '"' -> sb.append('"')
              '\\' -> sb.append('\\')
              '/' -> sb.append('/')
              'b' -> sb.append('\b')
              'f' -> sb.append('\u000C')
              'n' -> sb.append('\n')
              'r' -> sb.append('\r')
              't' -> sb.append('\t')
              'u' -> if (idx + 4 <= len) {
                sb.append(json.substring(idx, idx + 4).toInt(16).toChar())
                idx += 4
              }
              else -> sb.append(esc)
            }
          } else {
            sb.append(c)
          }
        }
        throw IllegalArgumentException("Unterminated string")
      }

      fun readValue(): Any? {
        skipWs()
        if (idx >= len) throw IllegalArgumentException("Unexpected end of JSON")
        return when (json[idx]) {
          '"' -> readString()
          '{' -> {
            idx++
            val obj = linkedMapOf<String, Any?>()
            while (idx < len) {
              skipWs()
              if (idx < len && json[idx] == '}') {
                idx++
                return obj
              }
              val k = readString()
              skipWs()
              if (idx >= len || json[idx] != ':') throw IllegalArgumentException("Expected ':' at $idx")
              idx++
              obj[k] = readValue()
              skipWs()
              if (idx < len && json[idx] == ',') idx++
            }
            throw IllegalArgumentException("Unterminated object")
          }
          '[' -> {
            idx++
            val list = mutableListOf<Any?>()
            while (idx < len) {
              skipWs()
              if (idx < len && json[idx] == ']') {
                idx++
                return list
              }
              list.add(readValue())
              skipWs()
              if (idx < len && json[idx] == ',') idx++
            }
            throw IllegalArgumentException("Unterminated array")
          }
          else -> {
            val start = idx
            while (idx < len && json[idx] !in charArrayOf(',', '}', ']', ' ', '\t', '\r', '\n')) idx++
            val tok = json.substring(start, idx)
            if (tok == "null") null else tok
          }
        }
      }

      @Suppress("UNCHECKED_CAST")
      return readValue() as? Map<String, Any?> ?: throw IllegalArgumentException("Expected object")
    }
  }
}
