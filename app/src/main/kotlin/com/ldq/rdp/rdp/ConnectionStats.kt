package com.ldq.rdp.rdp

import android.graphics.Bitmap
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.PortForwardStatus
import com.ldq.rdp.model.TransportMode
import com.ldq.rdp.tunnel.RouteQualitySnapshot
import com.ldq.rdp.tunnel.TunnelStatusSnapshot
import java.util.Locale

data class ConnectionStats(
  val rttMs: Double = -1.0,
  val minRttMs: Double = -1.0,
  val jitterMs: Double = -1.0,
  val packetLossPercent: Double = 0.0,
  val retransTotal: Long = 0L,
  val lostPackets: Long = 0L,
  val rxBytesPerSec: Long = 0L,
  val txBytesPerSec: Long = 0L,
  val totalRxBytes: Long = 0L,
  val totalTxBytes: Long = 0L,
  val fps: Int = 0,
  val codecLabel: String = "--",
  val serverBandwidthKbps: Long = 0L,
  val serverRttMs: Long = 0L,
  val targetBitrateMbps: Int = 0,
  val transportLabel: String = "RDP 直连",
  val activeTunnelMode: String = "",
  val activeRoute: String = "",
  val activeAddr: String = "",
  val activeFamily: String = "",
  val tunnelRemoteAddr: String = "",
  val peerFingerprintShort: String = "",
  val routeCandidatesSummary: String = "",
  val routeCandidates: List<RouteQualitySnapshot> = emptyList(),
  val relayDisabled: Boolean = false,
  val portForwardStatuses: List<PortForwardStatus> = emptyList(),
  val reverseForwardUnsupported: Boolean = false,
) {
  fun isRelayActive(profile: ConnectionProfile): Boolean =
    activeTunnelMode.equals("relay", ignoreCase = true) ||
      (activeTunnelMode.isBlank() && profile.transportMode == TransportMode.RELAY_ONLY)
  fun isRttHigh(): Boolean = rttMs > HUD_RTT_ALERT_THRESHOLD_MS

  fun isPacketLossHigh(): Boolean = packetLossPercent > HUD_LOSS_ALERT_THRESHOLD_PERCENT

  fun compactSummary(): String {
    val rttStr = if (rttMs >= 0) String.format(Locale.US, "%.0fms", rttMs) else "--ms"
    val lossStr = String.format(Locale.US, "%.1f%%", packetLossPercent)
    val rxStr = StatsCalculator.formatBitrateShort(rxBytesPerSec)
    return "$transportLabel · $rttStr · 丢包$lossStr · ↓$rxStr · ${fps}fps"
  }

  companion object {
    const val HUD_RTT_ALERT_THRESHOLD_MS = 100.0
    const val HUD_LOSS_ALERT_THRESHOLD_PERCENT = 10.0
  }

  fun withTunnelStatus(status: TunnelStatusSnapshot): ConnectionStats {
    val validRtt = status.rttMs >= 0.0
    val fpShort = if (status.peerFingerprint.isNotBlank()) {
      com.ldq.rdp.tunnel.TunnelClientManager.shortFingerprint(status.peerFingerprint)
    } else {
      peerFingerprintShort
    }
    val sortedReachable = sortRouteQualitySnapshotsForDisplay(
      status.candidateStats.filter { it.reachable && !it.relayDisabled },
    )
    val candSummary = sortedReachable
      .joinToString(" · ") { c ->
        val baseTitle = c.label.ifBlank { c.kind }
        val displayNode = formatRouteNodeDisplay(c)
        val nodeTag = if (displayNode.isNotBlank()) {
          "$baseTitle · $displayNode"
        } else {
          baseTitle
        }
        "$nodeTag ${String.format(Locale.US, "%.0fms", c.rttMs)}"
      }
    return copy(
      rttMs = if (validRtt) status.rttMs else rttMs,
      minRttMs = if (status.minRttMs >= 0.0) status.minRttMs else minRttMs,
      jitterMs = if (status.jitterMs >= 0.0) status.jitterMs else jitterMs,
      packetLossPercent = if (validRtt) maxOf(status.lossPercent, status.hostLossPercent).coerceIn(0.0, 100.0) else packetLossPercent,
      serverBandwidthKbps = if (status.hostCapKbps > 0L) status.hostCapKbps else serverBandwidthKbps,
      transportLabel = status.modeLabel.ifBlank { transportLabel },
      activeTunnelMode = status.mode.ifBlank { activeTunnelMode },
      activeRoute = status.activeRoute.ifBlank { activeRoute },
      activeAddr = status.activeAddr.ifBlank { status.remoteAddr.ifBlank { activeAddr } },
      activeFamily = status.activeFamily.ifBlank { activeFamily },
      tunnelRemoteAddr = status.remoteAddr.ifBlank { tunnelRemoteAddr },
      peerFingerprintShort = fpShort,
      routeCandidatesSummary = candSummary.ifBlank { routeCandidatesSummary },
      routeCandidates = if (sortedReachable.isNotEmpty()) sortedReachable else routeCandidates,
      relayDisabled = com.ldq.rdp.tunnel.TunnelClientManager.isSessionRelayDisabled(status),
      portForwardStatuses = status.portForwardStatuses,
      reverseForwardUnsupported = status.reverseForwardUnsupported,
    )
  }
}

