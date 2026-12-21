package com.ldq.rdp.ui.session

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class TerminalReconnectPolicyTest {
  @Test
  fun classifyOpenFailureDistinguishesExitedFromTransientRetry() {
    assertEquals(
      TerminalAttachFailureAction.MARK_EXITED,
      TerminalReconnectPolicy.classifyOpenFailure("attach", "not_found"),
    )
    assertEquals(
      TerminalAttachFailureAction.RETRY,
      TerminalReconnectPolicy.classifyOpenFailure("attach", "spawn_failed"),
    )
    assertEquals(
      TerminalAttachFailureAction.RETRY,
      TerminalReconnectPolicy.classifyOpenFailure("attach", ""),
    )
    assertEquals(
      TerminalAttachFailureAction.PROMPT_CREDENTIALS,
      TerminalReconnectPolicy.classifyOpenFailure("attach", "auth_required"),
    )
    assertEquals(
      TerminalAttachFailureAction.PROMPT_CREDENTIALS,
      TerminalReconnectPolicy.classifyOpenFailure("create", "auth_failed"),
    )
    assertEquals(
      TerminalAttachFailureAction.FATAL,
      TerminalReconnectPolicy.classifyOpenFailure("attach", "terminal_denied"),
    )
    assertEquals(
      TerminalAttachFailureAction.FATAL,
      TerminalReconnectPolicy.classifyOpenFailure("attach", "unsupported_os"),
    )
    assertEquals(
      TerminalAttachFailureAction.FATAL,
      TerminalReconnectPolicy.classifyOpenFailure("create", "spawn_failed"),
    )
    assertEquals(
      TerminalAttachFailureAction.FATAL,
      TerminalReconnectPolicy.classifyOpenFailure("create", "not_found"),
    )
  }

  @Test
  fun backoffDelaysClampAndProgress() {
    assertEquals(500L, TerminalReconnectPolicy.attachRetryDelayMs(-1))
    assertEquals(500L, TerminalReconnectPolicy.attachRetryDelayMs(0))
    assertEquals(1000L, TerminalReconnectPolicy.attachRetryDelayMs(1))
    assertEquals(2000L, TerminalReconnectPolicy.attachRetryDelayMs(2))
    assertEquals(4000L, TerminalReconnectPolicy.attachRetryDelayMs(3))
    assertEquals(5000L, TerminalReconnectPolicy.attachRetryDelayMs(4))
    assertEquals(5000L, TerminalReconnectPolicy.attachRetryDelayMs(99))

    assertEquals(1500L, TerminalReconnectPolicy.tunnelRetryDelayMs(0))
    assertEquals(2000L, TerminalReconnectPolicy.tunnelRetryDelayMs(1))
    assertEquals(3000L, TerminalReconnectPolicy.tunnelRetryDelayMs(2))
    assertEquals(4000L, TerminalReconnectPolicy.tunnelRetryDelayMs(3))
    assertEquals(5000L, TerminalReconnectPolicy.tunnelRetryDelayMs(4))
    assertEquals(5000L, TerminalReconnectPolicy.tunnelRetryDelayMs(20))

    assertEquals(500L, TerminalReconnectPolicy.nextTunnelRetryDelayMs(0, null))
    assertEquals(500L, TerminalReconnectPolicy.nextTunnelRetryDelayMs(0, ""))
    assertEquals(1500L, TerminalReconnectPolicy.nextTunnelRetryDelayMs(0, "network down"))
    assertEquals(2000L, TerminalReconnectPolicy.nextTunnelRetryDelayMs(1, null))
  }

  @Test
  fun shouldAutoRetryTunnelOnlyAfterConnectingOnce() {
    assertFalse(TerminalReconnectPolicy.shouldAutoRetryTunnelFailure(hasConnectedOnce = false, isDisposed = false))
    assertFalse(TerminalReconnectPolicy.shouldAutoRetryTunnelFailure(hasConnectedOnce = true, isDisposed = true))
    assertTrue(TerminalReconnectPolicy.shouldAutoRetryTunnelFailure(hasConnectedOnce = true, isDisposed = false))
  }

  @Test
  fun shouldStartStreamOnHandleChangeAvoidsDuplicateWorkOnSameHandle() {
    assertFalse(
      TerminalReconnectPolicy.shouldStartStreamOnHandleChange(
        tabStatus = "reconnecting",
        sessionId = "s1",
        currentHandle = 0L,
        activeHandleForTab = null,
        jobActive = false,
      ),
    )
    assertFalse(
      TerminalReconnectPolicy.shouldStartStreamOnHandleChange(
        tabStatus = "exited",
        sessionId = "s1",
        currentHandle = 2L,
        activeHandleForTab = 1L,
        jobActive = false,
      ),
    )
    assertFalse(
      TerminalReconnectPolicy.shouldStartStreamOnHandleChange(
        tabStatus = "reconnecting",
        sessionId = "s1",
        currentHandle = 2L,
        activeHandleForTab = 2L,
        jobActive = true,
      ),
    )
    assertTrue(
      TerminalReconnectPolicy.shouldStartStreamOnHandleChange(
        tabStatus = "reconnecting",
        sessionId = "s1",
        currentHandle = 2L,
        activeHandleForTab = 1L,
        jobActive = true,
      ),
    )
    assertTrue(
      TerminalReconnectPolicy.shouldStartStreamOnHandleChange(
        tabStatus = "reconnecting",
        sessionId = "s1",
        currentHandle = 2L,
        activeHandleForTab = 2L,
        jobActive = false,
      ),
    )
  }

  @Test
  fun formatReconnectBannerTextIncludesErrorWhenPresent() {
    assertEquals(
      "连接中断，后台任务仍在运行，正在重连...",
      TerminalReconnectPolicy.formatReconnectBannerText(null),
    )
    assertEquals(
      "连接中断，后台任务仍在运行，正在重连...",
      TerminalReconnectPolicy.formatReconnectBannerText("   "),
    )
    assertEquals(
      "连接中断（主机离线），正在重试...",
      TerminalReconnectPolicy.formatReconnectBannerText(" 主机离线 "),
    )
  }
}
