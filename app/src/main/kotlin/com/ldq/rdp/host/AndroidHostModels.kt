package com.ldq.rdp.host

import android.content.Context
import android.graphics.Bitmap
import android.graphics.Color
import android.os.Build
import com.google.zxing.BarcodeFormat
import com.google.zxing.EncodeHintType
import com.google.zxing.qrcode.QRCodeWriter
import com.google.zxing.qrcode.decoder.ErrorCorrectionLevel
import com.ldq.rdp.model.AndroidDeviceNameResolver
import com.ldq.rdp.model.AndroidResolutionPolicy
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.tunnel.HostPairingStatus
import com.ldq.rdp.tunnel.HostProbeStatus
import com.ldq.rdp.tunnel.HostTrustedClient
import com.ldq.rdp.tunnel.RemoteControllerInfo
import kotlin.math.max
import kotlin.math.min
import kotlin.math.roundToInt

/**
 * Dual-mode Android host strategy:
 * - [REMOTE_CONTROL]: MediaProjection + Accessibility gesture/action injection (Scheme 1).
 * - [VIEW_AND_GUIDE]: MediaProjection + floating guide cursor/ripple overlay only (Scheme 3).
 */
enum class AndroidHostMode(val wireValue: String, val label: String) {
  REMOTE_CONTROL("remote_control", "远程控制"),
  VIEW_AND_GUIDE("view_and_guide", "仅共享"),
  ;

  companion object {
    fun fromWire(raw: String?): AndroidHostMode =
      entries.firstOrNull { it.wireValue.equals(raw?.trim(), ignoreCase = true) } ?: REMOTE_CONTROL
  }
}

data class AndroidHostSettings(
  val deviceName: String = defaultAndroidHostDeviceName(),
  val mode: AndroidHostMode = AndroidHostMode.REMOTE_CONTROL,
  val relayPoolIds: List<String> = emptyList(),
  val audioEnabled: Boolean = true,
  val keepStandby: Boolean = true,
  val standbyWhenUnlocked: Boolean = true,
  val standbyExplicitlyEnabled: Boolean = false,
  val requireAuthBeforeProjection: Boolean = false,
  val resolutionMode: String = AndroidResolutionPolicy.MODE_NATIVE,
  val maxLongEdge: Int = 3840,
  val maxFps: Int = 60,
)

data class AndroidHostUiState(
  val running: Boolean = false,
  val starting: Boolean = false,
  val streaming: Boolean = false,
  val standbyActive: Boolean = false,
  val standbyPausedLocked: Boolean = false,
  val standbyLockedWithActiveConnections: Boolean = false,
  val hasMediaProjection: Boolean = false,
  val activeServiceConnCount: Int = 0,
  val awaitingConsentFrom: String = "",
  val configuredMode: AndroidHostMode = AndroidHostMode.REMOTE_CONTROL,
  val effectiveMode: AndroidHostMode = AndroidHostMode.REMOTE_CONTROL,
  val autoDegradedFromControl: Boolean = false,
  val accessibilityReady: Boolean = false,
  val accessibilitySettingEnabled: Boolean = false,
  val batteryOptimizationIgnored: Boolean = true,
  val imeEnabled: Boolean = false,
  val imeSelected: Boolean = false,
  val overlayReady: Boolean = false,
  val notificationsEnabled: Boolean = true,
  val writeSettingsGranted: Boolean = false,
  val storageAllFilesGranted: Boolean = false,
  val audioPermissionGranted: Boolean = false,
  val audioCapturing: Boolean = false,
  val videoCodecLabel: String = "",
  val streamWidth: Int = 0,
  val streamHeight: Int = 0,
  val streamFps: Int = 0,
  val room: String = "",
  val hostName: String = "",
  val fingerprint: String = "",
  val hostToken: String = "",
  val localPort: Int = 0,
  val localPort6: Int = 0,
  val lanPairPort: Int = 0,
  val pairing: HostPairingStatus? = null,
  val controllers: List<RemoteControllerInfo> = emptyList(),
  val trustedClients: List<HostTrustedClient> = emptyList(),
  val lastError: String = "",
) {
  val accessibilityNeedsRestart: Boolean
    get() = accessibilitySettingEnabled && !accessibilityReady
}

