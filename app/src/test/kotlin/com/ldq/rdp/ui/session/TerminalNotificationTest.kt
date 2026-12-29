package com.ldq.rdp.ui.session

import org.junit.Assert.assertEquals
import org.junit.Test

class TerminalNotificationTest {

  @Test
  fun formatsSummaryForAllStates() {
    assertEquals("已关闭", formatTerminalNotifySummary(TerminalUiSettings(notifyEnabled = false)))
    assertEquals("已开启", formatTerminalNotifySummary(TerminalUiSettings(notifyEnabled = true)))
    assertEquals(
      "震动提醒",
      formatTerminalNotifySummary(TerminalUiSettings(notifyEnabled = true, notifyAttention = true, notifyDesktop = false)),
    )
    assertEquals(
      "系统通知",
      formatTerminalNotifySummary(TerminalUiSettings(notifyEnabled = true, notifyAttention = false, notifyDesktop = true)),
    )
    assertEquals(
      "标签标记",
      formatTerminalNotifySummary(
        TerminalUiSettings(
          notifyEnabled = true,
          notifyAttention = false,
          notifyDesktop = false,
          notifyTabBadge = true,
        ),
      ),
    )
    assertEquals(
      "提示音",
      formatTerminalNotifySummary(
        TerminalUiSettings(
          notifyEnabled = true,
          notifyAttention = false,
          notifyDesktop = false,
          notifyTabBadge = false,
          notifySound = true,
        ),
      ),
    )
  }

  @Test
  fun resolvesNotificationTitleAndBodyCleanly() {
    assertEquals(
      "Claude" to "Done",
      resolveTerminalNotificationText("bash", "ubuntu", isBell = false, rawTitle = "Claude", rawBody = "Done"),
    )
    assertEquals(
      "bash · ubuntu" to "Build done",
      resolveTerminalNotificationText("bash", "ubuntu", isBell = false, rawTitle = "", rawBody = "Build done"),
    )
    assertEquals(
      "bash · ubuntu" to "终端发出了响铃提醒",
      resolveTerminalNotificationText("bash", "ubuntu", isBell = true, rawTitle = "", rawBody = ""),
    )
    assertEquals(
      "ubuntu" to "Only title",
      resolveTerminalNotificationText("ubuntu", "ubuntu", isBell = false, rawTitle = "Only title", rawBody = ""),
    )
  }
}
