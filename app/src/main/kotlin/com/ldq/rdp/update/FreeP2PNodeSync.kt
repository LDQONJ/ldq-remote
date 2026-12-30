package com.ldq.rdp.update

import com.ldq.rdp.BuildConfig
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.RelayPoolEntry
import com.ldq.rdp.model.RelayPoolState
import com.ldq.rdp.model.canonicalRelayPoolKey
import com.ldq.rdp.model.filterValidRelayPoolIds
import com.ldq.rdp.model.normalizeRelayPoolEntries
import com.ldq.rdp.model.propagateRelayPoolToProfiles
import com.ldq.rdp.tunnel.TunnelClientManager
import java.net.HttpURLConnection
import java.net.URI
import java.net.URL
import java.util.UUID
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

// TODO: 将此占位地址替换为实际托管的免费 P2P 节点清单 JSON URL
const val DEFAULT_FREE_P2P_NODES_URL = "https://p2p-nodes.pages.dev/free-p2p-nodes.json"
const val FREE_P2P_AUTO_SYNC_INTERVAL_MS = 10L * 60L * 1000L
const val FREE_P2P_AUTO_SYNC_MAX_JITTER_MS = 2L * 60L * 1000L
const val FREE_P2P_AUTO_SYNC_STARTUP_BASE_MS = 30L * 1000L
const val FREE_P2P_AUTO_SYNC_STARTUP_JITTER_MS = 45L * 1000L
private const val FREE_P2P_AUTO_SYNC_MIN_GAP_MS = 90L * 1000L

/**
 * Coordinates automatic free P2P node manifest syncs across foreground UI and the
 * online host standby service so both do not redundantly fetch the manifest back-to-back.
 */
object FreeP2PAutoSyncCoordinator {
  private val lastSuccessAtMs = java.util.concurrent.atomic.AtomicLong(0L)

  fun shouldRunAutoSync(nowMs: Long = System.currentTimeMillis(), minGapMs: Long = FREE_P2P_AUTO_SYNC_MIN_GAP_MS): Boolean {
    val last = lastSuccessAtMs.get()
    return last == 0L || (nowMs - last) >= minGapMs
  }

  fun markSynced(nowMs: Long = System.currentTimeMillis()) {
    lastSuccessAtMs.set(nowMs)
  }
}

fun hasFreeP2PRelayNodes(entries: List<RelayPoolEntry>): Boolean =
  entries.any { it.presetKey.trim().isNotEmpty() || isLegacyFreeP2PCandidate(it) }

fun hasFreeP2PRelayNodes(poolState: RelayPoolState): Boolean =
  hasFreeP2PRelayNodes(poolState.entries)

fun nextFreeP2PAutoSyncDelayMs(
  baseMs: Long = FREE_P2P_AUTO_SYNC_INTERVAL_MS,
  maxJitterMs: Long = FREE_P2P_AUTO_SYNC_MAX_JITTER_MS,
  randomFraction: Double = kotlin.random.Random.nextDouble(),
): Long {
  val safeBase = baseMs.coerceAtLeast(0L)
  val safeJitter = maxJitterMs.coerceAtLeast(0L)
  if (safeJitter == 0L) return safeBase
  val clamped = randomFraction.coerceIn(0.0, 1.0)
  return safeBase + (clamped * safeJitter.toDouble()).toLong()
}

data class FreeP2PNodeSpec(
  val presetKey: String,
  val name: String,
  val addr: String,
  val addrKey: String,
  val token: String = "",
  val p2pOnly: Boolean = true,
)

data class FreeP2PNodesManifest(
  val schemaVersion: Int = 1,
  val updatedAt: String = "",
  val enabledNodes: List<FreeP2PNodeSpec> = emptyList(),
  val disabledPresetKeys: Set<String> = emptySet(),
)

data class FreeP2PSyncOutcome(
  val poolState: RelayPoolState,
  val profiles: List<ConnectionProfile>,
  val profilesChanged: Boolean,
  val added: Int,
  val updated: Int,
  val removed: Int,
  val unchanged: Int,
  val syncedIds: List<String>,
  val boundProfilesCount: Int,
  val updatedAt: String,
  val message: String,
  val hostRelayPoolIds: List<String> = emptyList(),
  val hostRelayPoolChanged: Boolean = false,
  val hostRelayAutoMounted: Boolean = false,
)

private fun isLegacyFreeP2PDisplayName(name: String): Boolean {
  val compact = name.trim().replace(" ", "").replace("　", "").lowercase()
  return compact.startsWith("ldq免费p2p")
}

