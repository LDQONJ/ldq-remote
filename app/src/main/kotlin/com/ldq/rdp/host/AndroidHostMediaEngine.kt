package com.ldq.rdp.host

import android.Manifest
import android.annotation.SuppressLint
import android.content.Context
import android.content.pm.PackageManager
import android.hardware.display.DisplayManager
import android.hardware.display.VirtualDisplay
import android.media.AudioAttributes
import android.media.AudioFormat
import android.media.AudioPlaybackCaptureConfiguration
import android.media.AudioRecord
import android.media.MediaCodec
import android.media.MediaCodecInfo
import android.media.MediaFormat
import android.media.projection.MediaProjection
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.os.Process
import android.util.DisplayMetrics
import android.util.Log
import android.view.Display
import android.view.Surface
import android.view.WindowManager
import com.ldq.rdp.model.AndroidResolutionPolicy
import com.ldq.rdp.rdp.DirectStreamProtocol
import java.nio.ByteBuffer
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicLong
import kotlin.math.abs
import kotlin.math.min

data class HostStreamInfoSnapshot(
  val captureWidth: Int,
  val captureHeight: Int,
  val streamWidth: Int,
  val streamHeight: Int,
  val fps: Int,
  val isHevc: Boolean,
  val audioCapturing: Boolean,
)

/**
 * Hardware-accelerated Android screen & internal audio capture engine powered by [MediaProjection].
 *
 * Strictly complies with Android 14+ (API 34+) MediaProjection requirements:
 * 1. Registers [MediaProjection.Callback] BEFORE creating any [VirtualDisplay].
 * 2. Creates the [VirtualDisplay] exactly once per [MediaProjection] instance and transitions
 *    between active encoding, standby, and rotation via [VirtualDisplay.setSurface] / [VirtualDisplay.resize].
 */
