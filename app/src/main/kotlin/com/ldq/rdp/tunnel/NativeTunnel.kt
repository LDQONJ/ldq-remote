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

  @JvmStatic external fun nativeSetDebugNetemJson(handle: Long, spec: String): String

  @JvmStatic external fun nativeSetPortForwardsJson(handle: Long, rulesJson: String): String

  @JvmStatic external fun nativeFileOpJson(handle: Long, requestJson: String): String

  @JvmStatic external fun nativeStop(handle: Long)

  @JvmStatic external fun nativeStartExtendStandbyJson(cfgJson: String): String

  @JvmStatic external fun nativePollExtendInviteJson(handle: Long, timeoutMs: Int): String

  @JvmStatic external fun nativeStopExtendStandby(handle: Long)

  @JvmStatic external fun nativeSetWifiNetworkHintJson(hintJson: String)

  @JvmStatic external fun nativeKickRemoteSessionJson(requestJson: String): String
}