fun defaultAndroidHostDeviceName(context: Context? = null): String =
  if (context != null) {
    AndroidDeviceNameResolver.resolve(context)
  } else {
    AndroidDeviceNameResolver.cachedOrFallback()
  }.take(AndroidDeviceNameResolver.MAX_DEVICE_NAME_LEN)

object AndroidHostPreferences {
  private const val PREFS_NAME = "ldq_android_host_prefs"
  private const val KEY_DEVICE_NAME = "device_name"
  private const val KEY_DEVICE_NAME_CUSTOM = "device_name_custom"
  private const val KEY_MODE = "mode"
  private const val KEY_RELAY_POOL_IDS = "relay_pool_ids"
  private const val KEY_AUDIO_ENABLED = "audio_enabled"
  private const val KEY_KEEP_STANDBY = "keep_standby"
  private const val KEY_STANDBY_WHEN_UNLOCKED = "standby_when_unlocked"
  private const val KEY_STANDBY_EXPLICIT = "standby_explicitly_enabled"
  private const val KEY_REQUIRE_AUTH_BEFORE_PROJECTION = "require_auth_before_projection"
  private const val KEY_RESOLUTION_MODE = "resolution_mode"
  private const val KEY_MAX_LONG_EDGE = "max_long_edge"
  private const val KEY_MAX_FPS = "max_fps"
  private const val KEY_LAST_NON_LDQ_IME_ID = "last_non_ldq_ime_id"
  private const val KEY_HOST_RELAY_USER_MODIFIED = "host_relay_user_modified"
  private const val KEY_NOTIFICATION_AUTO_PROMPTED = "notification_auto_prompted"

  fun hasPromptedNotificationPermission(context: Context): Boolean {
    val prefs = context.applicationContext.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
    return prefs.getBoolean(KEY_NOTIFICATION_AUTO_PROMPTED, false)
  }

  fun markNotificationPermissionPrompted(context: Context, prompted: Boolean = true) {
    val prefs = context.applicationContext.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
    if (prefs.getBoolean(KEY_NOTIFICATION_AUTO_PROMPTED, false) != prompted) {
      prefs.edit().putBoolean(KEY_NOTIFICATION_AUTO_PROMPTED, prompted).apply()
    }
  }

  fun isHostRelayUserModified(context: Context): Boolean {
    val prefs = context.applicationContext.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
    return prefs.getBoolean(KEY_HOST_RELAY_USER_MODIFIED, false)
  }

  fun markHostRelayUserModified(context: Context, modified: Boolean = true) {
    val prefs = context.applicationContext.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
    if (prefs.getBoolean(KEY_HOST_RELAY_USER_MODIFIED, false) != modified) {
      prefs.edit().putBoolean(KEY_HOST_RELAY_USER_MODIFIED, modified).apply()
    }
  }

  fun loadLastNonLdqImeId(context: Context): String? {
    val prefs = context.applicationContext.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
    return prefs.getString(KEY_LAST_NON_LDQ_IME_ID, null)?.trim()?.takeIf { it.isNotEmpty() }
  }

  fun saveLastNonLdqImeId(context: Context, imeId: String) {
    val clean = imeId.trim()
    if (clean.isEmpty()) return
    val prefs = context.applicationContext.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
    if (prefs.getString(KEY_LAST_NON_LDQ_IME_ID, null) != clean) {
      prefs.edit().putString(KEY_LAST_NON_LDQ_IME_ID, clean).apply()
    }
  }

