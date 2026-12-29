package com.ldq.rdp.data

import android.content.Context
import android.content.ContextWrapper
import androidx.test.platform.app.InstrumentationRegistry
import java.io.File
import javax.crypto.KeyGenerator
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder

class ProfileRepositoryReadFailureTest {
  @get:Rule val temp = TemporaryFolder()

  private val context = object : ContextWrapper(InstrumentationRegistry.getInstrumentation().context) {
    override fun getApplicationContext(): Context = this
    override fun getFilesDir(): File = temp.root
  }

  @Test
  fun unreadablePoolDoesNotTriggerFreshInstallOrReplaceExistingFile() {
    val file = File(temp.root, "relay_pool.json")
    val repository = ProfileRepository(context)
    for (invalid in listOf("{", """{"entries":false}""")) {
      file.writeText(invalid)
      repository.loadRelayPoolState()
      assertFalse(repository.prepareAutoBootstrapFreeP2P(emptyList()))
      assertFalse(repository.needsFreeP2PPresetBackfill())
      assertTrue(runCatching { repository.saveDefaultPairRelayIds(emptyList()) }.isFailure)
      assertEquals(invalid, file.readText())
    }
  }

  @Test
  fun failedProfileReadDoesNotSaveAnEmptyList() {
    val file = File(temp.root, "profiles.json")
    file.writeText("[")
    val repository = ProfileRepository(context)
    val profiles = repository.loadProfiles()
    assertTrue(repository.saveProfiles(profiles).isFailure)
    assertFalse(repository.prepareAutoBootstrapFreeP2P(emptyList()))
    assertEquals("[", file.readText())

    file.writeText("[]")
    assertTrue(repository.saveProfiles(repository.loadProfiles()).isSuccess)
  }

  @Test
  fun temporaryKeyFailurePreservesRelayAndRetriesOnNextRead() {
    val key = KeyGenerator.getInstance("AES").apply { init(256) }.generateKey()
    var available = true
    val cipher = ProfileSecretCipher(object : SecretKeyProvider {
      override fun getOrCreateKey() = key.also { check(available) }
    })
    val token = cipher.encrypt("local")
    val file = File(temp.root, "relay_pool.json")
    val original = """{"bootstrappedFromV1":true,"entries":[{"id":"mine","addr":"private.test:34880","token":"$token"}]}"""
    file.writeText(original)
    val repository = ProfileRepository(context, cipher)

    available = false
    repository.loadRelayPoolState()
    assertTrue(runCatching { repository.saveDefaultPairRelayIds(listOf("mine")) }.isFailure)
    assertEquals(original, file.readText())

    available = true
    assertEquals("local", repository.loadRelayPoolState().entries.single().token)
    assertEquals(listOf("mine"), repository.saveDefaultPairRelayIds(listOf("mine")).defaultPairIds)
  }
}
