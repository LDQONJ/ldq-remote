package com.ldq.rdp.tunnel

/**
 * JNI bridge into Go/QUIC tunnel native library (`libldqtunnel.so`).
 */
object NativeTunnel {
  private val loadError: String?

  init {
    var err: String? = null
    try {
      System.loadLibrary("ldqtunnel")
    } catch (t: Throwable) {
      err = t.message ?: t::class.java.simpleName
    }
    loadError = err
  }

  fun isAvailable(): Boolean = loadError == null

  fun getLoadError(): String? = loadError

  @JvmStatic external fun nativeGetLocalFingerprintJson(identityDir: String): String

  @JvmStatic external fun nativePairHostJson(requestJson: String): String

  @JvmStatic external fun nativeProbeHostsJson(requestJson: String): String

  @JvmStatic external fun nativeFetchWallpaperJson(requestJson: String): String

  @JvmStatic external fun nativeFetchSessionWallpaperJson(handle: Long, knownHash: String): String

  @JvmStatic external fun nativeStartJson(configJson: String): String

  @JvmStatic external fun nativeGetStatusJson(handle: Long): String

  @JvmStatic external fun nativeSetAutoSwitchRelay(handle: Long, enabled: Boolean)

  @JvmStatic external fun nativeSetAggressivePunch(handle: Long, enabled: Boolean)

  @JvmStatic external fun nativeSetPunchStrength(handle: Long, strength: String, updatedAtMs: Long)

  @JvmStatic external fun nativeSetRoomPunchStrength(room: String, strength: String, updatedAtMs: Long)

  @JvmStatic external fun nativeSetIdleStandby(handle: Long, idle: Boolean)

  @JvmStatic external fun nativeCloseControlStreams(handle: Long)

  @JvmStatic external fun nativeCloseStandbyTunnels()

  @JvmStatic external fun nativeCloseSharedRoom(room: String)

  @JvmStatic external fun nativeListReadySharedRoomsJson(): String

  @JvmStatic external fun nativeSetDebugNetemJson(handle: Long, spec: String): String

  @JvmStatic external fun nativeSetPortForwardsJson(handle: Long, rulesJson: String): String

  @JvmStatic external fun nativeFileOpJson(handle: Long, requestJson: String): String

  @JvmStatic external fun nativeStop(handle: Long)

  @JvmStatic external fun nativeStartExtendStandbyJson(cfgJson: String): String

  @JvmStatic external fun nativePollExtendInviteJson(handle: Long, timeoutMs: Int): String

  @JvmStatic external fun nativeStopExtendStandby(handle: Long)

  @JvmStatic external fun nativeSetWifiNetworkHintJson(hintJson: String)

  @JvmStatic external fun nativeSetVpnNetworkHintJson(hintJson: String)

  @JvmStatic external fun nativeSetOverlayDiscoveryEnabled(enabled: Boolean)

  fun setVpnNetworkHintJson(hintJson: String) {
    if (!isAvailable()) return
    runCatching { nativeSetVpnNetworkHintJson(hintJson) }
  }

  fun setOverlayDiscoveryEnabled(enabled: Boolean) {
    if (!isAvailable()) return
    runCatching { nativeSetOverlayDiscoveryEnabled(enabled) }
  }

  @JvmStatic external fun nativeKickRemoteSessionJson(requestJson: String): String

  @JvmStatic external fun nativeUnpairRemotePeerJson(requestJson: String): String

  @JvmStatic external fun nativeSyncPunchStrengthJson(requestJson: String): String

  @JvmStatic external fun nativeStartHostJson(configJson: String): String

  @JvmStatic external fun nativeStopHost(handle: Long)

  @JvmStatic external fun nativeGetHostStatusJson(handle: Long): String

  @JvmStatic external fun nativeHostStartPairingJson(handle: Long): String

  @JvmStatic external fun nativeHostCancelPairingJson(handle: Long): String

  @JvmStatic external fun nativeHostUnpinClientJson(handle: Long, fp: String): String

  @JvmStatic external fun nativeHostUnpinClientPassiveJson(handle: Long, fp: String): String

  @JvmStatic external fun nativeHostRenameClientJson(handle: Long, fp: String, name: String): String

  @JvmStatic external fun nativeHostSetClientControlJson(handle: Long, fp: String, allowed: Boolean): String

  @JvmStatic external fun nativeHostSetClientControlOfflineJson(stateDir: String, fp: String, allowed: Boolean): String

  @JvmStatic external fun nativeHostSetClientIdleAccessJson(handle: Long, fp: String, allowed: Boolean): String

  @JvmStatic external fun nativeHostSetClientIdleAccessOfflineJson(stateDir: String, fp: String, allowed: Boolean): String

  @JvmStatic external fun nativeHostSetClientIdleTerminalJson(handle: Long, fp: String, allowed: Boolean): String

  @JvmStatic external fun nativeHostSetClientIdleTerminalOfflineJson(stateDir: String, fp: String, allowed: Boolean): String

  @JvmStatic external fun nativeTerminalListJson(handle: Long): String

  @JvmStatic external fun nativeTerminalKillJson(handle: Long, sessionId: String): String

  @JvmStatic external fun nativeTerminalRenameJson(handle: Long, sessionId: String, title: String): String
  @JvmStatic external fun nativeTerminalReorderJson(handle: Long, sessionIdsJson: String): String

  @JvmStatic external fun nativeTerminalOpenJson(handle: Long, requestJson: String): String

  @JvmStatic external fun nativeTerminalWriteBase64(termHandle: Long, dataBase64: String): Boolean

  @JvmStatic external fun nativeTerminalResize(termHandle: Long, cols: Int, rows: Int): Boolean

  @JvmStatic external fun nativeTerminalPollEventJson(termHandle: Long, timeoutMs: Int): String

  @JvmStatic external fun nativeTerminalClose(termHandle: Long, kill: Boolean)

  @JvmStatic external fun nativeTerminalStagePasteJson(handle: Long, sessionId: String, localPath: String, kind: String): String

  @JvmStatic external fun nativeHostUnpinClientOfflineJson(stateDir: String, fp: String): String

  @JvmStatic external fun nativeHostUnpinClientPassiveOfflineJson(stateDir: String, fp: String): String

  @JvmStatic external fun nativeHostAckPendingUnpairsJson(handle: Long, stateDir: String, fpsJson: String, maxUnpairedAtMs: Long): String

  @JvmStatic external fun nativeHostRenameClientOfflineJson(stateDir: String, fp: String, name: String): String

  @JvmStatic external fun nativeHostListTrustedClientsJson(stateDir: String): String

  @JvmStatic external fun nativeHostKickControllerJson(handle: Long, sessionId: String): String

  @JvmStatic external fun nativeHostInvalidateWallpaper(handle: Long)

  @JvmStatic external fun nativeHostUpdateScreenSize(handle: Long, width: Int, height: Int)

  @JvmStatic external fun nativeHostUpdateRelayServersJson(handle: Long, relayServersJson: String): String

  @JvmStatic external fun nativePollHostStreamRequestJson(handle: Long, timeoutMs: Int): String

  @JvmStatic external fun nativeHostRespondStreamRequestJson(
    handle: Long,
    reqId: Long,
    accept: Boolean,
    reason: String,
    targetAddr: String,
    authToken: String,
  ): String

  @JvmStatic external fun nativeHostSetStreamTarget(handle: Long, targetAddr: String, authToken: String)

  @JvmStatic external fun nativeHostGetConfigJson(stateDir: String, hostName: String): String

  @JvmStatic external fun nativeHostSaveConfigJson(requestJson: String): String
}
