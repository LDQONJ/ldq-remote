package com.ldq.rdp.rdp

import android.annotation.SuppressLint
import android.media.AudioFormat
import android.media.AudioRecord
import android.media.MediaRecorder
import android.os.SystemClock
import java.nio.ByteBuffer
import java.util.concurrent.Executor
import java.util.concurrent.atomic.AtomicBoolean
import kotlin.math.log10
import kotlin.math.sqrt
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow

/**
 * Computes normalized [0.0, 1.0] speech loudness from a 16-bit mono PCM16LE frame
 * using a -50 dBFS .. -6 dBFS logarithmic curve shared across all client platforms.
 */
internal fun computeMicLevelFromPcm16(pcmBytes: ByteArray): Float {
  val sampleCount = pcmBytes.size / 2
  if (sampleCount <= 0) return 0f
  var sumSq = 0.0
  for (i in 0 until sampleCount) {
    val lo = pcmBytes[i * 2].toInt() and 0xFF
    val hi = pcmBytes[i * 2 + 1].toInt()
    val sample = (hi shl 8) or lo
    val norm = sample.toDouble() / 32768.0
    sumSq += norm * norm
  }
  val rms = sqrt(sumSq / sampleCount.toDouble())
  if (rms <= 1e-6) return 0f
  val db = 20.0 * log10(rms)
  return ((db + 50.0) / 44.0).toFloat().coerceIn(0f, 1f)
}

internal enum class MicState(val enabled: Boolean, val hint: String) {
  OFF(false, "手机麦克风传到远端，仅本次前台会话"),
  WAITING(true, "正在确认远端设备，可关闭取消"),
  STREAMING(true, "传输中，远端应用请选择 CABLE Output"),
  NO_CABLE(false, "远端需安装并启用 VB-CABLE"),
  BUSY(false, "远端虚拟麦克风正被其他会话占用"),
  DEFAULT_SPEAKER(false, "请将远端默认播放设备改为实际扬声器"),
  REMOTE_ERROR(false, "请检查远端虚拟音频设备"),
  LOCAL_ERROR(false, "请检查手机麦克风和录音权限"),
  TIMEOUT(false, "远端未响应，请检查网络和两端版本"),
  ;

  fun hintForHost(isLinuxHost: Boolean, isMacOsHost: Boolean = false): String {
    if (!isLinuxHost && !isMacOsHost) return hint
    return when (this) {
      STREAMING -> "传输中，远端应用请选择 LDQ Remote Microphone"
      NO_CABLE -> if (isLinuxHost) {
        "远端音频服务不可用（需 PipeWire 或 PulseAudio）"
      } else {
        "远端需安装虚拟麦克风驱动（可在远端设置中一键安装）"
      }
      else -> hint
    }
  }
}

