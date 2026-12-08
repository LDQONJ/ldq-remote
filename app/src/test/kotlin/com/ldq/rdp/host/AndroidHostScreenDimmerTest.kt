package com.ldq.rdp.host

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class AndroidHostScreenDimmerTest {

  private class FakeScreenDimBackend(
    var canWrite: Boolean = true,
    var brightness: Int = 128,
    var mode: Int = ScreenDimmerController.MODE_MANUAL,
    var backup: BrightnessBackupSnapshot? = null,
    var overlayResult: Boolean = true,
    var wakeLockResult: Boolean = true,
    var interactive: Boolean = true,
    var wakeUpResult: Boolean = true,
  ) : ScreenDimBackend {
    val operations = mutableListOf<String>()
    var overlayDimmed = false
    var overlayKeepScreenOn = false
    var wakeLockHeld = false
    var wakeUpCalls = 0

    override fun canWriteSystemSettings(): Boolean = canWrite

    override fun readSystemBrightness(): Int = brightness

    override fun readSystemBrightnessMode(): Int = mode

    override fun writeSystemBrightness(value: Int): Boolean {
      operations.add("brightness:$value")
      if (!canWrite) return false
      brightness = value
      return true
    }

    override fun writeSystemBrightnessMode(mode: Int): Boolean {
      operations.add("mode:$mode")
      if (!canWrite) return false
      this.mode = mode
      return true
    }

    override fun loadBackup(): BrightnessBackupSnapshot? = backup

    override fun saveBackup(snapshot: BrightnessBackupSnapshot) {
      operations.add("save:${snapshot.brightness}:${snapshot.mode}")
      backup = snapshot
    }

    override fun clearBackup() {
      operations.add("clear")
      backup = null
    }

    override fun setOverlayDimmed(dimmed: Boolean): Boolean {
      operations.add("overlay:$dimmed")
      if (!overlayResult) return false
      overlayDimmed = dimmed
      return true
    }

    override fun setOverlayKeepScreenOn(keepOn: Boolean): Boolean {
      operations.add("keepOverlay:$keepOn")
      if (!overlayResult) return false
      overlayKeepScreenOn = keepOn
      return true
    }

    override fun setWakeLockHeld(held: Boolean): Boolean {
      operations.add("wakelock:$held")
      if (held && !wakeLockResult) return false
      wakeLockHeld = held
      return true
    }

    override fun isScreenInteractive(): Boolean = interactive

    override fun wakeUpScreen(): Boolean {
      operations.add("wakeup")
      wakeUpCalls++
      if (wakeUpResult) {
        interactive = true
      }
      return wakeUpResult
    }
  }

  @Test
  fun autoBrightnessBackupOrderAndRestore() {
    val backend = FakeScreenDimBackend(
      canWrite = true,
      brightness = 180,
      mode = ScreenDimmerController.MODE_AUTOMATIC,
    )
    val controller = ScreenDimmerController(backend)

    assertTrue(controller.setDimmed(true))
    assertTrue(controller.isDimmed())
    assertEquals(
      BrightnessBackupSnapshot(180, ScreenDimmerController.MODE_AUTOMATIC),
      backend.backup,
    )
    assertEquals(ScreenDimmerController.MODE_MANUAL, backend.mode)
    assertEquals(0, backend.brightness)

    val modeIndex = backend.operations.indexOf("mode:${ScreenDimmerController.MODE_MANUAL}")
    val dimBrightnessIndex = backend.operations.indexOf("brightness:0")
    assertTrue("mode write should occur", modeIndex >= 0)
    assertTrue("brightness write should occur", dimBrightnessIndex >= 0)
    assertTrue("manual mode must be written before brightness=0", modeIndex < dimBrightnessIndex)

    backend.operations.clear()

    assertTrue(controller.setDimmed(false))
    assertFalse(controller.isDimmed())
    assertNull(backend.backup)
    assertEquals(180, backend.brightness)
    assertEquals(ScreenDimmerController.MODE_AUTOMATIC, backend.mode)

    val restoreBrightnessIndex = backend.operations.indexOf("brightness:180")
    val restoreModeIndex = backend.operations.indexOf("mode:${ScreenDimmerController.MODE_AUTOMATIC}")
    assertTrue("brightness restore should occur", restoreBrightnessIndex >= 0)
    assertTrue("mode restore should occur", restoreModeIndex >= 0)
    assertTrue(
      "brightness must be restored before auto mode",
      restoreBrightnessIndex < restoreModeIndex,
    )
  }

  @Test
  fun manualBrightnessBackupAndRestorePreservesHighValue() {
    val backend = FakeScreenDimBackend(
      canWrite = true,
      brightness = 420,
      mode = ScreenDimmerController.MODE_MANUAL,
    )
    val controller = ScreenDimmerController(backend)

    assertTrue(controller.setDimmed(true))
    assertEquals(0, backend.brightness)
    assertEquals(
      BrightnessBackupSnapshot(420, ScreenDimmerController.MODE_MANUAL),
      backend.backup,
    )

    assertTrue(controller.setDimmed(false))
    assertEquals(420, backend.brightness)
    assertEquals(ScreenDimmerController.MODE_MANUAL, backend.mode)
    assertNull(backend.backup)
  }

  @Test
  fun idempotentDoubleDimPreservesOriginalBackup() {
    val backend = FakeScreenDimBackend(
      canWrite = true,
      brightness = 200,
      mode = ScreenDimmerController.MODE_AUTOMATIC,
    )
    val controller = ScreenDimmerController(backend)

    assertTrue(controller.setDimmed(true))
    backend.brightness = 15
    assertTrue(controller.setDimmed(true))

    assertTrue(controller.isDimmed())
    assertEquals(
      BrightnessBackupSnapshot(200, ScreenDimmerController.MODE_AUTOMATIC),
      backend.backup,
    )

    assertTrue(controller.setDimmed(false))
    assertEquals(200, backend.brightness)
    assertEquals(ScreenDimmerController.MODE_AUTOMATIC, backend.mode)
    assertNull(backend.backup)
  }

  @Test
  fun restorePendingBackupIfNeededRecoversAfterCrash() {
    val backend = FakeScreenDimBackend(
      canWrite = true,
      brightness = 0,
      mode = ScreenDimmerController.MODE_MANUAL,
      backup = BrightnessBackupSnapshot(150, ScreenDimmerController.MODE_AUTOMATIC),
    )
    val controller = ScreenDimmerController(backend)

    controller.restorePendingBackupIfNeeded()

    assertFalse(controller.isDimmed())
    assertEquals(150, backend.brightness)
    assertEquals(ScreenDimmerController.MODE_AUTOMATIC, backend.mode)
    assertNull(backend.backup)

    val restoreBrightnessIndex = backend.operations.indexOf("brightness:150")
    val restoreModeIndex = backend.operations.indexOf("mode:${ScreenDimmerController.MODE_AUTOMATIC}")
    assertTrue(restoreBrightnessIndex >= 0 && restoreModeIndex > restoreBrightnessIndex)
  }

  @Test
  fun overlayFallbackWhenWriteSettingsUnavailable() {
    val backend = FakeScreenDimBackend(
      canWrite = false,
      brightness = 140,
      mode = ScreenDimmerController.MODE_AUTOMATIC,
      overlayResult = true,
    )
    val controller = ScreenDimmerController(backend)

    assertTrue(controller.setDimmed(true))
    assertTrue(controller.isDimmed())
    assertTrue(backend.overlayDimmed)
    assertEquals(140, backend.brightness)
    assertEquals(ScreenDimmerController.MODE_AUTOMATIC, backend.mode)
    assertNull(backend.backup)

    assertTrue(controller.setDimmed(false))
    assertFalse(controller.isDimmed())
    assertFalse(backend.overlayDimmed)
  }

  @Test
  fun keepUnlockedAcquiresWakeLockAndOverlayAndReleasesCleanly() {
    val backend = FakeScreenDimBackend(
      overlayResult = true,
      wakeLockResult = true,
    )
    val controller = ScreenDimmerController(backend)

    assertTrue(controller.setKeepUnlocked(true))
    assertTrue(controller.isKeepUnlocked())
    assertTrue(backend.wakeLockHeld)
    assertTrue(backend.overlayKeepScreenOn)

    assertTrue(controller.setKeepUnlocked(true))
    assertEquals(1, backend.operations.count { it == "wakelock:true" })

    assertTrue(controller.setKeepUnlocked(false))
    assertFalse(controller.isKeepUnlocked())
    assertFalse(backend.wakeLockHeld)
    assertFalse(backend.overlayKeepScreenOn)
  }

  @Test
  fun keepUnlockedWorksWithWakeLockWhenOverlayUnavailable() {
    val backend = FakeScreenDimBackend(
      overlayResult = false,
      wakeLockResult = true,
    )
    val controller = ScreenDimmerController(backend)

    assertTrue(controller.setKeepUnlocked(true))
    assertTrue(controller.isKeepUnlocked())
    assertTrue(backend.wakeLockHeld)
    assertFalse(backend.overlayKeepScreenOn)

    assertTrue(controller.setKeepUnlocked(false))
    assertFalse(controller.isKeepUnlocked())
    assertFalse(backend.wakeLockHeld)
  }

  @Test
  fun keepUnlockedAndDimScreenOperateIndependently() {
    val backend = FakeScreenDimBackend(
      canWrite = false,
      overlayResult = true,
      wakeLockResult = true,
    )
    val controller = ScreenDimmerController(backend)

    assertTrue(controller.setKeepUnlocked(true))
    assertTrue(controller.setDimmed(true))
    assertTrue(controller.isKeepUnlocked())
    assertTrue(controller.isDimmed())
    assertTrue(backend.overlayKeepScreenOn)
    assertTrue(backend.overlayDimmed)
    assertTrue(backend.wakeLockHeld)

    assertTrue(controller.setDimmed(false))
    assertFalse(controller.isDimmed())
    assertFalse(backend.overlayDimmed)
    assertTrue(controller.isKeepUnlocked())
    assertTrue(backend.overlayKeepScreenOn)
    assertTrue(backend.wakeLockHeld)

    assertTrue(controller.setKeepUnlocked(false))
    assertFalse(controller.isKeepUnlocked())
    assertFalse(backend.overlayKeepScreenOn)
    assertFalse(backend.wakeLockHeld)
  }

  @Test
  fun wakeScreenCallsBackendOnlyWhenNonInteractive() {
    val backend = FakeScreenDimBackend(interactive = true)
    val controller = ScreenDimmerController(backend)

    assertTrue(controller.isScreenInteractive())
    assertTrue(controller.wakeScreen())
    assertEquals(0, backend.wakeUpCalls)

    backend.interactive = false
    assertFalse(controller.isScreenInteractive())
    assertTrue(controller.wakeScreen())
    assertEquals(1, backend.wakeUpCalls)
    assertTrue(controller.isScreenInteractive())
  }
}
