package com.ldq.rdp.rdp

import com.ldq.rdp.model.ConnectionProfile
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class FreeRdpEngineCredentialValidationTest {
  @Test
  fun validateRdpCredentialsDetectsMissingFieldsClearly() {
    val base = ConnectionProfile(name = "arm", host = "127.0.0.1")

    val bothBlank = FreeRdpEngine.validateRdpCredentials(base)
    assertNotNull(bothBlank)
    assertTrue(bothBlank!!.contains("用户名和密码"))

    val onlyUser = FreeRdpEngine.validateRdpCredentials(base.copy(username = "ldq", password = ""))
    assertNotNull(onlyUser)
    assertTrue(onlyUser!!.contains("密码"))

    val onlyPass = FreeRdpEngine.validateRdpCredentials(base.copy(username = "  ", password = "secret"))
    assertNotNull(onlyPass)
    assertTrue(onlyPass!!.contains("用户名"))

    assertNull(FreeRdpEngine.validateRdpCredentials(base.copy(username = "ldq", password = "secret")))
  }

  @Test
  fun formatRdpConnectionErrorExplainsCancelledErrorsInChinese() {
    val missingCredsMsg = FreeRdpEngine.formatRdpConnectionError(
      rawError = "The connection was cancelled",
      authRejectedMissingCreds = true,
    )
    assertTrue(missingCredsMsg.contains("用户名或密码"))

    val genericCancelMsg = FreeRdpEngine.formatRdpConnectionError(
      rawError = "The connection was cancelled",
      authRejectedMissingCreds = false,
    )
    assertTrue(genericCancelMsg.contains("被取消"))
    assertTrue(genericCancelMsg.contains("The connection was cancelled"))

    assertEquals(
      "Logon failed",
      FreeRdpEngine.formatRdpConnectionError(rawError = "Logon failed", authRejectedMissingCreds = false),
    )
  }
}
