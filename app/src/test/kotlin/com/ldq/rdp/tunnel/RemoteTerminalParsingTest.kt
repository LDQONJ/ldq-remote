package com.ldq.rdp.tunnel

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test

class RemoteTerminalParsingTest {

  @Test
  fun parsesTerminalOpenResultAndSessions() {
    val raw = """
      {
        "ok": true,
        "termHandle": 42,
        "resp": {
          "ok": true,
          "replayBaseSeq": 128,
          "currentSeq": 512,
          "session": {
            "sessionId": "term-abc",
            "title": "管理员:PowerShell 7",
            "shell": "pwsh",
            "shellLabel": "PowerShell 7",
            "elevated": true,
            "username": "HUAWEI\\admin",
            "pid": 9001,
            "cols": 120,
            "rows": 30,
            "state": "running",
            "attachedCount": 1
          },
          "availableShells": [
            {"id": "pwsh", "label": "PowerShell 7"},
            {"id": "powershell", "label": "PowerShell"},
            {"id": "cmd", "label": "命令提示符"}
          ]
        }
      }
    """.trimIndent()

    val res = TunnelClientManager.parseTerminalOpenResult(raw)
    assertTrue(res.ok)
    assertEquals(42L, res.termHandle)
    assertEquals(128L, res.resp.replayBaseSeq)
    assertEquals(512L, res.resp.currentSeq)
    assertNotNull(res.resp.session)
    assertEquals("term-abc", res.resp.session!!.sessionId)
    assertEquals("管理员:PowerShell 7", res.resp.session!!.title)
    assertTrue(res.resp.session!!.elevated)
    assertEquals(listOf("pwsh", "powershell", "cmd"), res.resp.availableShells.map { it.id })
  }

  @Test
  fun parsesTerminalAuthRequiredError() {
    val raw = """
      {
        "ok": false,
        "error": "目标设备当前尚未登录桌面会话",
        "resp": {
          "ok": false,
          "errorCode": "auth_required",
          "needsLogon": true,
          "defaultUser": "Administrator",
          "error": "目标设备当前尚未登录桌面会话"
        }
      }
    """.trimIndent()

    val res = TunnelClientManager.parseTerminalOpenResult(raw)
    assertFalse(res.ok)
    assertEquals("auth_required", res.resp.errorCode)
    assertTrue(res.resp.needsLogon)
    assertEquals("Administrator", res.resp.defaultUser)
  }

  @Test
  fun parsesIdleTerminalPermissionDefaultFalseOnTrustedClient() {
    val list = TunnelClientManager.parseHostTrustedClients(
      listOf(
        mapOf(
          "fingerprint" to "a".repeat(64),
          "shortFingerprint" to "a".repeat(16),
          "name" to "Phone",
          "controlDenied" to false,
          "idleAccessDenied" to false,
        ),
        mapOf(
          "fingerprint" to "b".repeat(64),
          "shortFingerprint" to "b".repeat(16),
          "name" to "Laptop",
          "controlDenied" to false,
          "idleTerminalAllowed" to true,
        ),
        mapOf(
          "fingerprint" to "c".repeat(64),
          "shortFingerprint" to "c".repeat(16),
          "name" to "Blocked",
          "controlDenied" to true,
          "idleTerminalAllowed" to true,
        ),
      ),
    )
    assertEquals(3, list.size)
    assertFalse(list[0].idleTerminalAllowed)
    assertTrue(list[1].idleTerminalAllowed)
    assertFalse(list[2].idleTerminalAllowed)
  }
}
