package com.ldq.rdp.host

import android.os.Handler
import android.os.Looper
import android.util.Log
import com.ldq.rdp.input.RdpAccessibilityService
import com.ldq.rdp.model.AndroidResolutionPolicy
import com.ldq.rdp.rdp.DirectStreamProtocol
import java.io.BufferedInputStream
import java.io.BufferedOutputStream
import java.io.DataInputStream
import java.io.EOFException
import java.net.InetAddress
import java.net.ServerSocket
import java.net.Socket
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.security.MessageDigest
import java.security.SecureRandom
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean
import kotlin.math.abs
import kotlin.math.roundToInt

/**
 * Localhost TCP server implementing LDQ's DirectStream host wire protocol so the embedded
 * Go [com.ldq.rdp.tunnel] HostService can bridge encrypted QUIC client sessions to Android
 * screen capture, internal audio capture, accessibility control, and guided overlay pointers.
 */
class AndroidHostStreamerServer(
  private val mediaEngine: AndroidHostMediaEngine,
  private val inputTranslator: HostInputTranslator,
  private val clipboardBridge: AndroidHostClipboardBridge,
  private val settingsProvider: () -> AndroidHostSettings,
  private val onSessionActiveChanged: (streaming: Boolean, info: HostStreamInfoSnapshot?) -> Unit,
  private val onScreenDimChanged: (Boolean) -> Unit = {},
  private val onKeepUnlockedChanged: (Boolean) -> Unit = {},
  private val onControllerImeStateChanged: (DirectStreamProtocol.HostImeState) -> Unit = {
    AndroidHostImeService.updateControllerImeState(it)
  },
) {
  val authToken: String = generateHexToken()
  private val serverSocket = ServerSocket(0, 4, InetAddress.getByName("127.0.0.1"))
  val port: Int = serverSocket.localPort
  val listenAddr: String = "127.0.0.1:$port"

  private val closed = AtomicBoolean(false)
  private val clientLock = Any()
  private val writeLock = Any()
  private val caretLock = Any()
  private val caretSendExecutor = Executors.newSingleThreadExecutor { r ->
    Thread(r, "ldq-host-caret").apply { isDaemon = true }
  }
  private val mainHandler by lazy(LazyThreadSafetyMode.SYNCHRONIZED) {
    Handler(Looper.getMainLooper())
  }
  private val a11yCaretProbeRunnable = Runnable {
    if (closed.get() || activeOut == null || AndroidHostImeService.hasRecentValidCaret(600L)) {
      return@Runnable
    }
    caretSendExecutor.execute {
      if (closed.get() || activeOut == null || AndroidHostImeService.hasRecentValidCaret(600L)) {
        return@execute
      }
      val rect = RdpAccessibilityService.getFocusedEditableBoundsInScreen() ?: return@execute
      val anchorX = (rect.left + 16).coerceAtMost(rect.right).toFloat()
      sendCaretPos(true, anchorX, rect.top.toFloat(), rect.height().toFloat())
    }
  }

  @Volatile private var activeClientSocket: Socket? = null
  @Volatile private var activeOut: BufferedOutputStream? = null
  @Volatile private var lastStreamWidth: Int = 0
  @Volatile private var lastStreamHeight: Int = 0
  private var lastCaretValid: Boolean? = null
  private var lastCaretX: Int = 0
  private var lastCaretY: Int = 0
  private var lastCaretH: Int = 0
  private var lastSentImeShown: Boolean? = null
  @Volatile private var latestImeShown: Boolean = false
  private var acceptThread: Thread? = null

  fun start() {
    if (closed.get() || acceptThread != null) return
    acceptThread = Thread({ acceptLoop() }, "ldq-host-stream-srv").apply { start() }
    Log.i(TAG, "AndroidHostStreamerServer listening on $listenAddr")
  }

  fun sendVideoInfo(snapshot: HostStreamInfoSnapshot) {
    val payload = ByteBuffer.allocate(10).order(ByteOrder.BIG_ENDIAN).apply {
      putShort(snapshot.captureWidth.coerceIn(1, 65535).toShort())
      putShort(snapshot.captureHeight.coerceIn(1, 65535).toShort())
      putShort(snapshot.streamWidth.coerceIn(1, 65535).toShort())
      putShort(snapshot.streamHeight.coerceIn(1, 65535).toShort())
      put(snapshot.fps.coerceIn(1, 240).toByte())
      put((if (snapshot.isHevc) 1 else 0).toByte())
    }.array()
    sendPacketSafe(DirectStreamProtocol.MSG_VIDEO_INFO, payload)

    val (dispW, dispH) = mediaEngine.currentDisplayDimensions()
    lastStreamWidth = snapshot.streamWidth
    lastStreamHeight = snapshot.streamHeight
    inputTranslator.updateGeometry(snapshot.streamWidth, snapshot.streamHeight, dispW, dispH)
    onSessionActiveChanged(true, snapshot)
  }

  fun sendVideoFrame(frame: PackedVideoFrame) {
    val flags = (if (frame.isIdr) DirectStreamProtocol.VIDEO_FLAG_IDR else 0) or
      (if (frame.isHevc) DirectStreamProtocol.VIDEO_FLAG_HEVC else 0)
    val payload = ByteArray(13 + frame.bitstream.size)
    val bb = ByteBuffer.wrap(payload, 0, 13).order(ByteOrder.BIG_ENDIAN)
    bb.put(flags.toByte())
    bb.putLong(frame.ptsUs.coerceAtLeast(0L))
    bb.putInt((frame.seq and 0xFFFFFFFFL).toInt())
    System.arraycopy(frame.bitstream, 0, payload, 13, frame.bitstream.size)
    sendPacketSafe(DirectStreamProtocol.MSG_VIDEO_FRAME, payload)
  }

  fun sendAudioInfo(codec: Int, sampleRate: Int, channels: Int, bitsPerSample: Int, csd: ByteArray) {
    val cfgLen = csd.size.coerceAtMost(255)
    val payload = ByteArray(8 + cfgLen)
    val bb = ByteBuffer.wrap(payload, 0, 8).order(ByteOrder.BIG_ENDIAN)
    bb.put(codec.toByte())
    bb.putInt(sampleRate)
    bb.put(channels.toByte())
    bb.put(bitsPerSample.toByte())
    bb.put(cfgLen.toByte())
    if (cfgLen > 0) {
      System.arraycopy(csd, 0, payload, 8, cfgLen)
    }
    sendPacketSafe(DirectStreamProtocol.MSG_AUDIO_INFO, payload)
  }

  fun sendAudioFrame(ptsUs: Long, seq: Long, data: ByteArray) {
    if (data.isEmpty()) return
    val payload = ByteArray(13 + data.size)
    val bb = ByteBuffer.wrap(payload, 0, 13).order(ByteOrder.BIG_ENDIAN)
    bb.putLong(ptsUs.coerceAtLeast(0L))
    bb.putInt((seq and 0xFFFFFFFFL).toInt())
    bb.put(0.toByte())
    System.arraycopy(data, 0, payload, 13, data.size)
    sendPacketSafe(DirectStreamProtocol.MSG_AUDIO_FRAME, payload)
  }

  fun sendClipboardText(text: String) {
    if (text.isEmpty() || activeOut == null) return
    val utf8 = text.toByteArray(Charsets.UTF_8)
    if (utf8.isEmpty() || utf8.size > DirectStreamProtocol.MAX_CLIPBOARD_UTF8_BYTES) return
    sendPacketSafe(DirectStreamProtocol.MSG_CLIPBOARD_TEXT, utf8)
  }

  fun sendImeToggle(targetMode: DirectStreamProtocol.HostImeInputMode) {
    if (closed.get() || activeOut == null) return
    val payload = DirectStreamProtocol.encodeImeToggle(targetMode)
    runCatching {
      caretSendExecutor.execute {
        if (closed.get() || activeOut == null) return@execute
        sendPacketSafe(DirectStreamProtocol.MSG_IME_TOGGLE, payload)
      }
    }
  }

  fun sendCaretPos(valid: Boolean, dispX: Float, dispY: Float, dispHeight: Float) {
    if (closed.get() || activeOut == null) return
    runCatching {
      caretSendExecutor.execute {
        if (closed.get() || activeOut == null) return@execute
        val sx: Int
        val sy: Int
        val sh: Int
        if (valid) {
          val (dispW, dispH) = mediaEngine.currentDisplayDimensions()
          val mapped = mapDisplayCaretToStream(
            dispX = dispX,
            dispY = dispY,
            dispHeight = dispHeight,
            dispW = dispW,
            dispH = dispH,
            streamW = lastStreamWidth,
            streamH = lastStreamHeight,
          ) ?: return@execute
          sx = mapped.first
          sy = mapped.second
          sh = mapped.third
        } else {
          sx = 0
          sy = 0
          sh = 0
        }

        sendCaretAndImePacketIfChanged(
          valid = valid,
          sx = sx,
          sy = sy,
          sh = sh,
          imeShown = latestImeShown,
        )
      }
    }
  }

  fun updateImeShown(shown: Boolean) {
    latestImeShown = shown
    if (closed.get() || activeOut == null) return
    runCatching {
      caretSendExecutor.execute {
        if (closed.get() || activeOut == null) return@execute
        val valid: Boolean
        val sx: Int
        val sy: Int
        val sh: Int
        synchronized(caretLock) {
          valid = lastCaretValid == true
          sx = lastCaretX
          sy = lastCaretY
          sh = lastCaretH
        }
        sendCaretAndImePacketIfChanged(
          valid = valid,
          sx = sx,
          sy = sy,
          sh = sh,
          imeShown = latestImeShown,
        )
      }
    }
  }

  private fun sendCaretAndImePacketIfChanged(
    valid: Boolean,
    sx: Int,
    sy: Int,
    sh: Int,
    imeShown: Boolean,
  ) {
    synchronized(caretLock) {
      val imeChanged = lastSentImeShown != imeShown
      val caretChanged = lastCaretValid != valid ||
        (valid && (abs(sx - lastCaretX) > 2 || abs(sy - lastCaretY) > 2 || abs(sh - lastCaretH) > 2))
      if (!imeChanged && !caretChanged) {
        return
      }
      lastCaretValid = valid
      lastCaretX = sx
      lastCaretY = sy
      lastCaretH = sh
      lastSentImeShown = imeShown
    }

    val flags = (if (valid) DirectStreamProtocol.CARET_FLAG_VALID else 0) or
      (if (imeShown) DirectStreamProtocol.CARET_FLAG_IME_SHOWN else 0)
    val payload = ByteBuffer.allocate(7).order(ByteOrder.BIG_ENDIAN).apply {
      put(flags.toByte())
      putShort(sx.coerceIn(0, 65535).toShort())
      putShort(sy.coerceIn(0, 65535).toShort())
      putShort(sh.coerceIn(0, 65535).toShort())
    }.array()
    sendPacketSafe(DirectStreamProtocol.MSG_CARET_POS, payload)
  }

  private fun scheduleAccessibilityCaretFallback() {
    if (closed.get() || activeOut == null) return
    if (AndroidHostImeService.hasRecentValidCaret(600L)) return
    mainHandler.removeCallbacks(a11yCaretProbeRunnable)
    mainHandler.postDelayed(a11yCaretProbeRunnable, 220L)
  }

  fun stop() {
    if (!closed.compareAndSet(false, true)) return
    runCatching { mainHandler.removeCallbacks(a11yCaretProbeRunnable) }
    closeActiveClient()
    runCatching { caretSendExecutor.shutdownNow() }
    runCatching { serverSocket.close() }
    val t = acceptThread
    acceptThread = null
    if (t != null && t !== Thread.currentThread()) {
      runCatching { t.join(600) }
    }
  }

  private fun acceptLoop() {
    while (!closed.get()) {
      val sock = try {
        serverSocket.accept()
      } catch (t: Throwable) {
        if (!closed.get()) {
          Log.w(TAG, "ServerSocket accept failed: ${t.message}")
        }
        break
      }
      runCatching {
        sock.tcpNoDelay = true
        sock.sendBufferSize = 256 * 1024
        sock.soTimeout = 3000
      }
      Thread({ handleClientConnection(sock) }, "ldq-host-stream-cli").start()
    }
  }

  private fun handleClientConnection(sock: Socket) {
    try {
      val input = DataInputStream(BufferedInputStream(sock.getInputStream(), 65536))
      val out = BufferedOutputStream(sock.getOutputStream(), 65536)

      // Authenticate Go HostService bridge first via MSG_AUTH before detaching previous session.
      val firstPkt = DirectStreamProtocol.readPacket(input) ?: return
      if (firstPkt.msgType != DirectStreamProtocol.MSG_AUTH) {
        Log.w(TAG, "Rejected unauthenticated local stream connection (msg=0x${firstPkt.msgType.toString(16)})")
        return
      }
      val gotToken = firstPkt.payload
      val expectedToken = authToken.toByteArray(Charsets.UTF_8)
      if (!MessageDigest.isEqual(gotToken, expectedToken)) {
        Log.w(TAG, "Rejected stream connection with mismatched auth token")
        return
      }

      sock.soTimeout = 0
      replaceActiveClient(sock, out)
      inputTranslator.resetTransientState()

      while (!closed.get()) {
        val pkt = DirectStreamProtocol.readPacket(input) ?: break
        // Drop packets from stale superseded connections cleanly.
        if (activeClientSocket !== sock) break
        dispatchClientPacket(pkt)
      }
    } catch (_: EOFException) {
      // Clean disconnect.
    } catch (t: Throwable) {
      if (!closed.get() && activeClientSocket === sock) {
        Log.i(TAG, "Host stream client disconnected: ${t.message}")
      }
    } finally {
      var clearedActive = false
      synchronized(clientLock) {
        if (activeClientSocket === sock) {
          activeClientSocket = null
          activeOut = null
          clearedActive = true
        }
      }
      runCatching { sock.close() }
      if (clearedActive) {
        inputTranslator.resetTransientState()
        onControllerImeStateChanged(DirectStreamProtocol.HostImeState())
        mediaEngine.enterStandby()
        onSessionActiveChanged(false, null)
      }
    }
  }

  private fun dispatchClientPacket(pkt: DirectStreamProtocol.FramedPacket) {
    when (pkt.msgType) {
      DirectStreamProtocol.MSG_HELLO,
      DirectStreamProtocol.MSG_SET_VIDEO_CONFIG -> {
        if (pkt.payload.size < 7) return
        val bb = ByteBuffer.wrap(pkt.payload).order(ByteOrder.BIG_ENDIAN)
        val reqW = bb.short.toInt() and 0xFFFF
        val reqH = bb.short.toInt() and 0xFFFF
        val fps = (bb.get().toInt() and 0xFF).coerceIn(15, 60)
        val mbps = bb.get().toInt() and 0xFF
        val flags = bb.get().toInt() and 0xFF
        val preferHevc = (flags and DirectStreamProtocol.CFG_FLAG_HEVC) != 0
        val wantAudio = (flags and DirectStreamProtocol.CFG_FLAG_AUDIO_REDIRECT) != 0
        val isExtendFlag = (flags and DirectStreamProtocol.CFG_FLAG_EXTEND_DISPLAY) != 0
        val clientWireResMode = if (pkt.payload.size >= 10 && !isExtendFlag) {
          pkt.payload[9].toInt() and 0xFF
        } else {
          AndroidResolutionPolicy.WIRE_NONE
        }
        val settings = settingsProvider()

        if (pkt.msgType == DirectStreamProtocol.MSG_HELLO) {
          onScreenDimChanged(false)
          onKeepUnlockedChanged(false)
          mediaEngine.startStreaming(
            preferHevc = preferHevc,
            fps = fps.coerceAtMost(settings.maxFps),
            bitrateMbps = mbps,
            maxLongEdge = settings.maxLongEdge,
            hostResolutionMode = settings.resolutionMode,
            wantAudio = wantAudio && settings.audioEnabled,
            clientReqWidth = reqW,
            clientReqHeight = reqH,
            clientWireResMode = clientWireResMode,
          )
        } else {
          mediaEngine.updateStreamConfig(
            fps = fps.coerceAtMost(settings.maxFps),
            bitrateMbps = mbps,
            maxLongEdge = settings.maxLongEdge,
            hostResolutionMode = settings.resolutionMode,
            wantAudio = wantAudio && settings.audioEnabled,
            clientReqWidth = reqW,
            clientReqHeight = reqH,
            clientWireResMode = clientWireResMode,
          )
        }
      }
      DirectStreamProtocol.MSG_REQUEST_IDR -> {
        mediaEngine.requestIdr()
      }
      DirectStreamProtocol.MSG_SET_BITRATE_CAP -> {
        if (pkt.payload.size >= 4) {
          val bbCap = ByteBuffer.wrap(pkt.payload).order(ByteOrder.BIG_ENDIAN)
          val capBps = bbCap.int.toLong() and 0xFFFFFFFFL
          val paceMs = if (pkt.payload.size >= 6) (bbCap.short.toInt() and 0xFFFF).coerceIn(0, 80) else 0
          mediaEngine.setDynamicBitrateCap(capBps, paceMs)
        }
      }
      DirectStreamProtocol.MSG_MOUSE_MOVE -> {
        inputTranslator.handleMouseMove(pkt.payload)
      }
      DirectStreamProtocol.MSG_MOUSE_BUTTON -> {
        inputTranslator.handleMouseButton(pkt.payload)
        if (pkt.payload.size >= 2 &&
          (pkt.payload[0].toInt() and 0xFF) == HostInputTranslator.MOUSE_BTN_LEFT &&
          pkt.payload[1].toInt() == 0
        ) {
          scheduleAccessibilityCaretFallback()
        }
      }
      DirectStreamProtocol.MSG_MOUSE_SCROLL -> {
        inputTranslator.handleMouseScroll(pkt.payload)
      }
      DirectStreamProtocol.MSG_TOUCH_INPUT -> {
        inputTranslator.handleTouchInput(pkt.payload)
        if (pkt.payload.size >= 3 &&
          (pkt.payload[2].toInt() and 0xFF) == DirectStreamProtocol.TOUCH_PHASE_UP
        ) {
          scheduleAccessibilityCaretFallback()
        }
      }
      DirectStreamProtocol.MSG_KEY_EVENT -> {
        inputTranslator.handleKeyEvent(pkt.payload)
      }
      DirectStreamProtocol.MSG_TEXT_INPUT -> {
        inputTranslator.handleTextInput(pkt.payload)
        scheduleAccessibilityCaretFallback()
      }
      DirectStreamProtocol.MSG_SPECIAL_ACTION -> {
        if (pkt.payload.isNotEmpty()) {
          when (pkt.payload[0].toInt() and 0xFF) {
            DirectStreamProtocol.SPECIAL_ANDROID_DIM_SCREEN_ON -> onScreenDimChanged(true)
            DirectStreamProtocol.SPECIAL_ANDROID_DIM_SCREEN_OFF -> onScreenDimChanged(false)
            DirectStreamProtocol.SPECIAL_ANDROID_KEEP_UNLOCKED_ON -> onKeepUnlockedChanged(true)
            DirectStreamProtocol.SPECIAL_ANDROID_KEEP_UNLOCKED_OFF -> onKeepUnlockedChanged(false)
            else -> inputTranslator.handleSpecialAction(pkt.payload)
          }
        }
      }
      DirectStreamProtocol.MSG_CLIPBOARD_TEXT -> {
        if (pkt.payload.isNotEmpty() && pkt.payload.size <= DirectStreamProtocol.MAX_CLIPBOARD_UTF8_BYTES) {
          val text = pkt.payload.toString(Charsets.UTF_8)
          clipboardBridge.applyRemoteClipboard(text)
        }
      }
      DirectStreamProtocol.MSG_IME_STATE -> {
        val imeState = DirectStreamProtocol.parseImeState(pkt.payload) ?: return
        onControllerImeStateChanged(imeState)
      }
    }
  }

  private fun replaceActiveClient(sock: Socket, out: BufferedOutputStream) {
    var prev: Socket?
    synchronized(clientLock) {
      prev = activeClientSocket
      activeClientSocket = sock
      activeOut = out
    }
    synchronized(caretLock) {
      lastCaretValid = null
      lastCaretX = 0
      lastCaretY = 0
      lastCaretH = 0
      lastSentImeShown = null
    }
    onControllerImeStateChanged(DirectStreamProtocol.HostImeState())
    if (prev != null && prev !== sock) {
      runCatching { prev?.close() }
    }
  }

  private fun closeActiveClient() {
    var prev: Socket?
    synchronized(clientLock) {
      prev = activeClientSocket
      activeClientSocket = null
      activeOut = null
    }
    synchronized(caretLock) {
      lastCaretValid = null
      lastCaretX = 0
      lastCaretY = 0
      lastCaretH = 0
      lastSentImeShown = null
    }
    onControllerImeStateChanged(DirectStreamProtocol.HostImeState())
    runCatching { prev?.close() }
  }

  private fun sendPacketSafe(msgType: Int, payload: ByteArray) {
    val out = activeOut ?: return
    synchronized(writeLock) {
      if (activeOut !== out || closed.get()) return
      try {
        DirectStreamProtocol.writePacket(out, msgType, payload)
      } catch (_: Throwable) {
        // Ignore write error; reader thread will tear down session.
      }
    }
  }

  companion object {
    private const val TAG = "AndroidHostStreamSrv"

    internal fun mapDisplayCaretToStream(
      dispX: Float,
      dispY: Float,
      dispHeight: Float,
      dispW: Int,
      dispH: Int,
      streamW: Int,
      streamH: Int,
    ): Triple<Int, Int, Int>? {
      if (dispW <= 0 || dispH <= 0 || streamW <= 0 || streamH <= 0) return null
      if (!dispX.isFinite() || !dispY.isFinite() || !dispHeight.isFinite()) return null
      val sx = ((dispX / dispW.toFloat()) * streamW.toFloat()).roundToInt().coerceIn(0, streamW - 1)
      val sy = ((dispY / dispH.toFloat()) * streamH.toFloat()).roundToInt().coerceIn(0, streamH - 1)
      val sh = ((dispHeight / dispH.toFloat()) * streamH.toFloat()).roundToInt().coerceIn(1, streamH)
      return Triple(sx, sy, sh)
    }

    private fun generateHexToken(): String {
      val bytes = ByteArray(24)
      SecureRandom().nextBytes(bytes)
      return bytes.joinToString("") { "%02x".format(it) }
    }
  }
}
