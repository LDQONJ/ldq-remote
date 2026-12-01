package com.ldq.rdp.rdp

import com.ldq.rdp.model.DeviceDisplayResolver
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test

class DirectStreamProtocolExtendTest {

  @Test
  fun normalVideoConfigRemainsNineBytesAndClampsHeightTo2400() {
    val payload = DirectStreamProtocol.encodeVideoConfig(
      width = 2560,
      height = 2800,
      fps = 60,
      bitrateMbps = 15,
      preferHevc = true,
      useVirtualDisplay = true,
      privacyScreen = true,
      enableCursorCache = true,
      redirectAudio = true,
      lockOnDisconnect = true,
      streamScalePercent = 150,
    )
    assertEquals(9, payload.size)
    val h = ((payload[2].toInt() and 0xFF) shl 8) or (payload[3].toInt() and 0xFF)
    assertEquals(2400, h)
    val flags = payload[6].toInt() and 0xFF
    assertEquals(0, flags and DirectStreamProtocol.CFG_FLAG_EXTEND_DISPLAY)
    assertTrue((flags and DirectStreamProtocol.CFG_FLAG_PRIVACY_SCREEN) != 0)
    assertTrue((flags and DirectStreamProtocol.CFG_FLAG_LOCK_ON_DISCONNECT) != 0)
  }

  @Test
  fun normalPortraitVideoConfigPreservesPortrait2KAnd4KDimensions() {
    val payload2k = DirectStreamProtocol.encodeVideoConfig(
      width = 1440,
      height = 2560,
      fps = 60,
      bitrateMbps = 15,
      preferHevc = true,
      useVirtualDisplay = true,
    )
    assertEquals(1440, ((payload2k[0].toInt() and 0xFF) shl 8) or (payload2k[1].toInt() and 0xFF))
    assertEquals(2560, ((payload2k[2].toInt() and 0xFF) shl 8) or (payload2k[3].toInt() and 0xFF))

    val payload4k = DirectStreamProtocol.encodeVideoConfig(
      width = 2160,
      height = 3840,
      fps = 60,
      bitrateMbps = 25,
      preferHevc = true,
      useVirtualDisplay = true,
    )
    assertEquals(2160, ((payload4k[0].toInt() and 0xFF) shl 8) or (payload4k[1].toInt() and 0xFF))
    assertEquals(3840, ((payload4k[2].toInt() and 0xFF) shl 8) or (payload4k[3].toInt() and 0xFF))
  }

  @Test
  fun extendVideoConfigUsesTenBytesSupportsPortraitAndDisablesPrivacyOrLock() {
    val payload = DirectStreamProtocol.encodeVideoConfig(
      width = 1752,
      height = 2800,
      fps = 90,
      bitrateMbps = 14,
      preferHevc = true,
      useVirtualDisplay = false,
      privacyScreen = true,
      enableCursorCache = true,
      redirectAudio = true,
      lockOnDisconnect = true,
      streamScalePercent = 175,
      extendDisplay = true,
      extendPlacement = DirectStreamProtocol.EXTEND_PLACEMENT_LEFT,
    )
    assertEquals(10, payload.size)
    val w = ((payload[0].toInt() and 0xFF) shl 8) or (payload[1].toInt() and 0xFF)
    val h = ((payload[2].toInt() and 0xFF) shl 8) or (payload[3].toInt() and 0xFF)
    assertEquals(1752, w)
    assertEquals(2800, h)
    val flags = payload[6].toInt() and 0xFF
    assertTrue((flags and DirectStreamProtocol.CFG_FLAG_EXTEND_DISPLAY) != 0)
    assertTrue((flags and DirectStreamProtocol.CFG_FLAG_VIRTUAL_DISPLAY) != 0)
    assertEquals(0, flags and DirectStreamProtocol.CFG_FLAG_PRIVACY_SCREEN)
    assertEquals(0, flags and DirectStreamProtocol.CFG_FLAG_LOCK_ON_DISCONNECT)
    assertEquals(DirectStreamProtocol.EXTEND_PLACEMENT_LEFT, payload[9].toInt() and 0xFF)
  }

  @Test
  fun encodeTouchFrameCapsContactsAtMaxAndEncodesBigEndianCoords() {
    val contacts = (0 until 15).map { idx ->
      DirectStreamProtocol.TouchContact(
        id = idx,
        phase = if (idx == 0) DirectStreamProtocol.TOUCH_PHASE_DOWN else DirectStreamProtocol.TOUCH_PHASE_MOVE,
        x = 1000 + idx,
        y = 500 + idx,
      )
    }
    val encoded = DirectStreamProtocol.encodeTouchFrame(contacts)
    assertEquals(1 + DirectStreamProtocol.MAX_TOUCH_CONTACTS * 6, encoded.size)
    assertEquals(DirectStreamProtocol.MAX_TOUCH_CONTACTS, encoded[0].toInt() and 0xFF)
    assertEquals(0, encoded[1].toInt() and 0xFF)
    assertEquals(DirectStreamProtocol.TOUCH_PHASE_DOWN, encoded[2].toInt() and 0xFF)
    val firstX = ((encoded[3].toInt() and 0xFF) shl 8) or (encoded[4].toInt() and 0xFF)
    val firstY = ((encoded[5].toInt() and 0xFF) shl 8) or (encoded[6].toInt() and 0xFF)
    assertEquals(1000, firstX)
    assertEquals(500, firstY)
  }

  @Test
  fun parseExtendControlParsesUpdateAndDisconnectJson() {
    val updateJson =
      """{"action":"update","sessionId":"s123","options":{"width":2800,"height":1752,"fps":120,"bitrateMbps":30,"scalePercent":150,"orientation":"portrait","placement":"top","adaptiveCutout":true,"nativeMode":false}}"""
    val ev = DirectStreamProtocol.parseExtendControl(updateJson.toByteArray())
    assertNotNull(ev)
    assertEquals("update", ev!!.action)
    assertEquals("s123", ev.sessionId)
    assertEquals(2800, ev.width)
    assertEquals(1752, ev.height)
    assertEquals(120, ev.fps)
    assertEquals(30, ev.bitrateMbps)
    assertEquals(150, ev.scalePercent)
    assertEquals("portrait", ev.orientation)
    assertEquals("top", ev.placement)
    assertEquals(true, ev.adaptiveCutout)
    assertEquals(false, ev.nativeMode)

    val discJson = """{"action":"disconnect","sessionId":"s123","reason":"host_disconnected"}"""
    val ev2 = DirectStreamProtocol.parseExtendControl(discJson.toByteArray())
    assertNotNull(ev2)
    assertEquals("disconnect", ev2!!.action)
    assertEquals("host_disconnected", ev2.reason)
  }

  @Test
  fun normalizeExtendSizeSupportsPortraitAndCapsAreaBudget() {
    val (lw, lh) = DeviceDisplayResolver.normalizeExtendSize(2800, 1752, "landscape")
    assertEquals(2800, lw)
    assertEquals(1752, lh)

    val (pw, ph) = DeviceDisplayResolver.normalizeExtendSize(2800, 1752, "portrait")
    assertEquals(1752, pw)
    assertEquals(2800, ph)

    val (cw, ch) = DeviceDisplayResolver.normalizeExtendSize(3840, 3840, "landscape")
    assertTrue(cw.toLong() * ch <= DeviceDisplayResolver.MAX_EXTEND_PIXELS)
  }
}
