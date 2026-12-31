package com.ldq.rdp.rdp

import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.SessionProtocol
import com.ldq.rdp.model.TransportMode
import java.util.concurrent.ConcurrentLinkedQueue
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executor
import java.util.concurrent.TimeUnit
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class StreamMicrophoneTest {
  private val direct = Executor { it.run() }

  @Test fun rdpNeedsBothProfileConsentAndPermission() {
    val profile = ConnectionProfile(name = "test", host = "localhost", redirectAudio = false)
    fun args(p: ConnectionProfile, permission: Boolean) =
      FreeRdpEngine.buildFreeRdpArgs(p, hasH264 = true, canRecord = permission).toList()
    val mic = "/microphone:sys:opensles"
    val enabled = profile.copy(redirectMicrophone = true)
    assertTrue(mic !in args(profile, true))
    assertTrue(mic !in args(enabled, false))
    assertTrue(mic in args(enabled, true) && "/sound" !in args(enabled, true))
    assertTrue(mic !in args(enabled.copy(sessionProtocol = SessionProtocol.DIRECT_STREAM), true))
    assertTrue(mic !in args(enabled.copy(hostOs = "android"), true))
  }

  @Test fun sessionEditsCannotTransferMicrophoneAccess() {
    val direct = ConnectionProfile(
      name = "test", host = "pc-a", transportMode = TransportMode.DIRECT_TCP, redirectMicrophone = true,
    )
    fun sendsMic(old: ConnectionProfile, edited: ConnectionProfile): Boolean {
      val next = edited.retainRdpMicrophoneFrom(old)
      return "/microphone:sys:opensles" in FreeRdpEngine.buildFreeRdpArgs(next, hasH264 = true, canRecord = true)
    }
    assertTrue(sendsMic(direct, direct.copy(host = "PC-A", width = 1280)))
    assertTrue(!sendsMic(direct, direct.copy(host = "pc-b")))
    assertTrue(!sendsMic(direct, direct.copy(port = 3391)))
    assertTrue(!sendsMic(direct, direct.copy(transportMode = TransportMode.P2P_FIRST)))
    assertTrue(!sendsMic(direct.copy(redirectMicrophone = false), direct))
    assertTrue(!direct.copy(sessionProtocol = SessionProtocol.DIRECT_STREAM)
      .retainRdpMicrophoneFrom(direct).redirectMicrophone)

    val paired = direct.copy(transportMode = TransportMode.P2P_FIRST, peerCertFingerprint = "A".repeat(64))
    assertTrue(sendsMic(paired, paired.copy(transportMode = TransportMode.RELAY_ONLY, tunnelServer = "relay-b")))
    assertTrue(!sendsMic(paired, paired.copy(transportMode = TransportMode.DIRECT_TCP)))
    assertTrue(!sendsMic(paired, paired.copy(peerCertFingerprint = "B".repeat(64))))
    assertTrue(!sendsMic(paired, paired.copy(tunnelRoom = "other")))
  }

  @Test fun requiresFreshAckAndExpires() {
    var now = 0L
    var opened = false
    val mic = StreamMicrophone(direct, { now }) { _, _ -> opened = true }
    val writes = mutableListOf<Pair<Int, ByteArray>>()
    mic.start { type, body -> writes += type to body }
    assertEquals(0x23, writes.first().first)
    assertArrayEquals(byteArrayOf(0, 0, 0, 1, 1), writes.first().second)
    mic.onStatus(byteArrayOf(0, 0, 0, 1))
    mic.onStatus(byteArrayOf(0, 0, 0, 1, 1, 1))
    assertEquals(MicState.WAITING, mic.state.value)
    mic.stop()
    assertArrayEquals(byteArrayOf(0, 0, 0, 1, 0), writes.last().second)
    mic.start { _, _ -> }
    mic.onStatus(writes.first().second)
    assertEquals(MicState.WAITING, mic.state.value)
    now = 3000
    mic.onStatus(byteArrayOf(0, 0, 0, 2, 1))
    assertEquals(MicState.TIMEOUT, mic.state.value)
    assertTrue(!opened)
  }

  @Test fun hostErrorsNeverStartRecording() {
    for ((code, state) in mapOf(2 to MicState.NO_CABLE, 3 to MicState.BUSY,
      4 to MicState.REMOTE_ERROR, 5 to MicState.DEFAULT_SPEAKER, 255 to MicState.REMOTE_ERROR)) {
      val mic = StreamMicrophone(direct, { 0L }) { _, _ -> error("unexpected capture") }
      mic.start { _, _ -> }
      mic.onStatus(byteArrayOf(0, 0, 0, 1, code.toByte()))
      assertEquals(state, mic.state.value)
    }
  }

  @Test fun capturesOnlyOnceAndDropsQueuedAudioOnStop() {
    val queue = ConcurrentLinkedQueue<Runnable>()
    val writes = mutableListOf<Pair<Int, ByteArray>>()
    val emitted = CountDownLatch(1)
    var now = 0L
    val mic = StreamMicrophone(Executor { queue.add(it) }, { now }) { _, emit ->
      repeat(100) { emit(ByteArray(640) { it.toByte() }) }
      emitted.countDown()
    }
    mic.start { type, data -> writes += type to data }
    queue.remove().run()
    val start = writes.first().second
    mic.onStatus(start)
    assertTrue(emitted.await(2, TimeUnit.SECONDS))
    assertEquals(1, queue.size)
    now = 2200
    mic.onStatus(start)
    now = 4000
    mic.checkTimeout()
    assertEquals(MicState.STREAMING, mic.state.value)
    now = 5200
    mic.checkTimeout()
    while (queue.isNotEmpty()) queue.remove().run()
    assertEquals(MicState.TIMEOUT, mic.state.value)
    assertEquals(listOf(0x23, 0x23), writes.map { it.first })
  }

  @Test fun localFailureReleasesRemoteDevice() {
    val stopped = CountDownLatch(1)
    val mic = StreamMicrophone(direct, { 0L }) { _, _ -> throw SecurityException("permission revoked") }
    mic.start { type, body ->
      if (type == 0x23 && body.contentEquals(byteArrayOf(0, 0, 0, 1, 0))) stopped.countDown()
    }
    mic.onStatus(byteArrayOf(0, 0, 0, 1, 1))
    assertTrue(stopped.await(2, TimeUnit.SECONDS))
    mic.onStatus(byteArrayOf(0, 0, 0, 1, 1))
    assertEquals(MicState.LOCAL_ERROR, mic.state.value)
  }

  @Test fun pcmMatchesWindowsWireFormat() {
    val pcm = ByteArray(640) { (it * 13).toByte() }
    val done = CountDownLatch(1)
    val mic = StreamMicrophone(direct, { 0L }) { _, emit -> emit(pcm) }
    mic.start { type, data ->
      if (type == 0x25) {
        assertArrayEquals(byteArrayOf(0, 0, 0, 1) + pcm, data)
        done.countDown()
      }
    }
    mic.onStatus(byteArrayOf(0, 0, 0, 1, 1))
    assertTrue(done.await(2, TimeUnit.SECONDS))
    mic.stop()
  }

  @Test fun opusSendsSixByteControlAndEncodedFramesAndLiveRestarts() {
    val pcm = ByteArray(640) { (it * 7).toByte() }
    val fakeOpus = byteArrayOf(0x78, 0x01, 0x02, 0x03, 0x04)
    val encodedLatch = CountDownLatch(1)
    var closedCount = 0
    val controls = mutableListOf<ByteArray>()
    var emittedFrame: ByteArray? = null

    val mic = StreamMicrophone(
      sender = direct,
      now = { 0L },
      record = { active, emit ->
        if (active()) emit(pcm)
      },
      createOpusEncoder = {
        object : MicFrameEncoder {
          override fun encode(pcm16le: ByteArray): ByteArray = fakeOpus
          override fun close() { closedCount++ }
        }
      },
    )
    mic.start(DirectStreamProtocol.MIC_CODEC_OPUS) { type, data ->
      if (type == DirectStreamProtocol.MSG_MIC_CONTROL) {
        controls += data
      } else if (type == DirectStreamProtocol.MSG_MIC_FRAME) {
        emittedFrame = data
        encodedLatch.countDown()
      }
    }
    assertEquals(1, controls.size)
    assertArrayEquals(byteArrayOf(0, 0, 0, 1, 1, 1), controls.first())

    mic.onStatus(byteArrayOf(0, 0, 0, 1, 1))
    assertTrue(encodedLatch.await(2, TimeUnit.SECONDS))
    assertArrayEquals(byteArrayOf(0, 0, 0, 1) + fakeOpus, emittedFrame)

    // Live-switching back to PCM sends stop(1) + 5-byte PCM start(2)
    mic.restartIfActive(DirectStreamProtocol.MIC_CODEC_PCM) { type, data ->
      if (type == DirectStreamProtocol.MSG_MIC_CONTROL) controls += data
    }
    assertEquals(3, controls.size)
    assertArrayEquals(byteArrayOf(0, 0, 0, 1, 0), controls[1])
    assertArrayEquals(byteArrayOf(0, 0, 0, 2, 1), controls[2])
    assertEquals(MicState.WAITING, mic.state.value)
    mic.stop()
    assertTrue(closedCount >= 1)
  }

  @Test fun opusEncoderInitFailureStopsRemoteGracefully() {
    val stopped = CountDownLatch(1)
    val mic = StreamMicrophone(
      sender = direct,
      now = { 0L },
      record = { _, _ -> error("should not capture without encoder") },
      createOpusEncoder = { null },
    )
    mic.start(DirectStreamProtocol.MIC_CODEC_OPUS) { type, data ->
      if (type == DirectStreamProtocol.MSG_MIC_CONTROL && data.contentEquals(byteArrayOf(0, 0, 0, 1, 0))) {
        stopped.countDown()
      }
    }
    mic.onStatus(byteArrayOf(0, 0, 0, 1, 1))
    assertTrue(stopped.await(2, TimeUnit.SECONDS))
    assertEquals(MicState.LOCAL_ERROR, mic.state.value)
  }

  @Test fun micLevelCurveMatchesSpec() {
    assertEquals(0f, computeMicLevelFromPcm16(ByteArray(0)), 0.0001f)
    assertEquals(0f, computeMicLevelFromPcm16(ByteArray(640)), 0.0001f)

    val midPcm = ByteArray(640)
    for (i in 0 until 320) {
      val s = if ((i and 1) == 0) 1840 else -1840
      midPcm[i * 2] = (s and 0xFF).toByte()
      midPcm[i * 2 + 1] = ((s ushr 8) and 0xFF).toByte()
    }
    val midLevel = computeMicLevelFromPcm16(midPcm)
    assertTrue("expected midLevel in (0.50, 0.65), got $midLevel", midLevel > 0.50f && midLevel < 0.65f)

    val loudPcm = ByteArray(640)
    for (i in 0 until 320) {
      val s = 24000
      loudPcm[i * 2] = (s and 0xFF).toByte()
      loudPcm[i * 2 + 1] = ((s ushr 8) and 0xFF).toByte()
    }
    assertEquals(1f, computeMicLevelFromPcm16(loudPcm), 0.0001f)
  }

  @Test fun linuxHostSupportsStreamMicrophoneAndUsesNativeHints() {
    val win = ConnectionProfile(name = "w", host = "127.0.0.1", hostOs = "windows", sessionProtocol = SessionProtocol.DIRECT_STREAM)
    val linux = ConnectionProfile(name = "l", host = "127.0.0.1", hostOs = "linux", sessionProtocol = SessionProtocol.DIRECT_STREAM)
    val mac = ConnectionProfile(name = "m", host = "127.0.0.1", hostOs = "darwin", sessionProtocol = SessionProtocol.DIRECT_STREAM)
    val android = ConnectionProfile(name = "a", host = "127.0.0.1", hostOs = "android", sessionProtocol = SessionProtocol.DIRECT_STREAM)
    val linuxRdp = linux.copy(sessionProtocol = SessionProtocol.RDP)

    assertTrue(win.supportsStreamMicrophone)
    assertTrue(linux.supportsStreamMicrophone)
    assertTrue(mac.supportsStreamMicrophone)
    assertTrue(!android.supportsStreamMicrophone)
    assertTrue(!linuxRdp.supportsStreamMicrophone)

    assertTrue(MicState.STREAMING.hintForHost(isLinuxHost = false).contains("CABLE Output"))
    assertTrue(MicState.STREAMING.hintForHost(isLinuxHost = true).contains("LDQ Remote Microphone"))
    assertTrue(MicState.STREAMING.hintForHost(isLinuxHost = false, isMacOsHost = true).contains("LDQ Remote Microphone"))
    assertTrue(MicState.NO_CABLE.hintForHost(isLinuxHost = false).contains("VB-CABLE"))
    assertTrue(MicState.NO_CABLE.hintForHost(isLinuxHost = true).contains("PipeWire"))
    assertTrue(MicState.NO_CABLE.hintForHost(isLinuxHost = false, isMacOsHost = true).contains("虚拟麦克风驱动"))
  }
}
