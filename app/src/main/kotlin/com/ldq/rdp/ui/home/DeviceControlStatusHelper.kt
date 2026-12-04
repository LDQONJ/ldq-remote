package com.ldq.rdp.ui.home

import com.ldq.rdp.tunnel.RemoteControllerInfo
import java.util.Locale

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
    return "继续进入将接管该电脑并断开当前控制端连接。"
  }
  if (externalControllers.size == 1) {
    val c = externalControllers.first()
    val name = c.deviceName.trim().ifBlank { "其他设备" }
    val proto = formatControllerProtocolLabel(c.protocol)
    return "当前正由 $name 远控（$proto），继续进入将接管该电脑并断开对方连接。"
  }
  val names = externalControllers.joinToString("、") { it.deviceName.trim().ifBlank { "未知设备" } }
  return "当前有 ${externalControllers.size} 台设备（$names）正在远控此电脑，继续进入将接管并断开对方连接。"
}
