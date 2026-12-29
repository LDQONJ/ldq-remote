package com.ldq.rdp.update

import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.FREE_P2P_GROUP_ID
import com.ldq.rdp.model.FREE_P2P_GROUP_NAME
import com.ldq.rdp.model.RelayPoolEntry
import com.ldq.rdp.model.RelayPoolState
import com.ldq.rdp.model.RelayServerEntry
import com.ldq.rdp.model.bindProfileToRelayPool
import com.ldq.rdp.model.buildRelayPoolDisplayItems
import com.ldq.rdp.model.expandRelayPoolIds
import com.ldq.rdp.model.isRelayPoolDisplayItemSelected
import com.ldq.rdp.model.toggleRelayPoolDisplayItem
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class FreeP2PNodeSyncTest {

  @Test
  fun resolveFetchUrlAppliesMirrorOnlyToGitHub() {
    val mirror = "https://ghfast.top/"
    val gh = "https://github.com/LDQONJ/ldq-remote/releases/download/latest-manifest/free-p2p-nodes.json"
    assertEquals(mirror + gh, resolveFreeP2PNodesFetchUrl(gh, mirror))

    val custom = "https://nodes.mydomain.com/free-p2p.json"
    assertEquals(custom, resolveFreeP2PNodesFetchUrl(custom, mirror))
  }

  @Test
  fun syncUpsertRotatesDomainAndPropagatesToBoundProfileWithoutDuplicates() {
    val v1 = parseFreeP2PNodesManifest(
      """
      {
        "schemaVersion": 1,
        "updatedAt": "2026-11-30T10:00:00Z",
        "nodes": [
          {
            "presetKey": "ldq-free-p2p-main",
            "name": "LDQ 免费 P2P 节点",
            "addr": "p2p1.ldq.test:34880",
            "token": "tok-v1",
            "p2pOnly": true,
            "enabled": true
          }
        ]
      }
      """.trimIndent(),
    )

    val privateEntry = RelayPoolEntry(
      id = "id-private",
      name = "我的自建节点",
      addr = "priv.ldq.test:34880",
      token = "priv-tok",
    )
    val manualSameAddr = RelayPoolEntry(
      id = "id-hk-manual",
      name = "手动加的HK",
      addr = "hk.ldq.test:34880",
      token = "old-hk-tok",
    )

    val initState = RelayPoolState(
      entries = listOf(privateEntry, manualSameAddr),
      defaultPairIds = emptyList(),
      bootstrappedFromV1 = true,
    )
    var nextSeq = 1
    val out1 = mergeFreeP2PNodes(
      currentState = initState,
      currentProfiles = emptyList(),
      manifest = v1,
      generateId = { "gen-${nextSeq++}" },
    )
    assertEquals(1, out1.added)
    assertEquals(0, out1.updated)
    assertEquals(3, out1.poolState.entries.size)
    assertEquals(listOf("gen-1"), out1.poolState.defaultPairIds)
    assertTrue(out1.poolState.entries.last().p2pOnly)

    val pairedProfile = bindProfileToRelayPool(
      profile = ConnectionProfile(
        id = "pc-1",
        name = "主力电脑",
        host = "127.0.0.1",
        tunnelRoom = "pc-room",
        tunnelToken = "room-secret",
        relayServers = listOf(RelayServerEntry(addr = "priv.ldq.test:34880", token = "priv-tok")),
      ),
      selectedIds = listOf("id-private", "gen-1", "id-hk-manual"),
      pool = out1.poolState.entries,
    )

    // Phase 2: rotate main node domain/port/token & adopt hk.ldq.test by canonical address.
    val v2 = parseFreeP2PNodesManifest(
      """
      {
        "schemaVersion": 1,
        "updatedAt": "2026-12-01T10:00:00Z",
        "nodes": [
          {
            "presetKey": "ldq-free-p2p-main",
            "name": "LDQ 免费 P2P 节点(新)",
            "addr": "p2p2.ldq.test:35880",
            "token": "tok-v2",
            "p2pOnly": true
          },
          {
            "presetKey": "ldq-free-p2p-hk",
            "name": "LDQ 免费 P2P 香港",
            "addr": "hk.ldq.test:34880",
            "token": "hk-tok-new",
            "p2pOnly": true
          }
        ]
      }
      """.trimIndent(),
    )
    val out2 = mergeFreeP2PNodes(
      currentState = out1.poolState,
      currentProfiles = listOf(pairedProfile),
      manifest = v2,
      generateId = { "gen-${nextSeq++}" },
    )
    assertEquals(0, out2.added)
    assertEquals(2, out2.updated)
    assertEquals(3, out2.poolState.entries.size)
    assertTrue(out2.profilesChanged)
    assertEquals(1, out2.boundProfilesCount)

    val updatedProfile = out2.profiles.single()
    assertEquals(listOf("id-private", "gen-1", "id-hk-manual"), updatedProfile.relayPoolIds)
    assertEquals("p2p2.ldq.test:35880", updatedProfile.relayServers[1].addr)
    assertEquals("tok-v2", updatedProfile.relayServers[1].token)
    assertEquals("hk-tok-new", updatedProfile.relayServers[2].token)

    // Phase 3: disable ldq-free-p2p-main upstream -> removed cleanly, manual node kept.
    val v3 = parseFreeP2PNodesManifest(
      """
      {
        "schemaVersion": 1,
        "nodes": [
          {
            "presetKey": "ldq-free-p2p-main",
            "name": "LDQ 免费 P2P 节点(新)",
            "addr": "p2p2.ldq.test:35880",
            "enabled": false
          },
          {
            "presetKey": "ldq-free-p2p-hk",
            "name": "LDQ 免费 P2P 香港",
            "addr": "hk.ldq.test:34880",
            "token": "hk-tok-new",
            "p2pOnly": true
          }
        ]
      }
      """.trimIndent(),
    )
    val out3 = mergeFreeP2PNodes(
      currentState = out2.poolState,
      currentProfiles = out2.profiles,
      manifest = v3,
    )
    assertEquals(1, out3.removed)
    assertEquals(2, out3.poolState.entries.size)
    assertEquals(listOf("id-private", "id-hk-manual"), out3.profiles.single().relayPoolIds)
    assertFalse(out3.poolState.entries.any { it.presetKey == "ldq-free-p2p-main" })
  }

  @Test
  fun replacingAllFreePresetsPreservesGroupAndPrivateSelections() {
    val privateNode = RelayPoolEntry(id = "mine", name = "自建", addr = "private.test:34880", token = "local", p2pOnly = true)
    val old = RelayPoolEntry(id = "old", name = "Free", addr = "old.test:34880", presetKey = "old-key")
    val state = RelayPoolState(entries = listOf(privateNode, old), defaultPairIds = listOf("mine", "old"))
    fun profile(id: String, vararg ids: String) = bindProfileToRelayPool(
      ConnectionProfile(id = id, name = id, host = "127.0.0.1"), ids.toList(), state.entries,
    )
    val privateOnly = profile("pc3", "mine")
    val manifest = parseFreeP2PNodesManifest(
      """{"nodes":[{"presetKey":"new","addr":"new.test:34880","token":"new-token"},{"addr":"other.test:34880"}]}""",
    )
    var seq = 1
    val result = mergeFreeP2PNodes(
      currentState = state,
      currentProfiles = listOf(profile("pc1", "old"), profile("pc2", "mine", "old"), privateOnly),
      manifest = manifest,
      currentHostRelayIds = listOf("mine", "old"),
      generateId = { "new-${seq++}" },
    )
    val group = listOf("new-1", "new-2")
    val mixed = listOf("mine") + group
    assertEquals(group, result.profiles[0].relayPoolIds)
    assertEquals("new-token", result.profiles[0].relayServers.first().token)
    assertEquals(mixed, result.profiles[1].relayPoolIds)
    assertEquals("local", result.profiles[1].relayServers.first().token)
    assertEquals(privateOnly, result.profiles[2])
    assertEquals(mixed, result.hostRelayPoolIds)
    assertEquals(mixed, result.poolState.defaultPairIds)

    val again = mergeFreeP2PNodes(result.poolState, result.profiles, manifest)
    assertFalse(again.profilesChanged)

    val disabled = parseFreeP2PNodesManifest("""{"nodes":[{"presetKey":"old-key","enabled":false}]}""")
    val off = mergeFreeP2PNodes(state, listOf(profile("pc1", "old"), profile("pc2", "mine", "old")), disabled)
    assertTrue(off.profiles[0].relayPoolIds.isEmpty())
    assertEquals(listOf("mine"), off.profiles[1].relayPoolIds)
  }

  @Test
  fun freshBootstrapChecksExistingStateAndAutoMountsHostRelaysWithRebindAndPrune() {
    assertTrue(
      shouldAutoBootstrapFreeP2P(
        poolState = RelayPoolState(),
        profiles = emptyList(),
        hostRelayIds = emptyList(),
      ),
    )
    assertFalse(
      shouldAutoBootstrapFreeP2P(
        poolState = RelayPoolState(autoBootstrapDone = true),
        profiles = emptyList(),
        hostRelayIds = emptyList(),
      ),
    )
    assertFalse(
      shouldAutoBootstrapFreeP2P(
        poolState = RelayPoolState(entries = listOf(RelayPoolEntry(id = "e1", name = "n", addr = "a:34880"))),
        profiles = emptyList(),
        hostRelayIds = emptyList(),
      ),
    )
    assertFalse(
      shouldAutoBootstrapFreeP2P(
        poolState = RelayPoolState(),
        profiles = listOf(ConnectionProfile(id = "p1", name = "pc", host = "127.0.0.1")),
        hostRelayIds = emptyList(),
      ),
    )
    assertFalse(
      shouldAutoBootstrapFreeP2P(
        poolState = RelayPoolState(),
        profiles = emptyList(),
        hostRelayIds = listOf("h1"),
      ),
    )

    val m1 = parseFreeP2PNodesManifest(
      """
      {
        "schemaVersion": 1,
        "nodes": [
          { "presetKey": "free-1", "name": "Free-1", "addr": "f1.ldq.test:34880", "token": "t1", "p2pOnly": true },
          { "presetKey": "free-2", "name": "Free-2", "addr": "f2.ldq.test:34880", "token": "t2", "p2pOnly": true }
        ]
      }
      """.trimIndent(),
    )
    var seq = 1
    val freshOut = mergeFreeP2PNodes(
      currentState = RelayPoolState(),
      currentProfiles = emptyList(),
      manifest = m1,
      generateId = { "free-id-${seq++}" },
      currentHostRelayIds = emptyList(),
      autoMountHostIfEmpty = true,
      markAutoBootstrapDone = true,
    )
    assertTrue(freshOut.poolState.autoBootstrapDone)
    assertTrue(freshOut.hostRelayAutoMounted)
    assertTrue(freshOut.hostRelayPoolChanged)
    assertEquals(listOf("free-id-1", "free-id-2"), freshOut.hostRelayPoolIds)
    assertEquals(listOf("free-id-1", "free-id-2"), freshOut.poolState.defaultPairIds)

    // User manually cleared host mounts -> manual sync must respect empty selection when autoMountHostIfEmpty=false.
    val respectedEmptyOut = mergeFreeP2PNodes(
      currentState = freshOut.poolState,
      currentProfiles = emptyList(),
      manifest = m1,
      currentHostRelayIds = emptyList(),
      autoMountHostIfEmpty = false,
    )
    assertFalse(respectedEmptyOut.hostRelayAutoMounted)
    assertFalse(respectedEmptyOut.hostRelayPoolChanged)
    assertEquals(emptyList<String>(), respectedEmptyOut.hostRelayPoolIds)

    // Upstream disables free-1 -> disabled ID is pruned from hostRelayPoolIds.
    val m2 = parseFreeP2PNodesManifest(
      """
      {
        "schemaVersion": 1,
        "nodes": [
          { "presetKey": "free-1", "name": "Free-1", "addr": "f1.ldq.test:34880", "enabled": false },
          { "presetKey": "free-2", "name": "Free-2", "addr": "f2.ldq.test:34880", "token": "t2", "p2pOnly": true }
        ]
      }
      """.trimIndent(),
    )
    val prunedOut = mergeFreeP2PNodes(
      currentState = freshOut.poolState,
      currentProfiles = emptyList(),
      manifest = m2,
      currentHostRelayIds = freshOut.hostRelayPoolIds,
      autoMountHostIfEmpty = false,
    )
    assertFalse(prunedOut.hostRelayAutoMounted)
    assertTrue(prunedOut.hostRelayPoolChanged)
    assertEquals(listOf("free-id-2"), prunedOut.hostRelayPoolIds)
  }

  @Test
  fun mergedFreeP2PDisplayCollapsesEntriesTogglesAllAndPreservesPresetKeyOnExpand() {
    val pool = listOf(
      RelayPoolEntry(id = "priv-1", name = "自建广州", addr = "gz.priv.test:34880", token = "pt1"),
      RelayPoolEntry(id = "free-1", name = "免费1", addr = "f1.secret.test:34880", token = "ft1", presetKey = "k1", p2pOnly = true),
      RelayPoolEntry(id = "free-2", name = "免费2", addr = "f2.secret.test:35880", token = "ft2", presetKey = "k2", p2pOnly = true),
      RelayPoolEntry(id = "priv-2", name = "自建上海", addr = "sh.priv.test:34880"),
    )

    val displayItems = buildRelayPoolDisplayItems(pool)
    assertEquals(3, displayItems.size)
    assertEquals(listOf("priv-1", FREE_P2P_GROUP_ID, "priv-2"), displayItems.map { it.id })

    val freeGroup = displayItems[1]
    assertTrue(freeGroup.isFreeGroup)
    assertEquals(FREE_P2P_GROUP_NAME, freeGroup.name)
    assertNullOrEmptyCheck(freeGroup.manualEntry)
    assertEquals(listOf("free-1", "free-2"), freeGroup.memberIds)
    assertTrue(freeGroup.p2pOnly)

    var selected = listOf("priv-1")
    assertFalse(isRelayPoolDisplayItemSelected(freeGroup, selected))

    selected = toggleRelayPoolDisplayItem(freeGroup, selected)
    assertTrue(isRelayPoolDisplayItemSelected(freeGroup, selected))
    assertEquals(listOf("priv-1", "free-1", "free-2"), selected)

    selected = toggleRelayPoolDisplayItem(freeGroup, selected)
    assertFalse(isRelayPoolDisplayItemSelected(freeGroup, selected))
    assertEquals(listOf("priv-1"), selected)

    val expanded = expandRelayPoolIds(pool, listOf("priv-2", FREE_P2P_GROUP_ID))
    assertEquals(listOf("sh.priv.test:34880", "f1.secret.test:34880", "f2.secret.test:35880"), expanded.map { it.addr })
    assertEquals(listOf("", "k1", "k2"), expanded.map { it.presetKey })
  }

  @Test
  fun legacyPresetBackfillAdoptsUnkeyedFreeNodesAndRetiresRotatedUnkeyedEntries() {
    val privateNode = RelayPoolEntry(id = "m1", name = "自建节点", addr = "m1.priv.test:34880", p2pOnly = true)
    val manualOnly = RelayPoolState(
      entries = listOf(privateNode),
      autoBootstrapDone = true,
    )
    assertFalse(needsFreeP2PPresetBackfill(manualOnly))
    assertFalse(hasFreeP2PRelayNodes(manualOnly.entries))
    assertFalse(isLegacyFreeP2PCandidate(privateNode.copy(name = "自建（非 LDQ 免费 P2P）")))

    val legacyState = RelayPoolState(
      entries = listOf(
        privateNode,
        RelayPoolEntry(id = "old-1", name = "LDQ 免费 P2P 1", addr = "f1.auto.test:34880", p2pOnly = true),
        RelayPoolEntry(id = "old-retired", name = "ldq　免费 P2P 旧地址", addr = "old.auto.test:34880", p2pOnly = false),
      ),
      defaultPairIds = listOf("old-retired"),
      bootstrappedFromV1 = true,
      autoBootstrapDone = true,
    )
    assertTrue(needsFreeP2PPresetBackfill(legacyState))

    val manifest = parseFreeP2PNodesManifest(
      """
      {
        "schemaVersion": 1,
        "nodes": [
          { "presetKey": "free-1", "name": "LDQ 免费 P2P 1", "addr": "f1.auto.test:34880", "token": "t1", "p2pOnly": true },
          { "presetKey": "free-2", "name": "LDQ 免费 P2P 2", "addr": "f2.auto.test:34880", "token": "t2", "p2pOnly": true }
        ]
      }
      """.trimIndent(),
    )
    var seq = 1
    val outcome = mergeFreeP2PNodes(
      currentState = legacyState,
      currentProfiles = listOf(
        ConnectionProfile(
          id = "p1",
          name = "HomePC",
          host = "127.0.0.1",
          relayPoolIds = listOf("m1", "old-retired"),
        ),
      ),
      manifest = manifest,
      generateId = { "new-${seq++}" },
      currentHostRelayIds = listOf("m1", "old-1"),
      autoMountHostIfEmpty = false,
      markAutoBootstrapDone = true,
    )

    assertFalse(needsFreeP2PPresetBackfill(outcome.poolState))
    assertEquals(privateNode, outcome.poolState.entries.single { it.id == privateNode.id })
    val display = buildRelayPoolDisplayItems(outcome.poolState.entries)
    assertEquals(listOf("m1", FREE_P2P_GROUP_ID), display.map { it.id })
    assertEquals(listOf("old-1", "new-1"), outcome.poolState.defaultPairIds)
    assertEquals(listOf("m1", "old-1", "new-1"), outcome.hostRelayPoolIds)
    assertEquals(listOf("m1", "old-1", "new-1"), outcome.profiles.single().relayPoolIds)
  }

  @Test
  fun hasFreeP2PRelayNodesAndAutoSyncDelayBoundsWork() {
    assertFalse(hasFreeP2PRelayNodes(emptyList()))
    assertFalse(
      hasFreeP2PRelayNodes(
        listOf(RelayPoolEntry(id = "m1", name = "自建广州", addr = "gz.priv.test:34880")),
      ),
    )
    assertTrue(
      hasFreeP2PRelayNodes(
        listOf(RelayPoolEntry(id = "f1", name = "Free", addr = "f1.test:34880", presetKey = "k1", p2pOnly = true)),
      ),
    )
    assertTrue(
      hasFreeP2PRelayNodes(
        listOf(RelayPoolEntry(id = "old", name = "LDQ免费P2P节点-1", addr = "old.test:34880", p2pOnly = true)),
      ),
    )

    assertEquals(FREE_P2P_AUTO_SYNC_INTERVAL_MS, nextFreeP2PAutoSyncDelayMs(randomFraction = 0.0))
    assertEquals(
      FREE_P2P_AUTO_SYNC_INTERVAL_MS + FREE_P2P_AUTO_SYNC_MAX_JITTER_MS,
      nextFreeP2PAutoSyncDelayMs(randomFraction = 1.0),
    )
    assertEquals(
      FREE_P2P_AUTO_SYNC_INTERVAL_MS + FREE_P2P_AUTO_SYNC_MAX_JITTER_MS / 2,
      nextFreeP2PAutoSyncDelayMs(randomFraction = 0.5),
    )

    FreeP2PAutoSyncCoordinator.markSynced(nowMs = 1_000_000L)
    assertFalse(FreeP2PAutoSyncCoordinator.shouldRunAutoSync(nowMs = 1_000_000L + 30_000L))
    assertTrue(FreeP2PAutoSyncCoordinator.shouldRunAutoSync(nowMs = 1_000_000L + 120_000L))
  }

  private fun assertNullOrEmptyCheck(entry: RelayPoolEntry?) {
    assertTrue(entry == null)
  }
}
