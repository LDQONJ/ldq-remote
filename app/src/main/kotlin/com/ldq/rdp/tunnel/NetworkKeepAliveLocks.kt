package com.ldq.rdp.tunnel

import android.content.Context
import android.media.AudioAttributes
import android.media.AudioFormat
import android.media.AudioTrack
import android.net.wifi.WifiManager
import android.os.Build
import android.os.PowerManager
import android.util.Log

/**
 * Coordinates a non-reference-counted [PowerManager.PARTIAL_WAKE_LOCK], a low-latency
 * [WifiManager.WifiLock], and an optional zero-volume static [AudioTrack] loop so active tunnels
 * remain responsive when the screen is off without keeping the display powered and without being
 * frozen by aggressive OEM cgroup freezers (e.g. Samsung Freecess `LEV`).
 */
internal class NetworkKeepAliveLocks(
  context: Context,
  private val wakeTag: String,
  private val wifiTag: String,
  private val enableSilentAudioOnAcquire: Boolean = false,
) {
  private val appCtx = context.applicationContext
  private val lock = Any()
  private var partialWakeLock: PowerManager.WakeLock? = null
  private var wifiLock: WifiManager.WifiLock? = null
  private var silentAudioTrack: AudioTrack? = null

  fun setHeld(held: Boolean, keepSilentAudio: Boolean = held && enableSilentAudioOnAcquire) {
    if (held) {
      acquire(keepSilentAudio = keepSilentAudio)
    } else {
      release()
    }
  }

  fun acquire(keepSilentAudio: Boolean = enableSilentAudioOnAcquire) {
    synchronized(lock) {
      runCatching {
        if (partialWakeLock == null) {
          val pm = appCtx.getSystemService(Context.POWER_SERVICE) as? PowerManager
          partialWakeLock = pm?.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, wakeTag)?.apply {
            setReferenceCounted(false)
          }
        }
        if (partialWakeLock?.isHeld == false) {
          partialWakeLock?.acquire()
        }
      }.onFailure { err ->
        Log.w(TAG, "Failed to acquire partial wake lock ($wakeTag): ${err.message}")
      }

      runCatching {
        if (wifiLock == null) {
          val wm = appCtx.applicationContext.getSystemService(Context.WIFI_SERVICE) as? WifiManager
          val mode = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            WifiManager.WIFI_MODE_FULL_LOW_LATENCY
          } else {
            @Suppress("DEPRECATION")
            WifiManager.WIFI_MODE_FULL_HIGH_PERF
          }
          wifiLock = wm?.createWifiLock(mode, wifiTag)?.apply {
            setReferenceCounted(false)
          }
        }
        if (wifiLock?.isHeld == false) {
          wifiLock?.acquire()
        }
      }.onFailure { err ->
        Log.w(TAG, "Failed to acquire wifi lock ($wifiTag): ${err.message}")
      }

      if (keepSilentAudio) {
        startSilentAudioLocked()
      } else {
        stopSilentAudioLocked()
      }
    }
  }

  fun release() {
    synchronized(lock) {
      stopSilentAudioLocked()
      runCatching {
        if (partialWakeLock?.isHeld == true) {
          partialWakeLock?.release()
        }
      }.onFailure { err ->
        Log.w(TAG, "Failed to release partial wake lock ($wakeTag): ${err.message}")
      }
      runCatching {
        if (wifiLock?.isHeld == true) {
          wifiLock?.release()
        }
      }.onFailure { err ->
        Log.w(TAG, "Failed to release wifi lock ($wifiTag): ${err.message}")
      }
    }
  }

  private fun startSilentAudioLocked() {
    val existing = silentAudioTrack
    if (existing != null && existing.playState == AudioTrack.PLAYSTATE_PLAYING) {
      return
    }
    stopSilentAudioLocked()
    runCatching {
      val minBuf = AudioTrack.getMinBufferSize(
        SILENT_SAMPLE_RATE_HZ,
        AudioFormat.CHANNEL_OUT_MONO,
        AudioFormat.ENCODING_PCM_16BIT,
      ).coerceAtLeast(SILENT_MIN_BUFFER_BYTES)
      val frameBytes = ((minBuf + 1) / 2) * 2
      val frameCount = frameBytes / 2
      val track = AudioTrack.Builder()
        .setAudioAttributes(
          AudioAttributes.Builder()
            .setUsage(AudioAttributes.USAGE_MEDIA)
            .setContentType(AudioAttributes.CONTENT_TYPE_MUSIC)
            .build(),
        )
        .setAudioFormat(
          AudioFormat.Builder()
            .setSampleRate(SILENT_SAMPLE_RATE_HZ)
            .setEncoding(AudioFormat.ENCODING_PCM_16BIT)
            .setChannelMask(AudioFormat.CHANNEL_OUT_MONO)
            .build(),
        )
        .setTransferMode(AudioTrack.MODE_STATIC)
        .setBufferSizeInBytes(frameBytes)
        .build()

      val zeros = ByteArray(frameBytes)
      val written = track.write(zeros, 0, zeros.size)
      if (written <= 0) {
        runCatching { track.release() }
        Log.w(TAG, "Silent AudioTrack write failed ($wakeTag): written=$written")
        return
      }
      val loopResult = track.setLoopPoints(0, frameCount, -1)
      if (loopResult != AudioTrack.SUCCESS) {
        Log.w(TAG, "Silent AudioTrack setLoopPoints returned $loopResult ($wakeTag)")
      }
      runCatching { track.setVolume(0f) }
      track.play()
      silentAudioTrack = track
      Log.i(TAG, "Started silent AudioTrack keep-alive ($wakeTag frames=$frameCount)")
    }.onFailure { err ->
      Log.w(TAG, "Failed to start silent AudioTrack ($wakeTag): ${err.message}")
      stopSilentAudioLocked()
    }
  }

  private fun stopSilentAudioLocked() {
    val track = silentAudioTrack ?: return
    silentAudioTrack = null
    runCatching {
      if (track.playState == AudioTrack.PLAYSTATE_PLAYING) {
        track.pause()
      }
    }
    runCatching { track.flush() }
    runCatching { track.stop() }
    runCatching { track.release() }
    Log.i(TAG, "Stopped silent AudioTrack keep-alive ($wakeTag)")
  }

  private companion object {
    const val TAG = "NetworkKeepAliveLocks"
    const val SILENT_SAMPLE_RATE_HZ = 48000
    const val SILENT_MIN_BUFFER_BYTES = SILENT_SAMPLE_RATE_HZ * 2
  }
}
