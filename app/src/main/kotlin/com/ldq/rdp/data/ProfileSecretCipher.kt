package com.ldq.rdp.data

import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import java.security.KeyStore
import java.util.Base64
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

interface SecretKeyProvider {
  fun getOrCreateKey(): SecretKey
}

class AndroidKeyStoreSecretKeyProvider(
  private val alias: String = DEFAULT_KEY_ALIAS,
) : SecretKeyProvider {
  @Volatile
  private var cachedKey: SecretKey? = null

  override fun getOrCreateKey(): SecretKey {
    cachedKey?.let { return it }
    return synchronized(this) {
      cachedKey?.let { return@synchronized it }
      val ks = KeyStore.getInstance(ANDROID_KEYSTORE).apply { load(null) }
      val existing = ks.getKey(alias, null) as? SecretKey
      if (existing != null) {
        cachedKey = existing
        return@synchronized existing
      }

      val keyGen = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, ANDROID_KEYSTORE)
      val spec = KeyGenParameterSpec.Builder(
        alias,
        KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT,
      )
        .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
        .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
        .setKeySize(256)
        .build()
      keyGen.init(spec)
      keyGen.generateKey().also { cachedKey = it }
    }
  }

  companion object {
    private const val ANDROID_KEYSTORE = "AndroidKeyStore"
    const val DEFAULT_KEY_ALIAS = "ldq_profile_secret_aes_v1"
  }
}

class ProfileSecretCipher(
  private val keyProvider: SecretKeyProvider,
) {
  data class DecryptResult(
    val plaintext: String,
    val wasPlaintext: Boolean,
  )

  fun encrypt(plaintext: String): String {
    if (plaintext.isEmpty()) return ""
    if (plaintext.startsWith(PREFIX)) return plaintext
    val cipher = Cipher.getInstance(TRANSFORMATION)
    // AndroidKeyStore AES-GCM forbids caller-supplied IVs on ENCRYPT_MODE when randomizedEncryptionRequired is true.
    cipher.init(Cipher.ENCRYPT_MODE, keyProvider.getOrCreateKey())
    val ciphertext = cipher.doFinal(plaintext.toByteArray(Charsets.UTF_8))
    val iv = cipher.iv
    require(iv != null && iv.size == GCM_IV_BYTES) { "Unexpected GCM IV length: ${iv?.size ?: -1}" }
    val payload = ByteArray(iv.size + ciphertext.size)
    System.arraycopy(iv, 0, payload, 0, iv.size)
    System.arraycopy(ciphertext, 0, payload, iv.size, ciphertext.size)
    return PREFIX + Base64.getEncoder().encodeToString(payload)
  }

  fun decrypt(stored: String): DecryptResult {
    if (stored.isEmpty()) return DecryptResult("", wasPlaintext = false)
    if (!stored.startsWith(PREFIX)) return DecryptResult(stored, wasPlaintext = true)
    val encoded = stored.removePrefix(PREFIX)
    val payload = Base64.getDecoder().decode(encoded)
    require(payload.size > GCM_IV_BYTES) { "Invalid encrypted secret payload" }
    val iv = payload.copyOfRange(0, GCM_IV_BYTES)
    val ciphertext = payload.copyOfRange(GCM_IV_BYTES, payload.size)
    val cipher = Cipher.getInstance(TRANSFORMATION)
    cipher.init(Cipher.DECRYPT_MODE, keyProvider.getOrCreateKey(), GCMParameterSpec(GCM_TAG_BITS, iv))
    val plainBytes = cipher.doFinal(ciphertext)
    return DecryptResult(String(plainBytes, Charsets.UTF_8), wasPlaintext = false)
  }

  companion object {
    const val PREFIX = "enc:v1:"
    private const val TRANSFORMATION = "AES/GCM/NoPadding"
    private const val GCM_IV_BYTES = 12
    private const val GCM_TAG_BITS = 128

    fun androidDefault(): ProfileSecretCipher =
      ProfileSecretCipher(AndroidKeyStoreSecretKeyProvider())
  }
}
