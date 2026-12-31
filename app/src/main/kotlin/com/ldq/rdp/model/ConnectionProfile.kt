package com.ldq.rdp.model

import java.net.Inet4Address
import java.net.Inet6Address
import java.net.InetAddress
import java.util.UUID
import kotlin.math.roundToInt
import kotlin.math.sqrt

enum class CodecMode(val displayName: String, val shortLabel: String) {
  AVC420("AVC420 流畅", "AVC420"),
  AVC444("AVC444 原画", "AVC444"),
  RFX("RFX 渐进瓦片", "RFX"),
  AUTO("自动", "AUTO"),
}

enum class TransportMode(val displayName: String, val shortLabel: String) {
  P2P_FIRST("P2P", "UDP P2P"),
  RELAY_ONLY("中继模式", "服务器中继"),
  DIRECT_TCP("RDP 直连", "RDP 直连");

  companion object {
    fun availableFor(protocol: SessionProtocol): List<TransportMode> =
      if (protocol == SessionProtocol.DIRECT_STREAM) {
        listOf(P2P_FIRST, RELAY_ONLY)
      } else {
        entries
      }
  }
}

enum class IdlePrewarmMode(
  val wireValue: String,
  val displayName: String,
  val description: String,
) {
  OFF("off", "关闭", "未远控时不建立后台长连接或预打洞，用到时再建立连接或打洞"),
  LAN("lan", "仅局域网", "在局域网或虚拟局域网内自动建立后台长连接，不在公网建立新连接或预打洞"),
  FULL("full", "完整", "自动建立后台长连接或预打洞");

  companion object {
    fun fromWire(raw: String?): IdlePrewarmMode = when (raw?.trim()?.lowercase()) {
      "off", "none", "disabled", "false" -> OFF
      "full", "aggressive", "all" -> FULL
      else -> LAN
    }
  }
}

enum class PunchStrength(
  val wireValue: String,
  val displayName: String,
  val description: String,
) {
  AUTO("auto", "自动", "公网 IPv6 优先，蜂窝流量禁用强力打洞，否则自动强力打洞"),
  GENTLE("gentle", "温和", "低速率小范围发包打洞，不自动升级强力打洞"),
  AGGRESSIVE("aggressive", "强力", "先尝试温和打洞，失败后自动升级为强力打洞");

  companion object {
    fun fromWire(raw: String?, legacyAggressive: Boolean = true): PunchStrength =
      when (raw?.trim()?.lowercase()) {
        "auto" -> AUTO
        "gentle", "medium", "moderate", "balanced", "standard", "normal", "low", "off", "false" -> GENTLE
        "aggressive", "high", "full", "strong", "true" -> AGGRESSIVE
        else -> if (legacyAggressive) AUTO else GENTLE
      }
  }
}

enum class SessionProtocol(val displayName: String, val shortLabel: String) {
  RDP("Windows RDP 桌面", "RDP"),
  DIRECT_STREAM("串流模式", "串流模式"),
}

enum class TouchInputMode(val displayName: String, val shortLabel: String) {
  FULLSCREEN_TOUCHPAD("全屏触控板", "全屏触控板"),
  DIRECT_TOUCH("触屏模式", "触屏模式"),
}

/**
 * Relay server address paired with its optional authentication token.
 * Empty [token] represents an unauthenticated relay without implicit fallback to room token.
 */
data class RelayServerEntry(
  val addr: String,
  val token: String = "",
  val name: String = "",
  val presetKey: String = "",
  val p2pOnly: Boolean = false,
)

/**
 * Named global relay server entry managed in Settings -> Relay Server Pool
 * and referenced by immutable [id] from connection profiles and PIN pairing.
 */
data class RelayPoolEntry(
  val id: String = UUID.randomUUID().toString(),
  val name: String,
  val addr: String,
  val token: String = "",
  val presetKey: String = "",
  val p2pOnly: Boolean = false,
)

data class RelayPoolState(
  val entries: List<RelayPoolEntry> = emptyList(),
  val defaultPairIds: List<String> = emptyList(),
  val bootstrappedFromV1: Boolean = false,
  val autoBootstrapDone: Boolean = false,
)

/**
 * Formats [raw] with [defaultPort] only when [defaultPort] is non-default (not 34880)
 * and [raw] does not already specify a port.
 */
fun formatRelayAddrWithDefaultPort(raw: String, defaultPort: Int = 34880): String {
  val trimmed = raw.trim()
  if (trimmed.isEmpty()) return ""
  val port = defaultPort.coerceIn(1, 65535)
  if (trimmed.startsWith("[")) {
    val closeIdx = trimmed.indexOf(']')
    if (closeIdx > 0) {
      val rest = trimmed.substring(closeIdx + 1)
      if (rest.startsWith(":")) return trimmed
      return if (port == 34880) trimmed else "$trimmed:$port"
    }
  }
  val firstColon = trimmed.indexOf(':')
  val lastColon = trimmed.lastIndexOf(':')
  if (firstColon >= 0 && firstColon == lastColon) {
    return trimmed
  }
  if (firstColon >= 0) {
    return if (port == 34880) trimmed else "[$trimmed]:$port"
  }
  return if (port == 34880) trimmed else "$trimmed:$port"
}

/**
 * Trims, filters blanks, and case-insensitively deduplicates relay server entries by address.
 */