  internal fun resolveLoadedDeviceName(
    savedRaw: String?,
    explicitCustomFlag: Boolean?,
    resolvedDefault: String,
    rawModel: String,
    rawDevice: String = "",
    rawBrand: String = "",
    rawManufacturer: String = "",
  ): String {
    val cleanSaved = AndroidDeviceNameResolver.cleanDeviceDisplayName(savedRaw)
    if (cleanSaved.isEmpty()) return resolvedDefault
    if (explicitCustomFlag == true) return cleanSaved
    if (explicitCustomFlag == false) return resolvedDefault
    // Legacy migration: entries written before KEY_DEVICE_NAME_CUSTOM existed were often just Build.MODEL.
    return if (
      AndroidDeviceNameResolver.looksLikeInternalModelCode(
        candidate = cleanSaved,
        rawModel = rawModel,
        rawDevice = rawDevice,
        brand = rawBrand,
        manufacturer = rawManufacturer,
      )
    ) {
      resolvedDefault
    } else {
      cleanSaved
    }
  }

  internal fun resolveSavedDeviceName(
    rawInput: String,
    resolvedDefault: String,
  ): Pair<String, Boolean> {
    val trimmed = AndroidDeviceNameResolver.cleanDeviceDisplayName(rawInput)
    if (trimmed.isEmpty() || trimmed == resolvedDefault || trimmed == AndroidDeviceNameResolver.FALLBACK_DEVICE_NAME) {
      return resolvedDefault to false
    }
    return trimmed to true
  }

  fun load(context: Context): AndroidHostSettings {
    val appCtx = context.applicationContext
    val prefs = appCtx.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
    val rawIds = prefs.getString(KEY_RELAY_POOL_IDS, "").orEmpty()
    val ids = rawIds.split(',').map { it.trim() }.filter { it.isNotEmpty() }.distinct()
    val resolvedDefault = defaultAndroidHostDeviceName(appCtx)
    val rawSavedName = prefs.getString(KEY_DEVICE_NAME, null)
    val explicitCustom = if (prefs.contains(KEY_DEVICE_NAME_CUSTOM)) {
      prefs.getBoolean(KEY_DEVICE_NAME_CUSTOM, false)
    } else {
      null
    }
    val devName = resolveLoadedDeviceName(
      savedRaw = rawSavedName,
      explicitCustomFlag = explicitCustom,
      resolvedDefault = resolvedDefault,
      rawModel = runCatching { Build.MODEL }.getOrNull().orEmpty(),
      rawDevice = runCatching { Build.DEVICE }.getOrNull().orEmpty(),
      rawBrand = runCatching { Build.BRAND }.getOrNull().orEmpty(),
      rawManufacturer = runCatching { Build.MANUFACTURER }.getOrNull().orEmpty(),
    )
    if (explicitCustom == null && rawSavedName != null && devName == resolvedDefault) {
      prefs.edit()
        .putString(KEY_DEVICE_NAME, devName)
        .putBoolean(KEY_DEVICE_NAME_CUSTOM, false)
        .apply()
    }
    val hasExplicitMode = prefs.contains(KEY_RESOLUTION_MODE)
    val legacyEdge = if (prefs.contains(KEY_MAX_LONG_EDGE)) {
      prefs.getInt(KEY_MAX_LONG_EDGE, 0).coerceIn(0, 3840)
    } else {
      0
    }
    val mode = if (hasExplicitMode) {
      AndroidResolutionPolicy.normalizeHostCeilingMode(prefs.getString(KEY_RESOLUTION_MODE, null))
    } else if (legacyEdge in 720..2560) {
      when {
        legacyEdge <= 1280 -> AndroidResolutionPolicy.MODE_1280
        legacyEdge <= 1920 -> AndroidResolutionPolicy.MODE_1920
        else -> AndroidResolutionPolicy.MODE_2560
      }
    } else {
      AndroidResolutionPolicy.MODE_NATIVE
    }
    return AndroidHostSettings(
      deviceName = devName,
      mode = AndroidHostMode.fromWire(prefs.getString(KEY_MODE, null)),
      relayPoolIds = ids,
      audioEnabled = prefs.getBoolean(KEY_AUDIO_ENABLED, true),
      keepStandby = prefs.getBoolean(KEY_KEEP_STANDBY, true),
      standbyWhenUnlocked = prefs.getBoolean(KEY_STANDBY_WHEN_UNLOCKED, true),
      standbyExplicitlyEnabled = prefs.getBoolean(KEY_STANDBY_EXPLICIT, false),
      requireAuthBeforeProjection = prefs.getBoolean(KEY_REQUIRE_AUTH_BEFORE_PROJECTION, false),
      resolutionMode = mode,
      maxLongEdge = AndroidResolutionPolicy.longEdgeCapForMode(mode).takeIf { it in 720..3840 }
        ?: if (mode == AndroidResolutionPolicy.MODE_NATIVE) 3840 else legacyEdge,
      maxFps = prefs.getInt(KEY_MAX_FPS, 60).coerceIn(15, 60),
    )
  }

