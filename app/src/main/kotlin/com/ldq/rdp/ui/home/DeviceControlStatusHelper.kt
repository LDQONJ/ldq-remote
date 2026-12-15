package com.ldq.rdp.ui.home

import com.ldq.rdp.host.AndroidHostUiState
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.SessionProtocol
import com.ldq.rdp.model.TransportMode
import com.ldq.rdp.rdp.ConnectionStats
import com.ldq.rdp.rdp.RdpSessionState
import com.ldq.rdp.rdp.resolveHudTransportModeLabel
import com.ldq.rdp.tunnel.RemoteControllerInfo
import java.util.Locale

internal enum class ActiveSessionTone {
  SUCCESS,
  WARNING,
  DANGER,
}

internal data class ActiveSessionStatusBadge(
  val label: String,
  val tone: ActiveSessionTone,
)

internal fun shouldShowLocalControlledHomeCard(hostState: AndroidHostUiState): Boolean =
  hostState.controllers.isNotEmpty() ||
    hostState.streaming ||
    hostState.awaitingConsentFrom.isNotBlank()

internal fun hasHostSettingsAttention(hostState: AndroidHostUiState): Boolean =
  hostState.autoDegradedFromControl ||
    hostState.accessibilityNeedsRestart ||
    hostState.lastError.isNotBlank()

private fun resolveIpFamilySuffix(stats: ConnectionStats): String {
  val fam = stats.activeFamily.trim().lowercase(Locale.US)
  if (fam == "v6" || fam == "ipv6" || fam == "6") return "v6"
  if (fam == "v4" || fam == "ipv4" || fam == "4") return "v4"
  val route = stats.activeRoute.trim().lowercase(Locale.US)
  return when {
    route.endsWith("v6") -> "v6"
    route.endsWith("v4") -> "v4"
    else -> ""
  }
}

internal fun formatActiveRemoteProtocolTransportTag(
  profile: ConnectionProfile,
  stats: ConnectionStats?,
): String {
  val proto = if (profile.sessionProtocol == SessionProtocol.DIRECT_STREAM) "串流" else "RDP"
  if (profile.transportMode == TransportMode.DIRECT_TCP) {
    return "$proto · 直连"
  }
  if (stats == null) {
    val fallbackTransport = when (profile.transportMode) {
      TransportMode.RELAY_ONLY -> "中继"
      TransportMode.DIRECT_TCP -> "直连"
      else -> "P2P"
    }
    return "$proto · $fallbackTransport"
  }
  val baseTransport = when (resolveHudTransportModeLabel(profile, stats)) {
    "Relay (Auto)" -> "自动中继"
    "Relay" -> "中继"
    "vLAN" -> "vLAN"
    "LAN" -> "LAN"
    else -> "P2P"
  }
  val familySuffix = if (baseTransport == "P2P" || baseTransport == "LAN" || baseTransport == "vLAN") {
    resolveIpFamilySuffix(stats)
  } else {
    ""
  }
  val transportText = if (familySuffix.isNotEmpty()) "$baseTransport $familySuffix" else baseTransport
  return "$proto · $transportText"
}

internal fun resolveActiveRemoteLatencyBadge(
  profile: ConnectionProfile,
  stats: ConnectionStats?,
  sessionState: RdpSessionState?,
): ActiveSessionStatusBadge = when {
  sessionState is RdpSessionState.HostUpdating ->
    ActiveSessionStatusBadge("更新中 ${sessionState.waitSeconds}s", ActiveSessionTone.WARNING)
  sessionState is RdpSessionState.Error ->
    ActiveSessionStatusBadge("连接中断", ActiveSessionTone.DANGER)
  sessionState is RdpSessionState.Disconnected ->
    ActiveSessionStatusBadge("已断开", ActiveSessionTone.DANGER)
  sessionState is RdpSessionState.Connecting ->
    ActiveSessionStatusBadge(if (sessionState.isReconnecting) "重连中" else "连接中", ActiveSessionTone.WARNING)
  profile.transportMode == TransportMode.DIRECT_TCP ->
    if (stats != null && stats.rttMs >= 0.0) {
      ActiveSessionStatusBadge(
        String.format(Locale.US, "%.1f ms", stats.rttMs),
        if (stats.isRttHigh()) ActiveSessionTone.WARNING else ActiveSessionTone.SUCCESS,
      )
    } else {
      ActiveSessionStatusBadge("直连", ActiveSessionTone.SUCCESS)
    }
  stats != null && stats.rttMs >= 0.0 ->
    ActiveSessionStatusBadge(
      String.format(Locale.US, "%.1f ms", stats.rttMs),
      if (stats.isRttHigh()) ActiveSessionTone.WARNING else ActiveSessionTone.SUCCESS,
    )
  else -> ActiveSessionStatusBadge("探测中", ActiveSessionTone.SUCCESS)
}