fun normalizeRelayServerEntries(entries: List<RelayServerEntry>): List<RelayServerEntry> {
  if (entries.isEmpty()) return emptyList()
  val seen = linkedSetOf<String>()
  val out = mutableListOf<RelayServerEntry>()
  for (entry in entries) {
    val cleanAddr = entry.addr.trim()
    if (cleanAddr.isEmpty()) continue
    val key = cleanAddr.lowercase()
    if (seen.add(key)) {
      out.add(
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
  return out
}

fun canonicalRelayPoolKey(rawAddr: String, defaultPort: Int = 34880): String {
  val port = defaultPort.coerceIn(1, 65535)
  val trimmed = rawAddr.trim()
  if (trimmed.isEmpty()) return ""
  if (trimmed.startsWith("[")) {
    val closeIdx = trimmed.indexOf(']')
    if (closeIdx > 0) {
      val hostPart = trimmed.substring(1, closeIdx).lowercase()
      val rest = trimmed.substring(closeIdx + 1)
      val parsedPort = rest.removePrefix(":").toIntOrNull()?.takeIf { it in 1..65535 } ?: port
      return "[$hostPart]:$parsedPort"
    }
  }
  val firstColon = trimmed.indexOf(':')
  val lastColon = trimmed.lastIndexOf(':')
  if (firstColon >= 0 && firstColon == lastColon) {
    val hostPart = trimmed.substring(0, firstColon).trim().lowercase()
    val parsedPort = trimmed.substring(firstColon + 1).toIntOrNull()?.takeIf { it in 1..65535 } ?: port
    return if (hostPart.isBlank()) "" else "$hostPart:$parsedPort"
  }
  if (firstColon >= 0) {
    return "[${trimmed.lowercase()}]:$port"
  }
  return "${trimmed.lowercase()}:$port"
}

fun formatCompactRelayAddrDisplay(rawAddr: String): String {
  val trimmed = rawAddr.trim()
  return if (trimmed.endsWith(":34880")) trimmed.removeSuffix(":34880") else trimmed
}

fun suggestRelayPoolName(
  rawAddr: String,
  sourceHostName: String = "",
  usedNames: Set<String> = emptySet(),
): String {
  val clean = rawAddr.trim()
  var hostPart = clean
  if (clean.startsWith("[")) {
    val closeIdx = clean.indexOf(']')
    if (closeIdx > 0) hostPart = clean.substring(1, closeIdx)
  } else {
    val firstColon = clean.indexOf(':')
    val lastColon = clean.lastIndexOf(':')
    if (firstColon >= 0 && firstColon == lastColon) {
      hostPart = clean.substring(0, firstColon).trim()
    }
  }
  val looksIpv4 = hostPart.count { it == '.' } == 3 && hostPart.all { it in '0'..'9' || it == '.' }
  val looksIpv6 = hostPart.contains(':')
  var base = if (!looksIpv4 && !looksIpv6 && hostPart.contains('.')) {
    hostPart.substringBefore('.').trim().ifBlank { hostPart }
  } else {
    hostPart
  }
  if (base.isBlank()) base = sourceHostName.trim()
  if (base.isBlank()) base = "中转节点"
  if (base.length > 24) base = base.take(24)

  val lowerUsed = usedNames.map { it.lowercase() }.toHashSet()
  var cand = base
  var n = 2
  while (lowerUsed.contains(cand.lowercase())) {
    cand = "$base ($n)"
    n++
  }
  return cand
}

fun normalizeRelayPoolEntries(entries: List<RelayPoolEntry>): List<RelayPoolEntry> {
  if (entries.isEmpty()) return emptyList()
  val seenIds = linkedSetOf<String>()
  val seenAddrs = linkedSetOf<String>()
  val seenPresets = linkedSetOf<String>()
  val usedNames = linkedSetOf<String>()
  val out = mutableListOf<RelayPoolEntry>()
  for (entry in entries) {
    val cleanAddr = entry.addr.trim()
    val addrKey = canonicalRelayPoolKey(cleanAddr)
    if (addrKey.isEmpty() || !seenAddrs.add(addrKey)) continue
    val id = entry.id.trim().takeIf { it.isNotEmpty() && seenIds.add(it) }
      ?: UUID.randomUUID().toString().also { seenIds.add(it) }
    val name = entry.name.trim().ifBlank { suggestRelayPoolName(cleanAddr, usedNames = usedNames) }
    usedNames.add(name)
    val rawPreset = entry.presetKey.trim()
    val presetKey = if (rawPreset.isNotEmpty() && seenPresets.add(rawPreset)) rawPreset else ""
    out.add(
      RelayPoolEntry(
        id = id,
        name = name,
        addr = cleanAddr,
        token = entry.token.trim(),
        presetKey = presetKey,
        p2pOnly = entry.p2pOnly,
      )
    )
  }
  return out
}

enum class PortForwardDirection(val wireName: String, val label: String) {
  FORWARD("forward", "正向"),
  REVERSE("reverse", "反向");

  companion object {
    fun fromWire(raw: String?): PortForwardDirection =
      if (raw.equals("reverse", ignoreCase = true)) REVERSE else FORWARD
  }
}

data class PortForwardRule(
  val id: String = "",
  val name: String = "",
  val direction: PortForwardDirection = PortForwardDirection.FORWARD,
  val enabled: Boolean = true,
  val localPort: Int = 0,
  val remotePort: Int = 0,
  val remoteHost: String = "127.0.0.1",
  val localHost: String = "127.0.0.1",
)

data class PortForwardStatus(
  val ruleId: String = "",
  val direction: PortForwardDirection = PortForwardDirection.FORWARD,
  val enabled: Boolean = false,
  val active: Boolean = false,
  val localPort: Int = 0,
  val remotePort: Int = 0,
  val activeConns: Int = 0,
  val bytesTx: Long = 0L,
  val bytesRx: Long = 0L,
  val error: String = "",
)

val HOST_RESERVED_REVERSE_PORTS: Set<Int> = setOf(3389, 34880, 34881, 34890)

fun normalizePortForwardRules(rules: List<PortForwardRule>): List<PortForwardRule> {
  if (rules.isEmpty()) return emptyList()
  val seenIds = linkedSetOf<String>()
  return rules.mapIndexed { idx, r ->
    val baseId = r.id.trim().takeIf { it.isNotEmpty() && seenIds.add(it) }
      ?: "pf-${idx + 1}-${UUID.randomUUID().toString().take(8)}".also { seenIds.add(it) }
    r.copy(
      id = baseId,
      name = r.name.trim(),
      remoteHost = r.remoteHost.trim().ifBlank { "127.0.0.1" },
      localHost = r.localHost.trim().ifBlank { "127.0.0.1" },
    )
  }
}

fun validatePortForwardRules(rules: List<PortForwardRule>): String? {
  val usedFwdLocalPorts = hashSetOf<Int>()
  val usedRevRemotePorts = hashSetOf<Int>()
  for (rule in rules) {
    if (rule.localPort !in 1..65535 || rule.remotePort !in 1..65535) {
      return "端口号必须在 1 到 65535 之间"
    }
    if (!rule.enabled) continue
    if (rule.direction == PortForwardDirection.REVERSE) {
      if (rule.remotePort in HOST_RESERVED_REVERSE_PORTS) {
        return "被控端端口与内置远控服务端口（3389/34880/34881/34890）冲突"
      }
      if (!usedRevRemotePorts.add(rule.remotePort)) {
        return "启用中的反向映射被控端端口不能重复（:${rule.remotePort}）"
      }
    } else {
      if (!usedFwdLocalPorts.add(rule.localPort)) {
        return "启用中的正向映射本地端口不能重复（:${rule.localPort}）"
      }
    }
  }
  return null
}

const val FREE_P2P_GROUP_ID = "__ldq_free_p2p__"
const val FREE_P2P_GROUP_NAME = "LDQ免费P2P节点"

data class RelayPoolDisplayItem(
  val id: String,
  val name: String,
  val isFreeGroup: Boolean,
  val memberIds: List<String>,
  val manualEntry: RelayPoolEntry? = null,
  val p2pOnly: Boolean = false,
)

fun isFreeP2PRelayEntry(entry: RelayPoolEntry): Boolean = entry.presetKey.trim().isNotEmpty()

fun buildRelayPoolDisplayItems(pool: List<RelayPoolEntry>): List<RelayPoolDisplayItem> {
  if (pool.isEmpty()) return emptyList()
  val freeEntries = pool.filter(::isFreeP2PRelayEntry)
  val freeMemberIds = freeEntries.map { it.id }
  val freeAllP2POnly = freeEntries.isNotEmpty() && freeEntries.all { it.p2pOnly }
  val out = mutableListOf<RelayPoolDisplayItem>()
  var emittedFreeGroup = false
  for (entry in pool) {
    if (isFreeP2PRelayEntry(entry)) {
      if (!emittedFreeGroup) {
        emittedFreeGroup = true
        out.add(
          RelayPoolDisplayItem(
            id = FREE_P2P_GROUP_ID,
            name = FREE_P2P_GROUP_NAME,
            isFreeGroup = true,
            memberIds = freeMemberIds,
            manualEntry = null,
            p2pOnly = freeAllP2POnly,
          ),
        )
      }
      continue
    }
    out.add(
      RelayPoolDisplayItem(
        id = entry.id,
        name = entry.name,
        isFreeGroup = false,
        memberIds = listOf(entry.id),
        manualEntry = entry,
        p2pOnly = entry.p2pOnly,
      ),
    )
  }
  return out
}

fun reorderRelayPoolEntries(
  entries: List<RelayPoolEntry>,
  orderedIds: List<String>,
): List<RelayPoolEntry> {
  if (entries.size <= 1 || orderedIds.isEmpty()) return entries
  val freeEntries = entries.filter(::isFreeP2PRelayEntry)
  val freeIds = freeEntries.mapTo(hashSetOf()) { it.id }
  val byId = entries.associateBy { it.id }

  val out = ArrayList<RelayPoolEntry>(entries.size)
  val placed = HashSet<String>(entries.size)
  var freePlaced = false

  fun placeFreeGroup() {
    if (freePlaced || freeEntries.isEmpty()) return
    freePlaced = true
    for (fe in freeEntries) {
      if (placed.add(fe.id)) {
        out.add(fe)
      }
    }
  }

  for (rawId in orderedIds) {
    val id = rawId.trim()
    if (id.isEmpty()) continue
    if (id == FREE_P2P_GROUP_ID || id in freeIds) {
      placeFreeGroup()
      continue
    }
    val entry = byId[id] ?: continue
    if (placed.add(id)) {
      out.add(entry)
    }
  }
  for (entry in entries) {
    if (placed.add(entry.id)) {
      out.add(entry)
    }
  }
  return if (out.map { it.id } == entries.map { it.id }) entries else out
}

fun isRelayPoolDisplayItemSelected(
  item: RelayPoolDisplayItem,
  selectedIds: List<String>,
): Boolean {
  val selectedSet = selectedIds.mapTo(hashSetOf()) { it.trim() }
  return if (item.isFreeGroup) {
    selectedSet.contains(FREE_P2P_GROUP_ID) || item.memberIds.any { selectedSet.contains(it) }
  } else {
    selectedSet.contains(item.id)
  }
}

fun toggleRelayPoolDisplayItem(
  item: RelayPoolDisplayItem,
  selectedIds: List<String>,
): List<String> {
  val clean = selectedIds.map { it.trim() }.filter { it.isNotEmpty() }.distinct()
  return if (item.isFreeGroup) {
    val memberSet = item.memberIds.toHashSet()
    val isSelected = clean.contains(FREE_P2P_GROUP_ID) || clean.any { memberSet.contains(it) }
    val withoutFree = clean.filterNot { it == FREE_P2P_GROUP_ID || memberSet.contains(it) }
    if (isSelected) withoutFree else withoutFree + item.memberIds
  } else {
    if (clean.contains(item.id)) clean.filterNot { it == item.id } else clean + item.id
  }
}

fun expandRelayPoolIdsWithFreeGroup(ids: List<String>, pool: List<RelayPoolEntry>): List<String> {
  if (ids.isEmpty()) return emptyList()
  val validSet = pool.mapTo(hashSetOf()) { it.id }
  val freeIds = pool.filter(::isFreeP2PRelayEntry).map { it.id }
  val freeSet = freeIds.toHashSet()
  val hasAnyFree = ids.any { raw ->
    val id = raw.trim()
    id == FREE_P2P_GROUP_ID || freeSet.contains(id)
  }
  val out = mutableListOf<String>()
  val seen = hashSetOf<String>()
  fun appendAllFree() {
    for (fid in freeIds) {
      if (seen.add(fid)) out.add(fid)
    }
  }
  for (raw in ids) {
    val id = raw.trim()
    if (id.isEmpty()) continue
    if (id == FREE_P2P_GROUP_ID) {
      appendAllFree()
      continue
    }
    if (validSet.contains(id) && seen.add(id)) {
      out.add(id)
    }
  }
  if (hasAnyFree) {
    appendAllFree()
  }
  return out
}

fun filterValidRelayPoolIds(ids: List<String>, pool: List<RelayPoolEntry>): List<String> {
  val validSet = pool.mapTo(hashSetOf()) { it.id }
  return ids.map { it.trim() }.filter { it.isNotEmpty() && validSet.contains(it) }.distinct()
}

fun expandRelayPoolIds(pool: List<RelayPoolEntry>, ids: List<String>): List<RelayServerEntry> {
  val byId = pool.associateBy { it.id }
  val resolvedIds = expandRelayPoolIdsWithFreeGroup(ids, pool)
  val entries = resolvedIds.mapNotNull { id ->
    val item = byId[id] ?: return@mapNotNull null
    RelayServerEntry(
      addr = item.addr,
      token = item.token,
      name = item.name,
      presetKey = item.presetKey,
      p2pOnly = item.p2pOnly,
    )
  }
  return normalizeRelayServerEntries(entries)
}

fun bindProfileToRelayPool(
  profile: ConnectionProfile,
  selectedIds: List<String>,
  pool: List<RelayPoolEntry>,
): ConnectionProfile {
  val validIds = expandRelayPoolIdsWithFreeGroup(selectedIds, pool)
  val expanded = expandRelayPoolIds(pool, validIds)
  val uniformToken = expanded.map { it.token }.distinct().singleOrNull().orEmpty()
  return profile.copy(
    relayPoolIds = validIds,
    relayServers = expanded,
    tunnelServer = expanded.joinToString(",") { it.addr },
    tunnelServerToken = uniformToken,
  )
}

fun propagateRelayPoolToProfiles(
  pool: List<RelayPoolEntry>,
  profiles: List<ConnectionProfile>,
): List<ConnectionProfile> {
  return profiles.map { profile ->
    if (profile.relayPoolIds.isEmpty()) {
      profile
    } else {
      bindProfileToRelayPool(profile, profile.relayPoolIds, pool)
    }
  }
}

fun backfillRelayNamesIntoProfiles(
  pool: List<RelayPoolEntry>,
  profiles: List<ConnectionProfile>,
): List<ConnectionProfile> {
  if (pool.isEmpty() || profiles.isEmpty()) return profiles
  val entryById = pool.associateBy { it.id }
  val nameByKey = linkedMapOf<String, String>()
  pool.forEach { e ->
    val cleanName = e.name.trim()
    val k = canonicalRelayPoolKey(e.addr)
    if (cleanName.isNotEmpty() && k.isNotEmpty() && !nameByKey.containsKey(k)) {
      nameByKey[k] = cleanName
    }
  }
  if (nameByKey.isEmpty()) return profiles
  return profiles.map { profile ->
    if (profile.relayServers.isEmpty()) {
      profile
    } else {
      val boundNameByKey = linkedMapOf<String, String>()
      profile.relayPoolIds.forEach { id ->
        val e = entryById[id] ?: return@forEach
        val n = e.name.trim()
        val k = canonicalRelayPoolKey(e.addr)
        if (n.isNotEmpty() && k.isNotEmpty()) boundNameByKey[k] = n
      }
      var profChanged = false
      val nextRelays = profile.relayServers.map { rel ->
        val k = canonicalRelayPoolKey(rel.addr, profile.tunnelPort)
        val wantName = boundNameByKey[k] ?: nameByKey[k].orEmpty()
        if (wantName.isNotEmpty() && rel.name.trim() != wantName) {
          profChanged = true
          rel.copy(name = wantName)
        } else {
          rel
        }
      }
      if (profChanged) profile.copy(relayServers = nextRelays) else profile
    }
  }
}

fun bootstrapRelayPoolFromProfiles(
  existingPool: RelayPoolState,
  profiles: List<ConnectionProfile>,
): Pair<RelayPoolState, List<ConnectionProfile>> {
  if (existingPool.bootstrappedFromV1) {
    return existingPool to profiles
  }
  val mutablePool = normalizeRelayPoolEntries(existingPool.entries).toMutableList()
  val usedNames = mutablePool.mapTo(linkedSetOf()) { it.name }
  val keyToIdx = linkedMapOf<String, Int>()
  mutablePool.forEachIndexed { idx, e -> keyToIdx[canonicalRelayPoolKey(e.addr)] = idx }

  val updatedProfiles = profiles.map { p ->
    if (p.relayPoolIds.isNotEmpty()) {
      p
    } else {
      val resolved = p.resolvedRelayServers()
      if (resolved.isEmpty()) {
        p
      } else {
        val ids = mutableListOf<String>()
        for (rel in resolved) {
          val key = canonicalRelayPoolKey(rel.addr, p.tunnelPort)
          if (key.isEmpty()) continue
          val existingIdx = keyToIdx[key]
          if (existingIdx != null) {
            val cur = mutablePool[existingIdx]
            var nextCur = cur
            if (rel.token.isNotEmpty() && cur.token.isEmpty()) {
              nextCur = nextCur.copy(token = rel.token)
            }
            if (rel.presetKey.isNotBlank() && cur.presetKey.isBlank()) {
              nextCur = nextCur.copy(presetKey = rel.presetKey.trim())
            }
            if (rel.p2pOnly && !cur.p2pOnly) {
              nextCur = nextCur.copy(p2pOnly = true)
            }
            if (nextCur != cur) {
              mutablePool[existingIdx] = nextCur
            }
            ids.add(cur.id)
          } else {
            val name = rel.name.trim().ifBlank { suggestRelayPoolName(rel.addr, p.name, usedNames) }
            usedNames.add(name)
            val created = RelayPoolEntry(
              id = UUID.randomUUID().toString(),
              name = name,
              addr = rel.addr,
              token = rel.token,
              presetKey = rel.presetKey.trim(),
              p2pOnly = rel.p2pOnly,
            )
            keyToIdx[key] = mutablePool.size
            mutablePool.add(created)
            ids.add(created.id)
          }
        }
        p.copy(relayPoolIds = ids.distinct())
      }
    }
  }

  val defaultIds = existingPool.defaultPairIds
    .ifEmpty { mutablePool.map { it.id } }
    .let { filterValidRelayPoolIds(it, mutablePool) }
  val nextPool = RelayPoolState(
    entries = mutablePool,
    defaultPairIds = defaultIds,
    bootstrappedFromV1 = true,
    autoBootstrapDone = existingPool.autoBootstrapDone || updatedProfiles.isNotEmpty() || mutablePool.isNotEmpty(),
  )
  return nextPool to updatedProfiles
}

fun syncPairedRelaysIntoPool(
  existingPool: RelayPoolState,
  pairedEntries: List<RelayServerEntry>,
  sourceHostName: String,
): Pair<RelayPoolState, List<String>> {
  val mutablePool = normalizeRelayPoolEntries(existingPool.entries).toMutableList()
  val usedNames = mutablePool.mapTo(linkedSetOf()) { it.name }
  val keyToIdx = linkedMapOf<String, Int>()
  mutablePool.forEachIndexed { idx, e -> keyToIdx[canonicalRelayPoolKey(e.addr)] = idx }

  val matchedIds = mutableListOf<String>()
  for (rel in pairedEntries) {
    val cleanAddr = rel.addr.trim()
    val key = canonicalRelayPoolKey(cleanAddr)
    if (key.isEmpty()) continue
    val existingIdx = keyToIdx[key]
    if (existingIdx != null) {
      val cur = mutablePool[existingIdx]
      var nextCur = cur
      if (rel.token.isNotEmpty() && cur.token != rel.token) {
        nextCur = nextCur.copy(token = rel.token)
      }
      if (rel.presetKey.isNotBlank() && cur.presetKey.isBlank()) {
        nextCur = nextCur.copy(presetKey = rel.presetKey.trim())
      }
      if (rel.p2pOnly && !cur.p2pOnly) {
        nextCur = nextCur.copy(p2pOnly = true)
      }
      if (nextCur != cur) {
        mutablePool[existingIdx] = nextCur
      }
      matchedIds.add(cur.id)
    } else {
      val name = rel.name.trim().ifBlank { suggestRelayPoolName(cleanAddr, sourceHostName, usedNames) }
      usedNames.add(name)
      val created = RelayPoolEntry(
        id = UUID.randomUUID().toString(),
        name = name,
        addr = cleanAddr,
        token = rel.token,
        presetKey = rel.presetKey.trim(),
        p2pOnly = rel.p2pOnly,
      )
      keyToIdx[key] = mutablePool.size
      mutablePool.add(created)
      matchedIds.add(created.id)
    }
  }
  val nextPool = existingPool.copy(
    entries = mutablePool,
    defaultPairIds = filterValidRelayPoolIds(existingPool.defaultPairIds, mutablePool),
    bootstrappedFromV1 = true,
  )
  return nextPool to filterValidRelayPoolIds(matchedIds, mutablePool)
}

fun matchRelayPoolIdsForProfile(
  profile: ConnectionProfile,
  pool: List<RelayPoolEntry>,
): List<String> {
  if (profile.relayPoolIds.isNotEmpty()) {
    val valid = filterValidRelayPoolIds(profile.relayPoolIds, pool)
    if (valid.isNotEmpty()) return valid
  }
  val resolved = profile.resolvedRelayServers()
  if (resolved.isEmpty() || pool.isEmpty()) return emptyList()
  val keyToId = linkedMapOf<String, String>()
  pool.forEach { e ->
    val k = canonicalRelayPoolKey(e.addr)
    if (k.isNotEmpty() && !keyToId.containsKey(k)) {
      keyToId[k] = e.id
    }
  }
  return resolved.mapNotNull { rel ->
    keyToId[canonicalRelayPoolKey(rel.addr, profile.tunnelPort)]
  }.distinct()
}

/**
 * Resolves the initial checked relay pool IDs when opening a host configuration editor.
 *
 * Already-paired/tokenized profiles with no configured relay servers preserve an empty
 * selection (LAN-only mode) instead of auto-checking global defaults.
 */
fun initialEditorRelayPoolIds(
  profile: ConnectionProfile,
  pool: List<RelayPoolEntry>,
  defaultRelayIds: List<String>,
): List<String> {
  val matched = matchRelayPoolIdsForProfile(profile, pool)
  if (matched.isNotEmpty()) return matched
  if (profile.resolvedRelayServers().isNotEmpty()) return emptyList()
  if (profile.tunnelToken.isNotBlank()) return emptyList()
  return filterValidRelayPoolIds(defaultRelayIds, pool).ifEmpty { pool.map { it.id } }
}

/**
 * Normalizes transport mode when DIRECT_STREAM disables DIRECT_TCP.
 */
fun effectiveProfileTransportMode(
  sessionProtocol: SessionProtocol,
  transportMode: TransportMode,
): TransportMode =
  if (sessionProtocol == SessionProtocol.DIRECT_STREAM && transportMode == TransportMode.DIRECT_TCP) {
    TransportMode.P2P_FIRST
  } else {
    transportMode
  }

/**
 * Returns a user-facing reason when a profile configuration cannot be saved or applied yet,
 * or null when valid.
 *
 * P2P_FIRST profiles with a configured/paired tunnel token may omit all relay nodes (LAN-only),
 * whereas RELAY_ONLY requires at least one relay node.
 */
fun profileSaveBlockerMessage(
  sessionProtocol: SessionProtocol,
  transportMode: TransportMode,
  host: String,
  username: String,
  password: String,
  selectedRelayCount: Int,
  hasLegacyFallbackRelay: Boolean,
  tunnelToken: String,
): String? {
  val effectiveTransport = effectiveProfileTransportMode(sessionProtocol, transportMode)
  val hasRelayNode = selectedRelayCount > 0 || hasLegacyFallbackRelay
  when (effectiveTransport) {
    TransportMode.DIRECT_TCP ->
      if (host.isBlank()) return "直连模式需填写主机 IP 或域名"
    TransportMode.RELAY_ONLY ->
      if (!hasRelayNode) return "中继模式需至少选择一个中转节点"
    TransportMode.P2P_FIRST ->
      if (!hasRelayNode && tunnelToken.isBlank()) {
        return "未配对主机需至少选择一个中转节点（或填写隧道密钥后以仅局域网保存）"
      }
  }
  if (sessionProtocol == SessionProtocol.RDP && (username.isBlank() || password.isBlank())) {
    return "RDP 模式需填写 Windows 用户名与密码"
  }
  return null
}

fun normalizeHostOs(raw: String?): String =
  when (raw?.trim()?.lowercase()) {
    "windows", "win", "win32" -> "windows"
    "darwin", "mac", "macos", "osx" -> "darwin"
    "android" -> "android"
    "linux" -> "linux"
    else -> ""
  }

/**
 * Per-display resolution and DPI scale overrides stored on [ConnectionProfile].
 * `width == 0 || height == 0` keeps the display's native resolution; `scalePercent == 0` keeps native DPI scaling.
 */
data class DisplayOverrideConfig(
  val width: Int = 0,
  val height: Int = 0,
  val scalePercent: Int = 0,
) {
  val isEmpty: Boolean
    get() = (width <= 0 || height <= 0) && scalePercent <= 0

  fun normalized(): DisplayOverrideConfig {
    val (nw, nh) = if (width in 320..7680 && height in 240..4320) {
      (width and 1.inv()) to (height and 1.inv())
    } else {
      0 to 0
    }
    val ns = if (scalePercent <= 0) 0 else scalePercent.coerceIn(100, 300)
    return DisplayOverrideConfig(width = nw, height = nh, scalePercent = ns)
  }
}

/**
 * Saved Windows or macOS remote desktop connection profile.
 */
data class ConnectionProfile(
  val id: String = UUID.randomUUID().toString(),
  val name: String,
  val host: String,
  val port: Int = 3389,
  val username: String = "",
  val password: String = "",
  val unlockPassword: String = "",
  val domain: String = "",
  val terminalUsername: String = "",
  val terminalPassword: String = "",
  val terminalDomain: String = "",
  val hostOs: String = "",
  val hostHeadless: Boolean = false,
  val hostScreenWidth: Int = 0,
  val hostScreenHeight: Int = 0,
  val androidResolutionMode: String = AndroidResolutionPolicy.MODE_AUTO,
  val linuxScaleMode: String = LINUX_SCALE_MODE_PROPORTIONAL,
  val sessionProtocol: SessionProtocol = SessionProtocol.RDP,
  val width: Int = DeviceDisplayResolver.FALLBACK_WIDTH,
  val height: Int = DeviceDisplayResolver.FALLBACK_HEIGHT,
  val streamFps: Int = 60,
  val preferHevc: Boolean = true,
  val scalePercent: Int = 100,
  val streamScalePercent: Int = 0, // 0 = keep Windows current/default DPI scaling
  val codecMode: CodecMode = CodecMode.AVC420,
  val targetBitrateMbps: Int = 0, // 0 = auto / unlimited
  val transportMode: TransportMode = TransportMode.P2P_FIRST,
  val autoSwitchRelay: Boolean = true,
  val aggressivePunch: Boolean = true,
  val idlePrewarmMode: IdlePrewarmMode = IdlePrewarmMode.LAN,
  val punchStrength: PunchStrength = PunchStrength.AUTO,
  val punchStrengthUpdatedAtMs: Long = 0L,
  val tunnelServer: String = "",
  val tunnelPort: Int = 34880,
  val tunnelRoom: String = "win-pc",
  val tunnelToken: String = "",
  val tunnelServerToken: String = "",
  val relayServers: List<RelayServerEntry> = emptyList(),
  val relayPoolIds: List<String> = emptyList(),
  val peerCertFingerprint: String = "",
  val peerClientFingerprint: String = "",
  val peerPairedAtMs: Long = 0L,
  val directCertFingerprint: String = "",
  val wallpaperHash: String = "",
  val usePointerCapture: Boolean = true,
  val interceptSystemKeys: Boolean = true,
  val redirectAudio: Boolean = true,
  val audioVolume: Int = 100,
  val redirectMicrophone: Boolean = false,
  val microphoneCodec: String = "pcm",
  val showMicFloatingButton: Boolean = false,
  val muteWhenUnfocused: Boolean = true,
  val redirectClipboard: Boolean = true,
  val blockHostInput: Boolean = false,
  val useVirtualDisplay: Boolean = true,
  val privacyScreen: Boolean = true,
  val autoUnlockWindows: Boolean = false,
  val lockOnDisconnect: Boolean = false,
  val requireAuthBeforeConnect: Boolean = false,
  val androidKeepUnlocked: Boolean = false,
  val androidDimScreen: Boolean = false,
  val touchInputMode: TouchInputMode = TouchInputMode.FULLSCREEN_TOUCHPAD,
  val showTouchpadMouseButtons: Boolean = false,
  val naturalScroll: Boolean = true,
  val threeFingerDrag: Boolean = false,
  val pointerAcceleration: Boolean = false,
  val windowsNativeTouchGestures: Boolean = true,
  val windowsNativeStylus: Boolean = true,
  val stylusSideButtonAsEraser: Boolean = false,
  val mouseSensitivity: Float = 1.0f,
  val physicalMouseSensitivity: Float = 1.0f,
  val selectedDisplayId: String = "",
  val displayOverrides: Map<String, DisplayOverrideConfig> = emptyMap(),
  val overlayHintIps: List<String> = emptyList(),
  val portForwards: List<PortForwardRule> = emptyList(),
  val videoEncoder: String = "",
  val hostVideoEncoders: HostVideoEncoderCapabilities = HostVideoEncoderCapabilities(),
) {
  val isMacOsHost: Boolean
    get() = normalizeHostOs(hostOs) == "darwin"

  val isAndroidHost: Boolean
    get() = normalizeHostOs(hostOs) == "android"

  val isLinuxHost: Boolean
    get() = normalizeHostOs(hostOs) == "linux"

  val isWindowsHost: Boolean
    get() = !isMacOsHost && !isAndroidHost && !isLinuxHost

  val isStreamOnlyHost: Boolean
    get() = isMacOsHost || isAndroidHost || isLinuxHost

  val supportsHostVideoEncoderSelection: Boolean
    get() = (isWindowsHost || isLinuxHost) && sessionProtocol == SessionProtocol.DIRECT_STREAM

  val supportsStreamMicrophone: Boolean
    get() = (isWindowsHost || isLinuxHost || isMacOsHost) && sessionProtocol == SessionProtocol.DIRECT_STREAM

  // Session edits may keep an existing grant, but cannot grant access to another computer.
  internal fun retainRdpMicrophoneFrom(previous: ConnectionProfile): ConnectionProfile {
    if (!redirectMicrophone) return this
    val sameTarget = if (transportMode == TransportMode.DIRECT_TCP || previous.transportMode == TransportMode.DIRECT_TCP) {
      transportMode == previous.transportMode && host.trim().equals(previous.host.trim(), ignoreCase = true) &&
        port == previous.port
    } else {
      tunnelRoom == previous.tunnelRoom &&
        peerCertFingerprint.trim().equals(previous.peerCertFingerprint.trim(), ignoreCase = true)
    }
    return if (sameTarget && previous.redirectMicrophone && previous.sessionProtocol == SessionProtocol.RDP &&
      sessionProtocol == SessionProtocol.RDP && isWindowsHost && !hostHeadless
    ) this else copy(redirectMicrophone = false)
  }

  val supportsWindowsNativeTouch: Boolean
    get() = isWindowsHost && sessionProtocol == SessionProtocol.DIRECT_STREAM

  val supportsWindowsNativeStylus: Boolean
    get() = supportsWindowsNativeTouch

  fun overrideForDisplay(displayId: String): DisplayOverrideConfig =
    displayOverrides[displayId]?.normalized() ?: DisplayOverrideConfig()

  fun withDisplayOverride(
    displayId: String,
    overrideWidth: Int,
    overrideHeight: Int,
    overrideScalePercent: Int,
  ): ConnectionProfile {
    val cleanId = displayId.trim()
    if (cleanId.isEmpty() || cleanId == "vdd") {
      return copy(
        width = if (overrideWidth > 0 && overrideHeight > 0) overrideWidth else width,
        height = if (overrideWidth > 0 && overrideHeight > 0) overrideHeight else height,
      ).withUnifiedScale(overrideScalePercent)
    }
    val norm = DisplayOverrideConfig(overrideWidth, overrideHeight, overrideScalePercent).normalized()
    val nextMap = displayOverrides.toMutableMap()
    if (norm.isEmpty) {
      nextMap.remove(cleanId)
    } else {
      nextMap[cleanId] = norm
    }
    return copy(displayOverrides = nextMap)
  }

  val usesNativeMultiTouch: Boolean
    get() = touchInputMode == TouchInputMode.DIRECT_TOUCH && (isAndroidHost || supportsWindowsNativeTouch)

  val supportsPerWindowMute: Boolean
    get() = sessionProtocol == SessionProtocol.DIRECT_STREAM

  fun fallbackDisplayName(): String = when {
    isMacOsHost -> "Mac 主机"
    isLinuxHost -> "Linux 主机"
    isAndroidHost -> "Android 设备"
    else -> "Windows 主机"
  }

  /**
   * Returns the unified Windows DPI scaling preference across RDP and DirectStream
   * (`0` = default 100%/host native, otherwise `100..500`).
   */
  fun resolvedUnifiedScale(): Int {
    if (streamScalePercent > 0) return streamScalePercent.coerceIn(100, 500)
    return if (scalePercent in 100..500 && scalePercent != 100) scalePercent else 0
  }

  /**
   * Returns the concrete Windows DesktopScaleFactor percentage passed to FreeRDP (`100..500`).
   */
  fun resolvedRdpScalePercent(): Int =
    effectiveRdpDesktopScale(resolvedUnifiedScale())

  /**
   * Returns a copy with both [streamScalePercent] and [scalePercent] synchronized so switching
   * between RDP and DirectStream keeps identical Windows DPI scaling.
   */
  fun withUnifiedScale(scale: Int): ConnectionProfile {
    val normalized = normalizeUnifiedScale(scale)
    return copy(
      streamScalePercent = normalized,
      scalePercent = effectiveRdpDesktopScale(normalized),
    )
  }

  /**
   * Returns normalized explicit [relayServers] when configured, or synthesizes entries
   * from legacy [tunnelServer]/[tunnelPort]/[tunnelServerToken] fields.
   */
  fun resolvedRelayServers(): List<RelayServerEntry> {
    val explicit = normalizeRelayServerEntries(relayServers)
    if (explicit.isNotEmpty()) return explicit
    val rawParts = tunnelServer.split(',', ';').map { it.trim() }.filter { it.isNotEmpty() }
    if (rawParts.isEmpty()) return emptyList()
    return normalizeRelayServerEntries(
      rawParts.map { part ->
        RelayServerEntry(
          addr = formatRelayAddrWithDefaultPort(part, tunnelPort),
          token = tunnelServerToken.trim(),
        )
      }
    )
  }

  /**
   * Returns whether at least one relay server address is configured.
   */
  fun hasConfiguredRelayServer(): Boolean =
    resolvedRelayServers().isNotEmpty() || tunnelServer.isNotBlank()

  companion object {
    val RESOLUTION_PRESETS: List<Pair<String, Pair<Int, Int>>> =
      DeviceDisplayResolver.buildResolutionPresets(
        DeviceDisplayResolver.FALLBACK_WIDTH,
        DeviceDisplayResolver.FALLBACK_HEIGHT,
      ).map { it.editorLabel to (it.width to it.height) }

    val UNIFIED_SCALE_PRESETS: List<Int> = listOf(0, 100, 125, 150, 175, 200, 225, 250)

    val SCALE_PRESETS: List<Int> = UNIFIED_SCALE_PRESETS

    val STREAM_SCALE_PRESETS: List<Int> = UNIFIED_SCALE_PRESETS

    fun normalizeUnifiedScale(rawScale: Int): Int =
      if (rawScale <= 0) 0 else rawScale.coerceIn(100, 500)

    fun effectiveRdpDesktopScale(unifiedScale: Int): Int =
      if (unifiedScale <= 0) 100 else unifiedScale.coerceIn(100, 500)

    val FPS_PRESETS: List<Int> = listOf(30, 60, 90, 120)

    const val MAX_STREAM_BITRATE_MBPS: Int = 200

    val BITRATE_PRESETS_MBPS: List<Int> = listOf(0, 2, 5, 15, 30, 60, 120, 200)

    /**
     * Maps target bitrate (1..200 Mbps) to normalized slider progress (0f..1f) using an inverse
     * quadratic curve so lower bitrates occupy more track width ("slow first, then fast").
     */
    fun bitrateMbpsToSliderProgress(mbps: Int): Float {
      val clamped = mbps.coerceIn(1, MAX_STREAM_BITRATE_MBPS)
      val span = (MAX_STREAM_BITRATE_MBPS - 1).toDouble()
      return sqrt((clamped - 1).toDouble() / span).toFloat().coerceIn(0f, 1f)
    }

    /**
     * Maps normalized slider progress (0f..1f) back to target bitrate (1..200 Mbps).
     */
    fun sliderProgressToBitrateMbps(progress: Float): Int {
      val f = progress.coerceIn(0f, 1f).toDouble()
      val span = (MAX_STREAM_BITRATE_MBPS - 1).toDouble()
      return (1.0 + span * f * f).roundToInt().coerceIn(1, MAX_STREAM_BITRATE_MBPS)
    }

    private fun stripDefaultPortFromSpec(raw: String): String {
      val trimmed = raw.trim()
      if (trimmed.isEmpty()) return ""
      if (trimmed.startsWith("[")) {
        val closeIdx = trimmed.indexOf(']')
        if (closeIdx > 0) {
          return trimmed.substring(1, closeIdx)
        }
      }
      val firstColon = trimmed.indexOf(':')
      val lastColon = trimmed.lastIndexOf(':')
      return if (firstColon >= 0 && firstColon == lastColon) {
        trimmed.substring(0, firstColon)
      } else {
        trimmed
      }
    }

    fun isDirectTargetMirroringTunnelServer(
      host: String,
      tunnelServer: String,
      tunnelPort: Int = 34880,
      relayServers: List<RelayServerEntry> = emptyList(),
    ): Boolean {
      val cleanHost = host.trim()
      if (cleanHost.isEmpty()) return false
      val cleanServer = tunnelServer.trim()
      if (cleanServer.isNotEmpty() && cleanHost.equals(cleanServer, ignoreCase = true)) return true
      val resolved = normalizeRelayServerEntries(relayServers)
      if (cleanServer.isEmpty() && resolved.isEmpty()) return false

      val bareHost = stripDefaultPortFromSpec(cleanHost)
      val entries = if (resolved.isNotEmpty()) {
        resolved.map { it.addr }
      } else {
        cleanServer.split(',', ';').map { it.trim() }.filter { it.isNotEmpty() }
      }
      return entries.any { entry ->
        val entryBare = stripDefaultPortFromSpec(entry)
        val entryWithPort = if (entry.contains(':')) entry else "$entry:$tunnelPort"
        cleanHost.equals(entry, ignoreCase = true) ||
          cleanHost.equals(entryWithPort, ignoreCase = true) ||
          bareHost.equals(entryBare, ignoreCase = true)
      }
    }
  }
}

const val MAX_OVERLAY_HINT_IPS = 4

private fun isIpLiteralSyntax(raw: String): Boolean {
  if (raw.isEmpty()) return false
  return if (raw.contains(':')) {
    raw.all { it.isDigit() || (it in 'a'..'f') || (it in 'A'..'F') || it == ':' || it == '.' }
  } else {
    raw.all { it.isDigit() || it == '.' }
  }
}

private fun parseNormalizedUnicastIp(raw: String, allowGlobalUnicast: Boolean): String? {
  var host = raw.trim()
  if (host.isEmpty()) return null
  if (host.startsWith('[')) {
    val closeIdx = host.indexOf(']')
    if (closeIdx <= 1) return null
    host = host.substring(1, closeIdx)
  } else {
    val firstColon = host.indexOf(':')
    val lastColon = host.lastIndexOf(':')
    if (firstColon > 0 && firstColon == lastColon) {
      val portPart = host.substring(firstColon + 1)
      if (portPart.all { it.isDigit() }) {
        host = host.substring(0, firstColon)
      }
    }
  }
  host = host.substringBefore('%').trim()
  if (!isIpLiteralSyntax(host)) return null
  val addr = runCatching { InetAddress.getByName(host) }.getOrNull() ?: return null
  if (addr.isLoopbackAddress || addr.isLinkLocalAddress || addr.isMulticastAddress || addr.isAnyLocalAddress) {
    return null
  }
  return when (addr) {
    is Inet4Address -> {
      val b = addr.address
      val b0 = b[0].toInt() and 0xFF
      val b1 = b[1].toInt() and 0xFF
      if (b0 == 28 || (b0 == 198 && (b1 == 18 || b1 == 19))) return null
      if (b0 == 255 && b1 == 255 && (b[2].toInt() and 0xFF) == 255 && (b[3].toInt() and 0xFF) == 255) return null
      val isCgnat = b0 == 100 && (b1 in 64..127)
      if (!allowGlobalUnicast && !addr.isSiteLocalAddress && !isCgnat) return null
      addr.hostAddress
    }
    is Inet6Address -> {
      val b = addr.address
      val isFakeIpV6 = (b[0].toInt() and 0xFF) == 0xFD &&
        (b[1].toInt() and 0xFF) == 0xFE &&
        (b[2].toInt() and 0xFF) == 0xDC &&
        (b[3].toInt() and 0xFF) == 0xBA &&
        (b[4].toInt() and 0xFF) == 0x98 &&
        (b[5].toInt() and 0xFF) == 0x76
      if (isFakeIpV6) return null
      val b0 = b[0].toInt() and 0xFF
      val isUla = (b0 and 0xFE) == 0xFC
      if (!allowGlobalUnicast && !isUla) return null
      addr.hostAddress?.substringBefore('%')?.takeIf { it.isNotBlank() }
    }
    else -> null
  }
}

fun normalizeOverlayHintIps(raw: Iterable<String>, maxCount: Int = MAX_OVERLAY_HINT_IPS): List<String> {
  val cap = maxCount.coerceAtLeast(1)
  val out = LinkedHashSet<String>()
  for (item in raw) {
    val norm = parseNormalizedUnicastIp(item, allowGlobalUnicast = false) ?: continue
    out.add(norm)
    if (out.size >= cap) break
  }
  return out.toList()
}

fun mergeOverlayHintIps(
  preferred: Iterable<String>,
  existing: Iterable<String>,
  maxCount: Int = MAX_OVERLAY_HINT_IPS,
): List<String> {
  val combined = ArrayList<String>()
  preferred.forEach { combined.add(it) }
  existing.forEach { combined.add(it) }
  return normalizeOverlayHintIps(combined, maxCount)
}

fun splitManualPeerHintIps(raw: String, maxCount: Int = MAX_OVERLAY_HINT_IPS): List<String> {
  val trimmed = raw.trim()
  if (trimmed.isEmpty()) return emptyList()
  val cap = maxCount.coerceAtLeast(1)
  val out = LinkedHashSet<String>()
  for (token in trimmed.split(',', ';', ' ', '\t', '\n', '\r')) {
    val norm = parseNormalizedUnicastIp(token, allowGlobalUnicast = true) ?: continue
    out.add(norm)
    if (out.size >= cap) break
  }
  return out.toList()
}

data class HostVideoEncoderInfo(
  val id: String,
  val vendor: String = "",
  val adapterName: String = "",
  val encoderName: String = "",
  val supportsHevc: Boolean = true,
  val supportsH264: Boolean = true,
)

data class HostVideoEncoderCapabilities(
  val supported: Boolean = false,
  val detected: Boolean = false,
  val cpuAvailable: Boolean = true,
  val hardwareEncoders: List<HostVideoEncoderInfo> = emptyList(),
)

data class VideoEncoderOptionItem(
  val id: String,
  val label: String,
  val enabled: Boolean = true,
)

fun normalizeVideoEncoderPreference(raw: String?): String {
  val s = raw.orEmpty().trim().lowercase()
  return when {
    s.isEmpty() || s == "auto" || s == "hw" || s == "hardware" || s == "gpu" -> ""
    s == "cpu" || s == "sw" || s == "software" -> "cpu"
    s == "nvidia" || s == "nvenc" || s == "gpu:nvidia" -> "gpu:nvidia"
    s == "intel" || s == "qsv" || s == "quicksync" || s == "gpu:intel" -> "gpu:intel"
    s == "amd" || s == "amf" || s == "radeon" || s == "gpu:amd" -> "gpu:amd"
    s == "qualcomm" || s == "adreno" || s == "qcom" || s == "gpu:qualcomm" -> "gpu:qualcomm"
    s == "vaapi" || s == "gpu:vaapi" -> "gpu:vaapi"
    s.startsWith("gpu:") -> {
      val suffix = s.removePrefix("gpu:")
      if (suffix.length in 1..32 && suffix.all { it in 'a'..'z' || it in '0'..'9' || it == '_' || it == '-' }) {
        "gpu:$suffix"
      } else {
        ""
      }
    }
    else -> ""
  }
}

fun buildVideoEncoderOptions(
  caps: HostVideoEncoderCapabilities?,
  selectedEncoder: String?,
): Pair<List<VideoEncoderOptionItem>, String> {
  val hwList = caps?.hardwareEncoders.orEmpty()
  val detected = caps?.detected == true
  var effective = normalizeVideoEncoderPreference(selectedEncoder)
  if (detected && hwList.isEmpty()) {
    effective = "cpu"
  } else if (detected && hwList.size == 1 && effective == hwList[0].id) {
    effective = ""
  }
  val options = buildList {
    when {
      detected && hwList.isEmpty() -> {
        add(VideoEncoderOptionItem(id = "", label = "显卡优先（无可用显卡）", enabled = false))
        add(VideoEncoderOptionItem(id = "cpu", label = "CPU 软件编码", enabled = true))
      }
      detected && hwList.size == 1 -> {
        val hw = hwList[0]
        val gpuLabel = hw.adapterName.ifBlank { hw.encoderName }.ifBlank { hw.vendor.ifBlank { hw.id } }
        add(VideoEncoderOptionItem(id = "", label = "显卡优先 ($gpuLabel)", enabled = true))
        add(VideoEncoderOptionItem(id = "cpu", label = "CPU 软件编码", enabled = true))
      }
      detected && hwList.size >= 2 -> {
        add(VideoEncoderOptionItem(id = "", label = "硬件编码优先", enabled = true))
        hwList.forEach { hw ->
          val gpuLabel = hw.adapterName.ifBlank { hw.encoderName }.ifBlank { hw.id }
          add(VideoEncoderOptionItem(id = hw.id, label = gpuLabel, enabled = true))
        }
        add(VideoEncoderOptionItem(id = "cpu", label = "CPU 软件编码", enabled = true))
      }
      else -> {
        add(VideoEncoderOptionItem(id = "", label = "硬件编码优先", enabled = true))
        add(VideoEncoderOptionItem(id = "cpu", label = "CPU 软件编码", enabled = true))
      }
    }
    if (effective.isNotEmpty() && none { it.id == effective }) {
      add(VideoEncoderOptionItem(id = effective, label = "$effective（当前设置）", enabled = true))
    }
  }
  return options to effective
}

fun resolveVideoEncoderSubtitle(
  caps: HostVideoEncoderCapabilities?,
  selectedEncoder: String?,
  activeEncoderName: String = "",
  activeCodec: String = "",
): String {
  val hwList = caps?.hardwareEncoders.orEmpty()
  val detected = caps?.detected == true
  if (detected && hwList.isEmpty()) {
    return "未检测到可用硬件编码器，当前使用 CPU 软件编码"
  }
  if (activeEncoderName.isNotBlank()) {
    val codecSuffix = if (activeCodec.isNotBlank()) " ($activeCodec)" else ""
    return "当前生效: $activeEncoderName$codecSuffix"
  }
  val norm = normalizeVideoEncoderPreference(selectedEncoder)
  if (norm == "cpu") {
    return "强制使用 CPU 软件编码"
  }
  if (norm.startsWith("gpu:")) {
    val matched = hwList.firstOrNull { it.id == norm }
    val gpuName = matched?.adapterName?.ifBlank { matched.encoderName } ?: norm.removePrefix("gpu:").uppercase()
    return "指定 $gpuName 硬件编码，跨卡自动高速直传"
  }
  return "优先使用屏幕所在显卡硬件编码，不可用时自动回退 CPU"
}

const val LINUX_SCALE_MODE_PROPORTIONAL = "proportional"
const val LINUX_SCALE_MODE_FRACTIONAL = "fractional"

fun normalizeLinuxScaleMode(raw: String?): String = when (raw?.trim()?.lowercase()) {
  LINUX_SCALE_MODE_FRACTIONAL, "hidpi", "supersample" -> LINUX_SCALE_MODE_FRACTIONAL
  else -> LINUX_SCALE_MODE_PROPORTIONAL
}

fun linuxScaleModeLabel(raw: String?): String = when (normalizeLinuxScaleMode(raw)) {
  LINUX_SCALE_MODE_FRACTIONAL -> "分数缩放"
  else -> "等比放大"
}

fun linuxScaleModeSubtitle(raw: String?): String = when (normalizeLinuxScaleMode(raw)) {
  LINUX_SCALE_MODE_FRACTIONAL -> "启用桌面高分缩放，文字更锐利；X11 下部分应用可能缩放异常且显卡占用较高"
  else -> "按逻辑分辨率等比放大，兼容全部应用且显卡占用更低（推荐）"
}

fun clampAudioVolume(percent: Int): Int = percent.coerceIn(0, 100)

fun normalizeMicrophoneCodec(raw: String?): String =
  if (raw?.trim().equals("opus", ignoreCase = true)) "opus" else "pcm"