  fun save(context: Context, settings: AndroidHostSettings) {
    val appCtx = context.applicationContext
    val prefs = appCtx.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
    val (cleanName, isCustom) = resolveSavedDeviceName(
      rawInput = settings.deviceName,
      resolvedDefault = defaultAndroidHostDeviceName(appCtx),
    )
    val normMode = AndroidResolutionPolicy.normalizeHostCeilingMode(settings.resolutionMode)
    val capEdge = when (normMode) {
      AndroidResolutionPolicy.MODE_1280 -> 1280
      AndroidResolutionPolicy.MODE_1920 -> 1920
      AndroidResolutionPolicy.MODE_2560 -> 2560
      AndroidResolutionPolicy.MODE_NATIVE -> 3840
      else -> 0
    }
    prefs.edit()
      .putString(KEY_DEVICE_NAME, cleanName)
      .putBoolean(KEY_DEVICE_NAME_CUSTOM, isCustom)
      .putString(KEY_MODE, settings.mode.wireValue)
      .putString(KEY_RELAY_POOL_IDS, settings.relayPoolIds.map { it.trim() }.filter { it.isNotEmpty() }.distinct().joinToString(","))
      .putBoolean(KEY_AUDIO_ENABLED, settings.audioEnabled)
      .putBoolean(KEY_KEEP_STANDBY, settings.keepStandby)
      .putBoolean(KEY_STANDBY_WHEN_UNLOCKED, settings.standbyWhenUnlocked)
      .putBoolean(KEY_STANDBY_EXPLICIT, settings.standbyExplicitlyEnabled)
      .putBoolean(KEY_REQUIRE_AUTH_BEFORE_PROJECTION, settings.requireAuthBeforeProjection)
      .putString(KEY_RESOLUTION_MODE, normMode)
      .putInt(KEY_MAX_LONG_EDGE, capEdge)
      .putInt(KEY_MAX_FPS, settings.maxFps.coerceIn(15, 60))
      .apply()
  }

  fun hasTrustedClientsOnDisk(context: Context): Boolean {
    val file = java.io.File(context.applicationContext.filesDir, "ldq-host/authorized_clients.json")
    if (!file.isFile) return false
    val raw = runCatching { file.readText() }.getOrNull()?.trim().orEmpty()
    if (raw.isEmpty() || raw == "[]") return false
    return runCatching {
      org.json.JSONArray(raw).length() > 0
    }.getOrDefault(false)
  }
}

/**
 * Pure stream dimension calculation preserving physical orientation and aspect ratio,
 * aligned to hardware-encoder-friendly multiples of 16 (or at least even bounds).
 */
