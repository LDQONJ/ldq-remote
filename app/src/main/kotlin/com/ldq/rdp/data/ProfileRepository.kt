package com.ldq.rdp.data

import android.content.Context
import com.ldq.rdp.model.AndroidDeviceNameResolver
import com.ldq.rdp.model.AndroidResolutionPolicy
import com.ldq.rdp.model.CodecMode
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.DeviceDisplayResolver
import com.ldq.rdp.model.HostVideoEncoderCapabilities
import com.ldq.rdp.model.HostVideoEncoderInfo
import com.ldq.rdp.model.PortForwardDirection
import com.ldq.rdp.model.PortForwardRule
import com.ldq.rdp.model.normalizePortForwardRules
import com.ldq.rdp.model.normalizeVideoEncoderPreference
import com.ldq.rdp.model.RelayPoolEntry
import com.ldq.rdp.model.RelayPoolState
import com.ldq.rdp.model.RelayServerEntry
import com.ldq.rdp.model.SessionProtocol
import com.ldq.rdp.model.TouchInputMode
import com.ldq.rdp.model.TransportMode
import com.ldq.rdp.model.backfillRelayNamesIntoProfiles
import com.ldq.rdp.model.bootstrapRelayPoolFromProfiles
import com.ldq.rdp.model.canonicalRelayPoolKey
import com.ldq.rdp.model.filterValidRelayPoolIds
import com.ldq.rdp.model.mergeOverlayHintIps
import com.ldq.rdp.model.normalizeHostOs
import com.ldq.rdp.model.normalizeOverlayHintIps
import com.ldq.rdp.model.normalizeRelayPoolEntries
import com.ldq.rdp.model.normalizeRelayServerEntries
import com.ldq.rdp.model.propagateRelayPoolToProfiles
import com.ldq.rdp.model.syncPairedRelaysIntoPool
import com.ldq.rdp.tunnel.AndroidVpnNetworkHelper
import com.ldq.rdp.tunnel.HostProbeStatus
import com.ldq.rdp.tunnel.PairHostResult
import com.ldq.rdp.tunnel.TunnelClientManager
import com.ldq.rdp.ui.home.filterCachedExternalControllers
import com.ldq.rdp.update.DEFAULT_FREE_P2P_NODES_URL
import com.ldq.rdp.update.FreeP2PSyncOutcome
import com.ldq.rdp.update.fetchFreeP2PNodesManifest
import com.ldq.rdp.update.mergeFreeP2PNodes
import com.ldq.rdp.update.shouldAutoBootstrapFreeP2P
import java.io.File
import java.security.MessageDigest
import java.util.Base64
import org.json.JSONArray
import org.json.JSONObject

/**
 * Persists RDP connection profiles locally as JSON inside app-private storage.
 */
