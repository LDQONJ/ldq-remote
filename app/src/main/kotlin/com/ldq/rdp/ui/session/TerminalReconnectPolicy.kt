package com.ldq.rdp.ui.session

internal enum class TerminalAttachFailureAction {
  PROMPT_CREDENTIALS,
  FATAL,
  MARK_EXITED,
  RETRY,
}

internal object TerminalReconnectPolicy {
  private val attachBackoffMs = longArrayOf(500L, 1000L, 2000L, 4000L, 5000L)
  private val tunnelBackoffMs = longArrayOf(1500L, 2000L, 3000L, 4000L, 5000L)

  fun classifyOpenFailure(action: String, errorCode: String): TerminalAttachFailureAction {
    val code = errorCode.trim().lowercase()
    val isAttach = action.trim().equals("attach", ignoreCase = true)
    return when (code) {
      "auth_required", "auth_failed" -> TerminalAttachFailureAction.PROMPT_CREDENTIALS
      "terminal_denied", "unsupported_os" -> TerminalAttachFailureAction.FATAL
      "not_found" -> if (isAttach) TerminalAttachFailureAction.MARK_EXITED else TerminalAttachFailureAction.FATAL
      else -> if (isAttach) TerminalAttachFailureAction.RETRY else TerminalAttachFailureAction.FATAL
    }
  }

  fun attachRetryDelayMs(attempt: Int): Long {
    val idx = attempt.coerceIn(0, attachBackoffMs.lastIndex)
    return attachBackoffMs[idx]
  }

  fun tunnelRetryDelayMs(attempt: Int): Long {
    val idx = attempt.coerceIn(0, tunnelBackoffMs.lastIndex)
    return tunnelBackoffMs[idx]
  }

  fun nextTunnelRetryDelayMs(attempt: Int, connectError: String?): Long =
    if (connectError.isNullOrBlank() && attempt <= 0) 500L else tunnelRetryDelayMs(attempt)

  fun shouldAutoRetryTunnelFailure(hasConnectedOnce: Boolean, isDisposed: Boolean): Boolean =
    hasConnectedOnce && !isDisposed

  fun shouldStartStreamOnHandleChange(
    tabStatus: String,
    sessionId: String,
    currentHandle: Long,
    activeHandleForTab: Long?,
    jobActive: Boolean,
  ): Boolean {
    if (currentHandle <= 0L || tabStatus != "reconnecting" || sessionId.isBlank()) {
      return false
    }
    return !jobActive || activeHandleForTab != currentHandle
  }

  fun formatReconnectBannerText(connectError: String?): String {
    val clean = connectError?.trim().orEmpty()
    return if (clean.isNotEmpty()) {
      "连接中断（$clean），正在重试..."
    } else {
      "连接中断，后台任务仍在运行，正在重连..."
    }
  }
}