fun computeHostStreamDimensions(
  displayWidth: Int,
  displayHeight: Int,
  maxLongEdge: Int,
  clientRequestedWidth: Int = 0,
  clientRequestedHeight: Int = 0,
): Pair<Int, Int> = AndroidResolutionPolicy.computeHostTargetDimensions(
  displayWidth = displayWidth,
  displayHeight = displayHeight,
  hostResolutionMode = AndroidResolutionPolicy.MODE_AUTO,
  hostLegacyMaxLongEdge = maxLongEdge.coerceIn(480, 3840),
  clientRequestedWidth = clientRequestedWidth,
  clientRequestedHeight = clientRequestedHeight,
  clientWireMode = AndroidResolutionPolicy.WIRE_NONE,
)

fun computeHostInitialBitrateBps(
  streamWidth: Int,
  streamHeight: Int,
  requestedMbps: Int,
): Long {
  val px = streamWidth.coerceAtLeast(256).toLong() * streamHeight.coerceAtLeast(256).toLong()
  val startupCeiling = when {
    px <= 1_000_000L -> 3_500_000L
    px <= 2_200_000L -> 6_000_000L
    else -> 9_000_000L
  }
  val reqBps = requestedMbps.coerceIn(1, 35).toLong() * 1_000_000L
  return min(reqBps, startupCeiling).coerceAtLeast(400_000L)
}

fun computeEffectiveEncoderBitrateBps(
  capBps: Long,
  paceMs: Int,
  userMaxMbps: Int,
  streamWidth: Int,
  streamHeight: Int,
): Long {
  val px = streamWidth.coerceAtLeast(256).toLong() * streamHeight.coerceAtLeast(256).toLong()
  val dynamicCeiling = when {
    px <= 1_000_000L -> 5_000_000L
    px <= 2_200_000L -> 9_000_000L
    else -> 15_000_000L
  }
  val maxAllowed = min(userMaxMbps.coerceIn(1, 35).toLong() * 1_000_000L, dynamicCeiling)
  val base = capBps.coerceIn(400_000L, maxAllowed)
  val paced = when {
    paceMs >= 24 -> (base * 78L) / 100L
    paceMs >= 10 -> (base * 88L) / 100L
    else -> base
  }
  return paced.coerceAtLeast(400_000L)
}

data class HostEncoderQpBounds(
  val iMin: Int,
  val iMax: Int,
  val pMin: Int,
  val pMax: Int,
)

fun computeHostEncoderQpBounds(isHevc: Boolean): HostEncoderQpBounds =
  if (isHevc) {
    HostEncoderQpBounds(iMin = 28, iMax = 44, pMin = 24, pMax = 46)
  } else {
    HostEncoderQpBounds(iMin = 26, iMax = 44, pMin = 22, pMax = 46)
  }

fun computeFpsCompensatedBitrateBps(
  targetBps: Long,
  configuredFps: Int,
  observedFps: Int,
): Long {
  val safeTarget = targetBps.coerceAtLeast(400_000L)
  val cfgFps = configuredFps.coerceIn(15, 120)
  if (observedFps > (cfgFps * 115) / 100) {
    return ((safeTarget * cfgFps.toLong()) / observedFps.toLong()).coerceAtLeast(400_000L)
  }
  return safeTarget
}

data class PackedVideoFrame(
  val isIdr: Boolean,
  val isHevc: Boolean,
  val ptsUs: Long,
  val seq: Long,
  val bitstream: ByteArray,
)

/**
 * Stateful Annex-B frame packer for Android [android.media.MediaCodec] outputs.
 *
 * Ensures decoders that do not consume out-of-band CSD (like LDQ's DirectStream clients)
 * receive SPS/PPS/VPS prepended to every IDR keyframe, drops pre-IDR P-frames, and assigns
 * strictly gap-free sequence numbers.
 */