data class QuickTransportSwitch(
  val targetMode: TransportMode,
  val label: String,
)

/**
 * Strips `:port` and IPv6 `[...]` wrappers for compact route display without altering raw probe
 * endpoints used by route switching RPCs.
 */
fun formatRouteAddrForDisplay(raw: String): String {
  val s = raw.trim()
  if (s.isEmpty()) return ""
  if (s.startsWith("[")) {
    val closeIdx = s.indexOf(']')
    if (closeIdx > 0) {
      return s.substring(1, closeIdx)
    }
  }
  val firstColon = s.indexOf(':')
  val lastColon = s.lastIndexOf(':')
  if (firstColon > 0 && firstColon == lastColon) {
    val portPart = s.substring(firstColon + 1)
    if (portPart.isNotEmpty() && portPart.all(Char::isDigit)) {
      return s.substring(0, firstColon)
    }
  }
  return s
}

/**
 * Returns the configured relay node label when present, falling back to formatted endpoint IP/host.
 */
fun formatRouteNodeDisplay(cand: RouteQualitySnapshot): String =
  cand.nodeName.trim().ifBlank { formatRouteAddrForDisplay(cand.addr) }

private fun routeDisplaySortRank(kind: String): Int {
  val lower = kind.trim().lowercase(Locale.US)
  if (lower.startsWith("relay")) return 4
  val isV6 = lower.endsWith("-v6") || lower.endsWith("v6")
  val isLan = lower.startsWith("lan-") || lower.startsWith("direct-")
  return when {
    !isV6 && isLan -> 0
    !isV6 -> 1
    isLan -> 2
    else -> 3
  }
}

private fun routeSnapshotOutranksForDisplay(
  cand: RouteQualitySnapshot,
  best: RouteQualitySnapshot,
): Boolean {
  if (cand.reachable != best.reachable) return cand.reachable
  if (cand.reachable) {
    val candHasRtt = cand.rttMs > 0.0
    val bestHasRtt = best.rttMs > 0.0
    if (candHasRtt != bestHasRtt) return candHasRtt
    if (candHasRtt && cand.rttMs != best.rttMs) return cand.rttMs < best.rttMs
    if (cand.lossPct != best.lossPct) return cand.lossPct < best.lossPct
  }
  return false
}

/**
 * Deduplicates non-relay routes sharing the same displayed IP/host (keeping the best representative)
 * and applies fixed display order (`p2p` before `relay`, `v4` before `v6`, while preserving incoming
 * relay fill order).
 */
fun sortRouteQualitySnapshotsForDisplay(candidates: List<RouteQualitySnapshot>): List<RouteQualitySnapshot> {
  val deduped = ArrayList<RouteQualitySnapshot>(candidates.size)
  val indexByKey = HashMap<String, Int>(candidates.size)
  for (cand in candidates) {
    val kindLower = cand.kind.trim().lowercase(Locale.US)
    if (kindLower.startsWith("relay")) {
      deduped.add(cand)
      continue
    }
    val hostDisp = formatRouteNodeDisplay(cand).lowercase(Locale.US)
    if (hostDisp.isEmpty()) {
      deduped.add(cand)
      continue
    }
    val key = "$kindLower|$hostDisp"
    val existingIdx = indexByKey[key]
    if (existingIdx != null) {
      if (routeSnapshotOutranksForDisplay(cand, deduped[existingIdx])) {
        deduped[existingIdx] = cand
      }
      continue
    }
    indexByKey[key] = deduped.size
    deduped.add(cand)
  }
  return deduped.sortedWith(compareBy { routeDisplaySortRank(it.kind) })
}

fun resolveQuickTransportSwitch(
  profile: ConnectionProfile,
  stats: ConnectionStats,
): QuickTransportSwitch {
  val relayActive = stats.isRelayActive(profile)
  val autoFallbackRelay = relayActive && profile.transportMode == TransportMode.P2P_FIRST
  return when {
    autoFallbackRelay -> QuickTransportSwitch(TransportMode.P2P_FIRST, "切回 P2P")
    relayActive -> QuickTransportSwitch(TransportMode.P2P_FIRST, "切至 P2P")
    else -> QuickTransportSwitch(TransportMode.RELAY_ONLY, "切至中继")
  }
}

