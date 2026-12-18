package com.ldq.rdp.ui.session

import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.FileRootItem
import com.ldq.rdp.model.FileRootsResult
import com.ldq.rdp.model.TransportMode
import com.ldq.rdp.model.resolveTargetDownloadsDir
import com.ldq.rdp.tunnel.HostProbeStatus
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class ShareSendHelpersTest {
  @Test
  fun resolveTargetDownloadsDirPrefersDownloadsOverDesktopOnWindowsAndMac() {
    val winRoots = FileRootsResult(
      os = "windows",
      pathSep = "\\",
      homeDir = """C:\Users\Alice""",
      defaultDropDir = """C:\Users\Alice\Desktop""",
      roots = listOf(
        FileRootItem(name = "桌面", path = """C:\Users\Alice\Desktop""", kind = "shortcut"),
        FileRootItem(name = "下载", path = """D:\Downloads""", kind = "shortcut"),
        FileRootItem(name = "文档", path = """C:\Users\Alice\Documents""", kind = "shortcut"),
      ),
    )
    assertEquals("""D:\Downloads""", resolveTargetDownloadsDir(winRoots))

    val macRoots = FileRootsResult(
      os = "darwin",
      pathSep = "/",
      homeDir = "/Users/alice",
      defaultDropDir = "/Users/alice/Desktop",
      roots = listOf(
        FileRootItem(name = "桌面", path = "/Users/alice/Desktop", kind = "shortcut"),
        FileRootItem(name = "下载", path = "/Users/alice/Downloads", kind = "shortcut"),
      ),
    )
    assertEquals("/Users/alice/Downloads", resolveTargetDownloadsDir(macRoots))
  }

  @Test
  fun resolveTargetDownloadsDirHandlesAndroidAndSegmentFallbacks() {
    val androidRoots = FileRootsResult(
      os = "android",
      pathSep = "/",
      homeDir = "/storage/emulated/0",
      defaultDropDir = "/storage/emulated/0/Download",
      roots = listOf(
        FileRootItem(name = "内部存储", path = "/storage/emulated/0", kind = "shortcut"),
        FileRootItem(name = "下载", path = "/storage/emulated/0/Download", kind = "shortcut"),
      ),
    )
    assertEquals("/storage/emulated/0/Download", resolveTargetDownloadsDir(androidRoots))

    val segmentFallbackRoots = FileRootsResult(
      os = "linux",
      pathSep = "/",
      homeDir = "/home/alice",
      defaultDropDir = "/home/alice/Desktop",
      roots = listOf(
        FileRootItem(name = "CustomLabel", path = "/home/alice/Downloads", kind = "shortcut"),
      ),
    )
    assertEquals("/home/alice/Downloads", resolveTargetDownloadsDir(segmentFallbackRoots))

    val noDownloadsRoots = FileRootsResult(
      os = "linux",
      pathSep = "/",
      homeDir = "/home/alice",
      defaultDropDir = "/home/alice/Desktop",
      roots = listOf(
        FileRootItem(name = "用户目录", path = "/home/alice", kind = "shortcut"),
      ),
    )
    assertEquals("/home/alice/Desktop", resolveTargetDownloadsDir(noDownloadsRoots))
  }

  @Test
  fun sortProfilesForQuickShareOrdersLiveOnlineUnknownOfflineAndDirectLast() {
    val direct = ConnectionProfile(id = "direct", name = "Direct", host = "1.1.1.1", transportMode = TransportMode.DIRECT_TCP)
    val offline = ConnectionProfile(id = "offline", name = "Offline", host = "127.0.0.1", tunnelRoom = "r1", transportMode = TransportMode.P2P_FIRST)
    val unknown = ConnectionProfile(id = "unknown", name = "Unknown", host = "127.0.0.1", tunnelRoom = "r2", transportMode = TransportMode.P2P_FIRST)
    val denied = ConnectionProfile(id = "denied", name = "Denied", host = "127.0.0.1", tunnelRoom = "r3", transportMode = TransportMode.P2P_FIRST)
    val idleDenied = ConnectionProfile(id = "idle_denied", name = "IdleDenied", host = "127.0.0.1", tunnelRoom = "r6", transportMode = TransportMode.P2P_FIRST)
    val online = ConnectionProfile(id = "online", name = "Online", host = "127.0.0.1", tunnelRoom = "r4", transportMode = TransportMode.P2P_FIRST)
    val live = ConnectionProfile(id = "live", name = "Live", host = "127.0.0.1", tunnelRoom = "r5", transportMode = TransportMode.P2P_FIRST)

    val sorted = sortProfilesForQuickShare(
      profiles = listOf(direct, offline, unknown, denied, idleDenied, online, live),
      liveSessionIds = setOf("live"),
      hostStatuses = mapOf(
        "offline" to HostProbeStatus(profileId = "offline", online = false, probed = true),
        "denied" to HostProbeStatus(profileId = "denied", online = true, probed = true, controlDenied = true),
        "idle_denied" to HostProbeStatus(profileId = "idle_denied", online = true, probed = true, idleAccessDenied = true),
        "online" to HostProbeStatus(profileId = "online", online = true, probed = true),
      ),
    )

    assertEquals(
      listOf("live", "online", "denied", "idle_denied", "unknown", "offline", "direct"),
      sorted.map { it.id },
    )
  }

  @Test
  fun directShareSelectionFiltersUnpairedOrDirectTcpAndPrioritizesReadyRooms() {
    val direct = ConnectionProfile(
      id = "direct",
      name = "Direct",
      host = "1.1.1.1",
      tunnelRoom = "r0",
      tunnelToken = "t0",
      transportMode = TransportMode.DIRECT_TCP,
    )
    val unpaired = ConnectionProfile(
      id = "unpaired",
      name = "Unpaired",
      host = "127.0.0.1",
      transportMode = TransportMode.P2P_FIRST,
    )
    val offline = ConnectionProfile(
      id = "offline",
      name = "Offline",
      host = "127.0.0.1",
      tunnelRoom = "r1",
      tunnelToken = "t1",
      transportMode = TransportMode.P2P_FIRST,
    )
    val online = ConnectionProfile(
      id = "online",
      name = "Online",
      host = "127.0.0.1",
      tunnelRoom = "r2",
      tunnelToken = "t2",
      transportMode = TransportMode.P2P_FIRST,
    )
    val ready = ConnectionProfile(
      id = "ready",
      name = "Ready",
      host = "127.0.0.1",
      tunnelRoom = "r3",
      tunnelToken = "t3",
      transportMode = TransportMode.P2P_FIRST,
    )
    val live = ConnectionProfile(
      id = "live",
      name = "Live",
      host = "127.0.0.1",
      tunnelRoom = "r4",
      tunnelToken = "t4",
      transportMode = TransportMode.P2P_FIRST,
    )

    val selected = ShareDirectShortcutManager.selectProfilesForDirectShare(
      profiles = listOf(direct, unpaired, offline, online, ready, live),
      liveSessionIds = setOf("live"),
      hostStatuses = mapOf(
        "offline" to HostProbeStatus(profileId = "offline", online = false, probed = true),
        "online" to HostProbeStatus(profileId = "online", online = true, probed = true),
        "ready" to HostProbeStatus(profileId = "ready", online = true, probed = true),
      ),
      readyRooms = setOf("r3"),
      maxCount = 3,
    )
    assertEquals(listOf("live", "ready", "online"), selected.map { it.id })
  }

  @Test
  fun shortcutIdRoundTripExtractsProfileId() {
    val shortcutId = ShareDirectShortcutManager.shortcutIdForProfile("prof-123")
    assertEquals("share_device_prof-123", shortcutId)
    assertEquals("prof-123", ShareDirectShortcutManager.parseProfileIdFromShortcutId(shortcutId))
    assertNull(ShareDirectShortcutManager.parseProfileIdFromShortcutId("other_id"))
    assertNull(ShareDirectShortcutManager.parseProfileIdFromShortcutId("share_device_   "))
  }
}
