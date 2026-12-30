package com.ldq.rdp.rdp

import com.ldq.rdp.model.AndroidResolutionPolicy
import com.ldq.rdp.model.DeviceDisplayResolver
import java.io.DataInputStream
import java.io.EOFException
import java.io.InputStream
import java.io.OutputStream
import java.nio.ByteBuffer
import java.nio.ByteOrder

/**
 * Binary wire protocol shared between Android [DirectStreamEngine], `ldq-tunnel`, and Windows
 * `ldq-streamer.exe`. Every frame on TCP/QUIC control/video pipes uses:
 * `[uint32BE totalLen (includes 1-byte type)][uint8 msgType][payload]`.
 */
object DirectStreamProtocol {
  const val MSG_VIDEO_FRAME = 0x01
  const val MSG_VIDEO_INFO = 0x02
  const val MSG_CURSOR_STATE = 0x03
  const val MSG_STREAM_STATS = 0x04
  const val MSG_AUDIO_INFO = 0x05
  const val MSG_AUDIO_FRAME = 0x06
  const val MSG_CLIPBOARD_TEXT = 0x07
  const val MSG_CARET_POS = 0x08
  const val MSG_HOST_UPDATING = 0x09
  const val MSG_EXTEND_CONTROL = 0x0A
  const val MSG_SESSION_ENDED = 0x0B
  const val MSG_HOST_AWAITING_CONSENT = 0x0D
  const val MSG_DISPLAY_LIST = 0x0E
  const val MSG_ENCODER_LIST = 0x0F
  const val SESSION_ENDED_REASON_CONTROL_DENIED = "control_denied"
  const val SESSION_ENDED_REASON_IDLE_ACCESS_DENIED = "idle_access_denied"
  const val SESSION_ENDED_REASON_PEER_UNPAIRED = "peer_unpaired"

  const val MSG_HELLO = 0x10
  const val MSG_SET_VIDEO_CONFIG = 0x11
  const val MSG_REQUEST_IDR = 0x12
  const val MSG_KEY_EVENT = 0x13
  const val MSG_MOUSE_MOVE = 0x14
  const val MSG_MOUSE_BUTTON = 0x15
  const val MSG_MOUSE_SCROLL = 0x16
  const val MSG_SPECIAL_ACTION = 0x17
  const val MSG_SET_BITRATE_CAP = 0x18
  const val MSG_TUNNEL_METRICS = 0x19
  const val MSG_UNLOCK_SESSION = 0x1A
  const val MSG_TEXT_INPUT = 0x1B
  const val MSG_TOUCH_INPUT = 0x1C
  const val MSG_PEN_INPUT = 0x1D
  const val MSG_SELECT_DISPLAY = 0x1E
  const val MSG_AUTH = 0x1F
  const val MSG_SET_VIDEO_ENCODER = 0x20
  const val MSG_IME_STATE = 0x21
  const val MSG_IME_TOGGLE = 0x22
  const val MSG_MIC_CONTROL = 0x23
  const val MSG_MIC_STATUS = 0x24
  const val MSG_MIC_FRAME = 0x25

  const val VIDEO_FLAG_IDR = 0x01
  const val VIDEO_FLAG_HEVC = 0x02

  const val VIDEO_INFO_FLAG_HEVC = 0x01
  const val VIDEO_INFO_FLAG_DISCRETE_RESOLUTION = 0x02

  const val CFG_FLAG_HEVC = 0x01
  const val CFG_FLAG_VIRTUAL_DISPLAY = 0x02
  const val CFG_FLAG_PRIVACY_SCREEN = 0x04
  const val CFG_FLAG_CURSOR_CACHE = 0x08
  const val CFG_FLAG_AUDIO_REDIRECT = 0x10
  const val CFG_FLAG_LOCK_ON_DISCONNECT = 0x20
  const val CFG_FLAG_EXTEND_DISPLAY = 0x40
  const val CFG_FLAG_BLOCK_HOST_INPUT = 0x80

  const val LINUX_SCALE_MODE_WIRE_NONE = 0x00
  const val LINUX_SCALE_MODE_WIRE_PROPORTIONAL = 0x10
  const val LINUX_SCALE_MODE_WIRE_FRACTIONAL = 0x11

  fun wireCodeForLinuxScaleMode(mode: String?): Int = when (com.ldq.rdp.model.normalizeLinuxScaleMode(mode)) {
    com.ldq.rdp.model.LINUX_SCALE_MODE_FRACTIONAL -> LINUX_SCALE_MODE_WIRE_FRACTIONAL
    else -> LINUX_SCALE_MODE_WIRE_PROPORTIONAL
  }

  const val AUDIO_CODEC_AAC = 1
  const val AUDIO_CODEC_PCM_S16 = 2
  const val AUDIO_FLAG_DISCONTINUITY = 0x01

  const val MIC_CODEC_PCM = 0
  const val MIC_CODEC_OPUS = 1
  const val MIC_OPUS_BITRATE_BPS = 32_000
  const val MIC_OPUS_MAX_FRAME_BYTES = 1276

  fun micCodecWireCode(raw: String?): Int =
    if (com.ldq.rdp.model.normalizeMicrophoneCodec(raw) == "opus") MIC_CODEC_OPUS else MIC_CODEC_PCM

  fun audioVolumePercentToGain(percent: Int): Float {
    val p = com.ldq.rdp.model.clampAudioVolume(percent)
    if (p <= 0) return 0f
    if (p >= 100) return 1f
    val x = p / 100.0
    return (x * kotlin.math.sqrt(x)).toFloat()
  }

  const val CURSOR_FLAG_VISIBLE = 0x01
  const val CURSOR_FLAG_HAS_SHAPE = 0x02
  const val CURSOR_FLAG_SHAPE_REF = 0x04
  const val CURSOR_FLAG_CACHE_STORE = 0x08
  const val CURSOR_FLAG_NO_POS = 0x10

  const val SPECIAL_WIN_TAP = 1
  const val SPECIAL_CTRL_ALT_DEL = 2
  const val SPECIAL_DISCONNECT_LOCK = 3
  const val SPECIAL_EXTEND_DISCONNECT = 4
  const val SPECIAL_ANDROID_BACK = 5
  const val SPECIAL_ANDROID_HOME = 6
  const val SPECIAL_ANDROID_RECENTS = 7
  const val SPECIAL_ANDROID_LOCK_SCREEN = 8
  const val SPECIAL_ANDROID_NOTIFICATIONS = 9
  const val SPECIAL_ANDROID_DIM_SCREEN_ON = 10
  const val SPECIAL_ANDROID_DIM_SCREEN_OFF = 11
  const val SPECIAL_ANDROID_KEEP_UNLOCKED_ON = 12
  const val SPECIAL_ANDROID_KEEP_UNLOCKED_OFF = 13
  const val SPECIAL_ANDROID_SWITCH_IME = 14

