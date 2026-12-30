package com.ldq.rdp.rdp

import com.ldq.rdp.model.AndroidResolutionPolicy
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.SessionProtocol
import com.ldq.rdp.model.TransportMode
import com.ldq.rdp.tunnel.RouteQualitySnapshot
import com.ldq.rdp.tunnel.TunnelStatusSnapshot
import java.io.ByteArrayInputStream
import java.io.ByteArrayOutputStream
import java.nio.ByteBuffer
import java.nio.ByteOrder
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class DirectStreamProtocolTest {
  @Test
  fun roundTripsConfigInputAndMediaFramesCleanly() {
    val baos = ByteArrayOutputStream()
    val cfg = DirectStreamProtocol.encodeVideoConfig(2560, 1600, 90, 25, preferHevc = true)
    DirectStreamProtocol.writePacket(baos, DirectStreamProtocol.MSG_HELLO, cfg)

    val key = DirectStreamProtocol.encodeKeyEvent(0x5B, isDown = true, extended = true)
    DirectStreamProtocol.writePacket(baos, DirectStreamProtocol.MSG_KEY_EVENT, key)

    val frameHdr = ByteArray(13 + 4)
    frameHdr[0] = (DirectStreamProtocol.VIDEO_FLAG_IDR or DirectStreamProtocol.VIDEO_FLAG_HEVC).toByte()
    frameHdr[8] = 42 // pts = 42 us
    frameHdr[12] = 7 // seq = 7
    frameHdr[13] = 0x00
    frameHdr[14] = 0x00
    frameHdr[15] = 0x00
    frameHdr[16] = 0x01
    DirectStreamProtocol.writePacket(baos, DirectStreamProtocol.MSG_VIDEO_FRAME, frameHdr)

    val bais = ByteArrayInputStream(baos.toByteArray())
    val p1 = DirectStreamProtocol.readPacket(bais)!!
    assertEquals(DirectStreamProtocol.MSG_HELLO, p1.msgType)
    assertEquals(9, p1.payload.size)
    assertEquals(2560, ((p1.payload[0].toInt() and 0xFF) shl 8) or (p1.payload[1].toInt() and 0xFF))
    assertEquals(90, p1.payload[4].toInt() and 0xFF)
    assertEquals(25, p1.payload[5].toInt() and 0xFF)
    assertEquals(1, p1.payload[6].toInt() and 0xFF)

    val p2 = DirectStreamProtocol.readPacket(bais)!!
    assertEquals(DirectStreamProtocol.MSG_KEY_EVENT, p2.msgType)
    assertEquals(0x03, p2.payload[2].toInt() and 0xFF)

    val p3 = DirectStreamProtocol.readPacket(bais)!!
    assertEquals(DirectStreamProtocol.MSG_VIDEO_FRAME, p3.msgType)
    val vf = DirectStreamProtocol.parseVideoFrame(p3.payload)!!
    assertTrue(vf.isIdr)
    assertTrue(vf.isHevc)
    assertEquals(42L, vf.ptsUs)
    assertEquals(7L, vf.seq)
    assertArrayEquals(byteArrayOf(0x00, 0x00, 0x00, 0x01), vf.bitstream)

    assertNull(DirectStreamProtocol.readPacket(bais))
  }

  @Test
  fun parsesVideoInfoAndCursorPayloads() {
    val info = DirectStreamProtocol.parseVideoInfo(
      byteArrayOf(
        0x0A, 0xF0.toByte(), 0x06, 0xD8.toByte(), // 2800x1752 capture
        0x07, 0x80.toByte(), 0x04, 0xB0.toByte(), // 1920x1200 stream
        120.toByte(),
        1,
      )
    )!!
    assertEquals(2800, info.captureWidth)
    assertEquals(1752, info.captureHeight)
    assertEquals(1920, info.streamWidth)
    assertEquals(1200, info.streamHeight)
    assertEquals(120, info.fps)
    assertTrue(info.isHevc)
    assertFalse(info.discreteResolution)

    val discreteHevcInfo = DirectStreamProtocol.parseVideoInfo(
      byteArrayOf(
        0x0A, 0x00, 0x05, 0xA0.toByte(), // 2560x1440 capture
        0x0A, 0x00, 0x05, 0xA0.toByte(), // 2560x1440 stream
        60.toByte(),
        (DirectStreamProtocol.VIDEO_INFO_FLAG_HEVC or DirectStreamProtocol.VIDEO_INFO_FLAG_DISCRETE_RESOLUTION).toByte(),
      )
    )!!
    assertTrue(discreteHevcInfo.isHevc)
    assertTrue(discreteHevcInfo.discreteResolution)

    val discreteAvcInfo = DirectStreamProtocol.parseVideoInfo(
      byteArrayOf(
        0x0A, 0x00, 0x05, 0xA0.toByte(),
        0x0A, 0x00, 0x05, 0xA0.toByte(),
        60.toByte(),
        DirectStreamProtocol.VIDEO_INFO_FLAG_DISCRETE_RESOLUTION.toByte(),
      )
    )!!
    assertFalse(discreteAvcInfo.isHevc)
    assertTrue(discreteAvcInfo.discreteResolution)

    val cursor = DirectStreamProtocol.parseCursorState(
      byteArrayOf(
        0x03, // visible + hasShape
        0x01, 0x00, // x=256
        0x00, 0x80.toByte(), // y=128
        0x00, 0x02, // w=2
        0x00, 0x02, // h=2
        0x00, 0x01, // hotX=1
        0x00, 0x01, // hotY=1
        1, 2, 3, 4,
      )
    )!!
    assertTrue(cursor.visible)
    assertTrue(cursor.hasShape)
    assertTrue(cursor.hasPosition)
    assertEquals(256, cursor.x)
    assertEquals(128, cursor.y)
    assertEquals(4, cursor.rgba.size)

    val shapeOnlyNoPos = DirectStreamProtocol.parseCursorState(
      byteArrayOf(
        (DirectStreamProtocol.CURSOR_FLAG_VISIBLE or
          DirectStreamProtocol.CURSOR_FLAG_HAS_SHAPE or
          DirectStreamProtocol.CURSOR_FLAG_NO_POS).toByte(),
        0x00, 0x00,
        0x00, 0x00,
        0x00, 0x01,
        0x00, 0x01,
        0x00, 0x00,
        0x00, 0x00,
        1, 2, 3, 4,
      )
    )!!
    assertTrue(shapeOnlyNoPos.visible)
    assertTrue(shapeOnlyNoPos.hasShape)
    assertFalse(shapeOnlyNoPos.hasPosition)

    val moveOnly = DirectStreamProtocol.parseCursorState(
      byteArrayOf(0x01, 0x00, 0x10, 0x00, 0x20, 0, 0, 0, 0, 0, 0, 0, 0)
    )!!
    assertTrue(moveOnly.visible)
    assertFalse(moveOnly.hasShape)
    assertEquals(0, moveOnly.rgba.size)
  }

  @Test
  fun packsAndUnpacksLocalCursorCoordinatesExact() {
    val cfgAll = DirectStreamProtocol.encodeVideoConfig(
      2800,
      1752,
      60,
      15,
      preferHevc = true,
      useVirtualDisplay = true,
      privacyScreen = true,
    )
    assertEquals(0x07, cfgAll[6].toInt() and 0xFF)

    val cfgVddOnly = DirectStreamProtocol.encodeVideoConfig(
      2800,
      1752,
      60,
      15,
      preferHevc = true,
      useVirtualDisplay = true,
      privacyScreen = false,
    )
    assertEquals(0x03, cfgVddOnly[6].toInt() and 0xFF)

    val cfgBlockHost = DirectStreamProtocol.encodeVideoConfig(
      2800,
      1752,
      60,
      15,
      preferHevc = true,
      useVirtualDisplay = false,
      blockHostInput = true,
    )
    assertEquals(
      DirectStreamProtocol.CFG_FLAG_HEVC or DirectStreamProtocol.CFG_FLAG_BLOCK_HOST_INPUT,
      cfgBlockHost[6].toInt() and 0xFF,
    )

    val cfgExtendIgnoresBlockHost = DirectStreamProtocol.encodeVideoConfig(
      1920,
      1080,
      60,
      14,
      preferHevc = true,
      useVirtualDisplay = true,
      extendDisplay = true,
      blockHostInput = true,
    )
    assertEquals(
      0,
      (cfgExtendIgnoresBlockHost[6].toInt() and 0xFF) and DirectStreamProtocol.CFG_FLAG_BLOCK_HOST_INPUT,
    )

    val packed = DirectStreamEngine.packMoveCoords(2559, 1439)
    assertEquals(2559, DirectStreamEngine.unpackMoveX(packed))
    assertEquals(1439, DirectStreamEngine.unpackMoveY(packed))

    val packedZero = DirectStreamEngine.packMoveCoords(0, 0)
    assertEquals(0, DirectStreamEngine.unpackMoveX(packedZero))
    assertEquals(0, DirectStreamEngine.unpackMoveY(packedZero))
  }

  @Test
  fun preservesWindowsWheelScrollPolarity() {
    val upUnits = DirectStreamEngine.scaleWheelDelta(1.0f)
    val downUnits = DirectStreamEngine.scaleWheelDelta(-1.0f)
    val rightUnits = DirectStreamEngine.scaleWheelDelta(0.5f)
    assertEquals(120, upUnits)
    assertEquals(-120, downUnits)
    assertEquals(60, rightUnits)

    val scrollPayload = DirectStreamProtocol.encodeMouseScroll(rightUnits, upUnits)
    val bb = ByteBuffer.wrap(scrollPayload).order(ByteOrder.BIG_ENDIAN)
    assertEquals(60, bb.short.toInt())
    assertEquals(120, bb.short.toInt())
  }

  @Test
  fun prefersLowLatencyHardwareDecoderOverStandardCodec() {
    val candidates = listOf(
      DirectStreamEngine.DecoderCandidate(
        name = "c2.android.hevc.decoder",
        isEncoder = false,
        isSoftwareOnly = true,
        isAlias = false,
        supportedTypes = listOf("video/hevc"),
        lowLatencyTypes = emptyList(),
      ),
      DirectStreamEngine.DecoderCandidate(
        name = "c2.qti.hevc.decoder",
        isEncoder = false,
        isSoftwareOnly = false,
        isAlias = false,
        supportedTypes = listOf("video/hevc"),
        lowLatencyTypes = emptyList(),
      ),
      DirectStreamEngine.DecoderCandidate(
        name = "c2.qti.hevc.decoder.low_latency",
        isEncoder = false,
        isSoftwareOnly = false,
        isAlias = false,
        supportedTypes = listOf("video/hevc"),
        lowLatencyTypes = listOf("video/hevc"),
      ),
    )

    assertEquals(
      "c2.qti.hevc.decoder.low_latency",
      DirectStreamEngine.selectPreferredDecoderName(candidates, "video/hevc"),
    )

    val noLowLat = candidates.filter { it.lowLatencyTypes.isEmpty() }
    assertEquals(
      "c2.qti.hevc.decoder",
      DirectStreamEngine.selectPreferredDecoderName(noLowLat, "video/hevc"),
    )
  }

  @Test
  fun parsesHostTunnelMetricsPayloadsCleanly() {
    val bb = ByteBuffer.allocate(10).order(ByteOrder.BIG_ENDIAN)
    bb.putShort(1825.toShort()) // 18.25%
    bb.putShort(12.toShort())   // 12 KB cwnd
    bb.putShort(54.toShort())   // 54 ms rtt
    bb.putInt(4500)             // 4500 kbps
    val parsed = DirectStreamProtocol.parseTunnelMetrics(bb.array())!!
    assertEquals(18.25, parsed.hostLossPercent, 0.001)
    assertEquals(12, parsed.hostCwndKB)
    assertEquals(54, parsed.hostRttMs)
    assertEquals(4500L, parsed.hostCapKbps)
    assertEquals(-1L, parsed.hostRetransTotal)
    assertNull(DirectStreamProtocol.parseTunnelMetrics(ByteArray(9)))

    val bb16 = ByteBuffer.allocate(16).order(ByteOrder.BIG_ENDIAN)
    bb16.putShort(250.toShort())   // 2.50%
    bb16.putShort(24.toShort())    // 24 KB cwnd
    bb16.putShort(50.toShort())    // 50 ms rtt
    bb16.putInt(3200)              // 3200 kbps
    bb16.putShort(0.toShort())     // effLoss 0%
    bb16.putInt(42)                // 42 retrans
    val parsed16 = DirectStreamProtocol.parseTunnelMetrics(bb16.array())!!
    assertEquals(3200L, parsed16.hostCapKbps)
    assertEquals(42L, parsed16.hostRetransTotal)
  }

  @Test
  fun parsesCachedCursorShapeStoreAndShapeRefCleanly() {
    val cfgCached = DirectStreamProtocol.encodeVideoConfig(
      2800,
      1752,
      60,
      15,
      preferHevc = true,
      useVirtualDisplay = true,
      privacyScreen = true,
      enableCursorCache = true,
    )
    assertEquals(0x0F, cfgCached[6].toInt() and 0xFF)

    val storeBuf = ByteBuffer.allocate(18 + 4).order(ByteOrder.BIG_ENDIAN)
    storeBuf.put((DirectStreamProtocol.CURSOR_FLAG_VISIBLE or DirectStreamProtocol.CURSOR_FLAG_HAS_SHAPE or DirectStreamProtocol.CURSOR_FLAG_CACHE_STORE).toByte())
    storeBuf.putShort(320)
    storeBuf.putShort(240)
    storeBuf.putShort(1)
    storeBuf.putShort(1)
    storeBuf.putShort(0)
    storeBuf.putShort(0)
    storeBuf.putInt(0x12345678)
    storeBuf.put(7) // shapeSeq
    storeBuf.put(byteArrayOf(10, 20, 30, 255.toByte()))

    val storePkt = DirectStreamProtocol.parseCursorState(storeBuf.array())!!
    assertTrue(storePkt.visible)
    assertTrue(storePkt.hasShape)
    assertFalse(storePkt.shapeRef)
    assertTrue(storePkt.cacheStore)
    assertEquals(0x12345678, storePkt.shapeHash)
    assertEquals(7, storePkt.shapeSeq)
    assertEquals(320, storePkt.x)
    assertEquals(240, storePkt.y)
    assertArrayEquals(byteArrayOf(10, 20, 30, 255.toByte()), storePkt.rgba)

    val refBuf = ByteBuffer.allocate(18).order(ByteOrder.BIG_ENDIAN)
    refBuf.put((DirectStreamProtocol.CURSOR_FLAG_VISIBLE or DirectStreamProtocol.CURSOR_FLAG_SHAPE_REF).toByte())
    refBuf.putShort(640)
    refBuf.putShort(480)
    refBuf.putShort(32)
    refBuf.putShort(32)
    refBuf.putShort(4)
    refBuf.putShort(2)
    refBuf.putInt(0x12345678)
    refBuf.put(8)

    val refPkt = DirectStreamProtocol.parseCursorState(refBuf.array())!!
    assertTrue(refPkt.visible)
    assertFalse(refPkt.hasShape)
    assertTrue(refPkt.shapeRef)
    assertFalse(refPkt.cacheStore)
    assertEquals(0x12345678, refPkt.shapeHash)
    assertEquals(8, refPkt.shapeSeq)
    assertEquals(640, refPkt.x)
    assertEquals(480, refPkt.y)
    assertEquals(0, refPkt.rgba.size)

    assertNull(DirectStreamProtocol.parseCursorState(ByteArray(13).also {
      it[0] = DirectStreamProtocol.CURSOR_FLAG_SHAPE_REF.toByte()
    }))
  }

  @Test
  fun ignoresUninitializedOriginCursorPacketUntilRealCursorArrives() {
    val idleOrigin = DirectStreamProtocol.CursorPacket(
      visible = true,
      hasShape = false,
      shapeRef = false,
      cacheStore = false,
      x = 0,
      y = 0,
      shapeWidth = 0,
      shapeHeight = 0,
      hotX = 0,
      hotY = 0,
      shapeHash = 0,
      shapeSeq = 0,
      rgba = ByteArray(0),
    )

    assertTrue(
      DirectStreamEngine.shouldIgnoreIdleOriginCursorPacket(
        packet = idleOrigin,
        hasDecodedShape = false,
        hadCursorUpdate = false,
        hasCachedBitmap = false,
        currentX = 0,
        currentY = 0,
      ),
    )

    // Real shape at (0, 0), cached ref at (0, 0), hidden cursor, non-zero coords,
    // or returning to (0, 0) after prior updates must not be suppressed.
    assertFalse(
      DirectStreamEngine.shouldIgnoreIdleOriginCursorPacket(
        packet = idleOrigin.copy(hasShape = true),
        hasDecodedShape = true,
        hadCursorUpdate = false,
        hasCachedBitmap = false,
        currentX = 0,
        currentY = 0,
      ),
    )
    assertFalse(
      DirectStreamEngine.shouldIgnoreIdleOriginCursorPacket(
        packet = idleOrigin.copy(shapeRef = true),
        hasDecodedShape = false,
        hadCursorUpdate = false,
        hasCachedBitmap = false,
        currentX = 0,
        currentY = 0,
      ),
    )
    assertFalse(
      DirectStreamEngine.shouldIgnoreIdleOriginCursorPacket(
        packet = idleOrigin.copy(visible = false),
        hasDecodedShape = false,
        hadCursorUpdate = false,
        hasCachedBitmap = false,
        currentX = 0,
        currentY = 0,
      ),
    )
    assertFalse(
      DirectStreamEngine.shouldIgnoreIdleOriginCursorPacket(
        packet = idleOrigin.copy(x = 120, y = 80),
        hasDecodedShape = false,
        hadCursorUpdate = false,
        hasCachedBitmap = false,
        currentX = 0,
        currentY = 0,
      ),
    )
    assertFalse(
      DirectStreamEngine.shouldIgnoreIdleOriginCursorPacket(
        packet = idleOrigin,
        hasDecodedShape = false,
        hadCursorUpdate = true,
        hasCachedBitmap = false,
        currentX = 0,
        currentY = 0,
      ),
    )
  }

  @Test
  fun encodesAudioRedirectFlagAndParsesAudioPacketsCleanly() {
    val cfg = DirectStreamProtocol.encodeVideoConfig(
      2800,
      1752,
      60,
      15,
      preferHevc = true,
      useVirtualDisplay = true,
      privacyScreen = true,
      enableCursorCache = true,
      redirectAudio = true,
    )
    assertEquals(0x1F, cfg[6].toInt() and 0xFF)

    val infoBuf = ByteBuffer.allocate(10).order(ByteOrder.BIG_ENDIAN)
    infoBuf.put(DirectStreamProtocol.AUDIO_CODEC_AAC.toByte())
    infoBuf.putInt(48000)
    infoBuf.put(2.toByte())
    infoBuf.put(16.toByte())
    infoBuf.put(2.toByte())
    infoBuf.put(byteArrayOf(0x11, 0x90.toByte()))
    val info = DirectStreamProtocol.parseAudioInfo(infoBuf.array())!!
    assertEquals(DirectStreamProtocol.AUDIO_CODEC_AAC, info.codec)
    assertEquals(48000, info.sampleRate)
    assertEquals(2, info.channels)
    assertEquals(16, info.bitsPerSample)
    assertArrayEquals(byteArrayOf(0x11, 0x90.toByte()), info.codecConfig)

    val frameBuf = ByteBuffer.allocate(17).order(ByteOrder.BIG_ENDIAN)
    frameBuf.putLong(21333L)
    frameBuf.putInt(42)
    frameBuf.put(DirectStreamProtocol.AUDIO_FLAG_DISCONTINUITY.toByte())
    frameBuf.put(byteArrayOf(1, 2, 3, 4))
    val frame = DirectStreamProtocol.parseAudioFrame(frameBuf.array())!!
    assertEquals(21333L, frame.ptsUs)
    assertEquals(42L, frame.seq)
    assertTrue(frame.discontinuity)
    assertArrayEquals(byteArrayOf(1, 2, 3, 4), frame.data)

    assertNull(DirectStreamProtocol.parseAudioInfo(ByteArray(7)))
    assertNull(DirectStreamProtocol.parseAudioFrame(ByteArray(13)))
  }

  @Test
  fun encodesLockOnDisconnectFlagAndUnlockPayload() {
    val cfg = DirectStreamProtocol.encodeVideoConfig(
      width = 1920,
      height = 1080,
      fps = 60,
      bitrateMbps = 15,
      preferHevc = true,
      useVirtualDisplay = false,
      privacyScreen = false,
      enableCursorCache = false,
      redirectAudio = false,
      lockOnDisconnect = true,
      streamScalePercent = 175,
    )
    assertEquals(9, cfg.size)
    assertEquals(
      DirectStreamProtocol.CFG_FLAG_HEVC or DirectStreamProtocol.CFG_FLAG_LOCK_ON_DISCONNECT,
      cfg[6].toInt() and 0xFF,
    )
    assertEquals(175, ((cfg[7].toInt() and 0xFF) shl 8) or (cfg[8].toInt() and 0xFF))

    val unlockBytes = DirectStreamProtocol.encodeUnlockSessionPayload("P@ssw0rd!123")
    assertEquals("P@ssw0rd!123", unlockBytes.toString(Charsets.UTF_8))

    val longPw = "a".repeat(600)
    assertEquals(512, DirectStreamProtocol.encodeUnlockSessionPayload(longPw).size)
    assertEquals(0, DirectStreamProtocol.encodeUnlockSessionPayload("").size)
  }

  @Test
  fun clipboardUtf8RoundTripsChineseEmojisAndBoundaryTruncationCleanly() {
    val chinese = "你好世界，这是Windows剪贴板中文同步测试！\r\n包含繁体：測試繁體中文、日文：こんにちは、Emoji：🚀🎉"
    val baos = ByteArrayOutputStream()
    val payload = DirectStreamProtocol.encodeClipboardText(chinese)
    DirectStreamProtocol.writePacket(baos, DirectStreamProtocol.MSG_CLIPBOARD_TEXT, payload)

    val pkt = DirectStreamProtocol.readPacket(ByteArrayInputStream(baos.toByteArray()))!!
    assertEquals(DirectStreamProtocol.MSG_CLIPBOARD_TEXT, pkt.msgType)
    val decoded = DirectStreamProtocol.parseClipboardText(pkt.payload)
    assertEquals(chinese, decoded)

    // UTF-8 BOM stripped cleanly on decode/encode
    val bomUtf8 = byteArrayOf(0xEF.toByte(), 0xBB.toByte(), 0xBF.toByte()) + "中文BOM".toByteArray(Charsets.UTF_8)
    assertEquals("中文BOM", DirectStreamProtocol.parseClipboardText(bomUtf8))
    assertNull(DirectStreamProtocol.parseClipboardText(ByteArray(0)))
    assertNull(DirectStreamProtocol.parseClipboardText(byteArrayOf(0xEF.toByte(), 0xBB.toByte(), 0xBF.toByte())))

    // Truncation must never split inside 3-byte Chinese chars or 4-byte emoji sequences
    assertEquals("你", DirectStreamProtocol.parseClipboardText(DirectStreamProtocol.encodeClipboardText("你好", maxBytes = 4)))
    assertEquals("你", DirectStreamProtocol.parseClipboardText(DirectStreamProtocol.encodeClipboardText("你好", maxBytes = 3)))
    assertEquals("A", DirectStreamProtocol.parseClipboardText(DirectStreamProtocol.encodeClipboardText("A🚀", maxBytes = 3)))

    // Line-ending canonicalization ensures CRLF <-> LF never triggers false echo mismatch
    assertEquals("第一行\n第二行\n第三行", DirectStreamProtocol.normalizeClipboardLf("第一行\r\n第二行\r第三行"))
  }

  @Test
  fun encodesAndDecodesSoftKeyboardTextInputPreservingMultiByteUtf8Boundaries() {
    val sample = "你好世界! Line1\n\tEmoji🚀"
    val baos = ByteArrayOutputStream()
    val payload = DirectStreamProtocol.encodeTextInput(sample)
    DirectStreamProtocol.writePacket(baos, DirectStreamProtocol.MSG_TEXT_INPUT, payload)

    val pkt = DirectStreamProtocol.readPacket(ByteArrayInputStream(baos.toByteArray()))!!
    assertEquals(DirectStreamProtocol.MSG_TEXT_INPUT, pkt.msgType)
    assertEquals(sample, DirectStreamProtocol.parseTextInput(pkt.payload))

    // Multi-byte UTF-8 boundary check: "你好" is 6 bytes; maxBytes=4 must cleanly trim to "你" (3 bytes).
    assertEquals("你", DirectStreamProtocol.parseTextInput(DirectStreamProtocol.encodeTextInput("你好", maxBytes = 4)))
    assertEquals("A", DirectStreamProtocol.parseTextInput(DirectStreamProtocol.encodeTextInput("A🚀", maxBytes = 3)))
    assertNull(DirectStreamProtocol.parseTextInput(ByteArray(0)))
  }

  @Test
  fun initialClipboardSkipsRemoteEchoLabelAndStaleEntries() {
    val now = 1_700_000_000_000L
    // A clip previously applied by remote sync carries label "LDQ" and must never bounce back on reconnect/unlock.
    assertFalse(
      DirectStreamEngine.shouldPushInitialLocalClipboard(
        clipLabel = DirectStreamEngine.CLIPBOARD_SYNC_LABEL,
        timestampMs = now - 2_000L,
        nowMs = now,
      ),
    )
    // Stale local clip (> 45s) or missing timestamp must not overwrite host clipboard on connect.
    assertFalse(
      DirectStreamEngine.shouldPushInitialLocalClipboard(
        clipLabel = "text/plain",
        timestampMs = now - 60_000L,
        nowMs = now,
      ),
    )
    assertFalse(
      DirectStreamEngine.shouldPushInitialLocalClipboard(
        clipLabel = "text/plain",
        timestampMs = 0L,
        nowMs = now,
      ),
    )
    // Genuine recent local Android copy within 45s window is synced on connect.
    assertTrue(
      DirectStreamEngine.shouldPushInitialLocalClipboard(
        clipLabel = null,
        timestampMs = now - 5_000L,
        nowMs = now,
      ),
    )
  }

  @Test
  fun handshakeTimeoutStrictlyDecrementsAcrossElapsedTicksAndExpires() {
    val startMs = 50_000L
    val deadlineMs = startMs + 12_000L
    assertEquals(12_000, DirectStreamEngine.computeRemainingHandshakeTimeoutMs(deadlineMs, startMs))
    assertEquals(7_500, DirectStreamEngine.computeRemainingHandshakeTimeoutMs(deadlineMs, startMs + 4_500L))
    assertEquals(1, DirectStreamEngine.computeRemainingHandshakeTimeoutMs(deadlineMs, deadlineMs - 1L))
    assertEquals(0, DirectStreamEngine.computeRemainingHandshakeTimeoutMs(deadlineMs, deadlineMs))
    assertEquals(0, DirectStreamEngine.computeRemainingHandshakeTimeoutMs(deadlineMs, deadlineMs + 2_500L))
  }

  @Test
  fun parsesRemoteCaretPositionPacketRoundTrip() {
    val validPayload = ByteBuffer.allocate(7).order(ByteOrder.BIG_ENDIAN)
      .put(DirectStreamProtocol.CARET_FLAG_VALID.toByte())
      .putShort(260)
      .putShort(1614)
      .putShort(24)
      .array()
    val valid = DirectStreamProtocol.parseCaretPos(validPayload)!!
    assertTrue(valid.valid)
    assertEquals(260, valid.x)
    assertEquals(1614, valid.y)
    assertEquals(24, valid.height)

    val invalidPayload = ByteArray(7)
    val invalid = DirectStreamProtocol.parseCaretPos(invalidPayload)!!
    assertFalse(invalid.valid)
    assertNull(DirectStreamProtocol.parseCaretPos(ByteArray(6)))
  }

  @Test
  fun enforcesVideoSequenceContinuityAndRequestsIdrOnGap() {
    var gate = DirectStreamEngine.VideoSequenceGateState()

    // Initial P-frame before first IDR must be dropped cleanly.
    val (g0, a0) = DirectStreamEngine.evaluateVideoFrameGate(gate, frameSeq = 1L, isIdr = false)
    assertEquals(DirectStreamEngine.VideoFrameGateAction.DROP_WAIT_IDR, a0)
    assertTrue(g0.needIdr)
    gate = g0

    // First IDR unlocks delivery at seq=10.
    val (g1, a1) = DirectStreamEngine.evaluateVideoFrameGate(gate, frameSeq = 10L, isIdr = true)
    assertEquals(DirectStreamEngine.VideoFrameGateAction.FEED, a1)
    assertFalse(g1.needIdr)
    assertEquals(10L, g1.lastFedSeq)
    gate = g1

    // Contiguous P-frame seq=11 passes.
    val (g2, a2) = DirectStreamEngine.evaluateVideoFrameGate(gate, frameSeq = 11L, isIdr = false)
    assertEquals(DirectStreamEngine.VideoFrameGateAction.FEED, a2)
    assertEquals(11L, g2.lastFedSeq)
    gate = g2

    // Gap (seq=13 arrives instead of 12) must drop P-frame and trigger IDR recovery.
    val (g3, a3) = DirectStreamEngine.evaluateVideoFrameGate(gate, frameSeq = 13L, isIdr = false)
    assertEquals(DirectStreamEngine.VideoFrameGateAction.DROP_AND_REQUEST_IDR, a3)
    assertTrue(g3.needIdr)
    gate = g3

    // Subsequent orphan P-frames remain gated until a new IDR arrives.
    val (g4, a4) = DirectStreamEngine.evaluateVideoFrameGate(gate, frameSeq = 14L, isIdr = false)
    assertEquals(DirectStreamEngine.VideoFrameGateAction.DROP_WAIT_IDR, a4)
    assertTrue(g4.needIdr)
    gate = g4

    // New IDR at 0xFFFFFFFF followed by wrap-around P-frame at 0L succeeds seamlessly.
    val (g5, a5) = DirectStreamEngine.evaluateVideoFrameGate(gate, frameSeq = 0xFFFFFFFFL, isIdr = true)
    assertEquals(DirectStreamEngine.VideoFrameGateAction.FEED, a5)
    assertFalse(g5.needIdr)
    val (g6, a6) = DirectStreamEngine.evaluateVideoFrameGate(g5, frameSeq = 0L, isIdr = false)
    assertEquals(DirectStreamEngine.VideoFrameGateAction.FEED, a6)
    assertEquals(0L, g6.lastFedSeq)
  }

  @Test
  fun suppressesStaleCursorEchoesDuringLatencySpikeUntilTargetConverges() {
    val ms = 1_000_000L
    // 1) Before any local move, remote coordinates apply directly.
    val initRes = DirectStreamEngine.evaluateRemoteCursorPosition(
      state = DirectStreamEngine.RemoteCursorSyncState(),
      remoteX = 400,
      remoteY = 300,
      isFastPosPacket = true,
      nowNs = 100 * ms,
      rttMs = 30.0,
      jitterMs = 5.0,
    )
    assertTrue(initRes.applyRemotePosition)

    // 2) User moved cursor to (900, 600) at t=500ms, then stopped while RTT spiked to 1000ms.
    var sync = initRes.nextState.copy(
      hasLocalMove = true,
      awaitingLocalEchoSync = true,
      lastLocalTargetX = 900,
      lastLocalTargetY = 600,
      lastLocalMoveNs = 500 * ms,
      lastFastCursorPosNs = 500 * ms,
    )

    // At t=750ms (+250ms, previously past 180ms hold!), stale echo (600, 400) arrives -> MUST be suppressed!
    val staleDuringSpike = DirectStreamEngine.evaluateRemoteCursorPosition(
      state = sync,
      remoteX = 600,
      remoteY = 400,
      isFastPosPacket = true,
      nowNs = 750 * ms,
      rttMs = 1000.0,
      jitterMs = 50.0,
    )
    assertFalse(staleDuringSpike.applyRemotePosition)
    assertTrue(staleDuringSpike.nextState.awaitingLocalEchoSync)
    sync = staleDuringSpike.nextState

    // Even at t=1400ms (+900ms) with another intermediate coordinate (850, 580) -> MUST stay suppressed!
    val stillConverging = DirectStreamEngine.evaluateRemoteCursorPosition(
      state = sync,
      remoteX = 850,
      remoteY = 580,
      isFastPosPacket = true,
      nowNs = 1400 * ms,
      rttMs = 1000.0,
      jitterMs = 50.0,
    )
    assertFalse(stillConverging.applyRemotePosition)
    assertTrue(stillConverging.nextState.awaitingLocalEchoSync)
    sync = stillConverging.nextState

    // Round-trip A->B->A premature match test: matching target within < minConfirmNs (900ms at 1000ms RTT) stays armed!
    val prematureEcho = DirectStreamEngine.evaluateRemoteCursorPosition(
      state = sync,
      remoteX = 900,
      remoteY = 600,
      isFastPosPacket = true,
      nowNs = 700 * ms, // only +200ms elapsed vs 900ms minConfirm
      rttMs = 1000.0,
      jitterMs = 50.0,
    )
    assertFalse(prematureEcho.applyRemotePosition)
    assertTrue(prematureEcho.nextState.awaitingLocalEchoSync)

    // 3) Host finally echoes target (902, 599) within 4px at t=1500ms (+1000ms >= 900ms minConfirm):
    // converges cleanly without snapping local cursor, and clears awaitingLocalEchoSync.
    val convergedRes = DirectStreamEngine.evaluateRemoteCursorPosition(
      state = sync,
      remoteX = 902,
      remoteY = 599,
      isFastPosPacket = true,
      nowNs = 1500 * ms,
      rttMs = 1000.0,
      jitterMs = 50.0,
    )
    assertFalse(convergedRes.applyRemotePosition)
    assertFalse(convergedRes.nextState.awaitingLocalEchoSync)
    sync = convergedRes.nextState

    // 4) After convergence, an active host-side cursor move applies with 0ms delay.
    val hostJump = DirectStreamEngine.evaluateRemoteCursorPosition(
      state = sync,
      remoteX = 1200,
      remoteY = 700,
      isFastPosPacket = true,
      nowNs = 1520 * ms,
      rttMs = 35.0,
      jitterMs = 5.0,
    )
    assertTrue(hostJump.applyRemotePosition)
    sync = hostJump.nextState

    // 5) Slow full-shape packet arriving right after fast pos update must not overwrite fast position.
    val slowShape = DirectStreamEngine.evaluateRemoteCursorPosition(
      state = sync,
      remoteX = 1150,
      remoteY = 680,
      isFastPosPacket = false,
      nowNs = 1580 * ms,
      rttMs = 35.0,
      jitterMs = 5.0,
    )
    assertFalse(slowShape.applyRemotePosition)

    // 6) Dynamic hold & uplink mouse move throttle intervals scale appropriately across RTT tiers.
    assertEquals(1200 * ms, DirectStreamEngine.computeLocalCursorHoldNs(rttMs = 20.0, jitterMs = 2.0))
    assertEquals(2600 * ms, DirectStreamEngine.computeLocalCursorHoldNs(rttMs = 1000.0, jitterMs = 50.0))
    assertEquals(3500 * ms, DirectStreamEngine.computeLocalCursorHoldNs(rttMs = 3000.0, jitterMs = 200.0))
    assertEquals(8 * ms, DirectStreamEngine.computeMouseMoveMinIntervalNs(30.0))
    assertEquals(14 * ms, DirectStreamEngine.computeMouseMoveMinIntervalNs(150.0))
    assertEquals(25 * ms, DirectStreamEngine.computeMouseMoveMinIntervalNs(1000.0))
  }

  @Test
  fun framesAndReadsHostUpdatingControlPacketCleanly() {
    val out = java.io.ByteArrayOutputStream()
    DirectStreamProtocol.writePacket(out, DirectStreamProtocol.MSG_HOST_UPDATING, ByteArray(0))
    val pkt = DirectStreamProtocol.readPacket(java.io.ByteArrayInputStream(out.toByteArray()))!!
    assertEquals(DirectStreamProtocol.MSG_HOST_UPDATING, pkt.msgType)
    assertEquals(0, pkt.payload.size)
  }

  @Test
  fun evaluatesTransientReconnectGuardsBackoffAndRouteRecoveryCleanly() {
    val p2pProf = ConnectionProfile(
      name = "MyPC",
      host = "1.2.3.4",
      sessionProtocol = SessionProtocol.DIRECT_STREAM,
      transportMode = TransportMode.P2P_FIRST,
    )

    // 1) Initial connect failure (session never established) and manual disconnect must NOT auto-reconnect.
    assertFalse(
      DirectStreamEngine.evaluateTransientReconnectPlan(
        manualDisconnect = false,
        sessionEstablished = false,
        currentAttempts = 0,
        profile = p2pProf,
        tunnelSnap = null,
        currentPreferredRoute = "",
        currentPreferredAddr = "",
      ).shouldRetry,
    )
    assertFalse(
      DirectStreamEngine.evaluateTransientReconnectPlan(
        manualDisconnect = true,
        sessionEstablished = true,
        currentAttempts = 0,
        profile = p2pProf,
        tunnelSnap = null,
        currentPreferredRoute = "",
        currentPreferredAddr = "",
      ).shouldRetry,
    )

    // 2) Established session dropping on relay-v4 clears pinned relay in P2P_FIRST mode so P2P can re-punch,
    //    unless a reachable direct P2P candidate is already known.
    val relayDropWithBackupRelayOnly = TunnelStatusSnapshot(
      connected = false,
      activeRoute = "relay-v4",
      activeAddr = "203.0.113.20:34880",
      rttMs = 1045.0,
      candidateStats = listOf(
        RouteQualitySnapshot(kind = "relay-v6", addr = "[2001:db8::1]:34880", reachable = true, rttMs = 314.0),
      ),
    )
    val plan1 = DirectStreamEngine.evaluateTransientReconnectPlan(
      manualDisconnect = false,
      sessionEstablished = true,
      currentAttempts = 0,
      profile = p2pProf,
      tunnelSnap = relayDropWithBackupRelayOnly,
      currentPreferredRoute = "relay-v4",
      currentPreferredAddr = "203.0.113.20:34880",
    )
    assertTrue(plan1.shouldRetry)
    assertEquals(1, plan1.nextAttempt)
    assertEquals(250L, plan1.delayMs)
    assertEquals("", plan1.nextPreferredRoute)
    assertEquals("", plan1.nextPreferredAddr)

    val relayDropWithReachableP2p = relayDropWithBackupRelayOnly.copy(
      candidateStats = listOf(
        RouteQualitySnapshot(kind = "direct-v4", addr = "198.51.100.84:26660", reachable = true, rttMs = 35.0),
        RouteQualitySnapshot(kind = "relay-v6", addr = "[2001:db8::1]:34880", reachable = true, rttMs = 314.0),
      ),
    )
    val planDirect = DirectStreamEngine.evaluateTransientReconnectPlan(
      manualDisconnect = false,
      sessionEstablished = true,
      currentAttempts = 0,
      profile = p2pProf,
      tunnelSnap = relayDropWithReachableP2p,
      currentPreferredRoute = "relay-v4",
      currentPreferredAddr = "203.0.113.20:34880",
    )
    assertTrue(planDirect.shouldRetry)
    assertEquals("direct-v4", planDirect.nextPreferredRoute)
    assertEquals("198.51.100.84:26660", planDirect.nextPreferredAddr)

    // 3) RELAY_ONLY switches to healthy backup relay on attempt 1 and never selects direct-v4.
    val relayOnlyProf = p2pProf.copy(transportMode = TransportMode.RELAY_ONLY)
    val planRelayOnly = DirectStreamEngine.evaluateTransientReconnectPlan(
      manualDisconnect = false,
      sessionEstablished = true,
      currentAttempts = 0,
      profile = relayOnlyProf,
      tunnelSnap = relayDropWithReachableP2p,
      currentPreferredRoute = "relay-v4",
      currentPreferredAddr = "203.0.113.20:34880",
    )
    assertTrue(planRelayOnly.shouldRetry)
    assertEquals("relay-v6", planRelayOnly.nextPreferredRoute)
    assertEquals("[2001:db8::1]:34880", planRelayOnly.nextPreferredAddr)

    // 4) Subsequent retries fall back to full auto-probe with increasing backoff and stop at max attempts.
    val plan2 = DirectStreamEngine.evaluateTransientReconnectPlan(
      manualDisconnect = false,
      sessionEstablished = true,
      currentAttempts = 1,
      profile = relayOnlyProf,
      tunnelSnap = relayDropWithReachableP2p,
      currentPreferredRoute = "relay-v6",
      currentPreferredAddr = "[2001:db8::1]:34880",
    )
    assertTrue(plan2.shouldRetry)
    assertEquals(2, plan2.nextAttempt)
    assertEquals(800L, plan2.delayMs)
    assertEquals("", plan2.nextPreferredRoute)
    assertFalse(
      DirectStreamEngine.evaluateTransientReconnectPlan(
        manualDisconnect = false,
        sessionEstablished = true,
        currentAttempts = DirectStreamEngine.MAX_TRANSIENT_RECONNECT_ATTEMPTS,
        profile = p2pProf,
        tunnelSnap = null,
        currentPreferredRoute = "",
        currentPreferredAddr = "",
      ).shouldRetry,
    )
  }

  @Test
  fun encodes10ByteAndroidResolutionModeWhilePreservingLegacy9ByteDesktopWire() {
    val autoAndroid = DirectStreamProtocol.encodeVideoConfig(
      width = 0,
      height = 0,
      fps = 60,
      bitrateMbps = 0,
      preferHevc = true,
      useVirtualDisplay = false,
      privacyScreen = false,
      enableCursorCache = true,
      redirectAudio = true,
      lockOnDisconnect = false,
      streamScalePercent = 0,
      blockHostInput = false,
      androidResolutionMode = AndroidResolutionPolicy.WIRE_AUTO,
    )
    assertEquals(10, autoAndroid.size)
    assertEquals(0, ((autoAndroid[0].toInt() and 0xFF) shl 8) or (autoAndroid[1].toInt() and 0xFF))
    assertEquals(0, ((autoAndroid[2].toInt() and 0xFF) shl 8) or (autoAndroid[3].toInt() and 0xFF))
    assertEquals(AndroidResolutionPolicy.WIRE_AUTO, autoAndroid[9].toInt() and 0xFF)

    val nativeAndroid = DirectStreamProtocol.encodeVideoConfig(
      width = 1440,
      height = 3088,
      fps = 60,
      bitrateMbps = 15,
      preferHevc = true,
      useVirtualDisplay = false,
      privacyScreen = false,
      enableCursorCache = true,
      redirectAudio = true,
      lockOnDisconnect = false,
      streamScalePercent = 0,
      blockHostInput = false,
      androidResolutionMode = AndroidResolutionPolicy.WIRE_NATIVE,
    )
    assertEquals(10, nativeAndroid.size)
    assertEquals(1440, ((nativeAndroid[0].toInt() and 0xFF) shl 8) or (nativeAndroid[1].toInt() and 0xFF))
    assertEquals(3088, ((nativeAndroid[2].toInt() and 0xFF) shl 8) or (nativeAndroid[3].toInt() and 0xFF))
    assertEquals(AndroidResolutionPolicy.WIRE_NATIVE, nativeAndroid[9].toInt() and 0xFF)

    val desktopLegacy = DirectStreamProtocol.encodeVideoConfig(
      width = 2560,
      height = 1440,
      fps = 60,
      bitrateMbps = 20,
      preferHevc = true,
    )
    assertEquals(9, desktopLegacy.size)

    val linuxProp = DirectStreamProtocol.encodeVideoConfig(
      width = 2800,
      height = 1752,
      fps = 30,
      bitrateMbps = 5,
      preferHevc = true,
      useVirtualDisplay = true,
      streamScalePercent = 150,
      linuxScaleMode = DirectStreamProtocol.wireCodeForLinuxScaleMode("proportional"),
    )
    assertEquals(10, linuxProp.size)
    assertEquals(DirectStreamProtocol.LINUX_SCALE_MODE_WIRE_PROPORTIONAL, linuxProp[9].toInt() and 0xFF)

    val linuxFrac = DirectStreamProtocol.encodeVideoConfig(
      width = 2800,
      height = 1752,
      fps = 30,
      bitrateMbps = 5,
      preferHevc = true,
      useVirtualDisplay = true,
      streamScalePercent = 150,
      linuxScaleMode = DirectStreamProtocol.wireCodeForLinuxScaleMode("fractional"),
    )
    assertEquals(10, linuxFrac.size)
    assertEquals(DirectStreamProtocol.LINUX_SCALE_MODE_WIRE_FRACTIONAL, linuxFrac[9].toInt() and 0xFF)
  }

  @Test
  fun localMovePreservesRemoteHiddenCursorVisibilityToPreventDragOverlap() {
    assertTrue(DirectStreamEngine.resolveLocalMoveCursorVisible(hasCursorUpdate = false, currentVisible = false))
    assertTrue(DirectStreamEngine.resolveLocalMoveCursorVisible(hasCursorUpdate = true, currentVisible = true))
    assertFalse(DirectStreamEngine.resolveLocalMoveCursorVisible(hasCursorUpdate = true, currentVisible = false))
  }

  @Test
  fun encodesKeyEventNumLockSyncFlagsBackwardsCompatibly() {
    val legacy = DirectStreamProtocol.encodeKeyEvent(0x47, isDown = true, extended = false)
    assertEquals(0x01, legacy[2].toInt() and 0xFF)

    val numOn = DirectStreamProtocol.encodeKeyEvent(
      scancode = 0x47,
      isDown = true,
      extended = false,
      hasNumLock = true,
      numLockOn = true,
    )
    assertEquals(0x0D, numOn[2].toInt() and 0xFF)

    val numOff = DirectStreamProtocol.encodeKeyEvent(
      scancode = 0x47,
      isDown = true,
      extended = false,
      hasNumLock = true,
      numLockOn = false,
    )
    assertEquals(0x05, numOff[2].toInt() and 0xFF)

    val numUp = DirectStreamProtocol.encodeKeyEvent(
      scancode = 0x47,
      isDown = false,
      extended = false,
      hasNumLock = false,
      numLockOn = true,
    )
    assertEquals(0x00, numUp[2].toInt() and 0xFF)
  }

  @Test
  fun encodesUpTo200MbpsAndSliderUsesSlowThenFastCurve() {
    val cfg200 = DirectStreamProtocol.encodeVideoConfig(
      width = 2560,
      height = 1440,
      fps = 120,
      bitrateMbps = 250,
      preferHevc = true,
    )
    assertEquals(200, cfg200[5].toInt() and 0xFF)

    assertEquals(1, com.ldq.rdp.model.ConnectionProfile.sliderProgressToBitrateMbps(0f))
    assertEquals(200, com.ldq.rdp.model.ConnectionProfile.sliderProgressToBitrateMbps(1f))
    val mid = com.ldq.rdp.model.ConnectionProfile.sliderProgressToBitrateMbps(0.5f)
    assertTrue("midpoint should be slow-first (~51 Mbps), got $mid", mid in 45..55)
    for (mbps in 1..200) {
      val p = com.ldq.rdp.model.ConnectionProfile.bitrateMbpsToSliderProgress(mbps)
      assertEquals(mbps, com.ldq.rdp.model.ConnectionProfile.sliderProgressToBitrateMbps(p))
    }
  }

  @Test
  fun encodesSetVideoEncoderAndParsesEncoderListCleanly() {
    val cpuMsg = DirectStreamProtocol.encodeSetVideoEncoder("SW")
    assertEquals("""{"encoder":"cpu"}""", cpuMsg.toString(Charsets.UTF_8))

    val intelMsg = DirectStreamProtocol.encodeSetVideoEncoder("intel")
    assertEquals("""{"encoder":"gpu:intel"}""", intelMsg.toString(Charsets.UTF_8))

    val rawList =
      """{"preferredEncoder":"gpu:intel","activeEncoder":"gpu:intel","activeEncoderName":"Intel Quick Sync","activeCodec":"HEVC","activeIsHardware":true,"cpuAvailable":true,"hardwareEncoders":[{"id":"gpu:nvidia","vendor":"nvidia","adapterName":"NVIDIA GeForce GTX 1070","supportsHevc":true,"supportsH264":true},{"id":"gpu:intel","vendor":"intel","adapterName":"Intel(R) HD Graphics 630","supportsHevc":true,"supportsH264":true}]}"""
        .toByteArray(Charsets.UTF_8)
    val parsed = DirectStreamProtocol.parseEncoderList(rawList)!!
    assertEquals("gpu:intel", parsed.preferredEncoder)
    assertEquals("gpu:intel", parsed.activeEncoder)
    assertEquals("HEVC", parsed.activeCodec)
    assertTrue(parsed.caps.detected)
    assertEquals(2, parsed.caps.hardwareEncoders.size)

    val sub = com.ldq.rdp.model.resolveVideoEncoderSubtitle(
      caps = parsed.caps,
      selectedEncoder = parsed.preferredEncoder,
      activeEncoderName = parsed.activeEncoderName,
      activeCodec = parsed.activeCodec,
    )
    assertTrue(sub.contains("Intel Quick Sync"))
    assertTrue(sub.contains("HEVC"))

    val (multiOpts, multiSel) = com.ldq.rdp.model.buildVideoEncoderOptions(parsed.caps, "gpu:nvidia")
    assertEquals(4, multiOpts.size)
    assertEquals("gpu:nvidia", multiSel)

    val singleCaps = parsed.caps.copy(hardwareEncoders = listOf(parsed.caps.hardwareEncoders[0]))
    val (singleOpts, singleSel) = com.ldq.rdp.model.buildVideoEncoderOptions(singleCaps, "gpu:nvidia")
    assertEquals(2, singleOpts.size)
    assertEquals("", singleSel)

    val zeroCaps = parsed.caps.copy(hardwareEncoders = emptyList())
    val (zeroOpts, zeroSel) = com.ldq.rdp.model.buildVideoEncoderOptions(zeroCaps, "")
    assertEquals(2, zeroOpts.size)
    assertFalse(zeroOpts[0].enabled)
    assertEquals("cpu", zeroSel)

    assertTrue(DirectStreamEngine.resolvePreferHevcFlag(preferHevcSetting = true, decoderSupportsHevc = true))
    assertFalse(DirectStreamEngine.resolvePreferHevcFlag(preferHevcSetting = false, decoderSupportsHevc = true))
    assertFalse(DirectStreamEngine.resolvePreferHevcFlag(preferHevcSetting = true, decoderSupportsHevc = false))

    assertEquals("gpu:vaapi", com.ldq.rdp.model.normalizeVideoEncoderPreference("vaapi"))
    assertEquals("gpu:vaapi", com.ldq.rdp.model.normalizeVideoEncoderPreference("GPU:VAAPI"))
    val winProfile = com.ldq.rdp.model.ConnectionProfile(
      id = "p-win",
      name = "win",
      host = "127.0.0.1",
      hostOs = "windows",
      sessionProtocol = com.ldq.rdp.model.SessionProtocol.DIRECT_STREAM,
    )
    val linuxProfile = winProfile.copy(id = "p-lin", name = "linux", hostOs = "linux")
    val macProfile = winProfile.copy(id = "p-mac", name = "mac", hostOs = "darwin")
    val androidProfile = winProfile.copy(id = "p-and", name = "android", hostOs = "android")
    val rdpProfile = winProfile.copy(id = "p-rdp", sessionProtocol = com.ldq.rdp.model.SessionProtocol.RDP)
    assertTrue(winProfile.supportsHostVideoEncoderSelection)
    assertTrue(linuxProfile.supportsHostVideoEncoderSelection)
    assertFalse(macProfile.supportsHostVideoEncoderSelection)
    assertFalse(androidProfile.supportsHostVideoEncoderSelection)
    assertFalse(rdpProfile.supportsHostVideoEncoderSelection)
  }

  @Test
  fun encodesAndParsesHostImeStateCleanly() {
    val zhState = DirectStreamProtocol.HostImeState(
      mode = DirectStreamProtocol.HostImeInputMode.CHINESE,
      capsLock = false,
      conversionOpen = true,
      label = "com.apple.inputmethod.SCIM.ITABC",
    )
    val zhBytes = DirectStreamProtocol.encodeImeState(zhState)
    assertEquals(zhState, DirectStreamProtocol.parseImeState(zhBytes))

    val enCapsBytes = byteArrayOf(
      DirectStreamProtocol.IME_MODE_ENGLISH.toByte(),
      DirectStreamProtocol.IME_FLAG_CAPS_LOCK.toByte(),
    )
    val parsedEn = DirectStreamProtocol.parseImeState(enCapsBytes)!!
    assertEquals(DirectStreamProtocol.HostImeInputMode.ENGLISH, parsedEn.mode)
    assertTrue(parsedEn.capsLock)
    assertFalse(parsedEn.conversionOpen)
    assertEquals("", parsedEn.label)

    assertEquals(null, DirectStreamProtocol.parseImeState(ByteArray(0)))

    assertEquals(
      DirectStreamProtocol.HostImeInputMode.ENGLISH,
      DirectStreamProtocol.resolveImeToggleTargetMode(DirectStreamProtocol.HostImeInputMode.CHINESE),
    )
    assertEquals(
      DirectStreamProtocol.HostImeInputMode.CHINESE,
      DirectStreamProtocol.resolveImeToggleTargetMode(DirectStreamProtocol.HostImeInputMode.ENGLISH),
    )
    assertEquals(
      DirectStreamProtocol.HostImeInputMode.UNKNOWN,
      DirectStreamProtocol.resolveImeToggleTargetMode(DirectStreamProtocol.HostImeInputMode.UNKNOWN),
    )
    assertEquals(
      DirectStreamProtocol.HostImeInputMode.CHINESE,
      DirectStreamProtocol.parseImeToggle(
        DirectStreamProtocol.encodeImeToggle(DirectStreamProtocol.HostImeInputMode.CHINESE),
      ),
    )
    assertEquals(null, DirectStreamProtocol.parseImeToggle(ByteArray(0)))
  }
}