private fun containsStandaloneLanToken(label: String): Boolean {
  val lower = label.lowercase(Locale.US)
  var idx = 0
  while (true) {
    val found = lower.indexOf("lan", startIndex = idx)
    if (found < 0) return false
    val leftOk = found == 0 || !lower[found - 1].isLetterOrDigit()
    val rightIdx = found + 3
    val rightOk = rightIdx >= lower.length || !lower[rightIdx].isLetterOrDigit()
    if (leftOk && rightOk) return true
    idx = found + 3
  }
}

fun resolveHudTransportModeLabel(
  profile: ConnectionProfile,
  stats: ConnectionStats,
): String {
  val isRelay = stats.isRelayActive(profile) ||
    stats.activeRoute.startsWith("relay", ignoreCase = true) ||
    stats.transportLabel.contains("中继") ||
    stats.transportLabel.contains("Relay", ignoreCase = true)
  if (!isRelay) {
    if (
      profile.transportMode == TransportMode.DIRECT_TCP &&
      (
        stats.activeRoute.isBlank() ||
          stats.transportLabel.contains("tcp", ignoreCase = true) ||
          stats.transportLabel.contains("rdp", ignoreCase = true) ||
          stats.transportLabel.contains("直连")
      )
    ) {
      return "RDP 直连"
    }
    return when {
      stats.activeRoute.startsWith("overlay", ignoreCase = true) -> "vLAN"
      stats.activeRoute.startsWith("lan", ignoreCase = true) -> "LAN"
      stats.activeRoute.startsWith("p2p", ignoreCase = true) -> "P2P"
      stats.transportLabel.contains("vLAN", ignoreCase = true) -> "vLAN"
      containsStandaloneLanToken(stats.transportLabel) -> "LAN"
      else -> "P2P"
    }
  }
  val isAuto = (profile.transportMode == TransportMode.P2P_FIRST && profile.autoSwitchRelay) ||
    stats.transportLabel.contains("自动") ||
    stats.transportLabel.contains("Auto", ignoreCase = true)
  return if (isAuto) "Relay (Auto)" else "Relay"
}

data class CursorVisualState(
  val x: Int = 0,
  val y: Int = 0,
  val desktopWidth: Int = 1920,
  val desktopHeight: Int = 1080,
  val captureWidth: Int = desktopWidth,
  val captureHeight: Int = desktopHeight,
  val bitmap: Bitmap? = null,
  val hotX: Int = 0,
  val hotY: Int = 0,
  val visible: Boolean = true,
)

/**
 * Pure Kotlin calculator converting raw kernel TCP_INFO and FreeRDP byte/packet counters
 * into smoothed per-second rates and packet loss percentages.
 */
class StatsCalculator {
  private var prevTimestampMs: Long = 0L
  private var prevInBytes: Long = 0L
  private var prevOutBytes: Long = 0L
  private var prevRetrans: Long = -1L
  private var prevSegsOut: Long = -1L
  private var prevFrames: Long = 0L

  fun reset() {
    prevTimestampMs = 0L
    prevInBytes = 0L
    prevOutBytes = 0L
    prevRetrans = -1L
    prevSegsOut = -1L
    prevFrames = 0L
  }