internal fun resolveActiveRemoteNotice(sessionState: RdpSessionState?): ActiveSessionStatusBadge? = when (sessionState) {
  is RdpSessionState.Connecting -> if (sessionState.isReconnecting) {
    ActiveSessionStatusBadge(
      sessionState.detail.ifBlank { "网络波动，正在尝试重连…" },
      ActiveSessionTone.WARNING,
    )
  } else {
    null
  }
  is RdpSessionState.HostUpdating -> ActiveSessionStatusBadge(
    "${sessionState.detail} (${sessionState.waitSeconds}s)",
    ActiveSessionTone.WARNING,
  )
  is RdpSessionState.Error -> ActiveSessionStatusBadge(
    sessionState.message.ifBlank { "远控连接异常" },
    ActiveSessionTone.DANGER,
  )
  is RdpSessionState.Disconnected -> ActiveSessionStatusBadge(
    sessionState.reason?.takeIf { it.isNotBlank() } ?: "远控会话已断开",
    ActiveSessionTone.DANGER,
  )
  else -> null
}

internal fun normalizeFingerprintHex(fp: String): String = buildString(fp.length) {
  for (ch in fp) {
    val low = ch.lowercaseChar()
    if (low in '0'..'9' || low in 'a'..'f') {
      append(low)
    }
  }
}

internal fun isControllerSelf(ctrl: RemoteControllerInfo, localFingerprint: String): Boolean {
  val ctrlHex = normalizeFingerprintHex(ctrl.clientFp)
  val localHex = normalizeFingerprintHex(localFingerprint)
  if (ctrlHex.length < 8 || localHex.length < 8) return false
  return localHex.startsWith(ctrlHex) || ctrlHex.startsWith(localHex)
}

internal fun findExternalControllers(
  controllers: List<RemoteControllerInfo>,
  localFingerprint: String,
): List<RemoteControllerInfo> = controllers.filterNot { isControllerSelf(it, localFingerprint) }

internal fun filterCachedExternalControllers(
  controllers: List<RemoteControllerInfo>,
  localFingerprint: String,
): List<RemoteControllerInfo> {
  if (controllers.isEmpty() || normalizeFingerprintHex(localFingerprint).length < 8) {
    return emptyList()
  }
  return findExternalControllers(controllers, localFingerprint)
}

internal fun visibleControllersForHost(
  controllers: List<RemoteControllerInfo>,
  localFingerprint: String,
  hasActiveSessionForHost: Boolean,
): List<RemoteControllerInfo> {
  if (controllers.isEmpty()) return emptyList()
  if (hasActiveSessionForHost) return controllers
  if (normalizeFingerprintHex(localFingerprint).length < 8) return controllers
  return findExternalControllers(controllers, localFingerprint)
}

internal fun formatDeviceControlledBadge(
  controllers: List<RemoteControllerInfo>,
  localFingerprint: String,
): String {
  if (controllers.isEmpty()) return ""
  val allSelf = localFingerprint.isNotBlank() && controllers.all { isControllerSelf(it, localFingerprint) }
  return if (allSelf) "本机远控中" else "${controllers.size}"
}

internal fun formatControllerElapsed(
  startedAtMs: Long,
  nowMs: Long = System.currentTimeMillis(),
): String {
  if (startedAtMs <= 0L) return "00:00:00"
  val totalSec = ((nowMs - startedAtMs) / 1000L).coerceAtLeast(0L)
  val hours = totalSec / 3600L
  val mins = (totalSec % 3600L) / 60L
  val secs = totalSec % 60L
  return String.format(Locale.US, "%02d:%02d:%02d", hours, mins, secs)
}

internal fun formatControllerProtocolLabel(protocol: String): String = when (protocol.trim().lowercase(Locale.US)) {
  "rdp" -> "RDP"
  "stream" -> "串流"
  else -> "远程控制"
}

internal fun isControllerPc(ctrl: RemoteControllerInfo): Boolean {
  val t = ctrl.deviceType.trim().lowercase(Locale.US)
  return t == "pc" || t == "desktop" || t == "windows" || t == "laptop" || t == "computer" || t == "mac"
}

internal fun formatTakeoverConfirmMessage(externalControllers: List<RemoteControllerInfo>): String {
  if (externalControllers.isEmpty()) {
    return "继续进入将接管该设备并断开当前控制端连接。"
  }
  if (externalControllers.size == 1) {
    val c = externalControllers.first()
    val name = c.deviceName.trim().ifBlank { "其他设备" }
    val proto = formatControllerProtocolLabel(c.protocol)
    return "当前正由 $name 远控（$proto），继续进入将接管该设备并断开对方连接。"
  }
  val names = externalControllers.joinToString("、") { it.deviceName.trim().ifBlank { "未知设备" } }
  return "当前有 ${externalControllers.size} 台设备（$names）正在远控此设备，继续进入将接管并断开对方连接。"
}
