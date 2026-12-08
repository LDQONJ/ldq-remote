package com.ldq.rdp.ui.home

import com.ldq.rdp.tunnel.RemoteControllerInfo
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class DeviceControlStatusHelperTest {

  @Test
  fun matchesLocalFingerprintCaseInsensitivelyWithPrefixAndColons() {
    val fullFp = "AABBCCDDEEFF00112233445566778899AABBCCDDEEFF00112233445566778899"
    val colonFullFp = "aa:bb:cc:dd:ee:ff:00:11:22:33:44:55:66:77:88:99"
    val selfCtrl = RemoteControllerInfo(
      sessionId = "s1",
      clientFp = "aabbccddeeff0011",
      deviceName = "My Phone",
      deviceType = "android",
      protocol = "stream",
      startedAtMs = 1_000L,
    )
    val otherCtrl = RemoteControllerInfo(
      sessionId = "s2",
      clientFp = "1122334455667788",
      deviceName = "Office PC",
      deviceType = "pc",
      protocol = "rdp",
      startedAtMs = 2_000L,
    )

    assertTrue(isControllerSelf(selfCtrl, fullFp))
    assertTrue(isControllerSelf(selfCtrl, colonFullFp))
    assertFalse(isControllerSelf(otherCtrl, fullFp))
    assertFalse(isControllerSelf(selfCtrl, "short"))
    assertFalse(isControllerSelf(selfCtrl, ""))

    val externals = findExternalControllers(listOf(selfCtrl, otherCtrl), fullFp)
    assertEquals(1, externals.size)
    assertEquals("s2", externals.first().sessionId)
  }

  @Test
  fun formatsBadgesElapsedAndTakeoverMessages() {
    val fullFp = "AABBCCDDEEFF00112233445566778899AABBCCDDEEFF00112233445566778899"
    val selfOnly = listOf(
      RemoteControllerInfo(
        sessionId = "s1",
        clientFp = "aabbccddeeff0011",
        deviceName = "Phone",
        protocol = "stream",
        startedAtMs = 10_000L,
      )
    )
    val mixed = selfOnly + RemoteControllerInfo(
      sessionId = "s2",
      clientFp = "9988776655443322",
      deviceName = "Galaxy Tab S8+",
      protocol = "rdp",
      startedAtMs = 20_000L,
    )

    assertEquals("", formatDeviceControlledBadge(emptyList(), fullFp))
    assertEquals("本机远控中", formatDeviceControlledBadge(selfOnly, fullFp))
    assertEquals("2", formatDeviceControlledBadge(mixed, fullFp))
    assertEquals("1", formatDeviceControlledBadge(selfOnly, ""))

    assertEquals("00:00:00", formatControllerElapsed(0L, 50_000L))
    assertEquals("00:00:00", formatControllerElapsed(60_000L, 50_000L))
    assertEquals("03:15:36", formatControllerElapsed(1_000L, 1_000L + (3 * 3600 + 15 * 60 + 36) * 1000L))

    assertEquals(
      "当前正由 Galaxy Tab S8+ 远控（RDP），继续进入将接管该设备并断开对方连接。",
      formatTakeoverConfirmMessage(mixed.drop(1)),
    )
    assertEquals(
      "当前有 2 台设备（Phone、Galaxy Tab S8+）正在远控此设备，继续进入将接管并断开对方连接。",
      formatTakeoverConfirmMessage(mixed),
    )

    assertFalse(isControllerPc(RemoteControllerInfo(sessionId = "s1", clientFp = "11", deviceName = "Pixel", deviceType = "android")))
    assertFalse(isControllerPc(RemoteControllerInfo(sessionId = "s2", clientFp = "22", deviceName = "Tab", deviceType = "tablet")))
    assertTrue(isControllerPc(RemoteControllerInfo(sessionId = "s3", clientFp = "33", deviceName = "Office", deviceType = "pc")))
  }

  @Test
  fun visibleControllersAndCachedFilterExcludeSelfWhenInactive() {
    val fullFp = "AABBCCDDEEFF00112233445566778899AABBCCDDEEFF00112233445566778899"
    val selfCtrl = RemoteControllerInfo(
      sessionId = "s-self",
      clientFp = "aabbccddeeff0011",
      deviceName = "My Tab",
      deviceType = "tablet",
      protocol = "stream",
    )
    val extCtrl = RemoteControllerInfo(
      sessionId = "s-ext",
      clientFp = "9988776655443322",
      deviceName = "WorkPC",
      deviceType = "pc",
      protocol = "rdp",
    )
    val combined = listOf(selfCtrl, extCtrl)

    val cached = filterCachedExternalControllers(combined, fullFp)
    assertEquals(listOf(extCtrl), cached)
    assertTrue(filterCachedExternalControllers(combined, "").isEmpty())

    assertEquals(listOf(extCtrl), visibleControllersForHost(combined, fullFp, hasActiveSessionForHost = false))
    assertEquals(combined, visibleControllersForHost(combined, fullFp, hasActiveSessionForHost = true))
  }
}
