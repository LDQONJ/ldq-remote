package com.ldq.rdp.data

import javax.crypto.AEADBadTagException
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class ProfileSecretCipherTest {

  private class InMemorySecretKeyProvider : SecretKeyProvider {
    private val key: SecretKey = KeyGenerator.getInstance("AES").apply { init(256) }.generateKey()
    override fun getOrCreateKey(): SecretKey = key
  }

  @Test
  fun encryptDecryptRoundtripAndLegacyPlaintextDetection() {
    val cipher = ProfileSecretCipher(InMemorySecretKeyProvider())

    assertEquals("", cipher.encrypt(""))
    val emptyDec = cipher.decrypt("")
    assertEquals("", emptyDec.plaintext)
    assertFalse(emptyDec.wasPlaintext)

    val secret = "P@ssw0rd-桌面秘钥!"
    val enc1 = cipher.encrypt(secret)
    val enc2 = cipher.encrypt(secret)
    assertTrue(enc1.startsWith(ProfileSecretCipher.PREFIX))
    assertTrue(enc2.startsWith(ProfileSecretCipher.PREFIX))
    assertNotEquals(enc1, enc2)

    val dec = cipher.decrypt(enc1)
    assertEquals(secret, dec.plaintext)
    assertFalse(dec.wasPlaintext)

    val legacy = cipher.decrypt("legacy-plaintext-password")
    assertEquals("legacy-plaintext-password", legacy.plaintext)
    assertTrue(legacy.wasPlaintext)
  }

  @Test(expected = AEADBadTagException::class)
  fun decryptWithWrongKeyFails() {
    val cipherA = ProfileSecretCipher(InMemorySecretKeyProvider())
    val cipherB = ProfileSecretCipher(InMemorySecretKeyProvider())
    val enc = cipherA.encrypt("secret-token")
    cipherB.decrypt(enc)
  }
}
