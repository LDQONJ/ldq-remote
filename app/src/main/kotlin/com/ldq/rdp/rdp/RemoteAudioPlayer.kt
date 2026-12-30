package com.ldq.rdp.rdp

import android.media.AudioAttributes
import android.media.AudioFormat
import android.media.AudioTrack
import android.media.MediaCodec
import android.media.MediaFormat
import android.os.Process
import android.util.Log
import java.nio.ByteBuffer
import java.util.ArrayDeque
import java.util.concurrent.locks.ReentrantLock
import kotlin.concurrent.withLock

/**
 * Low-latency remote audio decoder and [AudioTrack] playback engine for DirectStream sessions.
 * Decodes AAC-LC frames (or raw PCM fallback) on a dedicated audio-priority thread while capping
 * queued backlog so audio stays tightly synchronized with the remote desktop video stream.
 */
class RemoteAudioPlayer {
  private val lock = ReentrantLock()
  private val notEmpty = lock.newCondition()
  private val frameQueue = ArrayDeque<DirectStreamProtocol.AudioFramePacket>(MAX_QUEUE_FRAMES + 2)

  @Volatile private var activeInfo: DirectStreamProtocol.AudioInfo? = null
  @Volatile private var configGeneration: Long = 0L
  @Volatile private var running: Boolean = false
  @Volatile private var muted: Boolean = false
  @Volatile private var volumePercent: Int = 100
  @Volatile private var activeTrack: AudioTrack? = null

  private var playThread: Thread? = null

  fun configure(info: DirectStreamProtocol.AudioInfo) {
    lock.withLock {
      activeInfo = info
      configGeneration += 1L
      frameQueue.clear()
      if (!running) {
        running = true
        playThread = Thread({ playbackLoop() }, "ldq-audio-play").apply { start() }
      }
      notEmpty.signalAll()
    }
  }

  fun enqueue(frame: DirectStreamProtocol.AudioFramePacket) {
    lock.withLock {
      if (!running || activeInfo == null) return
      enqueueIntoQueue(frameQueue, frame)
      notEmpty.signal()
    }
  }

  private fun effectiveGain(): Float =
    if (muted) 0f else DirectStreamProtocol.audioVolumePercentToGain(volumePercent)

  fun setMuted(isMuted: Boolean) {
    muted = isMuted
    runCatching {
      activeTrack?.setVolume(effectiveGain())
    }
  }

  fun setVolume(percent: Int) {
    volumePercent = com.ldq.rdp.model.clampAudioVolume(percent)
    runCatching {
      activeTrack?.setVolume(effectiveGain())
    }
  }

  fun reset() {
    val toJoin: Thread?
    lock.withLock {
      running = false
      activeInfo = null
      configGeneration += 1L
      frameQueue.clear()
      notEmpty.signalAll()
      toJoin = playThread
      playThread = null
    }
    if (toJoin != null && toJoin !== Thread.currentThread()) {
      runCatching { toJoin.join(1000) }
    }
  }

