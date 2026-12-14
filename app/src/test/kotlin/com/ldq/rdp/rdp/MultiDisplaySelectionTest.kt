package com.ldq.rdp.rdp

import com.ldq.rdp.model.CodecMode
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.DisplayOverrideConfig
import com.ldq.rdp.model.SessionProtocol
import com.ldq.rdp.ui.session.hasDeferredControlPanelChanges
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test

class MultiDisplaySelectionTest {

  @Test
  fun parseDisplayList_and_encodeSelectDisplay_roundTrip() {
    val json = """
      {
        "activeDisplayId": "win:DISPLAY#DELA1D2#5&1234",
        "displays": [
          {
            "id": "vdd",
            "name": "虚拟显示器",
            "isVirtual": true,
            "isPrimary": true,
            "width": 2560,
            "height": 1600,
            "nativeWidth": 2560,
            "nativeHeight": 1600,
            "scalePercent": 150,
            "nativeScalePercent": 150,
            "refreshRate": 60,
            "modes": []
          },
          {
            "id": "win:DISPLAY#DELA1D2#5&1234",
            "name": "DELL U2723QE",
            "isVirtual": false,
            "isPrimary": false,
            "width": 2560,
            "height": 1440,
            "nativeWidth": 3840,
            "nativeHeight": 2160,
            "scalePercent": 125,
            "nativeScalePercent": 150,
            "refreshRate": 60,
            "modes": [
              {"w": 3840, "h": 2160},
              {"w": 2560, "h": 1440},
              {"w": 1920, "h": 1080}
            ]
          }
        ]
      }
    """.trimIndent().toByteArray(Charsets.UTF_8)

    val parsed = DirectStreamProtocol.parseDisplayList(json)
    assertNotNull(parsed)
    assertEquals("win:DISPLAY#DELA1D2#5&1234", parsed!!.activeDisplayId)
    assertEquals(2, parsed.displays.size)
    val active = parsed.findActive()
    assertNotNull(active)
    assertEquals("DELL U2723QE", active!!.name)
    assertFalse(active.isVirtual)
    assertEquals(3840, active.nativeWidth)
    assertEquals(2160, active.nativeHeight)
    assertEquals(150, active.nativeScalePercent)
    assertEquals(3, active.modes.size)
    assertEquals(2560, active.modes[1].width)
    assertEquals(1440, active.modes[1].height)

    val encoded = String(
      DirectStreamProtocol.encodeSelectDisplay(
        displayId = "win:DISPLAY#DELA1D2\\5\"test",
        width = 2561,
        height = 1441,
        scalePercent = 175,
      ),
      Charsets.UTF_8,
    )
    assertTrue(encoded.contains("\"displayId\":\"win:DISPLAY#DELA1D2\\\\5\\\"test\""))
    assertTrue(encoded.contains("\"width\":2560"))
    assertTrue(encoded.contains("\"height\":1440"))
    assertTrue(encoded.contains("\"scalePercent\":175"))
  }

  @Test
  fun connectionProfile_keepsSharedFpsBitrateAndPerDisplayResolutionScale() {
    val base = ConnectionProfile(
      name = "WorkPC",
      host = "127.0.0.1",
      sessionProtocol = SessionProtocol.DIRECT_STREAM,
      width = 2560,
      height = 1600,
      streamFps = 90,
      targetBitrateMbps = 45,
      streamScalePercent = 150,
      useVirtualDisplay = true,
      privacyScreen = false,
    )

    val withMon1 = base
      .copy(selectedDisplayId = "win:mon1")
      .withDisplayOverride("win:mon1", 1920, 1080, 125)
    val withMon2 = withMon1
      .copy(selectedDisplayId = "win:mon2")
      .withDisplayOverride("win:mon2", 0, 0, 200)

    // Virtual display width/height/scale and shared fps/bitrate remain untouched.
    assertEquals(2560, withMon2.width)
    assertEquals(1600, withMon2.height)
    assertEquals(150, withMon2.streamScalePercent)
    assertEquals(90, withMon2.streamFps)
    assertEquals(45, withMon2.targetBitrateMbps)

    assertEquals(DisplayOverrideConfig(1920, 1080, 125), withMon2.overrideForDisplay("win:mon1"))
    assertEquals(DisplayOverrideConfig(0, 0, 200), withMon2.overrideForDisplay("win:mon2"))
    assertEquals(DisplayOverrideConfig(0, 0, 0), withMon2.overrideForDisplay("win:mon3"))

    // Resetting mon1 back to default (0,0,0) removes its override entry cleanly.
    val resetMon1 = withMon2.withDisplayOverride("win:mon1", 0, 0, 0)
    assertFalse(resetMon1.displayOverrides.containsKey("win:mon1"))
    assertTrue(resetMon1.displayOverrides.containsKey("win:mon2"))
  }

  @Test
  fun hasDeferredControlPanelChanges_tracksPhysicalOverrideChanges() {
    val profile = ConnectionProfile(
      name = "WinHost",
      host = "10.0.0.2",
      sessionProtocol = SessionProtocol.DIRECT_STREAM,
      width = 1920,
      height = 1080,
      streamFps = 60,
      targetBitrateMbps = 20,
      useVirtualDisplay = false,
      privacyScreen = false,
    )
    assertFalse(
      hasDeferredControlPanelChanges(
        profile = profile,
        needReconnect = false,
        liveResolutionMismatch = false,
        pendingFps = 60,
        pendingBitrateMbps = 20,
        pendingAndroidResMode = profile.androidResolutionMode,
        pendingWidth = 1920,
        pendingHeight = 1080,
        scaleChanged = false,
        pendingVirtualDisplay = false,
        pendingPrivacyScreen = false,
        pendingAutoUnlockWindows = false,
        pendingUnlockPassword = "",
        pendingCodecMode = CodecMode.AVC420,
        physicalDisplayOverrideChanged = false,
      ),
    )
    assertTrue(
      hasDeferredControlPanelChanges(
        profile = profile,
        needReconnect = false,
        liveResolutionMismatch = false,
        pendingFps = 60,
        pendingBitrateMbps = 20,
        pendingAndroidResMode = profile.androidResolutionMode,
        pendingWidth = 1920,
        pendingHeight = 1080,
        scaleChanged = false,
        pendingVirtualDisplay = false,
        pendingPrivacyScreen = false,
        pendingAutoUnlockWindows = false,
        pendingUnlockPassword = "",
        pendingCodecMode = CodecMode.AVC420,
        physicalDisplayOverrideChanged = true,
      ),
    )
  }
}