internal class StreamMicrophone(
  private val sender: Executor,
  private val now: () -> Long = { SystemClock.elapsedRealtime() },
  private val createOpusEncoder: () -> MicFrameEncoder? = { OpusMicEncoder.create() },
  private val record: (active: () -> Boolean, emit: (ByteArray) -> Unit) -> Unit = ::recordMicrophone,
) {
  private val current = MutableStateFlow(MicState.OFF)
  val state = current.asStateFlow()
  private val levelState = MutableStateFlow(0f)
  val level = levelState.asStateFlow()
  @Volatile private var request = 0
  @Volatile private var activeCodec = DirectStreamProtocol.MIC_CODEC_PCM
  private var deadline = 0L
  private var send: ((Int, ByteArray) -> Unit)? = null

  @Synchronized
  fun start(
    codec: Int = DirectStreamProtocol.MIC_CODEC_PCM,
    write: (Int, ByteArray) -> Unit,
  ) {
    if (current.value.enabled) return
    val normCodec = if (codec == DirectStreamProtocol.MIC_CODEC_OPUS) {
      DirectStreamProtocol.MIC_CODEC_OPUS
    } else {
      DirectStreamProtocol.MIC_CODEC_PCM
    }
    activeCodec = normCodec
    send = write
    deadline = now() + 3000
    levelState.value = 0f
    current.value = MicState.WAITING
    val control = if (normCodec == DirectStreamProtocol.MIC_CODEC_OPUS) {
      ByteBuffer.allocate(6).putInt(++request).put(1).put(DirectStreamProtocol.MIC_CODEC_OPUS.toByte()).array()
    } else {
      ByteBuffer.allocate(5).putInt(++request).put(1).array()
    }
    sender.execute { write(DirectStreamProtocol.MSG_MIC_CONTROL, control) }
  }

  @Synchronized
  fun restartIfActive(codec: Int, write: (Int, ByteArray) -> Unit) {
    val normCodec = if (codec == DirectStreamProtocol.MIC_CODEC_OPUS) {
      DirectStreamProtocol.MIC_CODEC_OPUS
    } else {
      DirectStreamProtocol.MIC_CODEC_PCM
    }
    if (!current.value.enabled || normCodec == activeCodec) return
    stop()
    start(normCodec, write)
  }

  @Synchronized
  fun stop(reason: MicState = MicState.OFF) {
    levelState.value = 0f
    current.value = reason
    val write = send ?: return
    send = null
    val control = ByteBuffer.allocate(5).putInt(request).put(0).array()
    sender.execute { write(DirectStreamProtocol.MSG_MIC_CONTROL, control) }
  }

  @Synchronized
  fun checkTimeout() {
    if (current.value.enabled && now() >= deadline) stop(MicState.TIMEOUT)
  }

  @Synchronized
  fun onStatus(packet: ByteArray) {
    checkTimeout()
    val write = send ?: return
    val id = request
    val sessionCodec = activeCodec
    if (packet.size != 5 || ByteBuffer.wrap(packet).int != id) return
    when (packet[4].toInt()) {
      1 -> deadline = now() + 3000
      2 -> return stop(MicState.NO_CABLE)
      3 -> return stop(MicState.BUSY)
      5 -> return stop(MicState.DEFAULT_SPEAKER)
      else -> return stop(MicState.REMOTE_ERROR)
    }
    if (current.value != MicState.WAITING) return
    current.value = MicState.STREAMING
    val pendingQueue = ArrayDeque<ByteArray>()
    val draining = AtomicBoolean(false)
    val maxPendingFrames = 4 // 80 ms cap: absorbs short bursts while keeping one queued sender task
    val active = { request == id && state.value == MicState.STREAMING }
    fun scheduleDrain() {
      if (!draining.compareAndSet(false, true)) return
      sender.execute {
        val next = synchronized(pendingQueue) {
          if (!active()) {
            pendingQueue.clear()
            null
          } else {
            pendingQueue.removeFirstOrNull()
          }
        }
        try {
          if (next != null && active()) write(DirectStreamProtocol.MSG_MIC_FRAME, next)
        } finally {
          draining.set(false)
          val hasMore = synchronized(pendingQueue) {
            if (!active()) {
              pendingQueue.clear()
              false
            } else {
              pendingQueue.isNotEmpty()
            }
          }
          if (hasMore) scheduleDrain()
        }
      }
    }
    Thread({
      var opusEncoder: MicFrameEncoder? = null
      try {
        if (sessionCodec == DirectStreamProtocol.MIC_CODEC_OPUS) {
          opusEncoder = createOpusEncoder()
          if (opusEncoder == null) {
            synchronized(this) { if (active()) stop(MicState.LOCAL_ERROR) }
            return@Thread
          }
        }
        if (active()) record(active) { pcm ->
          levelState.value = computeMicLevelFromPcm16(pcm)
          val payload = if (opusEncoder != null) {
            opusEncoder.encode(pcm) ?: return@record
          } else {
            pcm
          }
          val frame = ByteBuffer.allocate(4 + payload.size).putInt(id).put(payload).array()
          synchronized(pendingQueue) {
            if (!active()) {
              pendingQueue.clear()
              return@record
            }
            while (pendingQueue.size >= maxPendingFrames) pendingQueue.removeFirst()
            pendingQueue.addLast(frame)
          }
          scheduleDrain()
        }
      } catch (_: Exception) {
        synchronized(this) { if (active()) stop(MicState.LOCAL_ERROR) }
      } finally {
        levelState.value = 0f
        runCatching { opusEncoder?.close() }
      }
    }, "ldq-stream-mic").start()
  }
}

// The foreground Activity requests RECORD_AUDIO before opening the stream.
// Revocation or device loss terminates only the microphone worker.
@SuppressLint("MissingPermission")
private fun recordMicrophone(active: () -> Boolean, emit: (ByteArray) -> Unit) {
  val rate = 16000
  val mono = AudioFormat.CHANNEL_IN_MONO
  val pcm = AudioFormat.ENCODING_PCM_16BIT
  val frame = ByteArray(640) // 20 ms mono PCM16LE
  val min = AudioRecord.getMinBufferSize(rate, mono, pcm)
  check(min > 0)
  val recorder = AudioRecord(MediaRecorder.AudioSource.MIC, rate, mono, pcm, maxOf(min, frame.size * 4))
  try {
    if (!active()) return
    recorder.startRecording()
    check(recorder.recordingState == AudioRecord.RECORDSTATE_RECORDING)
    var used = 0
    while (active()) {
      val n = recorder.read(frame, used, frame.size - used, AudioRecord.READ_NON_BLOCKING)
      check(n >= 0)
      if (n == 0) {
        Thread.sleep(5)
        continue
      }
      used += n
      if (used == frame.size) {
        emit(frame)
        used = 0
      }
    }
  } finally {
    recorder.release()
  }
}