class ProfileRepository(
  context: Context,
  private val secretCipher: ProfileSecretCipher = ProfileSecretCipher.androidDefault(),
) {
  private val appContext = context.applicationContext.also { AndroidDeviceNameResolver.warmUp(it) }
  private val storageFile = File(appContext.filesDir, "profiles.json")
  private val relayPoolFile = File(appContext.filesDir, "relay_pool.json")
  private val hostStatusCacheFile = File(appContext.filesDir, "host_statuses_cache.json")
  private val clientIdentityFile = File(appContext.filesDir, "ldq-tunnel/client_identity.json")
  private val uiPrefs = appContext.getSharedPreferences("ldq_ui_prefs", Context.MODE_PRIVATE)
  // Never write the UI's empty fallback back to disk after a failed read.
  private var profilesReadFailed = false
  private val deviceNativeSize: Pair<Int, Int> by lazy {
    DeviceDisplayResolver.detectLandscapeResolution(appContext)
  }

  init {
    AndroidVpnNetworkHelper.setOverlayDiscoveryEnabled(isOverlayDiscoveryEnabled())
    com.ldq.rdp.tunnel.AndroidNetworkPolicy.init(appContext)
    com.ldq.rdp.tunnel.AndroidNetworkPolicy.setMeteredMode(getMeteredMode())
  }

  fun isOverlayDiscoveryEnabled(): Boolean =
    uiPrefs.getBoolean(KEY_OVERLAY_DISCOVERY_ENABLED, true)

  fun setOverlayDiscoveryEnabled(enabled: Boolean) {
    uiPrefs.edit().putBoolean(KEY_OVERLAY_DISCOVERY_ENABLED, enabled).apply()
    AndroidVpnNetworkHelper.setOverlayDiscoveryEnabled(enabled)
  }

  fun getMeteredMode(): String =
    com.ldq.rdp.tunnel.AndroidNetworkPolicy.normalizeMode(
      uiPrefs.getString(KEY_METERED_MODE, com.ldq.rdp.tunnel.AndroidNetworkPolicy.MODE_AUTO),
    )

  fun setMeteredMode(mode: String) {
    val norm = com.ldq.rdp.tunnel.AndroidNetworkPolicy.normalizeMode(mode)
    uiPrefs.edit().putString(KEY_METERED_MODE, norm).apply()
    com.ldq.rdp.tunnel.AndroidNetworkPolicy.setMeteredMode(norm)
  }

  private fun decodeRelayServers(
    rawArray: JSONArray?,
    trackPlaintext: () -> Unit,
  ): List<RelayServerEntry> {
    if (rawArray == null || rawArray.length() == 0) return emptyList()
    val parsed = mutableListOf<RelayServerEntry>()
    for (i in 0 until rawArray.length()) {
      val item = rawArray.optJSONObject(i) ?: continue
      val addr = item.optString("addr", "").trim()
      if (addr.isEmpty()) continue
      val token = decodeStoredSecret(item.optString("token", ""), trackPlaintext)
      val name = item.optString("name", "").trim()
      val presetKey = item.optString("presetKey", "").trim()
      val p2pOnly = item.optBoolean("p2pOnly", false)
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

  private fun encodeRelayServers(entries: List<RelayServerEntry>): JSONArray {
    val arr = JSONArray()
    for (entry in normalizeRelayServerEntries(entries)) {
      val item = JSONObject()
      item.put("addr", entry.addr)
      item.put("token", secretCipher.encrypt(entry.token))
      if (entry.name.isNotBlank()) {
        item.put("name", entry.name)
      }
      if (entry.presetKey.isNotBlank()) {
        item.put("presetKey", entry.presetKey)
      }
      if (entry.p2pOnly) {
        item.put("p2pOnly", true)
      }
      arr.put(item)
    }
    return arr
  }

  private fun decodeDisplayOverrides(rawObj: JSONObject?): Map<String, com.ldq.rdp.model.DisplayOverrideConfig> {
    if (rawObj == null || rawObj.length() == 0) return emptyMap()
    val out = linkedMapOf<String, com.ldq.rdp.model.DisplayOverrideConfig>()
    val keys = rawObj.keys()
    while (keys.hasNext()) {
      val k = keys.next()?.trim().orEmpty()
      if (k.isEmpty() || k.length > 256) continue
      val item = rawObj.optJSONObject(k) ?: continue
      val ov = com.ldq.rdp.model.DisplayOverrideConfig(
        width = item.optInt("width", 0),
        height = item.optInt("height", 0),
        scalePercent = item.optInt("scalePercent", 0),
      ).normalized()
      if (!ov.isEmpty) {
        out[k] = ov
      }
    }
    return out
  }

  private fun encodeDisplayOverrides(map: Map<String, com.ldq.rdp.model.DisplayOverrideConfig>): JSONObject {
    val obj = JSONObject()
    for ((rawKey, rawVal) in map) {
      val k = rawKey.trim()
      if (k.isEmpty() || k.length > 256) continue
      val norm = rawVal.normalized()
      if (norm.isEmpty) continue
      obj.put(
        k,
        JSONObject().apply {
          put("width", norm.width)
          put("height", norm.height)
          put("scalePercent", norm.scalePercent)
        },
      )
    }
    return obj
  }

  private fun decodePortForwards(rawArray: JSONArray?): List<PortForwardRule> {
    if (rawArray == null || rawArray.length() == 0) return emptyList()
    val parsed = mutableListOf<PortForwardRule>()
    for (i in 0 until rawArray.length()) {
      val item = rawArray.optJSONObject(i) ?: continue
      val lp = item.optInt("localPort", 0)
      val rp = item.optInt("remotePort", 0)
      if (lp <= 0 && rp <= 0) continue
      parsed.add(
        PortForwardRule(
          id = item.optString("id", ""),
          name = item.optString("name", ""),
          direction = PortForwardDirection.fromWire(item.optString("direction", "forward")),
          enabled = item.optBoolean("enabled", true),
          localPort = lp,
          remotePort = rp,
          remoteHost = item.optString("remoteHost", "127.0.0.1"),
          localHost = item.optString("localHost", "127.0.0.1"),
        )
      )
    }
    return normalizePortForwardRules(parsed)
  }

  private fun encodePortForwards(rules: List<PortForwardRule>): JSONArray {
    val arr = JSONArray()
    for (r in normalizePortForwardRules(rules)) {
      arr.put(
        JSONObject().apply {
          put("id", r.id)
          if (r.name.isNotBlank()) put("name", r.name)
          put("direction", r.direction.wireName)
          put("enabled", r.enabled)
          put("localPort", r.localPort)
          put("remotePort", r.remotePort)
          put("remoteHost", r.remoteHost)
          put("localHost", r.localHost)
        }
      )
    }
    return arr
  }

  private fun decodeStoredSecret(rawValue: String, trackPlaintext: () -> Unit): String {
    if (rawValue.isEmpty()) return ""
    val res = secretCipher.decrypt(rawValue)
    if (res.wasPlaintext && res.plaintext.isNotEmpty()) {
      trackPlaintext()
    }
    return res.plaintext
  }

  fun loadProfiles(): List<ConnectionProfile> = synchronized(profileIoLock) {
    profilesReadFailed = false
    if (!storageFile.exists()) {
      saveProfiles(emptyList())
      uiPrefs.edit()
        .putBoolean(KEY_MIGRATED_LEGACY_RES, true)
        .putBoolean(KEY_MIGRATED_UNIFIED_SCALE, true)
        .putBoolean(KEY_MIGRATED_AUTO_AGGRESSIVE_PUNCH, true)
        .putBoolean(KEY_MIGRATED_ANDROID_DIRECT_TOUCH, true)
        .apply()
      return emptyList()
    }

    val (nativeW, nativeH) = deviceNativeSize
    val migratedAndroidTouch = uiPrefs.getBoolean(KEY_MIGRATED_ANDROID_DIRECT_TOUCH, false)
    var needsSave = false
    var result = runCatching {
      val array = JSONArray(storageFile.readText())
      buildList {
        for (i in 0 until array.length()) {
          val obj = array.getJSONObject(i)
          val codecName = obj.optString("codecMode", CodecMode.AVC420.name)
          val codecMode = runCatching { CodecMode.valueOf(codecName) }.getOrDefault(CodecMode.AVC420)
          val transportName = obj.optString("transportMode", TransportMode.P2P_FIRST.name)
          val transportMode =
            runCatching { TransportMode.valueOf(transportName) }.getOrDefault(TransportMode.P2P_FIRST)
          val protocolName = obj.optString("sessionProtocol", SessionProtocol.RDP.name)
          val sessionProtocol =
            runCatching { SessionProtocol.valueOf(protocolName) }.getOrDefault(SessionProtocol.RDP)
          val hostOs = normalizeHostOs(obj.optString("hostOs"))
          val isStreamOnly = hostOs == "darwin" || hostOs == "android" || hostOs == "linux"
          val hasExplicitAndroidResMode = obj.has("androidResolutionMode")
          val hostScreenW = obj.optInt("hostScreenWidth", 0).coerceAtLeast(0)
          val hostScreenH = obj.optInt("hostScreenHeight", 0).coerceAtLeast(0)
          var androidResMode = if (hasExplicitAndroidResMode) {
            AndroidResolutionPolicy.normalizeMode(obj.optString("androidResolutionMode", ""))
          } else {
            AndroidResolutionPolicy.MODE_AUTO
          }
          var resolvedProfileW = obj.optInt("width", nativeW)
          var resolvedProfileH = obj.optInt("height", nativeH)
          if (hostOs == "android") {
            if (!hasExplicitAndroidResMode) {
              androidResMode = AndroidResolutionPolicy.MODE_AUTO
              resolvedProfileW = 0
              resolvedProfileH = 0
              needsSave = true
            } else if (androidResMode == AndroidResolutionPolicy.MODE_AUTO) {
              resolvedProfileW = 0
              resolvedProfileH = 0
            } else if (hostScreenW > 0 && hostScreenH > 0) {
              val (cw, ch) = AndroidResolutionPolicy.computeTierDimensions(hostScreenW, hostScreenH, androidResMode)
              resolvedProfileW = cw
              resolvedProfileH = ch
            }
          }
          val effectiveProtocol = if (isStreamOnly) SessionProtocol.DIRECT_STREAM else sessionProtocol
          if (isStreamOnly && sessionProtocol != SessionProtocol.DIRECT_STREAM) {
            needsSave = true
          }
          val defaultTouchMode = if (hostOs == "android") TouchInputMode.DIRECT_TOUCH else TouchInputMode.FULLSCREEN_TOUCHPAD
          val touchModeName = obj.optString("touchInputMode", defaultTouchMode.name)
          val parsedTouchMode =
            runCatching { TouchInputMode.valueOf(touchModeName) }.getOrDefault(defaultTouchMode)
          val touchInputMode = if (
            hostOs == "android" &&
            !migratedAndroidTouch &&
            parsedTouchMode != TouchInputMode.DIRECT_TOUCH
          ) {
            needsSave = true
            TouchInputMode.DIRECT_TOUCH
          } else {
            parsedTouchMode
          }
          val rawHost = obj.optString("host")
          val tunnelPort = obj.optInt("tunnelPort", 34880).coerceIn(1, 65535)
          val tunnelServer = obj.optString("tunnelServer", "").ifBlank { rawHost }
          val effectiveTransport = if (
            effectiveProtocol == SessionProtocol.DIRECT_STREAM &&
            transportMode == TransportMode.DIRECT_TCP
          ) {
            TransportMode.P2P_FIRST
          } else {
            transportMode
          }
          val host = if (
            effectiveTransport != TransportMode.DIRECT_TCP &&
            ConnectionProfile.isDirectTargetMirroringTunnelServer(rawHost, tunnelServer, tunnelPort)
          ) {
            ""
          } else {
            rawHost
          }
          val rawPassword = decodeStoredSecret(obj.optString("password")) { needsSave = true }
          val storedUnlock = if (obj.has("unlockPassword")) {
            decodeStoredSecret(obj.optString("unlockPassword", "")) { needsSave = true }
          } else {
            ""
          }
          val unlockPassword = resolveLoadedUnlockPassword(
            hasUnlockKey = obj.has("unlockPassword"),
            rawUnlockPassword = storedUnlock,
            rawPassword = rawPassword,
            sessionProtocol = sessionProtocol,
          )
          val terminalPassword = if (obj.has("terminalPassword")) {
            decodeStoredSecret(obj.optString("terminalPassword", "")) { needsSave = true }
          } else {
            ""
          }
          val tunnelToken = decodeStoredSecret(obj.optString("tunnelToken", "")) { needsSave = true }
          val tunnelServerToken = decodeStoredSecret(obj.optString("tunnelServerToken", "")) { needsSave = true }
          val relayServers = decodeRelayServers(obj.optJSONArray("relayServers")) { needsSave = true }
          val relayPoolIds = decodeStringArray(obj.optJSONArray("relayPoolIds"))
          val resolvedTunnelServer = if (tunnelServer.isBlank() && relayServers.isNotEmpty()) {
            relayServers.joinToString(",") { it.addr }
          } else {
            tunnelServer
          }
          add(
            ConnectionProfile(
              id = obj.optString("id"),
              name = obj.optString("name"),
              host = host,
              port = obj.optInt("port", 3389),
              username = obj.optString("username"),
              password = rawPassword,
              unlockPassword = unlockPassword,
              domain = obj.optString("domain"),
              terminalUsername = obj.optString("terminalUsername", ""),
              terminalPassword = terminalPassword,
              terminalDomain = obj.optString("terminalDomain", ""),
              hostOs = hostOs,
              hostHeadless = obj.optBoolean("hostHeadless", false),
              hostScreenWidth = hostScreenW,
              hostScreenHeight = hostScreenH,
              androidResolutionMode = androidResMode,
              linuxScaleMode = com.ldq.rdp.model.normalizeLinuxScaleMode(obj.optString("linuxScaleMode", "")),
              sessionProtocol = effectiveProtocol,
              width = resolvedProfileW,
              height = resolvedProfileH,
              streamFps = obj.optInt("streamFps", 60).coerceIn(15, 120),
              preferHevc = obj.optBoolean("preferHevc", true),
              scalePercent = obj.optInt("scalePercent", 100).let {
                if (it <= 0) 100 else it.coerceIn(100, 500)
              },
              streamScalePercent = obj.optInt("streamScalePercent", 0).let {
                if (it <= 0) 0 else it.coerceIn(100, 500)
              },
              codecMode = codecMode,
              targetBitrateMbps = obj.optInt("targetBitrateMbps", 0).coerceIn(0, ConnectionProfile.MAX_STREAM_BITRATE_MBPS),
              transportMode = effectiveTransport,
              autoSwitchRelay = obj.optBoolean("autoSwitchRelay", true),
              aggressivePunch = obj.optBoolean("aggressivePunch", true).let { legacyAgg ->
                com.ldq.rdp.model.PunchStrength.fromWire(
                  obj.optString("punchStrength", ""),
                  legacyAgg,
                ) != com.ldq.rdp.model.PunchStrength.GENTLE
              },
              idlePrewarmMode = com.ldq.rdp.model.IdlePrewarmMode.fromWire(obj.optString("idlePrewarmMode", "")),
              punchStrength = com.ldq.rdp.model.PunchStrength.fromWire(
                obj.optString("punchStrength", ""),
                obj.optBoolean("aggressivePunch", true),
              ),
              punchStrengthUpdatedAtMs = obj.optLong("punchStrengthUpdatedAtMs", 0L).coerceAtLeast(0L),
              tunnelServer = resolvedTunnelServer,
              tunnelPort = tunnelPort,
              tunnelRoom = obj.optString("tunnelRoom", "win-pc").ifBlank { "win-pc" },
              tunnelToken = tunnelToken,
              tunnelServerToken = tunnelServerToken,
              relayServers = relayServers,
              relayPoolIds = relayPoolIds,
              peerCertFingerprint = obj.optString("peerCertFingerprint", ""),
              peerClientFingerprint = obj.optString("peerClientFingerprint", ""),
              peerPairedAtMs = obj.optLong("peerPairedAtMs", 0L).coerceAtLeast(0L),
              directCertFingerprint = obj.optString("directCertFingerprint", ""),
              wallpaperHash = obj.optString("wallpaperHash", ""),
              usePointerCapture = obj.optBoolean("usePointerCapture", true),
              interceptSystemKeys = obj.optBoolean("interceptSystemKeys", true),
              redirectAudio = obj.optBoolean("redirectAudio", false),
              audioVolume = com.ldq.rdp.model.clampAudioVolume(obj.optInt("audioVolume", 100)),
              redirectMicrophone = obj.optBoolean("redirectMicrophone", false),
              microphoneCodec = com.ldq.rdp.model.normalizeMicrophoneCodec(obj.optString("microphoneCodec", "pcm")),
              showMicFloatingButton = obj.optBoolean("showMicFloatingButton", false),
              muteWhenUnfocused = obj.optBoolean(KEY_MUTE_WHEN_UNFOCUSED, DEFAULT_MUTE_WHEN_UNFOCUSED),
              redirectClipboard = obj.optBoolean(KEY_REDIRECT_CLIPBOARD, DEFAULT_REDIRECT_CLIPBOARD),
              blockHostInput = obj.optBoolean("blockHostInput", false),
              useVirtualDisplay = obj.optBoolean("useVirtualDisplay", hostOs != "android"),
              privacyScreen = obj.optBoolean("privacyScreen", !isStreamOnly),
              autoUnlockWindows = obj.optBoolean("autoUnlockWindows", false),
              lockOnDisconnect = obj.optBoolean("lockOnDisconnect", false),
              requireAuthBeforeConnect = obj.optBoolean("requireAuthBeforeConnect", false),
              androidKeepUnlocked = hostOs == "android" && obj.optBoolean("androidKeepUnlocked", false),
              androidDimScreen = hostOs == "android" && obj.optBoolean("androidDimScreen", false),
              touchInputMode = touchInputMode,
              showTouchpadMouseButtons = obj.optBoolean("showTouchpadMouseButtons", false),
              naturalScroll = obj.optBoolean("naturalScroll", true),
              threeFingerDrag = obj.optBoolean("threeFingerDrag", false),
              pointerAcceleration = obj.optBoolean("pointerAcceleration", false),
              windowsNativeTouchGestures = obj.optBoolean("windowsNativeTouchGestures", true),
              windowsNativeStylus = obj.optBoolean("windowsNativeStylus", true),
              stylusSideButtonAsEraser = obj.optBoolean("stylusSideButtonAsEraser", false),
              mouseSensitivity = obj.optDouble("mouseSensitivity", 1.0).toFloat(),
              physicalMouseSensitivity = obj.optDouble("physicalMouseSensitivity", 1.0).toFloat(),
              selectedDisplayId = if (hostOs == "android") "" else obj.optString("selectedDisplayId", "").trim().take(256),
              displayOverrides = if (hostOs == "android") emptyMap() else decodeDisplayOverrides(obj.optJSONObject("displayOverrides")),
              overlayHintIps = normalizeOverlayHintIps(decodeStringArray(obj.optJSONArray("overlayHintIps"))),
              portForwards = decodePortForwards(obj.optJSONArray("portForwards")),
              videoEncoder = normalizeVideoEncoderPreference(obj.optString("videoEncoder", "")),
              hostVideoEncoders = decodeHostVideoEncoders(obj.optJSONObject("hostVideoEncoders")),
            )
          )
        }
      }
    }.getOrElse {
      profilesReadFailed = true
      return@synchronized emptyList()
    }

    if (!uiPrefs.getBoolean(KEY_MIGRATED_LEGACY_RES, false)) {
      uiPrefs.edit().putBoolean(KEY_MIGRATED_LEGACY_RES, true).apply()
      if ((nativeW to nativeH) != (LEGACY_HARDCODED_WIDTH to LEGACY_HARDCODED_HEIGHT) &&
        result.any { it.width == LEGACY_HARDCODED_WIDTH && it.height == LEGACY_HARDCODED_HEIGHT }
      ) {
        result = result.map { p ->
          if (p.width == LEGACY_HARDCODED_WIDTH && p.height == LEGACY_HARDCODED_HEIGHT) {
            p.copy(width = nativeW, height = nativeH)
          } else {
            p
          }
        }
        needsSave = true
      }
    }
    if (!uiPrefs.getBoolean(KEY_MIGRATED_UNIFIED_SCALE, false)) {
      uiPrefs.edit().putBoolean(KEY_MIGRATED_UNIFIED_SCALE, true).apply()
      val migratedScale = migrateLegacyUnifiedScale(result)
      if (migratedScale != result) {
        result = migratedScale
        needsSave = true
      }
    }
    if (!uiPrefs.getBoolean(KEY_MIGRATED_AUTO_AGGRESSIVE_PUNCH, false)) {
      uiPrefs.edit().putBoolean(KEY_MIGRATED_AUTO_AGGRESSIVE_PUNCH, true).apply()
      val migratedPunch = result.map { p ->
        if (!p.aggressivePunch) p.copy(aggressivePunch = true) else p
      }
      if (migratedPunch != result) {
        result = migratedPunch
        needsSave = true
      }
    }
    if (!migratedAndroidTouch) {
      uiPrefs.edit().putBoolean(KEY_MIGRATED_ANDROID_DIRECT_TOUCH, true).apply()
    }
    if (needsSave) {
      saveProfiles(result)
    }
    return result
  }

  private fun requireProfilesLocked(): List<ConnectionProfile> = loadProfiles().also {
    check(!profilesReadFailed) { "读取设备配置失败，请稍后重试" }
  }

  fun saveProfiles(profiles: List<ConnectionProfile>) = synchronized(profileIoLock) {
    if (profilesReadFailed) {
      return@synchronized Result.failure<Unit>(IllegalStateException("读取设备配置失败，请稍后重试"))
    }
    val array = JSONArray()
    profiles.forEach { profile ->
      array.put(
        JSONObject().apply {
          put("id", profile.id)
          put("name", profile.name)
          put("host", profile.host)
          put("port", profile.port)
          put("username", profile.username)
          put("password", secretCipher.encrypt(profile.password))
          put("unlockPassword", secretCipher.encrypt(profile.unlockPassword))
          put("domain", profile.domain)
          if (profile.terminalUsername.isNotBlank()) {
            put("terminalUsername", profile.terminalUsername)
          }
          if (profile.terminalPassword.isNotEmpty()) {
            put("terminalPassword", secretCipher.encrypt(profile.terminalPassword))
          }
          if (profile.terminalDomain.isNotBlank()) {
            put("terminalDomain", profile.terminalDomain)
          }
          put("hostOs", profile.hostOs)
          if (profile.hostHeadless) {
            put("hostHeadless", true)
          }
          if (profile.hostScreenWidth > 0 && profile.hostScreenHeight > 0) {
            put("hostScreenWidth", profile.hostScreenWidth)
            put("hostScreenHeight", profile.hostScreenHeight)
          }
          put("androidResolutionMode", AndroidResolutionPolicy.normalizeMode(profile.androidResolutionMode))
          put("linuxScaleMode", com.ldq.rdp.model.normalizeLinuxScaleMode(profile.linuxScaleMode))
          put("sessionProtocol", profile.sessionProtocol.name)
          put("width", profile.width)
          put("height", profile.height)
          put("streamFps", profile.streamFps)
          put("preferHevc", profile.preferHevc)
          put("scalePercent", profile.scalePercent)
          put("streamScalePercent", profile.streamScalePercent)
          put("codecMode", profile.codecMode.name)
          val normEnc = normalizeVideoEncoderPreference(profile.videoEncoder)
          if (normEnc.isNotEmpty()) {
            put("videoEncoder", normEnc)
          }
          if (profile.hostVideoEncoders.detected) {
            put("hostVideoEncoders", encodeHostVideoEncoders(profile.hostVideoEncoders))
          }
          put("targetBitrateMbps", profile.targetBitrateMbps)
          put("transportMode", profile.transportMode.name)
          put("autoSwitchRelay", profile.autoSwitchRelay)
          put("aggressivePunch", profile.punchStrength != com.ldq.rdp.model.PunchStrength.GENTLE)
          put("idlePrewarmMode", profile.idlePrewarmMode.wireValue)
          put("punchStrength", profile.punchStrength.wireValue)
          if (profile.punchStrengthUpdatedAtMs > 0L) {
            put("punchStrengthUpdatedAtMs", profile.punchStrengthUpdatedAtMs)
          }
          put("tunnelServer", profile.tunnelServer)
          put("tunnelPort", profile.tunnelPort)
          put("tunnelRoom", profile.tunnelRoom)
          put("tunnelToken", secretCipher.encrypt(profile.tunnelToken))
          put("tunnelServerToken", secretCipher.encrypt(profile.tunnelServerToken))
          if (profile.relayServers.isNotEmpty()) {
            put("relayServers", encodeRelayServers(profile.relayServers))
          }
          if (profile.relayPoolIds.isNotEmpty()) {
            put("relayPoolIds", JSONArray(profile.relayPoolIds))
          }
          put("peerCertFingerprint", profile.peerCertFingerprint)
          put("peerClientFingerprint", profile.peerClientFingerprint)
          if (profile.peerPairedAtMs > 0L) {
            put("peerPairedAtMs", profile.peerPairedAtMs)
          }
          put("directCertFingerprint", profile.directCertFingerprint)
          put("wallpaperHash", profile.wallpaperHash)
          put("usePointerCapture", profile.usePointerCapture)
          put("interceptSystemKeys", profile.interceptSystemKeys)
          put("redirectAudio", profile.redirectAudio)
          put("audioVolume", com.ldq.rdp.model.clampAudioVolume(profile.audioVolume))
          put("redirectMicrophone", profile.redirectMicrophone)
          put("microphoneCodec", com.ldq.rdp.model.normalizeMicrophoneCodec(profile.microphoneCodec))
          put("showMicFloatingButton", profile.showMicFloatingButton)
          put(KEY_MUTE_WHEN_UNFOCUSED, profile.muteWhenUnfocused)
          put(KEY_REDIRECT_CLIPBOARD, profile.redirectClipboard)
          put("blockHostInput", profile.blockHostInput)
          put("useVirtualDisplay", profile.useVirtualDisplay)
          put("privacyScreen", profile.privacyScreen)
          put("autoUnlockWindows", profile.autoUnlockWindows)
          put("lockOnDisconnect", profile.lockOnDisconnect)
          put("requireAuthBeforeConnect", profile.requireAuthBeforeConnect)
          put("androidKeepUnlocked", profile.isAndroidHost && profile.androidKeepUnlocked)
          put("androidDimScreen", profile.isAndroidHost && profile.androidDimScreen)
          put("touchInputMode", profile.touchInputMode.name)
          put("showTouchpadMouseButtons", profile.showTouchpadMouseButtons)
          put("naturalScroll", profile.naturalScroll)
          put("threeFingerDrag", profile.threeFingerDrag)
          put("pointerAcceleration", profile.pointerAcceleration)
          put("windowsNativeTouchGestures", profile.windowsNativeTouchGestures)
          put("windowsNativeStylus", profile.windowsNativeStylus)
          put("stylusSideButtonAsEraser", profile.stylusSideButtonAsEraser)
          put("mouseSensitivity", profile.mouseSensitivity.toDouble())
          put("physicalMouseSensitivity", profile.physicalMouseSensitivity.toDouble())
          if (!profile.isAndroidHost && profile.selectedDisplayId.isNotBlank()) {
            put("selectedDisplayId", profile.selectedDisplayId.trim().take(256))
          }
          if (!profile.isAndroidHost && profile.displayOverrides.isNotEmpty()) {
            val ovObj = encodeDisplayOverrides(profile.displayOverrides)
            if (ovObj.length() > 0) {
              put("displayOverrides", ovObj)
            }
          }
          if (profile.overlayHintIps.isNotEmpty()) {
            val ovNorm = normalizeOverlayHintIps(profile.overlayHintIps)
            if (ovNorm.isNotEmpty()) {
              put("overlayHintIps", JSONArray(ovNorm))
            }
          }
          if (profile.portForwards.isNotEmpty()) {
            put("portForwards", encodePortForwards(profile.portForwards))
          }
        }
      )
    }
    val jsonText = array.toString(2)
    storageFile.parentFile?.mkdirs()
    val tmp = File(storageFile.parentFile, "${storageFile.name}.tmp")
    runCatching {
      tmp.writeText(jsonText)
      if (!tmp.renameTo(storageFile)) {
        storageFile.writeText(jsonText)
        tmp.delete()
      }
    }.onFailure {
      storageFile.writeText(jsonText)
    }
  }

  fun upsertProfile(profile: ConnectionProfile) = synchronized(profileIoLock) {
    val current = loadProfiles()
    val exists = current.any { it.id == profile.id }
    val updated = if (exists) {
      current.map { if (it.id == profile.id) profile else it }
    } else {
      current + profile
    }
    saveProfiles(updated)
  }

  /** Applies a peer-synced punch capability update using LWW timestamps without re-bumping. */
  fun applySyncedPunchStrength(
    profileId: String,
    strengthWire: String,
    updatedAtMs: Long,
  ): ConnectionProfile? = synchronized(profileIoLock) {
    val cleanId = profileId.trim()
    val normWire = strengthWire.trim().lowercase()
    val nextStrength = when (normWire) {
      "auto" -> com.ldq.rdp.model.PunchStrength.AUTO
      "gentle", "standard" -> com.ldq.rdp.model.PunchStrength.GENTLE
      "aggressive" -> com.ldq.rdp.model.PunchStrength.AGGRESSIVE
      else -> return@synchronized null
    }
    if (cleanId.isEmpty() || updatedAtMs <= 0L) return@synchronized null
    val current = loadProfiles()
    var adopted: ConnectionProfile? = null
    val updated = current.map { prof ->
      if (prof.id == cleanId && updatedAtMs > prof.punchStrengthUpdatedAtMs) {
        prof.copy(
          punchStrength = nextStrength,
          aggressivePunch = nextStrength != com.ldq.rdp.model.PunchStrength.GENTLE,
          punchStrengthUpdatedAtMs = updatedAtMs,
        ).also { adopted = it }
      } else {
        prof
      }
    }
    if (adopted != null) {
      saveProfiles(updated)
    }
    adopted
  }

  /** Matches a peer by client fingerprint or peer host certificate fingerprint and applies LWW punchStrength. */
  fun applySyncedPunchStrengthByPeer(
    peerClientFp: String,
    peerHostFp: String,
    strengthWire: String,
    updatedAtMs: Long,
  ): ConnectionProfile? = synchronized(profileIoLock) {
    val normCli = peerClientFp.trim().uppercase()
    val normHost = peerHostFp.trim().uppercase()
    val normWire = strengthWire.trim().lowercase()
    val nextStrength = when (normWire) {
      "auto" -> com.ldq.rdp.model.PunchStrength.AUTO
      "gentle", "standard" -> com.ldq.rdp.model.PunchStrength.GENTLE
      "aggressive" -> com.ldq.rdp.model.PunchStrength.AGGRESSIVE
      else -> return@synchronized null
    }
    if ((normCli.length != 64 && normHost.length != 64) || updatedAtMs <= 0L) return@synchronized null
    val current = loadProfiles()
    var adopted: ConnectionProfile? = null
    val updated = current.map { prof ->
      val pCli = prof.peerClientFingerprint.trim().uppercase()
      val pHost = prof.peerCertFingerprint.trim().uppercase()
      val matched = (normCli.length == 64 && pCli == normCli) || (normHost.length == 64 && pHost == normHost)
      if (matched && updatedAtMs > prof.punchStrengthUpdatedAtMs) {
        prof.copy(
          punchStrength = nextStrength,
          aggressivePunch = nextStrength != com.ldq.rdp.model.PunchStrength.GENTLE,
          punchStrengthUpdatedAtMs = updatedAtMs,
        ).also { adopted = it }
      } else {
        prof
      }
    }
    if (adopted != null) {
      saveProfiles(updated)
    }
    adopted
  }

  private fun decodeStringArray(rawArray: JSONArray?): List<String> {
    if (rawArray == null || rawArray.length() == 0) return emptyList()
    val out = mutableListOf<String>()
    for (i in 0 until rawArray.length()) {
      val s = rawArray.optString(i, "").trim()
      if (s.isNotEmpty()) out.add(s)
    }
    return out.distinct()
  }

  private fun readRelayPoolStateRawLocked(): Pair<RelayPoolState, Boolean>? {
    if (!relayPoolFile.exists()) return RelayPoolState() to false
    var needsSave = false
    val parsed = runCatching {
      val obj = JSONObject(relayPoolFile.readText())
      val arr = obj.getJSONArray("entries")
      val list = mutableListOf<RelayPoolEntry>()
      for (i in 0 until arr.length()) {
        val item = arr.getJSONObject(i)
        val addr = item.optString("addr", "").trim()
        require(addr.isNotEmpty())
        val tok = decodeStoredSecret(item.optString("token", "")) { needsSave = true }
        list.add(
          RelayPoolEntry(
            id = item.optString("id", "").trim(),
            name = item.optString("name", "").trim(),
            addr = addr,
            token = tok,
            presetKey = item.optString("presetKey", "").trim(),
            p2pOnly = item.optBoolean("p2pOnly", false),
          )
        )
      }
      val normEntries = normalizeRelayPoolEntries(list)
      val defaultIds = filterValidRelayPoolIds(decodeStringArray(obj.optJSONArray("defaultPairIds")), normEntries)
      val bootstrapped = obj.optBoolean("bootstrappedFromV1", false)
      val autoBootstrapDone = obj.optBoolean("autoBootstrapDone", false)
      RelayPoolState(
        entries = normEntries,
        defaultPairIds = defaultIds,
        bootstrappedFromV1 = bootstrapped,
        autoBootstrapDone = autoBootstrapDone,
      )
    }.getOrElse { return null }
    return parsed to needsSave
  }

  private fun writeRelayPoolStateLocked(state: RelayPoolState) {
    val normEntries = normalizeRelayPoolEntries(state.entries)
    val defaultIds = filterValidRelayPoolIds(state.defaultPairIds, normEntries)
    val normState = RelayPoolState(
      entries = normEntries,
      defaultPairIds = defaultIds,
      bootstrappedFromV1 = state.bootstrappedFromV1,
      autoBootstrapDone = state.autoBootstrapDone,
    )
    cachedRelayPoolByPath[relayPoolFile.absolutePath] = normState
    val root = JSONObject().apply {
      put("bootstrappedFromV1", normState.bootstrappedFromV1)
      put("autoBootstrapDone", normState.autoBootstrapDone)
      put("defaultPairIds", JSONArray(defaultIds))
      val arr = JSONArray()
      normEntries.forEach { e ->
        arr.put(
          JSONObject().apply {
            put("id", e.id)
            put("name", e.name)
            put("addr", e.addr)
            put("token", secretCipher.encrypt(e.token))
            if (e.presetKey.isNotBlank()) {
              put("presetKey", e.presetKey)
            }
            if (e.p2pOnly) {
              put("p2pOnly", true)
            }
          }
        )
      }
      put("entries", arr)
    }
    val jsonText = root.toString(2)
    relayPoolFile.parentFile?.mkdirs()
    val tmp = File(relayPoolFile.parentFile, "${relayPoolFile.name}.tmp")
    runCatching {
      tmp.writeText(jsonText)
      if (!tmp.renameTo(relayPoolFile)) {
        relayPoolFile.writeText(jsonText)
        tmp.delete()
      }
    }.onFailure {
      relayPoolFile.writeText(jsonText)
    }
  }

  private fun loadRelayPoolStateLocked(): RelayPoolState? {
    val (rawState, needsResave) = readRelayPoolStateRawLocked() ?: return null
    if (rawState.bootstrappedFromV1) {
      if (needsResave) writeRelayPoolStateLocked(rawState)
      if (!uiPrefs.getBoolean(KEY_BACKFILLED_RELAY_NAMES, false)) {
        if (storageFile.exists() && rawState.entries.isNotEmpty()) {
          val profiles = loadProfiles()
          if (profilesReadFailed) return null
          val backfilled = backfillRelayNamesIntoProfiles(rawState.entries, profiles)
          if (backfilled != profiles) {
            saveProfiles(backfilled)
          }
        }
        uiPrefs.edit().putBoolean(KEY_BACKFILLED_RELAY_NAMES, true).apply()
      }
      cachedRelayPoolByPath[relayPoolFile.absolutePath] = rawState
      return rawState
    }
    val profiles = loadProfiles()
    if (profilesReadFailed) return null
    val (bootstrappedPool, updatedProfiles) = bootstrapRelayPoolFromProfiles(rawState, profiles)
    writeRelayPoolStateLocked(bootstrappedPool)
    uiPrefs.edit().putBoolean(KEY_BACKFILLED_RELAY_NAMES, true).apply()
    if (updatedProfiles != profiles) {
      saveProfiles(updatedProfiles)
    }
    return bootstrappedPool
  }

  fun peekCachedRelayPoolState(): RelayPoolState? =
    cachedRelayPoolByPath[relayPoolFile.absolutePath]

  fun loadRelayPoolState(): RelayPoolState = synchronized(profileIoLock) {
    loadRelayPoolStateLocked() ?: peekCachedRelayPoolState() ?: RelayPoolState()
  }

  private fun requireRelayPoolStateLocked(): RelayPoolState =
    checkNotNull(loadRelayPoolStateLocked()) { "读取节点配置失败，请稍后重试" }

  fun saveRelayPoolEntry(entry: RelayPoolEntry): Pair<RelayPoolState, List<ConnectionProfile>> = synchronized(profileIoLock) {
    val cleanName = entry.name.trim()
    val cleanAddr = entry.addr.trim()
    require(cleanName.isNotEmpty()) { "请填写中转服务器名称标签" }
    require(cleanAddr.isNotEmpty()) { "请填写中转服务器地址" }
    val addrKey = canonicalRelayPoolKey(cleanAddr)
    require(addrKey.isNotEmpty()) { "中转服务器地址格式无效" }

    val curState = requireRelayPoolStateLocked()
    val dup = curState.entries.firstOrNull {
      it.id != entry.id && canonicalRelayPoolKey(it.addr) == addrKey
    }
    require(dup == null) { "中转地址 ${cleanAddr} 已存在（名称：${dup?.name}）" }

    val reqId = entry.id.trim()
    require(reqId != com.ldq.rdp.model.FREE_P2P_GROUP_ID) { "LDQ免费P2P节点不支持编辑" }
    val existing = curState.entries.firstOrNull { it.id == reqId }
    require(existing == null || !com.ldq.rdp.model.isFreeP2PRelayEntry(existing)) { "LDQ免费P2P节点不支持编辑" }
    val cleanEntry = entry.copy(
      id = entry.id.trim().ifBlank { java.util.UUID.randomUUID().toString() },
      name = cleanName,
      addr = cleanAddr,
      token = entry.token.trim(),
      presetKey = entry.presetKey.trim().ifBlank { existing?.presetKey.orEmpty() },
      p2pOnly = entry.p2pOnly || (existing?.p2pOnly == true),
    )
    val exists = existing != null
    val nextEntries = if (exists) {
      curState.entries.map { if (it.id == cleanEntry.id) cleanEntry else it }
    } else {
      curState.entries + cleanEntry
    }
    val nextDefaultIds = if (!exists && curState.entries.isEmpty()) {
      listOf(cleanEntry.id)
    } else {
      filterValidRelayPoolIds(curState.defaultPairIds, nextEntries)
    }
    val nextState = RelayPoolState(
      entries = normalizeRelayPoolEntries(nextEntries),
      defaultPairIds = nextDefaultIds,
      bootstrappedFromV1 = true,
      autoBootstrapDone = curState.autoBootstrapDone || !exists,
    )
    val profiles = requireProfilesLocked()
    writeRelayPoolStateLocked(nextState)

    val propagated = propagateRelayPoolToProfiles(nextState.entries, profiles)
    if (propagated != profiles) {
      saveProfiles(propagated)
    }
    nextState to propagated
  }

  fun deleteRelayPoolEntry(id: String): Pair<RelayPoolState, List<ConnectionProfile>> = synchronized(profileIoLock) {
    val cleanId = id.trim()
    val curState = requireRelayPoolStateLocked()
    val nextEntries = if (cleanId == com.ldq.rdp.model.FREE_P2P_GROUP_ID) {
      curState.entries.filterNot { com.ldq.rdp.model.isFreeP2PRelayEntry(it) }
    } else {
      curState.entries.filterNot { it.id == cleanId }
    }
    val nextState = RelayPoolState(
      entries = nextEntries,
      defaultPairIds = filterValidRelayPoolIds(curState.defaultPairIds, nextEntries),
      bootstrappedFromV1 = true,
      autoBootstrapDone = curState.autoBootstrapDone,
    )
    val profiles = requireProfilesLocked()
    writeRelayPoolStateLocked(nextState)

    val propagated = propagateRelayPoolToProfiles(nextState.entries, profiles)
    if (propagated != profiles) {
      saveProfiles(propagated)
    }
    nextState to propagated
  }

  fun reorderRelayPoolEntries(orderedIds: List<String>): RelayPoolState = synchronized(profileIoLock) {
    val curState = requireRelayPoolStateLocked()
    val nextEntries = com.ldq.rdp.model.reorderRelayPoolEntries(curState.entries, orderedIds)
    if (nextEntries.map { it.id } == curState.entries.map { it.id }) {
      return@synchronized curState
    }
    val nextState = curState.copy(
      entries = nextEntries,
      bootstrappedFromV1 = true,
    )
    writeRelayPoolStateLocked(nextState)
    nextState
  }

  fun prepareAutoBootstrapFreeP2P(hostRelayIds: List<String>): Boolean = synchronized(profileIoLock) {
    val curState = loadRelayPoolStateLocked() ?: return@synchronized false
    if (curState.autoBootstrapDone) return@synchronized false
    val curProfiles = loadProfiles()
    if (profilesReadFailed) return@synchronized false
    if (shouldAutoBootstrapFreeP2P(curState, curProfiles, hostRelayIds)) {
      return@synchronized true
    }
    writeRelayPoolStateLocked(curState.copy(autoBootstrapDone = true))
    false
  }

  fun needsFreeP2PPresetBackfill(): Boolean = synchronized(profileIoLock) {
    com.ldq.rdp.update.needsFreeP2PPresetBackfill(loadRelayPoolStateLocked() ?: return@synchronized false)
  }

  fun hasFreeP2PRelayNodes(): Boolean = synchronized(profileIoLock) {
    com.ldq.rdp.update.hasFreeP2PRelayNodes(loadRelayPoolStateLocked() ?: return@synchronized false)
  }

  suspend fun syncFreeP2PNodes(
    mirrorPrefix: String = "",
    manifestUrl: String = DEFAULT_FREE_P2P_NODES_URL,
    currentHostRelayIds: List<String> = emptyList(),
    autoMountHostIfEmpty: Boolean = false,
    markAutoBootstrapDone: Boolean = false,
  ): Result<FreeP2PSyncOutcome> = runCatching {
    val manifest = fetchFreeP2PNodesManifest(
      manifestUrl = manifestUrl,
      mirrorPrefix = mirrorPrefix,
    ).getOrThrow()

    synchronized(profileIoLock) {
      val curState = requireRelayPoolStateLocked()
      val curProfiles = requireProfilesLocked()
      val outcome = mergeFreeP2PNodes(
        currentState = curState,
        currentProfiles = curProfiles,
        manifest = manifest,
        currentHostRelayIds = currentHostRelayIds,
        autoMountHostIfEmpty = autoMountHostIfEmpty,
        markAutoBootstrapDone = markAutoBootstrapDone,
      )
      writeRelayPoolStateLocked(outcome.poolState)
      if (outcome.profilesChanged) {
        saveProfiles(outcome.profiles)
      }
      outcome
    }
  }

  fun saveDefaultPairRelayIds(ids: List<String>): RelayPoolState = synchronized(profileIoLock) {
    val curState = requireRelayPoolStateLocked()
    val nextState = curState.copy(
      defaultPairIds = filterValidRelayPoolIds(ids, curState.entries),
      bootstrappedFromV1 = true,
      autoBootstrapDone = curState.autoBootstrapDone,
    )
    writeRelayPoolStateLocked(nextState)
    nextState
  }

  fun upsertFromBidirectionalPeer(
    peerHost: com.ldq.rdp.tunnel.PairedPeerHostDescriptor,
    peerClientFp: String,
  ): List<ConnectionProfile> {
    val firstRelay = peerHost.relayServers.firstOrNull()?.addr
      ?: peerHost.serverAddrs.firstOrNull()
      ?: peerHost.serverAddr
    val cleanServer = firstRelay.trim()
    val srvPort = cleanServer.substringAfterLast(':', "")
      .toIntOrNull()
      ?.takeIf { it in 1..65535 }
      ?: 34880
    val srvHost = if (cleanServer.contains(':')) cleanServer.substringBeforeLast(':') else cleanServer
    val synthetic = PairHostResult(
      hostName = peerHost.hostName,
      hostFingerprint = peerHost.hostFingerprint,
      hostClientFingerprint = peerClientFp.trim(),
      localFingerprint = "",
      serverHost = srvHost,
      serverPort = srvPort,
      room = peerHost.room,
      token = peerHost.token,
      serverToken = peerHost.serverToken,
      targetPort = peerHost.targetPort,
      streamPort = peerHost.streamPort,
      serverAddrs = peerHost.serverAddrs,
      relayServers = peerHost.relayServers,
      wallpaperBase64 = peerHost.wallpaperBase64,
      wallpaperHash = peerHost.wallpaperHash,
      hostOs = peerHost.hostOs,
      headless = peerHost.headless,
      screenWidth = peerHost.screenWidth,
      screenHeight = peerHost.screenHeight,
      pairedAtMs = peerHost.pairedAtMs,
    )
    return upsertPairedProfile(synthetic)
  }

  fun removeProfilesByPeerFingerprints(
    peerClientFp: String,
    peerHostFp: String,
    unpairedAtMs: Long = 0L,
  ): List<ConnectionProfile> = synchronized(profileIoLock) {
    val existing = loadProfiles()
    if (existing.isEmpty()) return@synchronized emptyList()
    val (kept, removed) = filterProfilesForPeerUnpair(
      existing = existing,
      peerClientFp = peerClientFp,
      peerHostFp = peerHostFp,
      unpairedAtMs = unpairedAtMs,
    )
    if (removed.isEmpty()) return@synchronized emptyList()
    saveProfiles(kept)
    removed.forEach { deleteWallpaper(it.id) }
    val removedIds = removed.map { it.id }.toSet()
    val fp = readCachedClientFingerprint()
    val cached = loadCachedHostStatuses(kept.map { it.id }.toSet(), fp).filterKeys { it !in removedIds }
    saveCachedHostStatuses(cached, fp)
    removed
  }

  fun upsertPairedProfile(paired: PairHostResult): List<ConnectionProfile> = synchronized(profileIoLock) {
    val mergedList = mergePairedProfile(requireProfilesLocked(), paired, nativeResolution = deviceNativeSize)
    val hostFp = paired.hostFingerprint.trim().uppercase()
    val matchedIdx = mergedList.indexOfFirst {
      hostFp.isNotBlank() && it.peerCertFingerprint.trim().equals(hostFp, ignoreCase = true)
    }.takeIf { it >= 0 } ?: mergedList.lastIndex

    var finalList = mergedList
    if (matchedIdx >= 0) {
      val target = mergedList[matchedIdx]
      val poolState = requireRelayPoolStateLocked()
      val (nextPoolState, matchedPoolIds) = syncPairedRelaysIntoPool(
        existingPool = poolState,
        pairedEntries = target.resolvedRelayServers(),
        sourceHostName = target.name,
      )
      if (nextPoolState != poolState) {
        writeRelayPoolStateLocked(nextPoolState)
      }
      if (matchedPoolIds.isNotEmpty()) {
        val updatedTarget = target.copy(relayPoolIds = matchedPoolIds)
        finalList = mergedList.mapIndexed { idx, p -> if (idx == matchedIdx) updatedTarget else p }
      }
    }
    saveProfiles(finalList)
    if (paired.wallpaperBase64.isNotBlank() && matchedIdx >= 0) {
      val matched = finalList[matchedIdx]
      saveWallpaperBase64(matched.id, paired.wallpaperHash, paired.wallpaperBase64)
    }
    finalList
  }

  fun wallpaperDir(): File = File(appContext.filesDir, "wallpapers").apply { mkdirs() }

  fun wallpaperFile(profileId: String): File {
    val cleanId = profileId.trim().filter { it.isLetterOrDigit() || it == '-' || it == '_' }
      .ifBlank { "default" }
    return File(wallpaperDir(), "$cleanId.jpg")
  }

  fun loadWallpaperBytes(profileId: String): ByteArray? = synchronized(profileIoLock) {
    val f = wallpaperFile(profileId)
    if (f.exists() && f.isFile && f.length() > 0L) runCatching { f.readBytes() }.getOrNull() else null
  }

  fun saveWallpaperBase64(profileId: String, hash: String, base64Data: String): Boolean {
    if (profileId.isBlank() || base64Data.isBlank()) return false
    val raw = runCatching { Base64.getDecoder().decode(base64Data.trim()) }.getOrNull() ?: return false
    return saveWallpaperBytes(profileId, hash, raw)
  }

  fun saveWallpaperBytes(profileId: String, hash: String, jpegBytes: ByteArray): Boolean = synchronized(profileIoLock) {
    if (profileId.isBlank() || jpegBytes.isEmpty()) return@synchronized false
    val dest = wallpaperFile(profileId)
    val tmp = File(dest.parentFile, "${dest.name}.tmp")
    val ok = runCatching {
      dest.parentFile?.mkdirs()
      tmp.writeBytes(jpegBytes)
      if (!tmp.renameTo(dest)) {
        dest.writeBytes(jpegBytes)
        tmp.delete()
      }
      true
    }.getOrDefault(false)
    if (ok && hash.isNotBlank()) {
      val current = loadProfiles()
      val next = current.map { p ->
        if (p.id == profileId && p.wallpaperHash != hash) p.copy(wallpaperHash = hash) else p
      }
      if (next != current) {
        saveProfiles(next)
      }
    }
    ok
  }

  fun updateAndroidHostToggles(
    profileId: String,
    keepUnlocked: Boolean,
    dimScreen: Boolean,
  ) = synchronized(profileIoLock) {
    if (profileId.isBlank()) return@synchronized
    val current = loadProfiles()
    val next = applyAndroidHostToggles(current, profileId, keepUnlocked, dimScreen)
    if (next !== current && next != current) {
      saveProfiles(next)
    }
  }

  fun updateWallpaperHash(profileId: String, hash: String) = synchronized(profileIoLock) {
    if (profileId.isBlank() || hash.isBlank()) return@synchronized
    val current = loadProfiles()
    val next = current.map { p ->
      if (p.id == profileId && p.wallpaperHash != hash) p.copy(wallpaperHash = hash) else p
    }
    if (next != current) {
      saveProfiles(next)
    }
  }

  fun updateHostOs(profileId: String, hostOs: String) =
    updateHostMetadata(profileId = profileId, hostOs = hostOs, screenWidth = 0, screenHeight = 0)

  fun updateHostMetadata(
    profileId: String,
    hostOs: String,
    screenWidth: Int,
    screenHeight: Int,
    hostVideoEncoders: HostVideoEncoderCapabilities? = null,
  ) = synchronized(profileIoLock) {
    val normOs = normalizeHostOs(hostOs)
    val hasScreen = screenWidth > 0 && screenHeight > 0
    val hasEncoders = hostVideoEncoders?.detected == true
    if (profileId.isBlank() || (normOs.isBlank() && !hasScreen && !hasEncoders)) return@synchronized
    val current = loadProfiles()
    val next = current.map { p ->
      if (p.id != profileId) return@map p
      val nextOs = normOs.ifBlank { normalizeHostOs(p.hostOs) }
      val isStreamOnly = nextOs == "darwin" || nextOs == "android" || nextOs == "linux"
      val nextSW = if (hasScreen) screenWidth else p.hostScreenWidth
      val nextSH = if (hasScreen) screenHeight else p.hostScreenHeight
      val nextEncoders = if (hostVideoEncoders?.detected == true) hostVideoEncoders else p.hostVideoEncoders
      val nextProtocol = if (isStreamOnly) SessionProtocol.DIRECT_STREAM else p.sessionProtocol
      val switchedToAndroid = nextOs == "android" && normalizeHostOs(p.hostOs) != "android"
      val nextAndroidMode = if (nextOs == "android") {
        if (switchedToAndroid) AndroidResolutionPolicy.MODE_AUTO
        else AndroidResolutionPolicy.normalizeMode(p.androidResolutionMode)
      } else {
        p.androidResolutionMode
      }
      val (nextW, nextH) = if (nextOs == "android") {
        if (nextAndroidMode == AndroidResolutionPolicy.MODE_AUTO) {
          0 to 0
        } else if (nextSW > 0 && nextSH > 0) {
          AndroidResolutionPolicy.computeTierDimensions(nextSW, nextSH, nextAndroidMode)
        } else {
          p.width to p.height
        }
      } else {
        p.width to p.height
      }
      if (normalizeHostOs(p.hostOs) == nextOs &&
        p.sessionProtocol == nextProtocol &&
        p.hostScreenWidth == nextSW &&
        p.hostScreenHeight == nextSH &&
        p.hostVideoEncoders == nextEncoders &&
        p.androidResolutionMode == nextAndroidMode &&
        p.width == nextW &&
        p.height == nextH
      ) {
        p
      } else {
        p.copy(
          hostOs = nextOs,
          hostScreenWidth = nextSW,
          hostScreenHeight = nextSH,
          hostVideoEncoders = nextEncoders,
          androidResolutionMode = nextAndroidMode,
          sessionProtocol = nextProtocol,
          width = nextW,
          height = nextH,
          useVirtualDisplay = if (switchedToAndroid) false else p.useVirtualDisplay,
          privacyScreen = if (switchedToAndroid) false else p.privacyScreen,
          autoUnlockWindows = if (switchedToAndroid) false else p.autoUnlockWindows,
          lockOnDisconnect = if (switchedToAndroid) false else p.lockOnDisconnect,
          androidKeepUnlocked = if (nextOs != "android" || switchedToAndroid) false else p.androidKeepUnlocked,
          androidDimScreen = if (nextOs != "android" || switchedToAndroid) false else p.androidDimScreen,
          touchInputMode = if (switchedToAndroid) TouchInputMode.DIRECT_TOUCH else p.touchInputMode,
        )
      }
    }
    if (next != current) {
      saveProfiles(next)
    }
  }

  fun updateOverlayHintIps(
    profileId: String,
    discoveredIps: List<String>,
  ): List<String> = synchronized(profileIoLock) {
    if (profileId.isBlank() || discoveredIps.isEmpty()) return@synchronized emptyList()
    val current = loadProfiles()
    var resultIps = emptyList<String>()
    var changed = false
    val next = current.map { p ->
      if (p.id != profileId) return@map p
      val merged = mergeOverlayHintIps(discoveredIps, p.overlayHintIps)
      resultIps = merged
      if (merged != p.overlayHintIps) {
        changed = true
        p.copy(overlayHintIps = merged)
      } else {
        p
      }
    }
    if (changed) {
      saveProfiles(next)
    }
    resultIps
  }

  fun deleteWallpaper(profileId: String) = synchronized(profileIoLock) {
    if (profileId.isBlank()) return@synchronized
    runCatching { wallpaperFile(profileId).delete() }
    Unit
  }

  fun findById(id: String): ConnectionProfile? =
    loadProfiles().firstOrNull { it.id == id }

  fun readCachedClientFingerprint(): String = synchronized(profileIoLock) {
    if (!clientIdentityFile.isFile) return@synchronized ""
    runCatching {
      val root = JSONObject(clientIdentityFile.readText())
      fingerprintFromPemCertificate(root.optString("certPem", ""))
    }.getOrDefault("")
  }

  fun loadCachedHostStatuses(
    validProfileIds: Set<String>? = null,
    localFingerprint: String = "",
  ): Map<String, HostProbeStatus> =
    synchronized(profileIoLock) {
      if (!hostStatusCacheFile.exists()) return@synchronized emptyMap()
      val resolvedFp = localFingerprint.ifBlank { readCachedClientFingerprint() }
      val parsed = runCatching {
        decodeCachedHostStatusesJson(hostStatusCacheFile.readText(), resolvedFp)
      }.getOrDefault(emptyMap())
      if (validProfileIds == null) parsed else parsed.filterKeys { it in validProfileIds }
    }

  fun saveCachedHostStatuses(
    statuses: Map<String, HostProbeStatus>,
    localFingerprint: String = "",
  ) = synchronized(profileIoLock) {
    val resolvedFp = localFingerprint.ifBlank { readCachedClientFingerprint() }
    val jsonText = encodeCachedHostStatusesJson(statuses, resolvedFp)
    hostStatusCacheFile.parentFile?.mkdirs()
    val tmp = File(hostStatusCacheFile.parentFile, "${hostStatusCacheFile.name}.tmp")
    runCatching {
      tmp.writeText(jsonText)
      if (!tmp.renameTo(hostStatusCacheFile)) {
        hostStatusCacheFile.writeText(jsonText)
        tmp.delete()
      }
    }.onFailure {
      runCatching { hostStatusCacheFile.writeText(jsonText) }
    }
    Unit
  }

  companion object {
    private val profileIoLock = Any()
    private val cachedRelayPoolByPath = java.util.concurrent.ConcurrentHashMap<String, RelayPoolState>()
    private const val DEFAULT_PLACEHOLDER_ID = "default-win"
    private const val DEFAULT_PLACEHOLDER_NAME = "主力 Windows 台式机"
    private const val KEY_MIGRATED_LEGACY_RES = "migrated_legacy_tablet_res_v1"
    private const val KEY_MIGRATED_UNIFIED_SCALE = "migrated_unified_scale_v1"
    private const val KEY_MIGRATED_AUTO_AGGRESSIVE_PUNCH = "migrated_auto_aggressive_punch_v1"
    private const val KEY_MIGRATED_ANDROID_DIRECT_TOUCH = "migrated_android_direct_touch_v1"
    private const val KEY_BACKFILLED_RELAY_NAMES = "backfilled_relay_names_v1"
    private const val LEGACY_HARDCODED_WIDTH = 2800
    private const val LEGACY_HARDCODED_HEIGHT = 1752

    private const val KEY_MUTE_WHEN_UNFOCUSED = "muteWhenUnfocused"
    private const val DEFAULT_MUTE_WHEN_UNFOCUSED = true
    private const val KEY_REDIRECT_CLIPBOARD = "redirectClipboard"
    private const val DEFAULT_REDIRECT_CLIPBOARD = true
    private const val KEY_OVERLAY_DISCOVERY_ENABLED = "overlay_discovery_enabled"
    private const val KEY_METERED_MODE = "metered_mode"

    internal fun filterProfilesForPeerUnpair(
      existing: List<ConnectionProfile>,
      peerClientFp: String,
      peerHostFp: String,
      unpairedAtMs: Long = 0L,
    ): Pair<List<ConnectionProfile>, List<ConnectionProfile>> {
      val normCli = peerClientFp.trim().uppercase().takeIf { it.length == 64 }.orEmpty()
      val normHost = peerHostFp.trim().uppercase().takeIf { it.length == 64 }.orEmpty()
      if ((normCli.isEmpty() && normHost.isEmpty()) || existing.isEmpty()) {
        return existing to emptyList()
      }
      val kept = mutableListOf<ConnectionProfile>()
      val removed = mutableListOf<ConnectionProfile>()
      for (p in existing) {
        val pCli = p.peerClientFingerprint.trim().uppercase()
        val pHost = p.peerCertFingerprint.trim().uppercase()
        var matched = (normHost.isNotEmpty() && pHost == normHost) ||
          (normCli.isNotEmpty() && pCli == normCli)
        if (matched && unpairedAtMs > 0L && p.peerPairedAtMs > 0L && unpairedAtMs <= p.peerPairedAtMs) {
          matched = false
        }
        if (matched) {
          removed.add(p)
        } else {
          kept.add(p)
        }
      }
      return kept to removed
    }

    internal fun encodeMuteWhenUnfocusedJson(profile: com.ldq.rdp.model.ConnectionProfile): String =
      "{\"$KEY_MUTE_WHEN_UNFOCUSED\":${profile.muteWhenUnfocused}}"

    internal fun decodeMuteWhenUnfocusedJson(rawJson: String): Boolean {
      val parsed = runCatching { TunnelClientManager.parseJsonObject(rawJson) }.getOrNull()
        ?: return DEFAULT_MUTE_WHEN_UNFOCUSED
      return parsed[KEY_MUTE_WHEN_UNFOCUSED]?.toString()?.toBooleanStrictOrNull()
        ?: DEFAULT_MUTE_WHEN_UNFOCUSED
    }

    internal fun encodeRedirectClipboardJson(profile: com.ldq.rdp.model.ConnectionProfile): String =
      "{\"$KEY_REDIRECT_CLIPBOARD\":${profile.redirectClipboard}}"

    internal fun decodeRedirectClipboardJson(rawJson: String): Boolean {
      val parsed = runCatching { TunnelClientManager.parseJsonObject(rawJson) }.getOrNull()
        ?: return DEFAULT_REDIRECT_CLIPBOARD
      return parsed[KEY_REDIRECT_CLIPBOARD]?.toString()?.toBooleanStrictOrNull()
        ?: DEFAULT_REDIRECT_CLIPBOARD
    }

    internal fun applyAndroidHostToggles(
      profiles: List<com.ldq.rdp.model.ConnectionProfile>,
      profileId: String,
      keepUnlocked: Boolean,
      dimScreen: Boolean,
    ): List<com.ldq.rdp.model.ConnectionProfile> {
      if (profileId.isBlank()) return profiles
      return profiles.map { p ->
        if (p.id == profileId && p.isAndroidHost &&
          (p.androidKeepUnlocked != keepUnlocked || p.androidDimScreen != dimScreen)
        ) {
          p.copy(
            androidKeepUnlocked = keepUnlocked,
            androidDimScreen = dimScreen,
          )
        } else {
          p
        }
      }
    }

    fun fingerprintFromPemCertificate(certPem: String): String {
      val startMarker = "-----BEGIN CERTIFICATE-----"
      val endMarker = "-----END CERTIFICATE-----"
      val startIdx = certPem.indexOf(startMarker)
      if (startIdx < 0) return ""
      val bodyStart = startIdx + startMarker.length
      val endIdx = certPem.indexOf(endMarker, bodyStart)
      if (endIdx <= bodyStart) return ""
      val b64 = certPem.substring(bodyStart, endIdx).filterNot { it.isWhitespace() }
      if (b64.isEmpty()) return ""
      val der = Base64.getDecoder().decode(b64)
      val digest = MessageDigest.getInstance("SHA-256").digest(der)
      return digest.joinToString("") { "%02X".format(it) }
    }

    fun encodeCachedHostStatusesJson(
      statuses: Map<String, HostProbeStatus>,
      localFingerprint: String = "",
    ): String = buildString {
      append("{\"statuses\":[")
      var first = true
      statuses.values.forEach { st ->
        if (st.profileId.isBlank() || !st.probed) return@forEach
        if (!first) append(',')
        first = false
        append('{')
        append("\"profileId\":").append(TunnelClientManager.quoteJson(st.profileId)).append(',')
        append("\"online\":").append(st.online).append(',')
        append("\"probed\":").append(st.probed).append(',')
        append("\"latencyMs\":").append(st.latencyMs).append(',')
        append("\"probeRoute\":").append(TunnelClientManager.quoteJson(st.probeRoute)).append(',')
        append("\"hostLastSeenMs\":").append(st.hostLastSeenMs).append(',')
        append("\"hostName\":").append(TunnelClientManager.quoteJson(st.hostName)).append(',')
        append("\"wallpaperHash\":").append(TunnelClientManager.quoteJson(st.wallpaperHash)).append(',')
        append("\"peerFingerprint\":").append(TunnelClientManager.quoteJson(st.peerFingerprint)).append(',')
        val cachedControllers = if (st.online) {
          filterCachedExternalControllers(st.activeControllers, localFingerprint)
        } else {
          emptyList()
        }
        if (cachedControllers.isNotEmpty()) {
          append("\"activeControllers\":[")
          cachedControllers.forEachIndexed { idx, ctrl ->
            if (idx > 0) append(',')
            append('{')
            append("\"sessionId\":").append(TunnelClientManager.quoteJson(ctrl.sessionId)).append(',')
            append("\"clientFp\":").append(TunnelClientManager.quoteJson(ctrl.clientFp)).append(',')
            append("\"deviceName\":").append(TunnelClientManager.quoteJson(ctrl.deviceName)).append(',')
            append("\"deviceType\":").append(TunnelClientManager.quoteJson(ctrl.deviceType)).append(',')
            append("\"hostOs\":").append(TunnelClientManager.quoteJson(ctrl.hostOs)).append(',')
            append("\"protocol\":").append(TunnelClientManager.quoteJson(ctrl.protocol)).append(',')
            append("\"startedAtMs\":").append(ctrl.startedAtMs)
            append('}')
          }
          append("],")
        }
        append("\"hostOs\":").append(TunnelClientManager.quoteJson(st.hostOs)).append(',')
        append("\"headless\":").append(st.headless).append(',')
        append("\"controlDenied\":").append(st.controlDenied).append(',')
        append("\"idleAccessDenied\":").append(st.controlDenied || st.idleAccessDenied).append(',')
        append("\"idleTerminalAllowed\":").append(!st.controlDenied && st.idleTerminalAllowed).append(',')
        append("\"error\":").append(TunnelClientManager.quoteJson(st.error))
        append('}')
      }
      append("]}")
    }

    fun decodeCachedHostStatusesJson(
      raw: String,
      localFingerprint: String = "",
    ): Map<String, HostProbeStatus> {
      if (raw.isBlank()) return emptyMap()
      return runCatching {
        val root = TunnelClientManager.parseJsonObject(raw)
        val list = root["statuses"] as? List<*> ?: return@runCatching emptyMap()
        buildMap {
          for (item in list) {
            val obj = item as? Map<*, *> ?: continue
            val id = obj["profileId"]?.toString()?.trim().orEmpty()
            if (id.isEmpty()) continue
            val probed = obj["probed"]?.toString()?.toBooleanStrictOrNull() ?: true
            if (!probed) continue
            val online = obj["online"]?.toString()?.toBooleanStrictOrNull() ?: false
            val cachedControllers = if (online) {
              filterCachedExternalControllers(
                TunnelClientManager.parseRemoteControllerList(obj["activeControllers"]),
                localFingerprint,
              )
            } else {
              emptyList()
            }
            put(
              id,
              HostProbeStatus(
                profileId = id,
                online = online,
                probed = true,
                latencyMs = obj["latencyMs"]?.toString()?.toLongOrNull() ?: 0L,
                probeRoute = obj["probeRoute"]?.toString().orEmpty(),
                hostLastSeenMs = obj["hostLastSeenMs"]?.toString()?.toLongOrNull() ?: 0L,
                hostName = obj["hostName"]?.toString().orEmpty(),
                wallpaperHash = obj["wallpaperHash"]?.toString().orEmpty(),
                peerFingerprint = obj["peerFingerprint"]?.toString().orEmpty(),
                activeControllers = cachedControllers,
                controlDenied = (obj["controlDenied"]?.toString()?.toBooleanStrictOrNull() ?: false),
                idleAccessDenied = (obj["controlDenied"]?.toString()?.toBooleanStrictOrNull() ?: false) ||
                  (obj["idleAccessDenied"]?.toString()?.toBooleanStrictOrNull() ?: false),
                idleTerminalAllowed = !(obj["controlDenied"]?.toString()?.toBooleanStrictOrNull() ?: false) &&
                  (obj["idleTerminalAllowed"]?.toString()?.toBooleanStrictOrNull() ?: false),
                hostOs = normalizeHostOs(obj["hostOs"]?.toString()),
                headless = (obj["headless"]?.toString()?.toBooleanStrictOrNull() ?: false),
                error = obj["error"]?.toString().orEmpty(),
              ),
            )
          }
        }
      }.getOrDefault(emptyMap())
    }

    /**
     * Resolves the lock-screen PIN/password for DirectStream profiles while ensuring
     * a stored RDP login password is never reused as the lock-screen unlock credential
     * unless migrating a legacy DIRECT_STREAM-only profile created before unlockPassword existed.
     */
    fun resolveLoadedUnlockPassword(
      hasUnlockKey: Boolean,
      rawUnlockPassword: String,
      rawPassword: String,
      sessionProtocol: SessionProtocol,
    ): String {
      if (hasUnlockKey) return rawUnlockPassword
      if (sessionProtocol == SessionProtocol.DIRECT_STREAM && rawPassword.isNotEmpty()) {
        return rawPassword
      }
      return ""
    }

    /**
     * Synchronizes legacy separate `scalePercent` / `streamScalePercent` fields into the
     * unified scale representation once so switching protocols never causes a surprise DPI jump.
     */
    fun migrateLegacyUnifiedScale(profiles: List<ConnectionProfile>): List<ConnectionProfile> =
      profiles.map { p ->
        when {
          p.streamScalePercent > 0 -> {
            val s = ConnectionProfile.normalizeUnifiedScale(p.streamScalePercent)
            p.copy(streamScalePercent = s, scalePercent = s)
          }
          p.sessionProtocol == SessionProtocol.DIRECT_STREAM || p.scalePercent == 140 -> {
            p.copy(streamScalePercent = 0, scalePercent = 100)
          }
          p.scalePercent in 100..500 && p.scalePercent != 100 -> {
            p.copy(streamScalePercent = p.scalePercent, scalePercent = p.scalePercent)
          }
          else -> p.copy(streamScalePercent = 0, scalePercent = 100)
        }
      }

    fun mergePairedProfile(
      existing: List<ConnectionProfile>,
      paired: PairHostResult,
      nativeResolution: Pair<Int, Int>? = null,
    ): List<ConnectionProfile> {
      val hostFp = paired.hostFingerprint.trim().uppercase()
      val srv = TunnelClientManager.mergeServerAddrLists(
      existing = paired.serverHost.trim(),
      discovered = paired.serverAddrs,
      defaultPort = paired.serverPort,
    )
    val pairedEntries = TunnelClientManager.mergeRelayServerEntries(
      existing = paired.relayServers.ifEmpty {
        srv.split(',', ';').map { it.trim() }.filter { it.isNotEmpty() }.map {
          RelayServerEntry(addr = it, token = paired.serverToken.trim())
        }
      },
      discovered = if (paired.relayServers.isEmpty()) paired.serverAddrs else emptyList(),
      fallbackToken = paired.serverToken.trim(),
      defaultPort = paired.serverPort,
    )
    val mergedSrvString = pairedEntries.joinToString(",") { it.addr }.ifBlank { srv }
    val uniformServerToken = pairedEntries.map { it.token }.distinct().singleOrNull() ?: ""
      val matchIdx = existing.indexOfFirst { p ->
        hostFp.isNotBlank() && p.peerCertFingerprint.trim().equals(hostFp, ignoreCase = true)
      }.takeIf { it >= 0 } ?: existing.indexOfFirst { p ->
        p.peerCertFingerprint.isBlank() && (
          p.id == DEFAULT_PLACEHOLDER_ID ||
            (p.tunnelToken.isBlank() &&
              p.tunnelRoom.equals(paired.room, ignoreCase = true) &&
              p.tunnelServer.equals(srv, ignoreCase = true))
          )
      }

      val pairedHostOs = normalizeHostOs(paired.hostOs)
      val peerCliFp = paired.hostClientFingerprint.trim().uppercase()
        .takeIf { it.length == 64 }
      if (matchIdx >= 0) {
        val prev = existing[matchIdx]
        val nextPeerCliFp = peerCliFp ?: prev.peerClientFingerprint.trim().uppercase().takeIf { it.length == 64 }.orEmpty()
        val nextPeerPairedAtMs = if (paired.pairedAtMs > 0L) paired.pairedAtMs else prev.peerPairedAtMs
        val resolvedHostOs = pairedHostOs.ifBlank { normalizeHostOs(prev.hostOs) }
        val isMacOs = resolvedHostOs == "darwin"
        val isLinuxOs = resolvedHostOs == "linux"
        val isAndroidOs = resolvedHostOs == "android"
        val isStreamOnly = isMacOs || isAndroidOs || isLinuxOs
        val defaultHostName = when {
          isMacOs -> "Mac 主机"
          isLinuxOs -> "Linux 主机"
          isAndroidOs -> "Android 设备"
          else -> "Windows 主机"
        }
        val keepCustomName = prev.name.isNotBlank() && prev.name != DEFAULT_PLACEHOLDER_NAME
        val pairedSW = paired.screenWidth.coerceAtLeast(0)
        val pairedSH = paired.screenHeight.coerceAtLeast(0)
        val effSW = if (pairedSW > 0 && pairedSH > 0) pairedSW else prev.hostScreenWidth
        val effSH = if (pairedSW > 0 && pairedSH > 0) pairedSH else prev.hostScreenHeight
        val switchedToAndroid = isAndroidOs && normalizeHostOs(prev.hostOs) != "android"
        val effAndroidMode = if (isAndroidOs) {
          if (switchedToAndroid) AndroidResolutionPolicy.MODE_AUTO
          else AndroidResolutionPolicy.normalizeMode(prev.androidResolutionMode)
        } else {
          prev.androidResolutionMode
        }
        val (resolvedW, resolvedH) = when {
          isAndroidOs && effAndroidMode == AndroidResolutionPolicy.MODE_AUTO -> 0 to 0
          isAndroidOs && effSW > 0 && effSH > 0 ->
            AndroidResolutionPolicy.computeTierDimensions(effSW, effSH, effAndroidMode)
          isAndroidOs -> prev.width to prev.height
          nativeResolution != null &&
            ((prev.id == DEFAULT_PLACEHOLDER_ID && prev.peerCertFingerprint.isBlank()) ||
              (prev.width == LEGACY_HARDCODED_WIDTH &&
                prev.height == LEGACY_HARDCODED_HEIGHT &&
                nativeResolution != (LEGACY_HARDCODED_WIDTH to LEGACY_HARDCODED_HEIGHT))) -> nativeResolution
          else -> prev.width to prev.height
        }
        val preservedDirectHost = prev.host.takeUnless {
          ConnectionProfile.isDirectTargetMirroringTunnelServer(it, srv, paired.serverPort) ||
            ConnectionProfile.isDirectTargetMirroringTunnelServer(it, prev.tunnelServer, prev.tunnelPort)
        }.orEmpty()
        val next = prev.copy(
          name = if (keepCustomName) prev.name else paired.hostName.ifBlank { prev.name.ifBlank { defaultHostName } },
          host = preservedDirectHost,
          port = if (paired.targetPort > 0) paired.targetPort else prev.port,
          hostOs = resolvedHostOs,
          hostHeadless = paired.headless || prev.hostHeadless,
          hostScreenWidth = effSW,
          hostScreenHeight = effSH,
          androidResolutionMode = effAndroidMode,
          sessionProtocol = if (isStreamOnly || (prev.id == DEFAULT_PLACEHOLDER_ID && prev.peerCertFingerprint.isBlank())) {
            SessionProtocol.DIRECT_STREAM
          } else {
            prev.sessionProtocol
          },
          width = resolvedW,
          height = resolvedH,
          transportMode = if (prev.transportMode == TransportMode.DIRECT_TCP) TransportMode.P2P_FIRST else prev.transportMode,
          tunnelServer = mergedSrvString.ifBlank { prev.tunnelServer },
          tunnelPort = paired.serverPort.coerceIn(1, 65535),
          tunnelRoom = paired.room,
          tunnelToken = paired.token,
          tunnelServerToken = if (pairedEntries.isNotEmpty()) uniformServerToken else prev.tunnelServerToken,
          relayServers = if (pairedEntries.isNotEmpty()) pairedEntries else prev.relayServers,
          peerCertFingerprint = hostFp,
          // A room/server match is enough for migration, not microphone consent.
          redirectMicrophone = prev.redirectMicrophone && hostFp.length == 64,
          peerClientFingerprint = nextPeerCliFp,
          peerPairedAtMs = nextPeerPairedAtMs,
          wallpaperHash = paired.wallpaperHash.ifBlank { prev.wallpaperHash },
          hostVideoEncoders = if (paired.videoEncoders?.detected == true) paired.videoEncoders else prev.hostVideoEncoders,
          useVirtualDisplay = if (isAndroidOs) false else prev.useVirtualDisplay,
          privacyScreen = if (isAndroidOs) false else prev.privacyScreen,
          autoUnlockWindows = if (isAndroidOs) false else prev.autoUnlockWindows,
          lockOnDisconnect = if (isAndroidOs) false else prev.lockOnDisconnect,
          androidKeepUnlocked = if (isAndroidOs && !switchedToAndroid) prev.androidKeepUnlocked else false,
          androidDimScreen = if (isAndroidOs && !switchedToAndroid) prev.androidDimScreen else false,
          overlayHintIps = mergeOverlayHintIps(paired.overlayIps, prev.overlayHintIps),
          touchInputMode = if (isAndroidOs && prev.peerCertFingerprint.isBlank()) TouchInputMode.DIRECT_TOUCH else prev.touchInputMode,
        ).retainRdpMicrophoneFrom(prev)
        return existing.mapIndexed { idx, p -> if (idx == matchIdx) next else p }
      }

      val isCreatedMacOs = pairedHostOs == "darwin"
      val isCreatedLinux = pairedHostOs == "linux"
      val isCreatedAndroid = pairedHostOs == "android"
      val createdDefaultName = when {
        isCreatedMacOs -> "Mac 主机"
        isCreatedLinux -> "Linux 主机"
        isCreatedAndroid -> "Android 设备"
        else -> "Windows 主机"
      }
      val created = ConnectionProfile(
        name = paired.hostName.ifBlank { createdDefaultName },
        host = "",
        port = if (paired.targetPort > 0) paired.targetPort else 3389,
        hostOs = pairedHostOs,
        hostHeadless = paired.headless,
        hostScreenWidth = paired.screenWidth.coerceAtLeast(0),
        hostScreenHeight = paired.screenHeight.coerceAtLeast(0),
        androidResolutionMode = AndroidResolutionPolicy.MODE_AUTO,
        sessionProtocol = SessionProtocol.DIRECT_STREAM,
        width = if (isCreatedAndroid) 0 else (nativeResolution?.first ?: DeviceDisplayResolver.FALLBACK_WIDTH),
        height = if (isCreatedAndroid) 0 else (nativeResolution?.second ?: DeviceDisplayResolver.FALLBACK_HEIGHT),
        transportMode = TransportMode.P2P_FIRST,
        tunnelServer = mergedSrvString,
        tunnelPort = paired.serverPort.coerceIn(1, 65535),
        tunnelRoom = paired.room,
        tunnelToken = paired.token,
        tunnelServerToken = uniformServerToken,
        relayServers = pairedEntries,
        peerCertFingerprint = hostFp,
        peerClientFingerprint = peerCliFp.orEmpty(),
        peerPairedAtMs = paired.pairedAtMs.coerceAtLeast(0L),
        wallpaperHash = paired.wallpaperHash,
        hostVideoEncoders = paired.videoEncoders?.takeIf { it.detected } ?: HostVideoEncoderCapabilities(),
        useVirtualDisplay = !isCreatedAndroid,
        privacyScreen = !isCreatedMacOs && !isCreatedAndroid,
        autoUnlockWindows = false,
        lockOnDisconnect = false,
        overlayHintIps = normalizeOverlayHintIps(paired.overlayIps),
        touchInputMode = if (isCreatedAndroid) TouchInputMode.DIRECT_TOUCH else TouchInputMode.FULLSCREEN_TOUCHPAD,
      )
      return existing + created
    }
  }

  private fun encodeHostVideoEncoders(caps: HostVideoEncoderCapabilities): JSONObject =
    JSONObject().apply {
      put("supported", caps.supported)
      put("detected", caps.detected)
      put("cpuAvailable", caps.cpuAvailable)
      put(
        "hardwareEncoders",
        JSONArray().apply {
          caps.hardwareEncoders.forEach { hw ->
            put(
              JSONObject().apply {
                put("id", normalizeVideoEncoderPreference(hw.id))
                put("vendor", hw.vendor)
                put("adapterName", hw.adapterName)
                put("encoderName", hw.encoderName)
                put("supportsHevc", hw.supportsHevc)
                put("supportsH264", hw.supportsH264)
              },
            )
          }
        },
      )
    }

  private fun decodeHostVideoEncoders(obj: JSONObject?): HostVideoEncoderCapabilities {
    if (obj == null) return HostVideoEncoderCapabilities()
    val detected = obj.optBoolean("detected", false)
    val supported = obj.optBoolean("supported", false)
    val cpuAvailable = obj.optBoolean("cpuAvailable", true)
    val rawArr = obj.optJSONArray("hardwareEncoders")
    val hwList = buildList {
      if (rawArr != null) {
        val seen = hashSetOf<String>()
        for (i in 0 until rawArr.length()) {
          val item = rawArr.optJSONObject(i) ?: continue
          val vendorRaw = item.optString("vendor", "").trim().lowercase()
          val id = normalizeVideoEncoderPreference(item.optString("id", "").ifBlank { if (vendorRaw.isNotEmpty()) "gpu:$vendorRaw" else "" })
          if (!id.startsWith("gpu:") || !seen.add(id)) continue
          add(
            HostVideoEncoderInfo(
              id = id,
              vendor = id.removePrefix("gpu:"),
              adapterName = item.optString("adapterName", "").trim(),
              encoderName = item.optString("encoderName", "").trim(),
              supportsHevc = item.optBoolean("supportsHevc", true),
              supportsH264 = item.optBoolean("supportsH264", true),
            ),
          )
        }
      }
    }
    return HostVideoEncoderCapabilities(
      supported = supported,
      detected = detected,
      cpuAvailable = cpuAvailable,
      hardwareEncoders = hwList,
    )
  }
}
