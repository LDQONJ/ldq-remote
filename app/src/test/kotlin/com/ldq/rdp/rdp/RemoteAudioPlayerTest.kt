package com.ldq.rdp.rdp

import java.util.ArrayDeque
import org.junit.Assert.assertEquals
import org.junit.Test

class RemoteAudioPlayerTest {
  @Test
  fun trimsExcessAudioBacklogAndResetsOnDiscontinuity() {
    val q = ArrayDeque<DirectStreamProtocol.AudioFramePacket>()
    for (i in 1..9) {
      RemoteAudioPlayer.enqueueIntoQueue(
        q,
        DirectStreamProtocol.AudioFramePacket(
          ptsUs = i * 21333L,
          seq = i.toLong(),
          discontinuity = false,
          data = byteArrayOf(i.toByte()),
        ),
      )
    }
    // Queue trimmed cleanly from 9 down to latest 2 frames (seq 8, 9) to keep latency tight.
    assertEquals(listOf(8L, 9L), q.map { it.seq })

    RemoteAudioPlayer.enqueueIntoQueue(
      q,
      DirectStreamProtocol.AudioFramePacket(
        ptsUs = 250000L,
        seq = 10L,
        discontinuity = false,
        data = byteArrayOf(10),
      ),
    )
    assertEquals(listOf(8L, 9L, 10L), q.map { it.seq })

    // Discontinuity trims prior queued frames down to 1 before appending resume frame.
    RemoteAudioPlayer.enqueueIntoQueue(
      q,
      DirectStreamProtocol.AudioFramePacket(
        ptsUs = 999000L,
        seq = 11L,
        discontinuity = true,
        data = byteArrayOf(11),
      ),
    )
    assertEquals(listOf(10L, 11L), q.map { it.seq })
  }

  @Test
  fun audioVolumeGainCurveIsMonotonicAndClamped() {
    assertEquals(0f, DirectStreamProtocol.audioVolumePercentToGain(-10), 0.0001f)
    assertEquals(0f, DirectStreamProtocol.audioVolumePercentToGain(0), 0.0001f)
    assertEquals(1f, DirectStreamProtocol.audioVolumePercentToGain(100), 0.0001f)
    assertEquals(1f, DirectStreamProtocol.audioVolumePercentToGain(180), 0.0001f)
    val g25 = DirectStreamProtocol.audioVolumePercentToGain(25)
    val g50 = DirectStreamProtocol.audioVolumePercentToGain(50)
    val g75 = DirectStreamProtocol.audioVolumePercentToGain(75)
    assertEquals(0.125f, g25, 0.001f)
    assertEquals(0.35355f, g50, 0.001f)
    assert(g25 < g50 && g50 < g75 && g75 < 1f)
  }
}