  const val EXTEND_PLACEMENT_RIGHT = 0
  const val EXTEND_PLACEMENT_LEFT = 1
  const val EXTEND_PLACEMENT_TOP = 2
  const val EXTEND_PLACEMENT_BOTTOM = 3

  const val TOUCH_PHASE_DOWN = 0
  const val TOUCH_PHASE_MOVE = 1
  const val TOUCH_PHASE_UP = 2
  const val TOUCH_PHASE_CANCEL = 3
  const val MAX_TOUCH_CONTACTS = 10

  const val PEN_PHASE_HOVER = 0
  const val PEN_PHASE_DOWN = 1
  const val PEN_PHASE_MOVE = 2
  const val PEN_PHASE_UP = 3
  const val PEN_PHASE_HOVER_EXIT = 4
  const val PEN_PHASE_CANCEL = 5

  const val PEN_FLAG_BARREL = 0x01
  const val PEN_FLAG_ERASER = 0x02
  const val PEN_FLAG_INVERTED = 0x04
  const val PEN_FLAG_HAS_PRESSURE = 0x08
  const val PEN_FLAG_HAS_TILT = 0x10
  const val PEN_FLAG_HAS_ROTATION = 0x20

  const val CARET_FLAG_VALID = 0x01
  const val CARET_FLAG_IME_SHOWN = 0x02

  const val IME_MODE_UNKNOWN = 0
  const val IME_MODE_ENGLISH = 1
  const val IME_MODE_CHINESE = 2
  const val IME_FLAG_CAPS_LOCK = 0x01
  const val IME_FLAG_CONVERSION_OPEN = 0x02

  const val KEY_FLAG_DOWN = 0x01
  const val KEY_FLAG_EXTENDED = 0x02
  const val KEY_FLAG_HAS_NUMLOCK = 0x04
  const val KEY_FLAG_NUMLOCK_ON = 0x08

  const val MAX_CLIPBOARD_UTF8_BYTES = 512 * 1024
  const val MAX_TEXT_INPUT_UTF8_BYTES = 64 * 1024
  private const val MAX_PACKET_BYTES = 16 * 1024 * 1024

  data class FramedPacket(
    val msgType: Int,
    val payload: ByteArray,
  )

  data class TouchContact(
    val id: Int,
    val phase: Int,
    val x: Int,
    val y: Int,
  )

  data class PenInputEvent(
    val phase: Int,
    val flags: Int = 0,
    val x: Int = 0,
    val y: Int = 0,
    val pressure: Int = 0,
    val tiltX: Int = 0,
    val tiltY: Int = 0,
    val rotation: Int = 0,
    val eventTimeMs: Long = 0L,
  )

  data class ExtendControlEvent(
    val action: String,
    val sessionId: String = "",
    val width: Int? = null,
    val height: Int? = null,
    val fps: Int? = null,
    val bitrateMbps: Int? = null,
    val scalePercent: Int? = null,
    val orientation: String? = null,
    val placement: String? = null,
    val adaptiveCutout: Boolean? = null,
    val nativeMode: Boolean? = null,
    val reason: String? = null,
  )

  data class CaretPosPacket(
    val valid: Boolean,
    val x: Int,
    val y: Int,
    val height: Int,
    val imeShown: Boolean = false,
  )

  data class VideoInfo(
    val captureWidth: Int,
    val captureHeight: Int,
    val streamWidth: Int,
    val streamHeight: Int,
    val fps: Int,
    val isHevc: Boolean,
    val discreteResolution: Boolean = false,
  )

  data class CursorPacket(
    val visible: Boolean,
    val hasShape: Boolean,
    val x: Int,
    val y: Int,
    val shapeWidth: Int,
    val shapeHeight: Int,
    val hotX: Int,
    val hotY: Int,
    val rgba: ByteArray,
    val shapeRef: Boolean = false,
    val cacheStore: Boolean = false,
    val shapeHash: Int = 0,
    val shapeSeq: Int = 0,
    val hasPosition: Boolean = true,
  )

  data class VideoFramePacket(
    val isIdr: Boolean,
    val isHevc: Boolean,
    val ptsUs: Long,
    val seq: Long,
    val bitstream: ByteArray,
  )

  data class AudioInfo(
    val codec: Int,
    val sampleRate: Int,
    val channels: Int,
    val bitsPerSample: Int,
    val codecConfig: ByteArray,
  )

  data class AudioFramePacket(
    val ptsUs: Long,
    val seq: Long,
    val discontinuity: Boolean,
    val data: ByteArray,
  )

  fun writePacket(out: OutputStream, msgType: Int, payload: ByteArray = ByteArray(0)) {
    val totalLen = 1 + payload.size
    val hdr = ByteArray(5)
    hdr[0] = ((totalLen ushr 24) and 0xFF).toByte()
    hdr[1] = ((totalLen ushr 16) and 0xFF).toByte()
    hdr[2] = ((totalLen ushr 8) and 0xFF).toByte()
    hdr[3] = (totalLen and 0xFF).toByte()
    hdr[4] = (msgType and 0xFF).toByte()
    out.write(hdr)
    if (payload.isNotEmpty()) {
      out.write(payload)
    }
    out.flush()
  }

  fun readPacket(inp: InputStream): FramedPacket? {
    val dis = DataInputStream(inp)
    val lenBytes = ByteArray(4)
    try {
      dis.readFully(lenBytes)
    } catch (_: EOFException) {
      return null
    }
    val totalLen = ByteBuffer.wrap(lenBytes).order(ByteOrder.BIG_ENDIAN).int
    if (totalLen < 1 || totalLen > MAX_PACKET_BYTES) {
      throw IllegalStateException("Invalid DirectStream packet length: $totalLen")
    }
    val msgType = dis.readUnsignedByte()
    val payloadLen = totalLen - 1
    val payload = ByteArray(payloadLen)
    if (payloadLen > 0) {
      dis.readFully(payload)
    }
    return FramedPacket(msgType = msgType, payload = payload)
  }