  private fun playbackLoop() {
    runCatching { Process.setThreadPriority(Process.THREAD_PRIORITY_AUDIO) }

    var boundGen = -1L
    var codec: MediaCodec? = null
    var track: AudioTrack? = null
    var currentInfo: DirectStreamProtocol.AudioInfo? = null
    var pcmTemp = ByteArray(0)

    fun releaseSink() {
      activeTrack = null
      runCatching { codec?.stop() }
      runCatching { codec?.release() }
      codec = null
      runCatching {
        track?.pause()
        track?.flush()
        track?.release()
      }
      track = null
    }

    fun buildAudioTrack(sampleRate: Int, channels: Int): AudioTrack? {
      val channelMask = if (channels <= 1) AudioFormat.CHANNEL_OUT_MONO else AudioFormat.CHANNEL_OUT_STEREO
      val minBuf = AudioTrack.getMinBufferSize(sampleRate, channelMask, AudioFormat.ENCODING_PCM_16BIT)
      val frameBytes = (sampleRate / 50) * channels * 2 // 20ms chunk
      val bufBytes = maxOf(minBuf, frameBytes * 4).coerceAtLeast(4096)
      return AudioTrack.Builder()
        .setAudioAttributes(
          AudioAttributes.Builder()
            .setUsage(AudioAttributes.USAGE_MEDIA)
            .setContentType(AudioAttributes.CONTENT_TYPE_MUSIC)
            .build()
        )
        .setAudioFormat(
          AudioFormat.Builder()
            .setEncoding(AudioFormat.ENCODING_PCM_16BIT)
            .setSampleRate(sampleRate)
            .setChannelMask(channelMask)
            .build()
        )
        .setBufferSizeInBytes(bufBytes)
        .setTransferMode(AudioTrack.MODE_STREAM)
        .setPerformanceMode(AudioTrack.PERFORMANCE_MODE_LOW_LATENCY)
        .build()
        .apply {
          setVolume(effectiveGain())
          play()
        }
    }

    fun initSinkForInfo(info: DirectStreamProtocol.AudioInfo) {
      releaseSink()
      currentInfo = info
      track = runCatching { buildAudioTrack(info.sampleRate, info.channels) }
        .onFailure { Log.w(TAG, "AudioTrack init failed: ${it.message}") }
        .getOrNull()
      activeTrack = track

      if (info.codec == DirectStreamProtocol.AUDIO_CODEC_AAC) {
        val csd = if (info.codecConfig.isNotEmpty()) info.codecConfig else byteArrayOf(0x11, 0x90.toByte())
        codec = runCatching {
          val format = MediaFormat.createAudioFormat(
            MediaFormat.MIMETYPE_AUDIO_AAC,
            info.sampleRate,
            info.channels,
          ).apply {
            setByteBuffer("csd-0", ByteBuffer.wrap(csd))
            setInteger(MediaFormat.KEY_IS_ADTS, 0)
            setInteger(MediaFormat.KEY_MAX_INPUT_SIZE, 8192)
          }
          MediaCodec.createDecoderByType(MediaFormat.MIMETYPE_AUDIO_AAC).apply {
            configure(format, null, null, 0)
            start()
          }
        }.onFailure { Log.e(TAG, "AAC MediaCodec init failed: ${it.message}") }.getOrNull()
      }
    }

    val bufferInfo = MediaCodec.BufferInfo()
    try {
      while (true) {
        var packet: DirectStreamProtocol.AudioFramePacket? = null
        var infoToInit: DirectStreamProtocol.AudioInfo? = null
        var nextGen = boundGen

        lock.withLock {
          while (running && frameQueue.isEmpty() && configGeneration == boundGen) {
            notEmpty.await()
          }
          if (!running) return
          if (configGeneration != boundGen) {
            nextGen = configGeneration
            infoToInit = activeInfo
          } else {
            packet = frameQueue.pollFirst()
          }
        }

        if (infoToInit != null) {
          boundGen = nextGen
          initSinkForInfo(infoToInit)
          continue
        }

        val frame = packet ?: continue
        val info = currentInfo ?: continue
        val outTrack = track ?: continue

        if (info.codec == DirectStreamProtocol.AUDIO_CODEC_PCM_S16) {
          outTrack.write(frame.data, 0, frame.data.size, AudioTrack.WRITE_BLOCKING)
          continue
        }

        val dec = codec ?: continue
        val inIdx = runCatching { dec.dequeueInputBuffer(5_000L) }.getOrDefault(-1)
        if (inIdx >= 0) {
          val inBuf = dec.getInputBuffer(inIdx)
          if (inBuf != null) {
            inBuf.clear()
            if (inBuf.capacity() >= frame.data.size) {
              inBuf.put(frame.data)
              dec.queueInputBuffer(inIdx, 0, frame.data.size, frame.ptsUs, 0)
            } else {
              dec.queueInputBuffer(inIdx, 0, 0, frame.ptsUs, 0)
            }
          }
        }

        while (running) {
          val outIdx = runCatching { dec.dequeueOutputBuffer(bufferInfo, 2_000L) }
            .getOrDefault(MediaCodec.INFO_TRY_AGAIN_LATER)
          when {
            outIdx >= 0 -> {
              if (bufferInfo.size > 0) {
                val outBuf = dec.getOutputBuffer(outIdx)
                if (outBuf != null) {
                  outBuf.position(bufferInfo.offset)
                  outBuf.limit(bufferInfo.offset + bufferInfo.size)
                  if (pcmTemp.size < bufferInfo.size) {
                    pcmTemp = ByteArray(bufferInfo.size)
                  }
                  outBuf.get(pcmTemp, 0, bufferInfo.size)
                  activeTrack?.write(pcmTemp, 0, bufferInfo.size, AudioTrack.WRITE_BLOCKING)
                }
              }
              dec.releaseOutputBuffer(outIdx, false)
            }
            outIdx == MediaCodec.INFO_OUTPUT_FORMAT_CHANGED -> {
              val fmt = dec.outputFormat
              val newRate = fmt.getInteger(MediaFormat.KEY_SAMPLE_RATE)
              val newCh = fmt.getInteger(MediaFormat.KEY_CHANNEL_COUNT)
              if (newRate != outTrack.sampleRate || newCh != outTrack.channelCount) {
                runCatching {
                  outTrack.pause()
                  outTrack.flush()
                  outTrack.release()
                }
                track = runCatching { buildAudioTrack(newRate, newCh) }.getOrNull()
                activeTrack = track
              }
            }
            else -> break
          }
        }
      }
    } finally {
      releaseSink()
    }
  }

  companion object {
    private const val TAG = "RemoteAudioPlayer"
    private const val MAX_QUEUE_FRAMES = 8
    private const val TARGET_TRIM_FRAMES = 2

    internal fun enqueueIntoQueue(
      queue: ArrayDeque<DirectStreamProtocol.AudioFramePacket>,
      frame: DirectStreamProtocol.AudioFramePacket,
    ) {
      if (frame.discontinuity && queue.size > 2) {
        while (queue.size > 1) {
          queue.removeFirst()
        }
      }
      queue.addLast(frame)
      if (queue.size > MAX_QUEUE_FRAMES) {
        // Drop excess backlog down to latest 2 frames (~42ms) to prevent audio drift behind video.
        while (queue.size > TARGET_TRIM_FRAMES) {
          queue.removeFirst()
        }
      }
    }
  }
}
