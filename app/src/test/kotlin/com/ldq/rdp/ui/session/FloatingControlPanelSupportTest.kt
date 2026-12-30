package com.ldq.rdp.ui.session

import com.ldq.rdp.model.AndroidResolutionPolicy
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.PortForwardDirection
import com.ldq.rdp.model.PortForwardRule
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class FloatingControlPanelSupportTest {
  @Test
  fun backNavigationReturnsToNetworkFromPortForwardEditorAndHomeOtherwise() {
    assertEquals(
      ControlPanelPage.NETWORK,
      resolveControlPanelBackTarget(ControlPanelPage.PORT_FORWARD_EDIT),
    )
    assertEquals(
      ControlPanelPage.HOME,
      resolveControlPanelBackTarget(ControlPanelPage.NETWORK),
    )
    assertEquals(
      ControlPanelPage.HOME,
      resolveControlPanelBackTarget(ControlPanelPage.DISPLAY),
    )
  }

  @Test
  fun pageTitleDistinguishesAddAndEditPortForwardModes() {
    val existing = PortForwardRule(
      id = "pf-1",
      name = "Web",
      direction = PortForwardDirection.FORWARD,
      localPort = 8080,
      remotePort = 80,
    )
    assertEquals(
      "新增 TCP 端口映射",
      resolveControlPanelPageTitle(ControlPanelPage.PORT_FORWARD_EDIT, null),
    )
    assertEquals(
      "编辑 TCP 端口映射",
      resolveControlPanelPageTitle(ControlPanelPage.PORT_FORWARD_EDIT, existing),
    )
    assertEquals(
      "网络与线路",
      resolveControlPanelPageTitle(ControlPanelPage.NETWORK, null),
    )
  }

  @Test
  fun buildValidatedPortForwardRuleSaveCreatesAndUpdatesRulesCleanly() {
    val added = buildValidatedPortForwardRuleSave(
      existingRule = null,
      existingRules = emptyList(),
      direction = PortForwardDirection.FORWARD,
      nameText = " Local Dev ",
      localPortText = "18080",
      remotePortText = "8080",
      targetHostText = "",
    )
    assertNull(added.errorMessage)
    val savedAdded = requireNotNull(added.savedRule)
    assertEquals(1, added.nextRules.size)
    assertEquals("Local Dev", savedAdded.name)
    assertEquals(18080, savedAdded.localPort)
    assertEquals(8080, savedAdded.remotePort)
    assertEquals("127.0.0.1", savedAdded.remoteHost)
    assertTrue(savedAdded.id.isNotBlank())

    val edited = buildValidatedPortForwardRuleSave(
      existingRule = savedAdded,
      existingRules = added.nextRules,
      direction = PortForwardDirection.REVERSE,
      nameText = "Callback",
      localPortText = "19000",
      remotePortText = "9000",
      targetHostText = "10.0.0.2",
    )
    assertNull(edited.errorMessage)
    val savedEdited = requireNotNull(edited.savedRule)
    assertEquals(1, edited.nextRules.size)
    assertEquals(savedAdded.id, savedEdited.id)
    assertEquals(PortForwardDirection.REVERSE, savedEdited.direction)
    assertEquals("10.0.0.2", savedEdited.localHost)
    assertEquals("127.0.0.1", savedEdited.remoteHost)
  }

  @Test
  fun buildValidatedPortForwardRuleSaveRejectsInvalidOrConflictingPorts() {
    val badPort = buildValidatedPortForwardRuleSave(
      existingRule = null,
      existingRules = emptyList(),
      direction = PortForwardDirection.FORWARD,
      nameText = "",
      localPortText = "0",
      remotePortText = "80",
      targetHostText = "127.0.0.1",
    )
    assertNull(badPort.savedRule)
    assertNotNull(badPort.errorMessage)

    val existing = PortForwardRule(
      id = "pf-dup",
      direction = PortForwardDirection.FORWARD,
      enabled = true,
      localPort = 18080,
      remotePort = 8080,
    )
    val dupPort = buildValidatedPortForwardRuleSave(
      existingRule = null,
      existingRules = listOf(existing),
      direction = PortForwardDirection.FORWARD,
      nameText = "Dup",
      localPortText = "18080",
      remotePortText = "8081",
      targetHostText = "127.0.0.1",
    )
    assertNull(dupPort.savedRule)
    assertNotNull(dupPort.errorMessage)
  }

  @Test
  fun instantApplySettingsDoNotTriggerDeferredApplyBarWhileDeferredSettingsDo() {
    val profile = ConnectionProfile(
      id = "p-1",
      name = "PC",
      host = "192.168.1.10",
      width = 1920,
      height = 1080,
      streamFps = 60,
      targetBitrateMbps = 14,
      mouseSensitivity = 1.0f,
      physicalMouseSensitivity = 1.0f,
    )
    val noDeferred = hasDeferredControlPanelChanges(
      profile = profile,
      needReconnect = false,
      liveResolutionMismatch = false,
      pendingFps = profile.streamFps,
      pendingBitrateMbps = profile.targetBitrateMbps,
      pendingAndroidResMode = AndroidResolutionPolicy.normalizeMode(profile.androidResolutionMode),
      pendingWidth = profile.width,
      pendingHeight = profile.height,
      scaleChanged = false,
      pendingVirtualDisplay = profile.useVirtualDisplay,
      pendingPrivacyScreen = profile.privacyScreen,
      pendingAutoUnlockWindows = profile.autoUnlockWindows,
      pendingUnlockPassword = profile.unlockPassword,
      pendingCodecMode = profile.codecMode,
    )
    assertFalse(noDeferred)

    val bitrateChanged = hasDeferredControlPanelChanges(
      profile = profile,
      needReconnect = false,
      liveResolutionMismatch = false,
      pendingFps = profile.streamFps,
      pendingBitrateMbps = 30,
      pendingAndroidResMode = AndroidResolutionPolicy.normalizeMode(profile.androidResolutionMode),
      pendingWidth = profile.width,
      pendingHeight = profile.height,
      scaleChanged = false,
      pendingVirtualDisplay = profile.useVirtualDisplay,
      pendingPrivacyScreen = profile.privacyScreen,
      pendingAutoUnlockWindows = profile.autoUnlockWindows,
      pendingUnlockPassword = profile.unlockPassword,
      pendingCodecMode = profile.codecMode,
    )
    assertTrue(bitrateChanged)

    val codecChanged = hasDeferredControlPanelChanges(
      profile = profile,
      needReconnect = false,
      liveResolutionMismatch = false,
      pendingFps = profile.streamFps,
      pendingBitrateMbps = profile.targetBitrateMbps,
      pendingAndroidResMode = AndroidResolutionPolicy.normalizeMode(profile.androidResolutionMode),
      pendingWidth = profile.width,
      pendingHeight = profile.height,
      scaleChanged = false,
      pendingVirtualDisplay = profile.useVirtualDisplay,
      pendingPrivacyScreen = profile.privacyScreen,
      pendingAutoUnlockWindows = profile.autoUnlockWindows,
      pendingUnlockPassword = profile.unlockPassword,
      pendingCodecMode = profile.codecMode,
      pendingPreferHevc = false,
    )
    assertTrue(codecChanged)

    val linuxProfile = profile.copy(hostOs = "linux", linuxScaleMode = "proportional")
    val linuxScaleChanged = hasDeferredControlPanelChanges(
      profile = linuxProfile,
      needReconnect = false,
      liveResolutionMismatch = false,
      pendingFps = linuxProfile.streamFps,
      pendingBitrateMbps = linuxProfile.targetBitrateMbps,
      pendingAndroidResMode = AndroidResolutionPolicy.normalizeMode(linuxProfile.androidResolutionMode),
      pendingWidth = linuxProfile.width,
      pendingHeight = linuxProfile.height,
      scaleChanged = false,
      pendingVirtualDisplay = linuxProfile.useVirtualDisplay,
      pendingPrivacyScreen = linuxProfile.privacyScreen,
      pendingAutoUnlockWindows = linuxProfile.autoUnlockWindows,
      pendingUnlockPassword = linuxProfile.unlockPassword,
      pendingCodecMode = linuxProfile.codecMode,
      pendingLinuxScaleMode = "fractional",
    )
    assertTrue(linuxScaleChanged)
  }
}