// A self-hosted relay can also be P2P-only.
fun isLegacyFreeP2PCandidate(entry: RelayPoolEntry): Boolean =
  entry.presetKey.trim().isEmpty() && isLegacyFreeP2PDisplayName(entry.name)

fun needsFreeP2PPresetBackfill(poolState: RelayPoolState): Boolean =
  poolState.entries.any(::isLegacyFreeP2PCandidate)

/**
 * Returns true when this device appears freshly installed (no relay pool entries,
 * no paired remote profiles, and no host-mounted relay IDs) and auto-bootstrap
 * has not yet completed.
 */
fun shouldAutoBootstrapFreeP2P(
  poolState: RelayPoolState,
  profiles: List<ConnectionProfile>,
  hostRelayIds: List<String>,
): Boolean =
  !poolState.autoBootstrapDone &&
    poolState.entries.isEmpty() &&
    profiles.isEmpty() &&
    hostRelayIds.isEmpty()

fun isGitHubHostedUrl(rawUrl: String): Boolean {
  val host = runCatching { URI(rawUrl.trim()).host?.lowercase().orEmpty() }.getOrDefault("")
  return host == "github.com" || host == "raw.githubusercontent.com" || host == "gist.githubusercontent.com" || host.endsWith(".githubusercontent.com")
}

fun resolveFreeP2PNodesFetchUrl(rawUrl: String, mirrorPrefix: String): String {
  val clean = rawUrl.trim()
  if (clean.isEmpty()) return ""
  return if (isGitHubHostedUrl(clean)) resolveMirroredUrl(clean, mirrorPrefix) else clean
}

fun isPlaceholderFreeP2PHost(rawUrl: String): Boolean {
  val host = runCatching { URI(rawUrl.trim()).host?.lowercase().orEmpty() }.getOrDefault("")
  return host == "example.com" || host.endsWith(".example.com")
}

private fun Map<*, *>.freeStr(key: String, default: String = ""): String =
  (this[key] as? String)?.trim() ?: this[key]?.toString()?.trim()?.takeIf { it != "null" } ?: default

private fun Map<*, *>.freeBool(key: String, default: Boolean): Boolean =
  when (val v = this[key]) {
    is Boolean -> v
    is String -> when (v.trim().lowercase()) {
      "true", "1", "yes" -> true
      "false", "0", "no" -> false
      else -> default
    }
    is Number -> v.toInt() != 0
    else -> default
  }

fun parseFreeP2PNodesManifest(jsonText: String): FreeP2PNodesManifest {
  val root = TunnelClientManager.parseJsonObject(jsonText)
  val rawVersion = (root["schemaVersion"] as? Number)?.toInt() ?: 1
  if (rawVersion != 0 && rawVersion != 1) {
    error("不支持的免费 P2P 节点清单版本: $rawVersion")
  }
  val updatedAt = root.freeStr("updatedAt")
  val rawNodes = root["nodes"] as? List<*>
    ?: error("免费 P2P 节点清单缺少 nodes 列表")

  val enabledNodes = mutableListOf<FreeP2PNodeSpec>()
  val disabledKeys = linkedSetOf<String>()
  val seenKeys = hashSetOf<String>()
  val seenAddrs = hashSetOf<String>()

  for (item in rawNodes) {
    val obj = item as? Map<*, *> ?: continue
    val isEnabled = obj.freeBool("enabled", true)
    val rawPresetKey = obj.freeStr("presetKey")
    if (!isEnabled) {
      if (rawPresetKey.isNotEmpty()) {
        disabledKeys.add(rawPresetKey)
      }
      continue
    }
    val cleanAddr = obj.freeStr("addr")
    val addrKey = canonicalRelayPoolKey(cleanAddr)
    if (addrKey.isEmpty()) continue
    val presetKey = rawPresetKey.ifBlank { "addr:$addrKey" }
    if (!seenKeys.add(presetKey) || !seenAddrs.add(addrKey)) continue
    disabledKeys.remove(presetKey)

    val cleanName = obj.freeStr("name").ifBlank { "LDQ 免费 P2P 节点" }
    enabledNodes.add(
      FreeP2PNodeSpec(
        presetKey = presetKey,
        name = cleanName,
        addr = cleanAddr,
        addrKey = addrKey,
        token = obj.freeStr("token"),
        p2pOnly = obj.freeBool("p2pOnly", true),
      )
    )
  }

  if (enabledNodes.isEmpty() && disabledKeys.isEmpty()) {
    error("云端免费 P2P 节点清单为空或未包含有效节点")
  }
  return FreeP2PNodesManifest(
    schemaVersion = if (rawVersion == 0) 1 else rawVersion,
    updatedAt = updatedAt,
    enabledNodes = enabledNodes,
    disabledPresetKeys = disabledKeys,
  )
}