class AndroidHostMediaEngine(
  private val context: Context,
  private val mediaProjection: MediaProjection,
  private val onVideoInfo: (HostStreamInfoSnapshot) -> Unit,
  private val onVideoFrame: (PackedVideoFrame) -> Unit,
  private val onAudioInfo: (codec: Int, sampleRate: Int, channels: Int, bitsPerSample: Int, csd: ByteArray) -> Unit,
  private val onAudioFrame: (ptsUs: Long, seq: Long, data: ByteArray) -> Unit,
  private val onProjectionRevoked: () -> Unit,
  private val onError: (String) -> Unit,
  private val onAudioCapturingChanged: (Boolean) -> Unit = {},
  private val onDisplayMetricsChanged: ((width: Int, height: Int) -> Unit)? = null,
) {
  private val appContext = context.applicationContext
  private val displayManager = appContext.getSystemService(Context.DISPLAY_SERVICE) as DisplayManager
  private val windowManager = appContext.getSystemService(Context.WINDOW_SERVICE) as WindowManager
  private val mainHandler = Handler(Looper.getMainLooper())
  private val lock = Any()
  private val released = AtomicBoolean(false)

  private var virtualDisplay: VirtualDisplay? = null
  private var videoCodec: MediaCodec? = null
  private var inputSurface: Surface? = null
  private var videoThread: Thread? = null
  private var videoLoopRunning = AtomicBoolean(false)
  private var packer: VideoBitstreamPacker? = null

  private var audioThread: Thread? = null
  private var audioLoopRunning = AtomicBoolean(false)

  @Volatile private var activeStreaming: Boolean = false
  @Volatile private var audioCapturingNow: Boolean = false
  @Volatile private var wantHevc: Boolean = true
  @Volatile private var targetFps: Int = 60
  @Volatile private var targetBitrateMbps: Int = 8
  @Volatile private var maxLongEdge: Int = 3840
  @Volatile private var hostResolutionMode: String = AndroidResolutionPolicy.MODE_NATIVE
  @Volatile private var wantAudio: Boolean = true
  @Volatile private var clientReqWidth: Int = 0
  @Volatile private var clientReqHeight: Int = 0
  @Volatile private var clientWireResMode: Int = AndroidResolutionPolicy.WIRE_NONE
  @Volatile private var currentDisplayW: Int = 0
  @Volatile private var currentDisplayH: Int = 0
  @Volatile private var currentStreamW: Int = 0
  @Volatile private var currentStreamH: Int = 0
  @Volatile private var currentIsHevc: Boolean = false
  @Volatile private var currentEncoderTargetBps: Long = 0L
  @Volatile private var observedInputFps: Int = 0
  private val sentFirstVideoFrame = AtomicBoolean(false)
  private var lastAppliedCapBps: Long = 0L
  private var lastRawCapBps: Long = 0L
  private var lastPaceMs: Int = 0
  private var lastBitrateAdjustAtMs: Long = 0L
  private var lastIdrRequestAtMs: Long = 0L
  private var overshootHoldUntilMs: Long = 0L
  private var overshootCeilingBps: Long = 0L
  private val audioSeq = AtomicLong(1L)

  private val projectionCallback = object : MediaProjection.Callback() {
    override fun onStop() {
      Log.i(TAG, "MediaProjection revoked/stopped by system")
      if (!released.get()) {
        stopAllAndNotifyRevoked()
      }
    }
  }

  private val displayListener = object : DisplayManager.DisplayListener {
    override fun onDisplayAdded(displayId: Int) = Unit
    override fun onDisplayRemoved(displayId: Int) = Unit
    override fun onDisplayChanged(displayId: Int) {
      if (displayId != Display.DEFAULT_DISPLAY || released.get()) return
      val (newDispW, newDispH, _) = queryPhysicalDisplayMetrics()
      if (newDispW != currentDisplayW || newDispH != currentDisplayH) {
        currentDisplayW = newDispW
        currentDisplayH = newDispH
        onDisplayMetricsChanged?.invoke(newDispW, newDispH)
      }
      if (!activeStreaming) return
      val (newStreamW, newStreamH) = computeEffectiveTargetDimensions(newDispW, newDispH)
      if (newStreamW != currentStreamW || newStreamH != currentStreamH) {
        Log.i(
          TAG,
          "Display rotated/resized (${currentStreamW}x${currentStreamH} -> ${newStreamW}x${newStreamH}), reconfiguring encoder",
        )
        reconfigureVideoInBackground()
      }
    }
  }

  private fun computeEffectiveTargetDimensions(dispW: Int, dispH: Int): Pair<Int, Int> =
    AndroidResolutionPolicy.computeHostTargetDimensions(
      displayWidth = dispW,
      displayHeight = dispH,
      hostResolutionMode = hostResolutionMode,
      hostLegacyMaxLongEdge = maxLongEdge,
      clientRequestedWidth = clientReqWidth,
      clientRequestedHeight = clientReqHeight,
      clientWireMode = clientWireResMode,
    )

  init {
    mediaProjection.registerCallback(projectionCallback, mainHandler)
    displayManager.registerDisplayListener(displayListener, mainHandler)
    // Create the VirtualDisplay once immediately with a null Surface in standby until a client connects.
    val (dispW, dispH, dpi) = queryPhysicalDisplayMetrics()
    val (initW, initH) = computeEffectiveTargetDimensions(dispW, dispH)
    currentDisplayW = dispW
    currentDisplayH = dispH
    currentStreamW = initW
    currentStreamH = initH
    virtualDisplay = mediaProjection.createVirtualDisplay(
      "ldq-android-host",
      initW,
      initH,
      dpi,
      DisplayManager.VIRTUAL_DISPLAY_FLAG_AUTO_MIRROR,
      null,
      null,
      mainHandler,
    )
  }

  fun currentDisplayDimensions(): Pair<Int, Int> {
    val (dw, dh, _) = queryPhysicalDisplayMetrics()
    currentDisplayW = dw
    currentDisplayH = dh
    return dw to dh
  }

  fun currentStreamDimensions(): Pair<Int, Int> =
    currentStreamW.coerceAtLeast(1) to currentStreamH.coerceAtLeast(1)

  fun startStreaming(
    preferHevc: Boolean,
    fps: Int,
    bitrateMbps: Int,
    maxLongEdge: Int = 0,
    wantAudio: Boolean,
    clientReqWidth: Int = 0,
    clientReqHeight: Int = 0,
    hostResolutionMode: String = AndroidResolutionPolicy.MODE_NATIVE,
    clientWireResMode: Int = AndroidResolutionPolicy.WIRE_NONE,
  ) {
    if (released.get()) return
    synchronized(lock) {
      this.wantHevc = preferHevc
      this.targetFps = fps.coerceIn(15, 60)
      this.targetBitrateMbps = bitrateMbps.takeIf { it in 1..35 } ?: 8
      this.maxLongEdge = maxLongEdge.coerceIn(0, 3840)
      this.hostResolutionMode = AndroidResolutionPolicy.normalizeMode(hostResolutionMode)
      this.wantAudio = wantAudio
      this.clientReqWidth = clientReqWidth
      this.clientReqHeight = clientReqHeight
      this.clientWireResMode = clientWireResMode
      this.activeStreaming = true
      this.lastAppliedCapBps = 0L
      this.lastRawCapBps = 0L
      this.lastPaceMs = 0
      this.lastBitrateAdjustAtMs = 0L
      this.lastIdrRequestAtMs = 0L
      this.overshootHoldUntilMs = 0L
      this.overshootCeilingBps = 0L
      this.observedInputFps = 0
      this.sentFirstVideoFrame.set(false)
      startAudioCaptureLocked()
      startVideoPipelineLocked()
    }
  }

  fun updateStreamConfig(
    fps: Int,
    bitrateMbps: Int,
    maxLongEdge: Int = 0,
    wantAudio: Boolean,
    hostResolutionMode: String = this.hostResolutionMode,
    clientReqWidth: Int = this.clientReqWidth,
    clientReqHeight: Int = this.clientReqHeight,
    clientWireResMode: Int = this.clientWireResMode,
  ) {
    if (released.get() || !activeStreaming) return
    synchronized(lock) {
      val clampedFps = fps.coerceIn(15, 60)
      val resolvedMbps = bitrateMbps.takeIf { it in 1..35 } ?: this.targetBitrateMbps
      val clampedEdge = maxLongEdge.coerceIn(0, 3840)
      val normHostMode = AndroidResolutionPolicy.normalizeMode(hostResolutionMode)
      this.maxLongEdge = clampedEdge
      this.hostResolutionMode = normHostMode
      this.clientReqWidth = clientReqWidth
      this.clientReqHeight = clientReqHeight
      this.clientWireResMode = clientWireResMode
      val (dispW, dispH, _) = queryPhysicalDisplayMetrics()
      val (nextStreamW, nextStreamH) = computeEffectiveTargetDimensions(dispW, dispH)
      val needVideoRestart =
        clampedFps != this.targetFps ||
          nextStreamW != this.currentStreamW ||
          nextStreamH != this.currentStreamH
      this.targetFps = clampedFps
      this.targetBitrateMbps = resolvedMbps

      if (needVideoRestart) {
        startVideoPipelineLocked()
      } else {
        val sw = currentStreamW.coerceAtLeast(256)
        val sh = currentStreamH.coerceAtLeast(256)
        val nextBps = if (lastRawCapBps > 0L) {
          computeEffectiveEncoderBitrateBps(lastRawCapBps, lastPaceMs, resolvedMbps, sw, sh).also {
            lastAppliedCapBps = it
          }
        } else {
          computeHostInitialBitrateBps(sw, sh, resolvedMbps)
        }
        currentEncoderTargetBps = nextBps
        applyBitrateLocked(nextBps)
      }

      if (this.wantAudio != wantAudio) {
        this.wantAudio = wantAudio
        if (wantAudio) {
          startAudioCaptureLocked()
        } else {
          stopAudioCaptureLocked()
        }
      }
    }
  }

  fun updateHostSettings(
    resolutionMode: String,
    maxLongEdge: Int,
    maxFps: Int,
    audioEnabled: Boolean,
  ) {
    if (released.get()) return
    synchronized(lock) {
      val normHostMode = AndroidResolutionPolicy.normalizeMode(resolutionMode)
      val clampedEdge = maxLongEdge.coerceIn(0, 3840)
      val nextFps = this.targetFps.coerceAtMost(maxFps.coerceIn(15, 60))
      this.hostResolutionMode = normHostMode
      this.maxLongEdge = clampedEdge
      val (dispW, dispH, _) = queryPhysicalDisplayMetrics()
      val (nextStreamW, nextStreamH) = computeEffectiveTargetDimensions(dispW, dispH)
      if (!activeStreaming) {
        currentDisplayW = dispW
        currentDisplayH = dispH
        return
      }
      val needRestart = nextFps != this.targetFps || nextStreamW != currentStreamW || nextStreamH != currentStreamH
      this.targetFps = nextFps
      if (needRestart) {
        startVideoPipelineLocked()
      }
      if (!audioEnabled && audioCapturingNow) {
        this.wantAudio = false
        stopAudioCaptureLocked()
      }
    }
  }

  fun requestIdr() {
    synchronized(lock) {
      val codec = videoCodec ?: return
      val now = System.currentTimeMillis()
      val cooldownMs = if (currentEncoderTargetBps in 1L..1_999_999L) 1200L else 800L
      if (sentFirstVideoFrame.get() && (now - lastIdrRequestAtMs) < cooldownMs) {
        return
      }
      lastIdrRequestAtMs = now
      runCatching {
        val params = Bundle().apply {
          putInt(MediaCodec.PARAMETER_KEY_REQUEST_SYNC_FRAME, 0)
        }
        codec.setParameters(params)
      }
    }
  }

  fun setDynamicBitrateCap(capBps: Long, paceMs: Int = 0) {
    if (capBps <= 0L) return
    synchronized(lock) {
      val sw = currentStreamW.coerceAtLeast(256)
      val sh = currentStreamH.coerceAtLeast(256)
      val clampedPace = paceMs.coerceIn(0, 80)
      val now = System.currentTimeMillis()
      val rawTargetBps = computeEffectiveEncoderBitrateBps(
        capBps = capBps,
        paceMs = clampedPace,
        userMaxMbps = targetBitrateMbps,
        streamWidth = sw,
        streamHeight = sh,
      )
      val targetBps = if (now < overshootHoldUntilMs && overshootCeilingBps > 0L) {
        min(rawTargetBps, overshootCeilingBps)
      } else {
        rawTargetBps
      }
      val isCut = lastAppliedCapBps <= 0L || targetBps < lastAppliedCapBps
      val deltaRatio = if (lastAppliedCapBps > 0L) {
        abs(targetBps - lastAppliedCapBps).toDouble() / lastAppliedCapBps.toDouble()
      } else {
        1.0
      }
      lastRawCapBps = capBps
      lastPaceMs = clampedPace
      val shouldApply = if (isCut) {
        lastAppliedCapBps <= 0L ||
          deltaRatio >= 0.20 ||
          (deltaRatio >= 0.10 && (now - lastBitrateAdjustAtMs) >= 450L)
      } else {
        deltaRatio >= 0.16 && (now - lastBitrateAdjustAtMs) >= 1200L
      }
      if (!shouldApply) {
        return
      }
      lastAppliedCapBps = targetBps
      lastBitrateAdjustAtMs = now
      currentEncoderTargetBps = targetBps
      applyBitrateLocked(targetBps)
    }
  }

  fun enterStandby() {
    synchronized(lock) {
      activeStreaming = false
      observedInputFps = 0
      overshootHoldUntilMs = 0L
      overshootCeilingBps = 0L
      sentFirstVideoFrame.set(false)
      stopVideoPipelineLocked()
      stopAudioCaptureLocked()
      runCatching { virtualDisplay?.surface = null }
    }
  }

  fun release() {
    if (!released.compareAndSet(false, true)) return
    synchronized(lock) {
      activeStreaming = false
      stopVideoPipelineLocked()
      stopAudioCaptureLocked()
      runCatching { virtualDisplay?.surface = null }
      runCatching { virtualDisplay?.release() }
      virtualDisplay = null
    }
    runCatching { displayManager.unregisterDisplayListener(displayListener) }
    runCatching { mediaProjection.unregisterCallback(projectionCallback) }
    runCatching { mediaProjection.stop() }
  }

  private fun stopAllAndNotifyRevoked() {
    release()
    onProjectionRevoked()
  }

  private fun reconfigureVideoInBackground() {
    Thread({
      synchronized(lock) {
        if (activeStreaming && !released.get()) {
          startVideoPipelineLocked()
        }
      }
    }, "ldq-host-reconfig").start()
  }

  private fun applyBitrateLocked(bps: Long) {
    val codec = videoCodec ?: return
    val compensatedBps = computeFpsCompensatedBitrateBps(
      targetBps = bps,
      configuredFps = targetFps,
      observedFps = observedInputFps,
    ).coerceIn(400_000L, 40_000_000L)
    runCatching {
      val b = Bundle().apply {
        putInt(MediaCodec.PARAMETER_KEY_VIDEO_BITRATE, compensatedBps.toInt())
      }
      codec.setParameters(b)
    }
  }

  private fun buildLowLatencyVideoFormat(
    mime: String,
    streamW: Int,
    streamH: Int,
    bitrateBps: Int,
    bitrateMode: Int,
    includeOperatingRate: Boolean,
    includeQpBounds: Boolean,
    repeatPreviousFrameAfterUs: Long,
  ): MediaFormat = MediaFormat.createVideoFormat(mime, streamW, streamH).apply {
    setInteger(MediaFormat.KEY_COLOR_FORMAT, MediaCodecInfo.CodecCapabilities.COLOR_FormatSurface)
    setInteger(MediaFormat.KEY_BIT_RATE, bitrateBps)
    setInteger(MediaFormat.KEY_FRAME_RATE, targetFps)
    // Long on-demand GOP avoids periodic 2s IDR spikes; P2P NACK/IDR triggers sync frames cleanly.
    setInteger(MediaFormat.KEY_I_FRAME_INTERVAL, 60)
    setInteger(MediaFormat.KEY_BITRATE_MODE, bitrateMode)
    setInteger(MediaFormat.KEY_PRIORITY, 0)
    if (includeOperatingRate) {
      setInteger(MediaFormat.KEY_OPERATING_RATE, targetFps.coerceAtLeast(60))
    }
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
      setFloat(MediaFormat.KEY_MAX_FPS_TO_ENCODER, targetFps.toFloat())
      setInteger(MediaFormat.KEY_MAX_B_FRAMES, 0)
    }
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
      setInteger(MediaFormat.KEY_LATENCY, 0)
    }
    if (includeQpBounds && Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
      val qpBounds = computeHostEncoderQpBounds(isHevc = mime == MediaFormat.MIMETYPE_VIDEO_HEVC)
      setInteger(MediaFormat.KEY_VIDEO_QP_I_MIN, qpBounds.iMin)
      setInteger(MediaFormat.KEY_VIDEO_QP_I_MAX, qpBounds.iMax)
      setInteger(MediaFormat.KEY_VIDEO_QP_P_MIN, qpBounds.pMin)
      setInteger(MediaFormat.KEY_VIDEO_QP_P_MAX, qpBounds.pMax)
    }
    setLong(MediaFormat.KEY_REPEAT_PREVIOUS_FRAME_AFTER, repeatPreviousFrameAfterUs)
  }

  private fun startVideoPipelineLocked() {
    stopVideoPipelineLocked()
    sentFirstVideoFrame.set(false)
    observedInputFps = 0
    overshootHoldUntilMs = 0L
    overshootCeilingBps = 0L
    val (dispW, dispH, dpi) = queryPhysicalDisplayMetrics()
    val (reqStreamW, reqStreamH) = computeEffectiveTargetDimensions(dispW, dispH)
    var streamW = reqStreamW
    var streamH = reqStreamH
    currentDisplayW = dispW
    currentDisplayH = dispH

    val initBps = computeHostInitialBitrateBps(streamW, streamH, targetBitrateMbps)
    val effectiveInitBps = if (lastAppliedCapBps > 0L) {
      min(initBps, lastAppliedCapBps).coerceAtLeast(400_000L)
    } else {
      initBps
    }
    currentEncoderTargetBps = effectiveInitBps
    val bitrateBps = effectiveInitBps.coerceIn(400_000L, 40_000_000L).toInt()
    val mimeCandidates = if (wantHevc) {
      listOf(MediaFormat.MIMETYPE_VIDEO_HEVC, MediaFormat.MIMETYPE_VIDEO_AVC)
    } else {
      listOf(MediaFormat.MIMETYPE_VIDEO_AVC)
    }

    data class EncoderAttempt(
      val bitrateMode: Int,
      val modeLabel: String,
      val includeOperatingRate: Boolean,
      val includeQpBounds: Boolean,
    )
    val attempts = listOf(
      EncoderAttempt(MediaCodecInfo.EncoderCapabilities.BITRATE_MODE_CBR, "CBR", includeOperatingRate = true, includeQpBounds = true),
      EncoderAttempt(MediaCodecInfo.EncoderCapabilities.BITRATE_MODE_CBR, "CBR-noQp", includeOperatingRate = true, includeQpBounds = false),
      EncoderAttempt(MediaCodecInfo.EncoderCapabilities.BITRATE_MODE_CBR, "CBR-noOpRate", includeOperatingRate = false, includeQpBounds = false),
      EncoderAttempt(MediaCodecInfo.EncoderCapabilities.BITRATE_MODE_VBR, "VBR-fallback", includeOperatingRate = false, includeQpBounds = false),
    )

    var createdCodec: MediaCodec? = null
    var createdSurface: Surface? = null
    var usingHevc = false
    var configuredModeLabel = ""
    var usedQpBounds = false
    var usedRepeatUs = 500_000L
    var lastFailure: Throwable? = null

    fun tryConfigureForSize(candW: Int, candH: Int): Boolean {
      loop@ for (mime in mimeCandidates) {
        for (attempt in attempts) {
          var candidateCodec: MediaCodec? = null
          try {
            candidateCodec = MediaCodec.createEncoderByType(mime)
            if (attempt.includeQpBounds) {
              val supportsQpBounds = Build.VERSION.SDK_INT >= Build.VERSION_CODES.S && runCatching {
                candidateCodec.codecInfo
                  .getCapabilitiesForType(mime)
                  .isFeatureSupported(MediaCodecInfo.CodecCapabilities.FEATURE_QpBounds)
              }.getOrDefault(false)
              if (!supportsQpBounds) {
                runCatching { candidateCodec.release() }
                continue
              }
            }
            val repeatUs = if (attempt.includeQpBounds) 250_000L else 500_000L
            val format = buildLowLatencyVideoFormat(
              mime = mime,
              streamW = candW,
              streamH = candH,
              bitrateBps = bitrateBps,
              bitrateMode = attempt.bitrateMode,
              includeOperatingRate = attempt.includeOperatingRate,
              includeQpBounds = attempt.includeQpBounds,
              repeatPreviousFrameAfterUs = repeatUs,
            )
            candidateCodec.configure(format, null, null, MediaCodec.CONFIGURE_FLAG_ENCODE)
            val surface = candidateCodec.createInputSurface()
            candidateCodec.start()
            createdCodec = candidateCodec
            createdSurface = surface
            usingHevc = (mime == MediaFormat.MIMETYPE_VIDEO_HEVC)
            configuredModeLabel = attempt.modeLabel
            usedQpBounds = attempt.includeQpBounds
            usedRepeatUs = repeatUs
            return true
          } catch (t: Throwable) {
            lastFailure = t
            runCatching { candidateCodec?.release() }
            Log.w(TAG, "Encoder init failed for $mime (${attempt.modeLabel}, ${candW}x${candH}): ${t.message}")
          }
        }
      }
      return false
    }

    if (!tryConfigureForSize(streamW, streamH)) {
      val (a8W, a8H) = AndroidResolutionPolicy.computeAspectAlignedFallback(dispW, dispH, streamW, streamH, alignment = 8)
      if ((a8W != streamW || a8H != streamH) && tryConfigureForSize(a8W, a8H)) {
        streamW = a8W
        streamH = a8H
      } else {
        val (a16W, a16H) = AndroidResolutionPolicy.computeAspectAlignedFallback(dispW, dispH, streamW, streamH, alignment = 16)
        if ((a16W != streamW || a16H != streamH) && tryConfigureForSize(a16W, a16H)) {
          streamW = a16W
          streamH = a16H
        }
      }
    }
    currentStreamW = streamW
    currentStreamH = streamH

    if (createdCodec == null || createdSurface == null) {
      val msg = "屏幕视频编码器启动失败: ${lastFailure?.message ?: "未知错误"}"
      onError(msg)
      return
    }

    val qpBounds = computeHostEncoderQpBounds(isHevc = usingHevc)
    val finalCodec = createdCodec!!
    val finalSurface = createdSurface!!
    Log.i(
      TAG,
      "Configured video encoder=${finalCodec.name} mime=${if (usingHevc) MediaFormat.MIMETYPE_VIDEO_HEVC else MediaFormat.MIMETYPE_VIDEO_AVC} " +
        "mode=$configuredModeLabel ${streamW}x${streamH}@${targetFps}fps initKbps=${bitrateBps / 1000} " +
        "qp=${if (usedQpBounds) "${qpBounds.iMin}..${qpBounds.iMax}/${qpBounds.pMin}..${qpBounds.pMax}" else "off"} " +
        "repeatMs=${usedRepeatUs / 1000}",
    )

    currentIsHevc = usingHevc
    videoCodec = finalCodec
    inputSurface = finalSurface
    val newPacker = VideoBitstreamPacker(isHevc = usingHevc)
    packer = newPacker

    runCatching {
      virtualDisplay?.resize(streamW, streamH, dpi)
      virtualDisplay?.surface = finalSurface
    }.onFailure { err ->
      Log.e(TAG, "VirtualDisplay attach surface failed: ${err.message}")
      onError("更新虚拟显示画面失败: ${err.message}")
    }

    onVideoInfo(
      HostStreamInfoSnapshot(
        captureWidth = dispW,
        captureHeight = dispH,
        streamWidth = streamW,
        streamHeight = streamH,
        fps = targetFps,
        isHevc = usingHevc,
        audioCapturing = audioCapturingNow,
      ),
    )

    videoLoopRunning.set(true)
    videoThread = Thread(
      { drainVideoEncoderLoop(finalCodec, newPacker) },
      "ldq-host-venc",
    ).apply { start() }
  }

  private fun stopVideoPipelineLocked() {
    videoLoopRunning.set(false)
    val t = videoThread
    videoThread = null
    runCatching { virtualDisplay?.surface = null }
    val codec = videoCodec
    videoCodec = null
    val surf = inputSurface
    inputSurface = null
    runCatching { codec?.signalEndOfInputStream() }
    if (t != null && t !== Thread.currentThread()) {
      runCatching { t.join(800) }
    }
    runCatching { codec?.stop() }
    runCatching { codec?.release() }
    runCatching { surf?.release() }
  }

  private fun applyOvershootGuardBitrate(expectedCodec: MediaCodec, correctiveBps: Long) {
    synchronized(lock) {
      if (released.get() || videoCodec !== expectedCodec) return
      val now = System.currentTimeMillis()
      lastAppliedCapBps = correctiveBps
      lastBitrateAdjustAtMs = now
      overshootCeilingBps = correctiveBps
      overshootHoldUntilMs = now + 2500L
      applyBitrateLocked(correctiveBps)
    }
  }

  private fun drainVideoEncoderLoop(codec: MediaCodec, framePacker: VideoBitstreamPacker) {
    runCatching { Process.setThreadPriority(Process.THREAD_PRIORITY_DISPLAY) }
    val info = MediaCodec.BufferInfo()
    val startNs = System.nanoTime()
    var winStartMs = System.currentTimeMillis()
    var winBytes = 0L
    var winFrames = 0
    var winIdrs = 0
    var winMaxFrameBytes = 0
    var loggedFirstActiveWindow = false
    while (videoLoopRunning.get() && !released.get()) {
      val outIdx = try {
        codec.dequeueOutputBuffer(info, 25_000L)
      } catch (t: Throwable) {
        if (videoLoopRunning.get()) {
          Log.w(TAG, "dequeueOutputBuffer failed: ${t.message}")
        }
        break
      }
      if (outIdx == MediaCodec.INFO_TRY_AGAIN_LATER || outIdx == MediaCodec.INFO_OUTPUT_FORMAT_CHANGED) {
        continue
      }
      if (outIdx >= 0) {
        try {
          val buf = codec.getOutputBuffer(outIdx)
          if (buf != null && info.size > 0) {
            buf.position(info.offset)
            buf.limit(info.offset + info.size)
            val bytes = ByteArray(info.size)
            buf.get(bytes)

            val isConfig = (info.flags and MediaCodec.BUFFER_FLAG_CODEC_CONFIG) != 0
            val isKey = (info.flags and MediaCodec.BUFFER_FLAG_KEY_FRAME) != 0
            val ptsUs = if (info.presentationTimeUs > 0L) {
              info.presentationTimeUs
            } else {
              (System.nanoTime() - startNs) / 1000L
            }
            val packet = framePacker.processOutputBuffer(bytes, isConfig, isKey, ptsUs)
            if (packet != null) {
              sentFirstVideoFrame.set(true)
              onVideoFrame(packet)
              winBytes += packet.bitstream.size.toLong()
              if (packet.bitstream.size > winMaxFrameBytes) {
                winMaxFrameBytes = packet.bitstream.size
              }
              winFrames++
              if (packet.isIdr) winIdrs++
              val nowMs = System.currentTimeMillis()
              val elapsedMs = nowMs - winStartMs
              if (elapsedMs >= 1000L) {
                val safeElapsedMs = elapsedMs.coerceAtLeast(1L)
                val actualBps = (winBytes * 8L * 1000L) / safeElapsedMs
                val measuredFps = ((winFrames.toLong() * 1000L) / safeElapsedMs).toInt()
                val cfgFps = targetFps.coerceIn(15, 120)
                if (measuredFps > (cfgFps * 115) / 100) {
                  observedInputFps = measuredFps
                } else if (measuredFps <= (cfgFps * 105) / 100) {
                  observedInputFps = 0
                }
                val targetCap = currentEncoderTargetBps
                if (!loggedFirstActiveWindow && winFrames >= 10) {
                  loggedFirstActiveWindow = true
                  Log.i(
                    TAG,
                    "First active encode window: frames=$winFrames fps=$measuredFps " +
                      "actualKbps=${actualBps / 1000} targetKbps=${targetCap / 1000} maxKB=${winMaxFrameBytes / 1024}",
                  )
                }
                if (targetCap > 0L && winFrames >= 5 && actualBps > (targetCap * 16L) / 10L) {
                  val correctiveBps = (targetCap * 70L / 100L).coerceAtLeast(400_000L)
                  applyOvershootGuardBitrate(codec, correctiveBps)
                  Log.i(
                    TAG,
                    "Encoder overshoot guard: actualKbps=${actualBps / 1000} > 1.6x targetKbps=${targetCap / 1000} " +
                      "(frames=$winFrames fps=$measuredFps idrs=$winIdrs maxKB=${winMaxFrameBytes / 1024} obsInFps=$observedInputFps), " +
                      "forcing correctiveKbps=${correctiveBps / 1000}",
                  )
                }
                winStartMs = nowMs
                winBytes = 0L
                winFrames = 0
                winIdrs = 0
                winMaxFrameBytes = 0
              }
            }
          }
        } finally {
          runCatching { codec.releaseOutputBuffer(outIdx, false) }
        }
      }
    }
  }

  private fun startAudioCaptureLocked() {
    stopAudioCaptureLocked()
    if (!wantAudio || Build.VERSION.SDK_INT < Build.VERSION_CODES.Q) {
      updateAudioCapturingState(false)
      return
    }
    if (appContext.checkSelfPermission(Manifest.permission.RECORD_AUDIO) != PackageManager.PERMISSION_GRANTED) {
      Log.i(TAG, "RECORD_AUDIO permission not granted; streaming video without audio")
      updateAudioCapturingState(false)
      return
    }

    audioLoopRunning.set(true)
    audioLoopThreadStart()
  }

  private fun audioLoopThreadStart() {
    audioThread = Thread({ runAudioCaptureLoop() }, "ldq-host-aenc").apply { start() }
  }

  private fun stopAudioCaptureLocked() {
    audioLoopRunning.set(false)
    updateAudioCapturingState(false)
    val t = audioThread
    audioThread = null
    if (t != null && t !== Thread.currentThread()) {
      runCatching { t.join(800) }
    }
  }

  private fun updateAudioCapturingState(active: Boolean) {
    if (audioCapturingNow != active) {
      audioCapturingNow = active
      onAudioCapturingChanged(active)
    } else {
      audioCapturingNow = active
    }
  }

  @SuppressLint("MissingPermission")
  private fun runAudioCaptureLoop() {
    if (Build.VERSION.SDK_INT < Build.VERSION_CODES.Q) return
    runCatching { Process.setThreadPriority(Process.THREAD_PRIORITY_AUDIO) }

    val sampleRate = 48_000
    val channels = 2
    val channelMask = AudioFormat.CHANNEL_IN_STEREO
    val encoding = AudioFormat.ENCODING_PCM_16BIT
    val frameSamples = 1024 // ~21.33ms matching AAC-LC AU size
    val pcmChunkBytes = frameSamples * channels * 2
    val minRecBuf = AudioRecord.getMinBufferSize(sampleRate, channelMask, encoding)
    val recBufBytes = maxOf(minRecBuf, pcmChunkBytes * 6).coerceAtLeast(8192)

    val captureCfg = AudioPlaybackCaptureConfiguration.Builder(mediaProjection)
      .addMatchingUsage(AudioAttributes.USAGE_MEDIA)
      .addMatchingUsage(AudioAttributes.USAGE_GAME)
      .addMatchingUsage(AudioAttributes.USAGE_UNKNOWN)
      .build()

    val record = try {
      AudioRecord.Builder()
        .setAudioFormat(
          AudioFormat.Builder()
            .setSampleRate(sampleRate)
            .setEncoding(encoding)
            .setChannelMask(channelMask)
            .build(),
        )
        .setAudioPlaybackCaptureConfig(captureCfg)
        .setBufferSizeInBytes(recBufBytes)
        .build()
    } catch (t: Throwable) {
      Log.w(TAG, "AudioPlaybackCapture init failed: ${t.message}")
      audioCapturingNow = false
      return
    }

    if (record.state != AudioRecord.STATE_INITIALIZED) {
      Log.w(TAG, "AudioRecord uninitialized")
      runCatching { record.release() }
      audioCapturingNow = false
      return
    }

    var aacCodec: MediaCodec? = try {
      val fmt = MediaFormat.createAudioFormat(MediaFormat.MIMETYPE_AUDIO_AAC, sampleRate, channels).apply {
        setInteger(MediaFormat.KEY_AAC_PROFILE, MediaCodecInfo.CodecProfileLevel.AACObjectLC)
        setInteger(MediaFormat.KEY_BIT_RATE, 128_000)
        setInteger(MediaFormat.KEY_MAX_INPUT_SIZE, pcmChunkBytes * 2)
      }
      MediaCodec.createEncoderByType(MediaFormat.MIMETYPE_AUDIO_AAC).apply {
        configure(fmt, null, null, MediaCodec.CONFIGURE_FLAG_ENCODE)
        start()
      }
    } catch (t: Throwable) {
      Log.w(TAG, "AAC encoder unavailable, falling back to PCM_S16: ${t.message}")
      null
    }

    try {
      record.startRecording()
      updateAudioCapturingState(true)
    } catch (t: Throwable) {
      Log.w(TAG, "AudioRecord startRecording failed: ${t.message}")
      runCatching { aacCodec?.stop(); aacCodec?.release() }
      runCatching { record.release() }
      updateAudioCapturingState(false)
      return
    }

    val pcmBuf = ByteArray(pcmChunkBytes)
    val startNs = System.nanoTime()
    var sentAudioInfo = false

    if (aacCodec == null) {
      onAudioInfo(DirectStreamProtocol.AUDIO_CODEC_PCM_S16, sampleRate, channels, 16, ByteArray(0))
      sentAudioInfo = true
    }

    val outInfo = MediaCodec.BufferInfo()
    try {
      while (audioLoopRunning.get() && !released.get()) {
        val readBytes = record.read(pcmBuf, 0, pcmBuf.size, AudioRecord.READ_BLOCKING)
        if (readBytes <= 0) {
          if (readBytes < 0) break
          continue
        }
        val ptsUs = (System.nanoTime() - startNs) / 1000L
        val codec = aacCodec
        if (codec == null) {
          onAudioFrame(ptsUs, audioSeq.getAndIncrement(), pcmBuf.copyOf(readBytes))
          continue
        }

        val inIdx = runCatching { codec.dequeueInputBuffer(15_000L) }.getOrDefault(-1)
        if (inIdx >= 0) {
          val inBuf = codec.getInputBuffer(inIdx)
          if (inBuf != null) {
            inBuf.clear()
            val putBytes = readBytes.coerceAtMost(inBuf.remaining())
            inBuf.put(pcmBuf, 0, putBytes)
            codec.queueInputBuffer(inIdx, 0, putBytes, ptsUs, 0)
          } else {
            codec.queueInputBuffer(inIdx, 0, 0, ptsUs, 0)
          }
        }

        while (audioLoopRunning.get() && !released.get()) {
          val outIdx = runCatching { codec.dequeueOutputBuffer(outInfo, 0L) }.getOrDefault(-1)
          if (outIdx < 0) break
          try {
            val outBuf = codec.getOutputBuffer(outIdx)
            if (outBuf != null && outInfo.size > 0) {
              outBuf.position(outInfo.offset)
              outBuf.limit(outInfo.offset + outInfo.size)
              val raw = ByteArray(outInfo.size)
              outBuf.get(raw)
              if ((outInfo.flags and MediaCodec.BUFFER_FLAG_CODEC_CONFIG) != 0) {
                onAudioInfo(DirectStreamProtocol.AUDIO_CODEC_AAC, sampleRate, channels, 16, raw)
                sentAudioInfo = true
              } else {
                if (!sentAudioInfo) {
                  // Default 48kHz stereo AAC-LC AudioSpecificConfig (0x11 0x90).
                  onAudioInfo(
                    DirectStreamProtocol.AUDIO_CODEC_AAC,
                    sampleRate,
                    channels,
                    16,
                    byteArrayOf(0x11, 0x90.toByte()),
                  )
                  sentAudioInfo = true
                }
                val framePts = if (outInfo.presentationTimeUs > 0L) outInfo.presentationTimeUs else ptsUs
                onAudioFrame(framePts, audioSeq.getAndIncrement(), raw)
              }
            }
          } finally {
            runCatching { codec.releaseOutputBuffer(outIdx, false) }
          }
        }
      }
    } finally {
      updateAudioCapturingState(false)
      runCatching { record.stop() }
      runCatching { record.release() }
      runCatching { aacCodec?.stop() }
      runCatching { aacCodec?.release() }
      aacCodec = null
    }
  }

  private fun queryPhysicalDisplayMetrics(): Triple<Int, Int, Int> {
    val dm = DisplayMetrics()
    @Suppress("DEPRECATION")
    displayManager.getDisplay(Display.DEFAULT_DISPLAY)?.getRealMetrics(dm)
    var w = dm.widthPixels
    var h = dm.heightPixels
    val dpi = dm.densityDpi.takeIf { it > 0 } ?: 320
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
      val bounds = runCatching { windowManager.maximumWindowMetrics.bounds }.getOrNull()
      if (bounds != null && bounds.width() > 0 && bounds.height() > 0) {
        w = bounds.width()
        h = bounds.height()
      }
    }
    return Triple(w.coerceAtLeast(360), h.coerceAtLeast(360), dpi)
  }

  companion object {
    private const val TAG = "AndroidHostMediaEngine"
  }
}
