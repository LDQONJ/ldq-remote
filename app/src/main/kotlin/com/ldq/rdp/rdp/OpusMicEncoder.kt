package com.ldq.rdp.rdp

internal interface MicFrameEncoder : AutoCloseable {
  fun encode(pcm16le: ByteArray): ByteArray?
}

internal class OpusMicEncoder private constructor(
  private var handle: Long,
) : MicFrameEncoder {
  private val outBuf = ByteArray(DirectStreamProtocol.MIC_OPUS_MAX_FRAME_BYTES)

  @Synchronized
  override fun encode(pcm16le: ByteArray): ByteArray? {
    val h = handle
    if (h == 0L || pcm16le.size != 640) return null
    val n = nativeEncode(h, pcm16le, 320, outBuf)
    if (n <= 0 || n > outBuf.size) return null
    return outBuf.copyOf(n)
  }

  @Synchronized
  override fun close() {
    val h = handle
    if (h != 0L) {
      handle = 0L
      nativeDestroy(h)
    }
  }

  companion object {
    @Volatile private var nativeLoaded: Boolean? = null

    private fun ensureNativeLoaded(): Boolean {
      nativeLoaded?.let { return it }
      synchronized(this) {
        nativeLoaded?.let { return it }
        val ok = runCatching {
          runCatching { System.loadLibrary("opus") }
          System.loadLibrary("ldqtunnel")
          true
        }.getOrDefault(false)
        nativeLoaded = ok
        return ok
      }
    }

    fun create(bitrateBps: Int = DirectStreamProtocol.MIC_OPUS_BITRATE_BPS): OpusMicEncoder? {
      if (!ensureNativeLoaded()) return null
      val h = runCatching { nativeCreate(16_000, 1, bitrateBps) }.getOrDefault(0L)
      return if (h != 0L) OpusMicEncoder(h) else null
    }

    @JvmStatic
    private external fun nativeCreate(sampleRate: Int, channels: Int, bitrateBps: Int): Long

    @JvmStatic
    private external fun nativeEncode(
      handle: Long,
      pcm16le: ByteArray,
      frameSamples: Int,
      outBuf: ByteArray,
    ): Int

    @JvmStatic
    private external fun nativeDestroy(handle: Long)
  }
}