  fun encodeVideoConfig(
    width: Int,
    height: Int,
    fps: Int,
    bitrateMbps: Int,
    preferHevc: Boolean,
    useVirtualDisplay: Boolean = false,
    privacyScreen: Boolean = false,
    enableCursorCache: Boolean = false,
    redirectAudio: Boolean = false,
    lockOnDisconnect: Boolean = false,
    streamScalePercent: Int = 0,
    extendDisplay: Boolean = false,
    extendPlacement: Int = EXTEND_PLACEMENT_RIGHT,
    blockHostInput: Boolean = false,
    androidResolutionMode: Int = AndroidResolutionPolicy.WIRE_NONE,
    linuxScaleMode: Int = LINUX_SCALE_MODE_WIRE_NONE,
  ): ByteArray {
    val sanitizedScale = if (streamScalePercent <= 0) 0 else streamScalePercent.coerceIn(100, 300)
    val isAndroidWire = androidResolutionMode != AndroidResolutionPolicy.WIRE_NONE && !extendDisplay
    val isLinuxScaleWire = !extendDisplay && !isAndroidWire &&
      (linuxScaleMode == LINUX_SCALE_MODE_WIRE_PROPORTIONAL || linuxScaleMode == LINUX_SCALE_MODE_WIRE_FRACTIONAL)
    val (sanitizedW, sanitizedH) = if (isAndroidWire) {
      val sw = if (width <= 0) 0 else ((width.coerceIn(256, 3840)) and 1.inv()).coerceAtLeast(256)
      val sh = if (height <= 0) 0 else ((height.coerceIn(256, 3840)) and 1.inv()).coerceAtLeast(256)
      sw to sh
    } else {
      DeviceDisplayResolver.normalizeStreamDimensions(
        width = width,
        height = height,
        extendDisplay = extendDisplay,
      )
    }

    val payloadLen = if (extendDisplay || isAndroidWire || isLinuxScaleWire) 10 else 9
    val buf = ByteBuffer.allocate(payloadLen).order(ByteOrder.BIG_ENDIAN)
    buf.putShort(sanitizedW.toShort())
    buf.putShort(sanitizedH.toShort())
    buf.put(fps.coerceIn(15, 120).toByte())
    buf.put(bitrateMbps.coerceIn(1, com.ldq.rdp.model.ConnectionProfile.MAX_STREAM_BITRATE_MBPS).toByte())
    var flags = 0
    if (preferHevc) flags = flags or CFG_FLAG_HEVC
    if (useVirtualDisplay || extendDisplay) {
      flags = flags or CFG_FLAG_VIRTUAL_DISPLAY
      if (privacyScreen && !extendDisplay) {
        flags = flags or CFG_FLAG_PRIVACY_SCREEN
      }
    }
    if (enableCursorCache) {
      flags = flags or CFG_FLAG_CURSOR_CACHE
    }
    if (redirectAudio) {
      flags = flags or CFG_FLAG_AUDIO_REDIRECT
    }
    if (lockOnDisconnect && !extendDisplay) {
      flags = flags or CFG_FLAG_LOCK_ON_DISCONNECT
    }
    if (extendDisplay) {
      flags = flags or CFG_FLAG_EXTEND_DISPLAY
    }
    if (blockHostInput && !extendDisplay) {
      flags = flags or CFG_FLAG_BLOCK_HOST_INPUT
    }
    buf.put(flags.toByte())
    buf.putShort(sanitizedScale.toShort())
    if (extendDisplay) {
      buf.put(extendPlacement.coerceIn(EXTEND_PLACEMENT_RIGHT, EXTEND_PLACEMENT_BOTTOM).toByte())
    } else if (isAndroidWire) {
      buf.put(androidResolutionMode.coerceIn(1, 255).toByte())
    } else if (isLinuxScaleWire) {
      buf.put(linuxScaleMode.toByte())
    }
    return buf.array()
  }

  fun encodeTouchFrame(contacts: List<TouchContact>): ByteArray {
    if (contacts.isEmpty()) return ByteArray(0)
    val capped = if (contacts.size > MAX_TOUCH_CONTACTS) contacts.subList(0, MAX_TOUCH_CONTACTS) else contacts
    val buf = ByteBuffer.allocate(1 + capped.size * 6).order(ByteOrder.BIG_ENDIAN)
    buf.put(capped.size.toByte())
    for (c in capped) {
      buf.put((c.id and 0xFF).toByte())
      buf.put(c.phase.coerceIn(TOUCH_PHASE_DOWN, TOUCH_PHASE_CANCEL).toByte())
      buf.putShort(c.x.coerceIn(0, 65535).toShort())
      buf.putShort(c.y.coerceIn(0, 65535).toShort())
    }
    return buf.array()
  }

  fun encodePenInput(event: PenInputEvent): ByteArray {
    val buf = ByteBuffer.allocate(16).order(ByteOrder.BIG_ENDIAN)
    buf.put(event.phase.coerceIn(PEN_PHASE_HOVER, PEN_PHASE_CANCEL).toByte())
    buf.put((event.flags and 0xFF).toByte())
    buf.putShort(event.x.coerceIn(0, 65535).toShort())
    buf.putShort(event.y.coerceIn(0, 65535).toShort())
    buf.putShort(event.pressure.coerceIn(0, 1024).toShort())
    buf.put(event.tiltX.coerceIn(-90, 90).toByte())
    buf.put(event.tiltY.coerceIn(-90, 90).toByte())
    buf.putShort(event.rotation.mod(360).toShort())
    buf.putInt((event.eventTimeMs and 0xFFFFFFFFL).toInt())
    return buf.array()
  }

  fun parsePenInput(payload: ByteArray): PenInputEvent? {
    if (payload.size < 12) return null
    val bb = ByteBuffer.wrap(payload).order(ByteOrder.BIG_ENDIAN)
    val phase = bb.get().toInt() and 0xFF
    val flags = bb.get().toInt() and 0xFF
    val x = bb.short.toInt() and 0xFFFF
    val y = bb.short.toInt() and 0xFFFF
    val pressure = bb.short.toInt() and 0xFFFF
    val tiltX = bb.get().toInt()
    val tiltY = bb.get().toInt()
    val rotation = bb.short.toInt() and 0xFFFF
    val eventTimeMs = if (payload.size >= 16) bb.int.toLong() and 0xFFFFFFFFL else 0L
    return PenInputEvent(
      phase = phase,
      flags = flags,
      x = x,
      y = y,
      pressure = pressure,
      tiltX = tiltX,
      tiltY = tiltY,
      rotation = rotation,
      eventTimeMs = eventTimeMs,
    )
  }