private fun remapProfilePoolIds(ids: List<String>, rebind: Map<String, String>): Pair<List<String>, Boolean> {
  if (ids.isEmpty() || rebind.isEmpty()) return ids to false
  var changed = false
  val out = mutableListOf<String>()
  val seen = hashSetOf<String>()
  for (raw in ids) {
    val mapped = rebind[raw]?.takeIf { it != raw } ?: raw
    if (mapped != raw) changed = true
    if (seen.add(mapped)) {
      out.add(mapped)
    } else {
      changed = true
    }
  }
  return out to changed
}

fun mergeFreeP2PNodes(
  currentState: RelayPoolState,
  currentProfiles: List<ConnectionProfile>,
  manifest: FreeP2PNodesManifest,
  generateId: () -> String = { UUID.randomUUID().toString() },
  currentHostRelayIds: List<String> = emptyList(),
  autoMountHostIfEmpty: Boolean = false,
  markAutoBootstrapDone: Boolean = false,
): FreeP2PSyncOutcome {
  val mutableEntries = currentState.entries.toMutableList()
  val rebind = linkedMapOf<String, String>()
  val syncedIds = mutableListOf<String>()
  val activePresets = hashSetOf<String>()

  var added = 0
  var updated = 0
  var unchanged = 0

  for (node in manifest.enabledNodes) {
    activePresets.add(node.presetKey)
    var matchIdx = mutableEntries.indexOfFirst { it.presetKey.trim() == node.presetKey }
    if (matchIdx < 0) {
      matchIdx = mutableEntries.indexOfFirst { canonicalRelayPoolKey(it.addr) == node.addrKey }
    }

    if (matchIdx >= 0) {
      val prev = mutableEntries[matchIdx]
      // Resolve address collision if another existing entry already uses node.addrKey.
      for (j in mutableEntries.indices.reversed()) {
        if (j == matchIdx) continue
        if (canonicalRelayPoolKey(mutableEntries[j].addr) == node.addrKey) {
          rebind[mutableEntries[j].id] = prev.id
          mutableEntries.removeAt(j)
          if (j < matchIdx) matchIdx--
        }
      }
      val nextEntry = RelayPoolEntry(
        id = prev.id,
        name = node.name,
        addr = node.addr,
        token = node.token,
        presetKey = node.presetKey,
        p2pOnly = node.p2pOnly,
      )
      if (nextEntry != prev) {
        mutableEntries[matchIdx] = nextEntry
        updated++
      } else {
        unchanged++
      }
      syncedIds.add(nextEntry.id)
    } else {
      val created = RelayPoolEntry(
        id = generateId(),
        name = node.name,
        addr = node.addr,
        token = node.token,
        presetKey = node.presetKey,
        p2pOnly = node.p2pOnly,
      )
      mutableEntries.add(created)
      added++
      syncedIds.add(created.id)
    }
  }

  var removed = 0
  val keptEntries = mutableListOf<RelayPoolEntry>()
  for (entry in mutableEntries) {
    val pk = entry.presetKey.trim()
    val retired = pk.isNotEmpty() && pk !in activePresets
    val legacy = syncedIds.isNotEmpty() && isLegacyFreeP2PCandidate(entry)
    if (retired || legacy) {
      // Keep the group selected even when every member has been replaced.
      syncedIds.firstOrNull()?.let { rebind[entry.id] = it }
      removed++
      continue
    }
    keptEntries.add(entry)
  }

  val normalizedEntries = normalizeRelayPoolEntries(keptEntries)
  val validSyncedIds = filterValidRelayPoolIds(syncedIds, normalizedEntries)
  val syncedSet = validSyncedIds.toHashSet()
  fun expandSyncedGroupIfActive(ids: List<String>): List<String> {
    if (validSyncedIds.isEmpty() || ids.none { it in syncedSet }) return ids
    val seen = ids.toHashSet()
    val missing = validSyncedIds.filter { seen.add(it) }
    return if (missing.isEmpty()) ids else ids + missing
  }

  val (remappedDefaults, _) = remapProfilePoolIds(currentState.defaultPairIds, rebind)
  val validDefaultIds = filterValidRelayPoolIds(remappedDefaults, normalizedEntries)
  val nextDefaultIds = if (validDefaultIds.isEmpty() && validSyncedIds.isNotEmpty()) {
    validSyncedIds
  } else {
    expandSyncedGroupIfActive(validDefaultIds)
  }

  val nextPoolState = RelayPoolState(
    entries = normalizedEntries,
    defaultPairIds = nextDefaultIds,
    bootstrappedFromV1 = true,
    autoBootstrapDone = currentState.autoBootstrapDone || markAutoBootstrapDone,
  )

  val (remappedHostIds, _) = remapProfilePoolIds(currentHostRelayIds, rebind)
  val validHostIds = filterValidRelayPoolIds(remappedHostIds, normalizedEntries)
  val hostAutoMounted = autoMountHostIfEmpty && validHostIds.isEmpty() && validSyncedIds.isNotEmpty()
  val nextHostRelayIds = if (hostAutoMounted) validSyncedIds else expandSyncedGroupIfActive(validHostIds)
  val hostRelayPoolChanged = nextHostRelayIds != currentHostRelayIds

  var reboundProfiles = false
  val remappedProfiles = currentProfiles.map { profile ->
    if (profile.relayPoolIds.isEmpty()) {
      profile
    } else {
      val (remappedIds, ch) = remapProfilePoolIds(profile.relayPoolIds, rebind)
      val nextIds = expandSyncedGroupIfActive(remappedIds)
      if (ch || nextIds != profile.relayPoolIds) {
        reboundProfiles = true
        profile.copy(relayPoolIds = nextIds)
      } else {
        profile
      }
    }
  }
  val propagatedProfiles = propagateRelayPoolToProfiles(normalizedEntries, remappedProfiles)
  val profilesChanged = reboundProfiles || propagatedProfiles != currentProfiles

  val boundProfilesCount = propagatedProfiles.count { p -> p.relayPoolIds.any { it in syncedSet } }

  val ops = buildList {
    if (added > 0) add("新增 $added 个")
    if (updated > 0) add("更新 $updated 个")
    if (removed > 0) add("移除已下线 $removed 个")
  }
  val baseMsg = if (ops.isEmpty()) {
    "LDQ 免费 P2P 节点已是最新配置"
  } else {
    "已同步 LDQ 免费 P2P 节点（${ops.joinToString("，")}）"
  }
  val message = if (boundProfilesCount > 0 && (updated > 0 || removed > 0)) {
    "$baseMsg；已自动同步至 $boundProfilesCount 台已绑定设备"
  } else {
    baseMsg
  }

  return FreeP2PSyncOutcome(
    poolState = nextPoolState,
    profiles = propagatedProfiles,
    profilesChanged = profilesChanged,
    added = added,
    updated = updated,
    removed = removed,
    unchanged = unchanged,
    syncedIds = validSyncedIds,
    boundProfilesCount = boundProfilesCount,
    updatedAt = manifest.updatedAt,
    message = message,
    hostRelayPoolIds = nextHostRelayIds,
    hostRelayPoolChanged = hostRelayPoolChanged,
    hostRelayAutoMounted = hostAutoMounted,
  )
}

suspend fun fetchFreeP2PNodesManifest(
  manifestUrl: String = DEFAULT_FREE_P2P_NODES_URL,
  mirrorPrefix: String = "",
): Result<FreeP2PNodesManifest> = withContext(Dispatchers.IO) {
  runCatching {
    val raw = manifestUrl.trim().ifBlank { DEFAULT_FREE_P2P_NODES_URL }
    val candidates = buildGitHubFetchCandidates(raw, mirrorPrefix, AppUpdateRepository.lastGoodMirror)
    val (parsed, usedCand) = try {
      fetchWithGitHubMirrorFallback(
        candidates = candidates,
        userAgent = "ldq-remote-android/${BuildConfig.VERSION_NAME}",
      ) { body ->
        parseFreeP2PNodesManifest(body)
      }
    } catch (t: Throwable) {
      if (isPlaceholderFreeP2PHost(raw)) {
        error("免费 P2P 节点清单地址尚未配置（当前为占位地址 example.com）")
      }
      throw t
    }
    if (usedCand.mirrorPrefix.isNotBlank()) {
      AppUpdateRepository.lastGoodMirror = usedCand.mirrorPrefix
    }
    parsed
  }
}
