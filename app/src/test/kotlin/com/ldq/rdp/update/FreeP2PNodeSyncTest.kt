package com.ldq.rdp.update

import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.RelayPoolEntry
import com.ldq.rdp.model.RelayPoolState
import com.ldq.rdp.model.RelayServerEntry
import com.ldq.rdp.model.bindProfileToRelayPool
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
}