  fun encodeUnlockSessionPayload(password: String): ByteArray {
    if (password.isEmpty()) return ByteArray(0)
    val utf8 = password.toByteArray(Charsets.UTF_8)
    return if (utf8.size <= 512) utf8 else utf8.copyOf(512)
  }

  fun encodeKeyEvent(
    scancode: Int,
    isDown: Boolean,
    extended: Boolean,
    hasNumLock: Boolean = false,
    numLockOn: Boolean = false,
  ): ByteArray {
    val buf = ByteBuffer.allocate(3).order(ByteOrder.BIG_ENDIAN)
    buf.putShort((scancode and 0xFFFF).toShort())
    var flags = 0
    if (isDown) flags = flags or KEY_FLAG_DOWN
    if (extended) flags = flags or KEY_FLAG_EXTENDED
    if (hasNumLock) {
      flags = flags or KEY_FLAG_HAS_NUMLOCK
      if (numLockOn) {
        flags = flags or KEY_FLAG_NUMLOCK_ON
      }
    }
    buf.put(flags.toByte())
    return buf.array()
  }

  fun encodeMouseMove(x: Int, y: Int): ByteArray {
    val buf = ByteBuffer.allocate(4).order(ByteOrder.BIG_ENDIAN)
    buf.putShort(x.coerceIn(0, 65535).toShort())
    buf.putShort(y.coerceIn(0, 65535).toShort())
    return buf.array()
  }

  fun encodeMouseButton(button: Int, isDown: Boolean, x: Int, y: Int): ByteArray {
    val buf = ByteBuffer.allocate(6).order(ByteOrder.BIG_ENDIAN)
    buf.put(button.toByte())
    buf.put(if (isDown) 1.toByte() else 0.toByte())
    buf.putShort(x.coerceIn(0, 65535).toShort())
    buf.putShort(y.coerceIn(0, 65535).toShort())
    return buf.array()
  }

  fun encodeMouseScroll(deltaX: Int, deltaY: Int): ByteArray {
    val buf = ByteBuffer.allocate(4).order(ByteOrder.BIG_ENDIAN)
    buf.putShort(deltaX.coerceIn(Short.MIN_VALUE.toInt(), Short.MAX_VALUE.toInt()).toShort())
    buf.putShort(deltaY.coerceIn(Short.MIN_VALUE.toInt(), Short.MAX_VALUE.toInt()).toShort())
    return buf.array()
  }

  fun parseVideoInfo(payload: ByteArray): VideoInfo? {
    if (payload.size < 10) return null
    val bb = ByteBuffer.wrap(payload).order(ByteOrder.BIG_ENDIAN)
    val capW = bb.short.toInt() and 0xFFFF
    val capH = bb.short.toInt() and 0xFFFF
    val streamW = bb.short.toInt() and 0xFFFF
    val streamH = bb.short.toInt() and 0xFFFF
    val fps = bb.get().toInt() and 0xFF
    val codec = bb.get().toInt() and 0xFF
    return VideoInfo(
      captureWidth = capW,
      captureHeight = capH,
      streamWidth = streamW,
      streamHeight = streamH,
      fps = fps,
      isHevc = (codec and VIDEO_INFO_FLAG_HEVC) != 0,
      discreteResolution = (codec and VIDEO_INFO_FLAG_DISCRETE_RESOLUTION) != 0,
    )
  }

  fun parseCursorState(payload: ByteArray): CursorPacket? {
    if (payload.size < 13) return null
    val bb = ByteBuffer.wrap(payload).order(ByteOrder.BIG_ENDIAN)
    val flags = bb.get().toInt() and 0xFF
    val x = bb.short.toInt() and 0xFFFF
    val y = bb.short.toInt() and 0xFFFF
    val shapeW = bb.short.toInt() and 0xFFFF
    val shapeH = bb.short.toInt() and 0xFFFF
    val hotX = bb.short.toInt() and 0xFFFF
    val hotY = bb.short.toInt() and 0xFFFF
    val hasShape = (flags and CURSOR_FLAG_HAS_SHAPE) != 0
    val shapeRef = (flags and CURSOR_FLAG_SHAPE_REF) != 0
    val cacheStore = (flags and CURSOR_FLAG_CACHE_STORE) != 0

    var shapeHash = 0
    var shapeSeq = 0
    val rgba: ByteArray = if (shapeRef && !hasShape) {
      if (payload.size < 18) return null
      shapeHash = bb.int
      shapeSeq = bb.get().toInt() and 0xFF
      ByteArray(0)
    } else if (hasShape && cacheStore) {
      if (payload.size < 18) return null
      shapeHash = bb.int
      shapeSeq = bb.get().toInt() and 0xFF
      if (payload.size > 18) payload.copyOfRange(18, payload.size) else ByteArray(0)
    } else if (hasShape && payload.size > 13) {
      payload.copyOfRange(13, payload.size)
    } else {
      ByteArray(0)
    }

    return CursorPacket(
      visible = (flags and CURSOR_FLAG_VISIBLE) != 0,
      hasShape = hasShape,
      x = x,
      y = y,
      shapeWidth = shapeW,
      shapeHeight = shapeH,
      hotX = hotX,
      hotY = hotY,
      rgba = rgba,
      shapeRef = shapeRef,
      cacheStore = cacheStore,
      shapeHash = shapeHash,
      shapeSeq = shapeSeq,
      hasPosition = (flags and CURSOR_FLAG_NO_POS) == 0,
    )
  }

  data class TunnelMetrics(
    val hostLossPercent: Double,
    val hostCwndKB: Int,
    val hostRttMs: Int,
    val hostCapKbps: Long,
    val hostRetransTotal: Long = -1L,
  )

  fun parseTunnelMetrics(payload: ByteArray): TunnelMetrics? {
    if (payload.size < 10) return null
    val bb = ByteBuffer.wrap(payload).order(ByteOrder.BIG_ENDIAN)
    val lossX100 = bb.short.toInt() and 0xFFFF
    val cwndKB = bb.short.toInt() and 0xFFFF
    val rttMs = bb.short.toInt() and 0xFFFF
    val capKbps = bb.int.toLong() and 0xFFFFFFFFL
    val retransTotal = if (payload.size >= 16) {
      bb.short // skip effLossX100
      bb.int.toLong() and 0xFFFFFFFFL
    } else {
      -1L
    }
    return TunnelMetrics(
      hostLossPercent = lossX100 / 100.0,
      hostCwndKB = cwndKB,
      hostRttMs = rttMs,
      hostCapKbps = capKbps,
      hostRetransTotal = retransTotal,
    )
  }