class VideoBitstreamPacker(
  private val isHevc: Boolean,
) {
  private var cachedCsd: ByteArray = ByteArray(0)
  private var sentFirstIdr: Boolean = false
  private var nextSeq: Long = 1L

  @Synchronized
  fun reset() {
    cachedCsd = ByteArray(0)
    sentFirstIdr = false
    nextSeq = 1L
  }

  @Synchronized
  fun processOutputBuffer(
    data: ByteArray,
    isCodecConfig: Boolean,
    isKeyFrame: Boolean,
    ptsUs: Long,
  ): PackedVideoFrame? {
    if (isCodecConfig) {
      if (data.isNotEmpty()) {
        cachedCsd = data.copyOf()
      }
      return null
    }
    if (data.isEmpty()) {
      return null
    }
    if (!isKeyFrame && !sentFirstIdr) {
      return null
    }

    val payload = if (isKeyFrame && cachedCsd.isNotEmpty() && !startsWithBytes(data, cachedCsd)) {
      ByteArray(cachedCsd.size + data.size).also { combined ->
        System.arraycopy(cachedCsd, 0, combined, 0, cachedCsd.size)
        System.arraycopy(data, 0, combined, cachedCsd.size, data.size)
      }
    } else {
      data.copyOf()
    }

    if (isKeyFrame) {
      sentFirstIdr = true
    }
    val seq = nextSeq++
    return PackedVideoFrame(
      isIdr = isKeyFrame,
      isHevc = isHevc,
      ptsUs = ptsUs.coerceAtLeast(0L),
      seq = seq,
      bitstream = payload,
    )
  }

  companion object {
    internal fun startsWithBytes(haystack: ByteArray, prefix: ByteArray): Boolean {
      if (prefix.isEmpty() || haystack.size < prefix.size) return false
      for (i in prefix.indices) {
        if (haystack[i] != prefix[i]) return false
      }
      return true
    }
  }
}

object AndroidHostQrGenerator {
  data class QrPixelMatrix(
    val width: Int,
    val height: Int,
    val pixels: IntArray,
  )

  fun encodePixels(content: String, sizePx: Int = 512): QrPixelMatrix? {
    val clean = content.trim()
    if (clean.isEmpty()) return null
    val dim = sizePx.coerceIn(128, 1024)
    val hints = mapOf(
      EncodeHintType.CHARACTER_SET to "UTF-8",
      EncodeHintType.ERROR_CORRECTION to ErrorCorrectionLevel.M,
      EncodeHintType.MARGIN to 1,
    )
    val bitMatrix = runCatching {
      QRCodeWriter().encode(clean, BarcodeFormat.QR_CODE, dim, dim, hints)
    }.getOrNull() ?: return null

    val w = bitMatrix.width
    val h = bitMatrix.height
    val pixels = IntArray(w * h)
    for (y in 0 until h) {
      val rowOffset = y * w
      for (x in 0 until w) {
        pixels[rowOffset + x] = if (bitMatrix[x, y]) Color.BLACK else Color.WHITE
      }
    }
    return QrPixelMatrix(width = w, height = h, pixels = pixels)
  }

  fun generateBitmap(content: String, sizePx: Int = 512): Bitmap? {
    val matrix = encodePixels(content, sizePx) ?: return null
    return Bitmap.createBitmap(matrix.pixels, matrix.width, matrix.height, Bitmap.Config.ARGB_8888)
  }
}

data class AndroidHostTrustedRowModel(
  val client: HostTrustedClient,
  val activeControllers: List<RemoteControllerInfo> = emptyList(),
) {
  val isConnected: Boolean get() = activeControllers.isNotEmpty()
}

data class AndroidHostClientsViewModel(
  val trustedRows: List<AndroidHostTrustedRowModel> = emptyList(),
  val unmatchedControllers: List<RemoteControllerInfo> = emptyList(),
)

internal fun doesControllerMatchTrustedClient(
  controller: RemoteControllerInfo,
  trusted: HostTrustedClient,
): Boolean {
  val ctrlFp = controller.clientFp.trim()
  val trustFp = trusted.fingerprint.trim()
  if (ctrlFp.length < 6 || trustFp.length < 6) return false
  return trustFp.startsWith(ctrlFp, ignoreCase = true) ||
    ctrlFp.startsWith(trustFp, ignoreCase = true)
}