  fun update(
    nowMs: Long,
    rawStats: LongArray,
    totalFrames: Long,
    targetBitrateMbps: Int,
  ): ConnectionStats {
    val inBytes = rawStats.getOrElse(0) { 0L }.coerceAtLeast(0L)
    val outBytes = rawStats.getOrElse(1) { 0L }.coerceAtLeast(0L)
    val tcpRttUs = rawStats.getOrElse(4) { -1L }
    val tcpMinRttUs = rawStats.getOrElse(5) { -1L }
    val tcpRttVarUs = rawStats.getOrElse(6) { -1L }
    val tcpRetrans = rawStats.getOrElse(7) { -1L }
    val tcpLost = rawStats.getOrElse(8) { -1L }
    val tcpSegsOut = rawStats.getOrElse(9) { -1L }
    val netCharBwKbps = rawStats.getOrElse(12) { 0L }.coerceAtLeast(0L)
    val netCharAvgRttMs = rawStats.getOrElse(13) { 0L }.coerceAtLeast(0L)
    val codecFlags = rawStats.getOrElse(14) { 0L }.toInt()

    var rxBps = 0L
    var txBps = 0L
    var fps = 0
    if (prevTimestampMs > 0L && nowMs > prevTimestampMs) {
      val dtMs = nowMs - prevTimestampMs
      rxBps = ((inBytes - prevInBytes).coerceAtLeast(0L) * 1000L) / dtMs
      txBps = ((outBytes - prevOutBytes).coerceAtLeast(0L) * 1000L) / dtMs
      fps = (((totalFrames - prevFrames).coerceAtLeast(0L) * 1000L) / dtMs).toInt()
    }

    var lossPercent = 0.0
    if (tcpRetrans >= 0 && tcpSegsOut > 0) {
      if (prevRetrans >= 0 && prevSegsOut >= 0 && tcpSegsOut > prevSegsOut) {
        val dRetrans = (tcpRetrans - prevRetrans).coerceAtLeast(0L)
        val dSegs = (tcpSegsOut - prevSegsOut).coerceAtLeast(1L)
        lossPercent = ((dRetrans.toDouble() / dSegs.toDouble()) * 100.0).coerceIn(0.0, 100.0)
      } else {
        lossPercent = ((tcpRetrans.toDouble() / tcpSegsOut.toDouble()) * 100.0).coerceIn(0.0, 100.0)
      }
    }

    prevTimestampMs = nowMs
    prevInBytes = inBytes
    prevOutBytes = outBytes
    prevRetrans = tcpRetrans
    prevSegsOut = tcpSegsOut
    prevFrames = totalFrames

    val rttMs = when {
      tcpRttUs >= 0 -> tcpRttUs / 1000.0
      netCharAvgRttMs > 0 -> netCharAvgRttMs.toDouble()
      else -> -1.0
    }
    val minRttMs = if (tcpMinRttUs >= 0) tcpMinRttUs / 1000.0 else -1.0
    val jitterMs = if (tcpRttVarUs >= 0) tcpRttVarUs / 1000.0 else -1.0

    val codecLabel = decodeCodecLabel(codecFlags)

    return ConnectionStats(
      rttMs = rttMs,
      minRttMs = minRttMs,
      jitterMs = jitterMs,
      packetLossPercent = lossPercent,
      retransTotal = tcpRetrans.coerceAtLeast(0L),
      lostPackets = tcpLost.coerceAtLeast(0L),
      rxBytesPerSec = rxBps,
      txBytesPerSec = txBps,
      totalRxBytes = inBytes,
      totalTxBytes = outBytes,
      fps = fps,
      codecLabel = codecLabel,
      serverBandwidthKbps = netCharBwKbps,
      serverRttMs = netCharAvgRttMs,
      targetBitrateMbps = targetBitrateMbps,
    )
  }

  companion object {
    fun decodeCodecLabel(flags: Int): String = when {
      (flags and 4) != 0 -> "AVC444"
      (flags and 2) != 0 -> "AVC420"
      (flags and 8) != 0 -> "RFX"
      (flags and 1) != 0 -> "GFX"
      else -> "GDI"
    }

    fun formatBitrateShort(bytesPerSec: Long): String {
      val bitsPerSec = bytesPerSec * 8.0
      return when {
        bitsPerSec >= 1_000_000.0 -> String.format(Locale.US, "%.1fMbps", bitsPerSec / 1_000_000.0)
        bitsPerSec >= 1_000.0 -> String.format(Locale.US, "%.0fKbps", bitsPerSec / 1_000.0)
        else -> "${bytesPerSec}B/s"
      }
    }

    fun formatBitrateSpaced(bytesPerSec: Long): String {
      val bitsPerSec = bytesPerSec * 8.0
      return when {
        bitsPerSec >= 1_000_000.0 -> String.format(Locale.US, "%.1f Mbps", bitsPerSec / 1_000_000.0)
        bitsPerSec >= 1_000.0 -> String.format(Locale.US, "%.1f Kbps", bitsPerSec / 1_000.0)
        else -> "$bytesPerSec B/s"
      }
    }

    fun formatElapsedHms(elapsedSeconds: Long): String {
      val safe = elapsedSeconds.coerceAtLeast(0L)
      val hours = safe / 3600L
      val minutes = (safe % 3600L) / 60L
      val seconds = safe % 60L
      return String.format(Locale.US, "%02d:%02d:%02d", hours, minutes, seconds)
    }

    fun formatBytesTotal(bytes: Long): String = when {
      bytes >= 1_073_741_824L -> String.format(Locale.US, "%.2f GB", bytes / 1_073_741_824.0)
      bytes >= 1_048_576L -> String.format(Locale.US, "%.1f MB", bytes / 1_048_576.0)
      bytes >= 1024L -> String.format(Locale.US, "%.1f KB", bytes / 1024.0)
      else -> "$bytes B"
    }
  }
}