  fun parseVideoFrame(payload: ByteArray): VideoFramePacket? {
    if (payload.size <= 13) return null
    val bb = ByteBuffer.wrap(payload).order(ByteOrder.BIG_ENDIAN)
    val flags = bb.get().toInt() and 0xFF
    val ptsUs = bb.long
    val seq = bb.int.toLong() and 0xFFFFFFFFL
    val bitstream = payload.copyOfRange(13, payload.size)
    return VideoFramePacket(
      isIdr = (flags and VIDEO_FLAG_IDR) != 0,
      isHevc = (flags and VIDEO_FLAG_HEVC) != 0,
      ptsUs = ptsUs,
      seq = seq,
      bitstream = bitstream,
    )
  }

  fun parseAudioInfo(payload: ByteArray): AudioInfo? {
    if (payload.size < 8) return null
    val bb = ByteBuffer.wrap(payload).order(ByteOrder.BIG_ENDIAN)
    val codec = bb.get().toInt() and 0xFF
    val sampleRate = bb.int
    val channels = bb.get().toInt() and 0xFF
    val bits = bb.get().toInt() and 0xFF
    val cfgLen = bb.get().toInt() and 0xFF
    if (sampleRate <= 0 || channels <= 0 || payload.size < 8 + cfgLen) return null
    val cfg = if (cfgLen > 0) payload.copyOfRange(8, 8 + cfgLen) else ByteArray(0)
    return AudioInfo(
      codec = codec,
      sampleRate = sampleRate,
      channels = channels,
      bitsPerSample = bits,
      codecConfig = cfg,
    )
  }

  fun parseAudioFrame(payload: ByteArray): AudioFramePacket? {
    if (payload.size <= 13) return null
    val bb = ByteBuffer.wrap(payload).order(ByteOrder.BIG_ENDIAN)
    val ptsUs = bb.long
    val seq = bb.int.toLong() and 0xFFFFFFFFL
    val flags = bb.get().toInt() and 0xFF
    return AudioFramePacket(
      ptsUs = ptsUs,
      seq = seq,
      discontinuity = (flags and AUDIO_FLAG_DISCONTINUITY) != 0,
      data = payload.copyOfRange(13, payload.size),
    )
  }

  /**
   * Encodes clipboard text into raw UTF-8 bytes truncated safely at a multi-byte UTF-8 character
   * boundary so CJK characters and 4-byte emojis never become malformed mojibake at the tail.
   */
  fun encodeClipboardText(text: String, maxBytes: Int = MAX_CLIPBOARD_UTF8_BYTES): ByteArray {
    if (text.isEmpty() || maxBytes <= 0) return ByteArray(0)
    val cleaned = if (text.startsWith("\uFEFF")) text.substring(1) else text
    return encodeUtf8Bounded(cleaned, maxBytes)
  }

  /**
   * Encodes soft-keyboard committed text as UTF-8 bytes truncated safely on a multi-byte boundary
   * for direct Unicode injection via `MSG_TEXT_INPUT`.
   */
  fun encodeTextInput(text: String, maxBytes: Int = MAX_TEXT_INPUT_UTF8_BYTES): ByteArray =
    encodeUtf8Bounded(text, maxBytes)

  fun parseTextInput(payload: ByteArray): String? {
    if (payload.isEmpty()) return null
    val text = String(payload, Charsets.UTF_8)
    return text.ifEmpty { null }
  }

  private fun encodeUtf8Bounded(text: String, maxBytes: Int): ByteArray {
    if (text.isEmpty() || maxBytes <= 0) return ByteArray(0)
    val raw = text.toByteArray(Charsets.UTF_8)
    if (raw.size <= maxBytes) return raw

    var end = maxBytes
    var cont = 0
    while (end > 0 && (raw[end - 1].toInt() and 0xC0) == 0x80) {
      end--
      cont++
      if (cont >= 4) break
    }
    if (end > 0 && cont < 4) {
      val lead = raw[end - 1].toInt() and 0xFF
      val expectedLen = when {
        (lead and 0x80) == 0 -> 1
        (lead and 0xE0) == 0xC0 -> 2
        (lead and 0xF0) == 0xE0 -> 3
        (lead and 0xF8) == 0xF0 -> 4
        else -> 1
      }
      if (expectedLen > 1 + cont) {
        end -= 1
      } else {
        end += cont
      }
    }
    return raw.copyOf(end)
  }

  fun parseClipboardText(payload: ByteArray): String? {
    if (payload.isEmpty()) return null
    var offset = 0
    if (payload.size >= 3 &&
      payload[0] == 0xEF.toByte() &&
      payload[1] == 0xBB.toByte() &&
      payload[2] == 0xBF.toByte()
    ) {
      offset = 3
    }
    if (offset >= payload.size) return null
    val text = String(payload, offset, payload.size - offset, Charsets.UTF_8)
    return text.ifEmpty { null }
  }

  fun parseCaretPos(payload: ByteArray): CaretPosPacket? {
    if (payload.size < 7) return null
    val bb = ByteBuffer.wrap(payload).order(ByteOrder.BIG_ENDIAN)
    val flags = bb.get().toInt() and 0xFF
    val x = bb.short.toInt() and 0xFFFF
    val y = bb.short.toInt() and 0xFFFF
    val height = bb.short.toInt() and 0xFFFF
    return CaretPosPacket(
      valid = (flags and CARET_FLAG_VALID) != 0,
      x = x,
      y = y,
      height = height,
      imeShown = (flags and CARET_FLAG_IME_SHOWN) != 0,
    )
  }

  enum class HostImeInputMode {
    UNKNOWN,
    ENGLISH,
    CHINESE,
    ;

    companion object {
      fun fromWire(code: Int): HostImeInputMode = when (code) {
        IME_MODE_ENGLISH -> ENGLISH
        IME_MODE_CHINESE -> CHINESE
        else -> UNKNOWN
      }
    }
  }

  data class HostImeState(
    val mode: HostImeInputMode = HostImeInputMode.UNKNOWN,
    val capsLock: Boolean = false,
    val conversionOpen: Boolean = false,
    val label: String = "",
  )

  fun encodeImeState(state: HostImeState): ByteArray {
    val modeByte = when (state.mode) {
      HostImeInputMode.UNKNOWN -> IME_MODE_UNKNOWN
      HostImeInputMode.ENGLISH -> IME_MODE_ENGLISH
      HostImeInputMode.CHINESE -> IME_MODE_CHINESE
    }.toByte()
    var flags = 0
    if (state.capsLock) flags = flags or IME_FLAG_CAPS_LOCK
    if (state.conversionOpen) flags = flags or IME_FLAG_CONVERSION_OPEN
    val labelBytes = state.label.toByteArray(Charsets.UTF_8)
    val trimmedLen = labelBytes.size.coerceAtMost(256)
    val out = ByteArray(2 + trimmedLen)
    out[0] = modeByte
    out[1] = flags.toByte()
    if (trimmedLen > 0) {
      System.arraycopy(labelBytes, 0, out, 2, trimmedLen)
    }
    return out
  }