fun buildAndroidHostClientsViewModel(
  controllers: List<RemoteControllerInfo>,
  trustedClients: List<HostTrustedClient>,
): AndroidHostClientsViewModel {
  if (trustedClients.isEmpty()) {
    return AndroidHostClientsViewModel(
      trustedRows = emptyList(),
      unmatchedControllers = controllers,
    )
  }
  val matchedCtrlIds = HashSet<String>()
  val rows = trustedClients.map { trusted ->
    val matched = controllers.filter { ctrl ->
      val ok = doesControllerMatchTrustedClient(ctrl, trusted)
      if (ok) {
        matchedCtrlIds.add(ctrl.sessionId)
      }
      ok
    }
    AndroidHostTrustedRowModel(client = trusted, activeControllers = matched)
  }.sortedByDescending { it.isConnected }
  val unmatched = controllers.filterNot { it.sessionId in matchedCtrlIds }
  return AndroidHostClientsViewModel(trustedRows = rows, unmatchedControllers = unmatched)
}

data class AndroidHostPermissionSummary(
  val grantedCount: Int,
  val totalCount: Int,
  val missingCriticalCount: Int,
  val summaryLine: String,
  val shouldAutoExpand: Boolean,
)

fun summarizeAndroidHostPermissions(
  uiState: AndroidHostUiState,
  sdkInt: Int = Build.VERSION.SDK_INT,
): AndroidHostPermissionSummary {
  val hasAllFilesRow = sdkInt >= Build.VERSION_CODES.R
  val imeReady = uiState.imeSelected || uiState.imeEnabled
  val flags = buildList {
    add(uiState.accessibilityReady)
    add(uiState.overlayReady)
    add(uiState.notificationsEnabled)
    add(uiState.writeSettingsGranted)
    if (hasAllFilesRow) add(uiState.storageAllFilesGranted)
    add(imeReady)
  }
  val grantedCount = flags.count { it }
  val totalCount = flags.size
  val missingNames = buildList {
    if (!uiState.accessibilityReady) {
      add(if (uiState.accessibilityNeedsRestart) "无障碍已失效" else "无障碍")
    }
    if (!uiState.overlayReady) add("悬浮窗")
    if (!uiState.notificationsEnabled) add("通知权限")
    if (!uiState.writeSettingsGranted) add("亮度权限")
    if (hasAllFilesRow && !uiState.storageAllFilesGranted) add("文件访问")
    if (!imeReady) add("远程输入法")
  }
  val imeStatusText = when {
    uiState.imeSelected -> "输入法已激活"
    uiState.imeEnabled -> "输入法已启用"
    else -> "输入法未启用"
  }
  val summaryLine = if (missingNames.isEmpty()) {
    "核心权限已就绪 · $imeStatusText"
  } else {
    "待开启：${missingNames.joinToString("、")}"
  }
  val missingCriticalCount = listOf(
    !uiState.accessibilityReady && uiState.configuredMode == AndroidHostMode.REMOTE_CONTROL,
    !uiState.overlayReady,
    !uiState.notificationsEnabled,
  ).count { it }
  return AndroidHostPermissionSummary(
    grantedCount = grantedCount,
    totalCount = totalCount,
    missingCriticalCount = missingCriticalCount,
    summaryLine = summaryLine,
    shouldAutoExpand = missingCriticalCount > 0 || uiState.autoDegradedFromControl,
  )
}

data class UnifiedAndroidDeviceItem(
  val profile: ConnectionProfile,
  val probeStatus: HostProbeStatus?,
  val isLiveSession: Boolean,
  val matchedClient: HostTrustedClient? = null,
) {
  val peerControlDenied: Boolean
    get() = !isLiveSession && probeStatus?.online == true && probeStatus.controlDenied
}