  fun parseImeState(payload: ByteArray): HostImeState? {
    if (payload.isEmpty()) return null
    val mode = HostImeInputMode.fromWire(payload[0].toInt() and 0xFF)
    val flags = if (payload.size >= 2) (payload[1].toInt() and 0xFF) else 0
    val label = if (payload.size > 2) {
      val len = (payload.size - 2).coerceAtMost(256)
      String(payload, 2, len, Charsets.UTF_8)
    } else {
      ""
    }
    return HostImeState(
      mode = mode,
      capsLock = (flags and IME_FLAG_CAPS_LOCK) != 0,
      conversionOpen = (flags and IME_FLAG_CONVERSION_OPEN) != 0,
      label = label,
    )
  }

  fun resolveImeToggleTargetMode(current: HostImeInputMode): HostImeInputMode = when (current) {
    HostImeInputMode.CHINESE -> HostImeInputMode.ENGLISH
    HostImeInputMode.ENGLISH -> HostImeInputMode.CHINESE
    HostImeInputMode.UNKNOWN -> HostImeInputMode.UNKNOWN
  }

  fun encodeImeToggle(targetMode: HostImeInputMode): ByteArray {
    val modeByte = when (targetMode) {
      HostImeInputMode.UNKNOWN -> IME_MODE_UNKNOWN
      HostImeInputMode.ENGLISH -> IME_MODE_ENGLISH
      HostImeInputMode.CHINESE -> IME_MODE_CHINESE
    }.toByte()
    return byteArrayOf(modeByte)
  }

  fun parseImeToggle(payload: ByteArray): HostImeInputMode? {
    if (payload.isEmpty()) return null
    return HostImeInputMode.fromWire(payload[0].toInt() and 0xFF)
  }

  fun parseExtendControl(payload: ByteArray): ExtendControlEvent? {
    if (payload.isEmpty()) return null
    val raw = String(payload, Charsets.UTF_8).trim()
    if (!raw.startsWith("{")) return null
    val root = runCatching { com.ldq.rdp.tunnel.TunnelClientManager.parseJsonObject(raw) }.getOrNull() ?: return null
    val action = root["action"]?.toString()?.trim()?.takeIf { it.isNotEmpty() } ?: return null
    @Suppress("UNCHECKED_CAST")
    val opts = root["options"] as? Map<String, Any?>
    return ExtendControlEvent(
      action = action,
      sessionId = root["sessionId"]?.toString().orEmpty(),
      width = opts?.get("width")?.toString()?.toIntOrNull(),
      height = opts?.get("height")?.toString()?.toIntOrNull(),
      fps = opts?.get("fps")?.toString()?.toIntOrNull(),
      bitrateMbps = opts?.get("bitrateMbps")?.toString()?.toIntOrNull(),
      scalePercent = opts?.get("scalePercent")?.toString()?.toIntOrNull(),
      orientation = opts?.get("orientation")?.toString()?.takeIf { it.isNotBlank() },
      placement = opts?.get("placement")?.toString()?.takeIf { it.isNotBlank() },
      adaptiveCutout = opts?.get("adaptiveCutout")?.toString()?.toBooleanStrictOrNull(),
      nativeMode = opts?.get("nativeMode")?.toString()?.toBooleanStrictOrNull(),
      reason = root["reason"]?.toString()?.takeIf { it.isNotBlank() },
    )
  }

  data class HostAwaitingConsentEvent(
    val hostName: String = "",
    val timeoutSec: Int = 45,
  )

  fun parseHostAwaitingConsent(payload: ByteArray): HostAwaitingConsentEvent {
    if (payload.isEmpty()) return HostAwaitingConsentEvent()
    val raw = String(payload, Charsets.UTF_8).trim()
    if (!raw.startsWith("{")) return HostAwaitingConsentEvent()
    val root = runCatching { com.ldq.rdp.tunnel.TunnelClientManager.parseJsonObject(raw) }.getOrNull()
      ?: return HostAwaitingConsentEvent()
    val hostName = root["host"]?.toString()?.trim().orEmpty()
    val timeoutSec = root["timeoutSec"]?.toString()?.trim()?.toIntOrNull()?.coerceIn(10, 120) ?: 45
    return HostAwaitingConsentEvent(hostName = hostName, timeoutSec = timeoutSec)
  }

  data class SessionEndedEvent(
    val reason: String,
    val by: String = "",
  )

  fun normalizeSessionEndedReason(reason: String): String = when (reason.trim().lowercase()) {
    "taken_over" -> "taken_over"
    "consent_rejected" -> "consent_rejected"
    "consent_timeout" -> "consent_timeout"
    "host_locked" -> "host_locked"
    SESSION_ENDED_REASON_CONTROL_DENIED -> SESSION_ENDED_REASON_CONTROL_DENIED
    SESSION_ENDED_REASON_IDLE_ACCESS_DENIED -> SESSION_ENDED_REASON_IDLE_ACCESS_DENIED
    SESSION_ENDED_REASON_PEER_UNPAIRED -> SESSION_ENDED_REASON_PEER_UNPAIRED
    else -> "kicked"
  }

  fun parseSessionEnded(payload: ByteArray): SessionEndedEvent {
    val fallback = SessionEndedEvent(reason = "kicked", by = "")
    if (payload.isEmpty()) return fallback
    val raw = String(payload, Charsets.UTF_8).trim()
    if (!raw.startsWith("{")) return fallback
    val root = runCatching { com.ldq.rdp.tunnel.TunnelClientManager.parseJsonObject(raw) }.getOrNull() ?: return fallback
    val reason = normalizeSessionEndedReason(root["reason"]?.toString().orEmpty())
    val by = root["by"]?.toString()?.trim().orEmpty()
    return SessionEndedEvent(reason = reason, by = by)
  }

  fun formatSessionEndedMessage(reason: String, by: String): String {
    val cleanBy = by.trim()
    return when (normalizeSessionEndedReason(reason)) {
      "taken_over" -> if (cleanBy.isNotEmpty()) "当前远控已被 $cleanBy 接管" else "当前远控已被其他设备接管"
      "consent_rejected" -> if (cleanBy.isNotEmpty()) "$cleanBy 拒绝了屏幕共享授权" else "对方拒绝了屏幕共享授权"
      "consent_timeout" -> if (cleanBy.isNotEmpty()) "等待 $cleanBy 确认屏幕共享超时" else "等待对方确认屏幕共享超时"
      "host_locked" -> if (cleanBy.isNotEmpty()) "$cleanBy 已锁屏，无法启用屏幕共享" else "被控端已锁屏，无法启用屏幕共享"
      SESSION_ENDED_REASON_CONTROL_DENIED -> if (cleanBy.isNotEmpty()) "$cleanBy 未允许你控制此设备" else "对方未允许你控制此设备"
      SESSION_ENDED_REASON_IDLE_ACCESS_DENIED -> "对方未开启“允许未远控本机时查看文件或转发端口”"
      SESSION_ENDED_REASON_PEER_UNPAIRED -> if (cleanBy.isNotEmpty()) "$cleanBy 已解除与本机的配对" else "对方已解除与本机的配对"
      else -> if (cleanBy.isNotEmpty()) "当前远控已被 $cleanBy 远程断开" else "当前远控已被远程断开"
    }
  }

  fun normalizeClipboardLf(text: String): String {
    if (text.isEmpty()) return ""
    val sb = StringBuilder(text.length)
    var i = 0
    while (i < text.length) {
      val c = text[i]
      if (c == '\r') {
        sb.append('\n')
        if (i + 1 < text.length && text[i + 1] == '\n') {
          i++
        }
      } else if (c != '\u0000') {
        sb.append(c)
      }
      i++
    }
    return sb.toString()
  }

  data class DisplayModeOption(
    val width: Int,
    val height: Int,
  )

  data class HostDisplayInfo(
    val id: String,
    val name: String,
    val isVirtual: Boolean,
    val isPrimary: Boolean,
    val width: Int,
    val height: Int,
    val nativeWidth: Int,
    val nativeHeight: Int,
    val scalePercent: Int,
    val nativeScalePercent: Int,
    val refreshRate: Int,
    val modes: List<DisplayModeOption> = emptyList(),
  )

  data class HostDisplayListState(
    val activeDisplayId: String = "",
    val displays: List<HostDisplayInfo> = emptyList(),
  ) {
    fun findActive(): HostDisplayInfo? =
      displays.firstOrNull { it.id == activeDisplayId } ?: displays.firstOrNull()
  }

  private fun escapeJsonString(raw: String): String {
    val sb = StringBuilder(raw.length + 8)
    for (ch in raw) {
      when (ch) {
        '"' -> sb.append("\\\"")
        '\\' -> sb.append("\\\\")
        '\b' -> sb.append("\\b")
        '\u000C' -> sb.append("\\f")
        '\n' -> sb.append("\\n")
        '\r' -> sb.append("\\r")
        '\t' -> sb.append("\\t")
        else -> {
          if (ch.code < 0x20) {
            sb.append(String.format("\\u%04x", ch.code))
          } else {
            sb.append(ch)
          }
        }
      }
    }
    return sb.toString()
  }

  fun encodeSelectDisplay(
    displayId: String,
    width: Int = 0,
    height: Int = 0,
    scalePercent: Int = 0,
  ): ByteArray {
    val cleanId = displayId.trim().take(256)
    val (nw, nh) = if (width in 320..7680 && height in 240..4320) {
      (width and 1.inv()) to (height and 1.inv())
    } else {
      0 to 0
    }
    val ns = if (scalePercent <= 0) 0 else scalePercent.coerceIn(100, 300)
    val json = "{\"displayId\":\"${escapeJsonString(cleanId)}\",\"width\":$nw,\"height\":$nh,\"scalePercent\":$ns}"
    return json.toByteArray(Charsets.UTF_8)
  }

  fun parseDisplayList(payload: ByteArray): HostDisplayListState? {
    if (payload.isEmpty() || payload.size > 262_144) return null
    val raw = String(payload, Charsets.UTF_8).trim()
    if (!raw.startsWith("{")) return null
    val root = runCatching { MiniJsonReader(raw).readValue() as? Map<*, *> }.getOrNull() ?: return null
    val activeId = (root["activeDisplayId"] as? String).orEmpty().trim()
    val rawDisplays = root["displays"] as? List<*> ?: emptyList<Any>()
    val displays = mutableListOf<HostDisplayInfo>()
    for (entry in rawDisplays) {
      val m = entry as? Map<*, *> ?: continue
      val id = (m["id"] as? String)?.trim().orEmpty()
      if (id.isEmpty()) continue
      val name = (m["name"] as? String)?.trim().orEmpty().ifEmpty { id }
      val isVirtual = (m["isVirtual"] as? Boolean) ?: false
      val isPrimary = (m["isPrimary"] as? Boolean) ?: false
      val w = (m["width"] as? Number)?.toInt() ?: 0
      val h = (m["height"] as? Number)?.toInt() ?: 0
      val natW = ((m["nativeWidth"] as? Number)?.toInt() ?: 0).takeIf { it > 0 } ?: w
      val natH = ((m["nativeHeight"] as? Number)?.toInt() ?: 0).takeIf { it > 0 } ?: h
      val scale = ((m["scalePercent"] as? Number)?.toInt() ?: 0).takeIf { it > 0 } ?: 100
      val natScale = ((m["nativeScalePercent"] as? Number)?.toInt() ?: 0).takeIf { it > 0 } ?: scale
      val rr = ((m["refreshRate"] as? Number)?.toInt() ?: 0).takeIf { it > 0 } ?: 60
      val rawModes = m["modes"] as? List<*> ?: emptyList<Any>()
      val modes = mutableListOf<DisplayModeOption>()
      for (me in rawModes) {
        val mm = me as? Map<*, *> ?: continue
        val mw = (mm["w"] as? Number)?.toInt() ?: 0
        val mh = (mm["h"] as? Number)?.toInt() ?: 0
        if (mw >= 320 && mh >= 240) {
          modes.add(DisplayModeOption(mw, mh))
        }
      }
      displays.add(
        HostDisplayInfo(
          id = id,
          name = name,
          isVirtual = isVirtual,
          isPrimary = isPrimary,
          width = w,
          height = h,
          nativeWidth = natW,
          nativeHeight = natH,
          scalePercent = scale,
          nativeScalePercent = natScale,
          refreshRate = rr,
          modes = modes,
        )
      )
    }
    return HostDisplayListState(activeDisplayId = activeId, displays = displays)
  }