data class UnifiedAndroidDevicesViewModel(
  val devices: List<UnifiedAndroidDeviceItem> = emptyList(),
  val legacyTrustedClients: List<HostTrustedClient> = emptyList(),
)

private fun normFp64OrEmpty(raw: String): String {
  val norm = raw.trim().filter { it in '0'..'9' || it in 'a'..'f' || it in 'A'..'F' }.uppercase()
  return if (norm.length == 64) norm else ""
}

fun buildUnifiedAndroidDevices(
  profiles: List<ConnectionProfile>,
  hostStatuses: Map<String, HostProbeStatus>,
  activeSessionProfileId: String?,
  hasActiveSession: Boolean,
  trustedClients: List<HostTrustedClient>,
  activeSessionProfileIds: Set<String> = emptySet(),
): UnifiedAndroidDevicesViewModel {
  val byFp = LinkedHashMap<String, HostTrustedClient>(trustedClients.size)
  val byPeerHostFp = LinkedHashMap<String, HostTrustedClient>(trustedClients.size)
  for (client in trustedClients) {
    val cfp = normFp64OrEmpty(client.fingerprint)
    if (cfp.isNotEmpty()) {
      byFp[cfp] = client
    }
    val phfp = normFp64OrEmpty(client.peerHostFingerprint)
    if (phfp.isNotEmpty() && !byPeerHostFp.containsKey(phfp)) {
      byPeerHostFp[phfp] = client
    }
  }

  val liveProfileIds = if (activeSessionProfileIds.isNotEmpty()) {
    activeSessionProfileIds
  } else if (hasActiveSession && !activeSessionProfileId.isNullOrBlank()) {
    setOf(activeSessionProfileId)
  } else {
    emptySet()
  }

  val matchedClientFps = HashSet<String>()
  val items = profiles.map { profile ->
    val pCli = normFp64OrEmpty(profile.peerClientFingerprint)
    val pHost = normFp64OrEmpty(profile.peerCertFingerprint)
    val matched = when {
      pCli.isNotEmpty() && byFp.containsKey(pCli) -> byFp[pCli]
      pHost.isNotEmpty() && byPeerHostFp.containsKey(pHost) -> byPeerHostFp[pHost]
      else -> null
    }
    if (matched != null) {
      val mfp = normFp64OrEmpty(matched.fingerprint)
      if (mfp.isNotEmpty()) {
        matchedClientFps.add(mfp)
      }
    }
    val isLive = profile.id in liveProfileIds
    UnifiedAndroidDeviceItem(
      profile = profile,
      probeStatus = hostStatuses[profile.id],
      isLiveSession = isLive,
      matchedClient = matched,
    )
  }
  val legacy = trustedClients.filter { client ->
    val fp = normFp64OrEmpty(client.fingerprint)
    fp.isEmpty() || !matchedClientFps.contains(fp)
  }
  return UnifiedAndroidDevicesViewModel(
    devices = items,
    legacyTrustedClients = legacy,
  )
}

fun filterUnmergedHostTrustedRows(
  trustedRows: List<AndroidHostTrustedRowModel>,
  profiles: List<ConnectionProfile>,
): List<AndroidHostTrustedRowModel> {
  if (trustedRows.isEmpty() || profiles.isEmpty()) return trustedRows
  val legacyFps = buildUnifiedAndroidDevices(
    profiles = profiles,
    hostStatuses = emptyMap(),
    activeSessionProfileId = null,
    hasActiveSession = false,
    trustedClients = trustedRows.map { it.client },
  ).legacyTrustedClients
    .mapNotNull { normFp64OrEmpty(it.fingerprint).takeIf { fp -> fp.isNotEmpty() } }
    .toHashSet()
  return trustedRows.filter { row ->
    val fp = normFp64OrEmpty(row.client.fingerprint)
    fp.isEmpty() || fp in legacyFps
  }
}