  data class HostEncoderListState(
    val preferredEncoder: String = "",
    val activeEncoder: String = "",
    val activeEncoderName: String = "",
    val activeCodec: String = "",
    val activeIsHardware: Boolean = false,
    val caps: com.ldq.rdp.model.HostVideoEncoderCapabilities = com.ldq.rdp.model.HostVideoEncoderCapabilities(),
  )

  fun encodeSetVideoEncoder(encoderPref: String): ByteArray {
    val norm = com.ldq.rdp.model.normalizeVideoEncoderPreference(encoderPref)
    return "{\"encoder\":\"${escapeJsonString(norm)}\"}".toByteArray(Charsets.UTF_8)
  }

  fun parseEncoderList(payload: ByteArray): HostEncoderListState? {
    if (payload.isEmpty() || payload.size > 131_072) return null
    val raw = String(payload, Charsets.UTF_8).trim()
    if (!raw.startsWith("{")) return null
    val root = runCatching { MiniJsonReader(raw).readValue() as? Map<*, *> }.getOrNull() ?: return null
    val prefEnc = com.ldq.rdp.model.normalizeVideoEncoderPreference(root["preferredEncoder"] as? String)
    val actEnc = com.ldq.rdp.model.normalizeVideoEncoderPreference(root["activeEncoder"] as? String)
    val actName = (root["activeEncoderName"] as? String).orEmpty().trim()
    val actCodec = (root["activeCodec"] as? String).orEmpty().trim()
    val actHw = (root["activeIsHardware"] as? Boolean) ?: false
    val cpuAvailable = (root["cpuAvailable"] as? Boolean) ?: true
    val hasHardwareKey = root.containsKey("hardwareEncoders") || root.containsKey("cpuAvailable")
    val rawHw = root["hardwareEncoders"] as? List<*> ?: emptyList<Any>()
    val seen = hashSetOf<String>()
    val hwList = buildList {
      for (entry in rawHw) {
        val m = entry as? Map<*, *> ?: continue
        val vendorRaw = (m["vendor"] as? String).orEmpty().trim().lowercase()
        val id = com.ldq.rdp.model.normalizeVideoEncoderPreference(
          (m["id"] as? String).orEmpty().ifBlank { if (vendorRaw.isNotEmpty()) "gpu:$vendorRaw" else "" },
        )
        if (!id.startsWith("gpu:") || !seen.add(id)) continue
        add(
          com.ldq.rdp.model.HostVideoEncoderInfo(
            id = id,
            vendor = id.removePrefix("gpu:"),
            adapterName = (m["adapterName"] as? String).orEmpty().trim(),
            encoderName = (m["encoderName"] as? String).orEmpty().trim(),
            supportsHevc = (m["supportsHevc"] as? Boolean) ?: true,
            supportsH264 = (m["supportsH264"] as? Boolean) ?: true,
          ),
        )
      }
    }
    return HostEncoderListState(
      preferredEncoder = prefEnc,
      activeEncoder = actEnc,
      activeEncoderName = actName,
      activeCodec = actCodec,
      activeIsHardware = actHw,
      caps = com.ldq.rdp.model.HostVideoEncoderCapabilities(
        supported = true,
        detected = hasHardwareKey,
        cpuAvailable = cpuAvailable,
        hardwareEncoders = hwList,
      ),
    )
  }

  private class MiniJsonReader(private val s: String) {
    private var i = 0

    private fun skipWs() {
      while (i < s.length && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n')) i++
    }

    fun readValue(): Any? {
      skipWs()
      if (i >= s.length) return null
      return when (s[i]) {
        '{' -> readObject()
        '[' -> readArray()
        '"' -> readString()
        't' -> if (s.startsWith("true", i)) { i += 4; true } else null
        'f' -> if (s.startsWith("false", i)) { i += 5; false } else null
        'n' -> if (s.startsWith("null", i)) { i += 4; null } else null
        else -> readNumber()
      }
    }

    private fun readObject(): Map<String, Any?> {
      val map = linkedMapOf<String, Any?>()
      i++ // '{'
      skipWs()
      if (i < s.length && s[i] == '}') { i++; return map }
      while (i < s.length) {
        skipWs()
        if (i >= s.length || s[i] != '"') break
        val key = readString()
        skipWs()
        if (i >= s.length || s[i] != ':') break
        i++
        map[key] = readValue()
        skipWs()
        if (i < s.length && s[i] == ',') {
          i++
          continue
        }
        if (i < s.length && s[i] == '}') {
          i++
          break
        }
        break
      }
      return map
    }

    private fun readArray(): List<Any?> {
      val list = mutableListOf<Any?>()
      i++ // '['
      skipWs()
      if (i < s.length && s[i] == ']') { i++; return list }
      while (i < s.length) {
        list.add(readValue())
        skipWs()
        if (i < s.length && s[i] == ',') {
          i++
          continue
        }
        if (i < s.length && s[i] == ']') {
          i++
          break
        }
        break
      }
      return list
    }

    private fun readString(): String {
      i++ // '"'
      val sb = StringBuilder()
      while (i < s.length) {
        val ch = s[i++]
        if (ch == '"') return sb.toString()
        if (ch == '\\' && i < s.length) {
          when (val esc = s[i++]) {
            '"', '\\', '/' -> sb.append(esc)
            'b' -> sb.append('\b')
            'f' -> sb.append('\u000C')
            'n' -> sb.append('\n')
            'r' -> sb.append('\r')
            't' -> sb.append('\t')
            'u' -> {
              if (i + 4 <= s.length) {
                val cp = s.substring(i, i + 4).toIntOrNull(16)
                if (cp != null) sb.append(cp.toChar())
                i += 4
              }
            }
            else -> sb.append(esc)
          }
        } else {
          sb.append(ch)
        }
      }
      return sb.toString()
    }

    private fun readNumber(): Number? {
      val start = i
      if (i < s.length && s[i] == '-') i++
      while (i < s.length && s[i] in '0'..'9') i++
      var isFloat = false
      if (i < s.length && s[i] == '.') {
        isFloat = true
        i++
        while (i < s.length && s[i] in '0'..'9') i++
      }
      if (i < s.length && (s[i] == 'e' || s[i] == 'E')) {
        isFloat = true
        i++
        if (i < s.length && (s[i] == '+' || s[i] == '-')) i++
        while (i < s.length && s[i] in '0'..'9') i++
      }
      val token = s.substring(start, i)
      return if (isFloat) token.toDoubleOrNull() else token.toLongOrNull()
    }
  }
}
