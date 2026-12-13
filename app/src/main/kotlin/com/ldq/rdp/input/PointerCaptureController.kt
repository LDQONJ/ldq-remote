package com.ldq.rdp.input

import android.view.MotionEvent
import com.ldq.rdp.rdp.RdpMouseButton
import kotlin.math.roundToInt

/**
 * Thread-safe state machine that converts Android relative pointer deltas into clamped Windows
 * desktop coordinates and derives exact button press/release transitions from MotionEvent masks.
 */
class PointerCaptureController(
  desktopWidth: Int,
  desktopHeight: Int,
  var sensitivity: Float = 1.0f,
  var touchpadSensitivity: Float = 1.0f,
) {
  @Volatile
  var desktopWidth: Int = desktopWidth.coerceAtLeast(1)
    private set

  @Volatile
  var desktopHeight: Int = desktopHeight.coerceAtLeast(1)
    private set

  private var cursorXFloat: Float = (this.desktopWidth / 2f)
  private var cursorYFloat: Float = (this.desktopHeight / 2f)
  private var lastButtonMask: Int = 0

  val cursorX: Int
    @Synchronized get() = cursorXFloat.roundToInt().coerceIn(0, desktopWidth - 1)

  val cursorY: Int
    @Synchronized get() = cursorYFloat.roundToInt().coerceIn(0, desktopHeight - 1)

  @Synchronized
  fun updateDesktopSize(width: Int, height: Int) {
    val oldW = desktopWidth.coerceAtLeast(1)
    val oldH = desktopHeight.coerceAtLeast(1)
    val nextW = width.coerceAtLeast(1)
    val nextH = height.coerceAtLeast(1)
    if (oldW != nextW || oldH != nextH) {
      cursorXFloat = (cursorXFloat / oldW.toFloat()) * nextW.toFloat()
      cursorYFloat = (cursorYFloat / oldH.toFloat()) * nextH.toFloat()
    }
    desktopWidth = nextW
    desktopHeight = nextH
    clampCursor()
  }

  @Synchronized
  fun moveRelative(
    deltaX: Float,
    deltaY: Float,
    sensitivityOverride: Float = sensitivity,
  ): Pair<Int, Int> {
    cursorXFloat += deltaX * sensitivityOverride
    cursorYFloat += deltaY * sensitivityOverride
    clampCursor()
    return cursorX to cursorY
  }

  /** Moves the cursor using the full-screen touchpad sensitivity rather than physical mouse sensitivity. */
  @Synchronized
  fun moveTouchpadRelative(deltaX: Float, deltaY: Float): Pair<Int, Int> =
    moveRelative(deltaX, deltaY, sensitivityOverride = touchpadSensitivity)

  @Synchronized
  fun moveAbsolute(viewX: Float, viewY: Float, viewWidth: Int, viewHeight: Int): Pair<Int, Int> {
    if (viewWidth <= 0 || viewHeight <= 0) return cursorX to cursorY
    cursorXFloat = (viewX / viewWidth.toFloat()) * (desktopWidth - 1)
    cursorYFloat = (viewY / viewHeight.toFloat()) * (desktopHeight - 1)
    clampCursor()
    return cursorX to cursorY
  }

  /**
   * Computes button press/release transitions by diffing Android's current buttonState bitmask
   * against the previously observed mask so duplicate ACTION_DOWN + ACTION_BUTTON_PRESS events
   * never double-trigger a click.
   */
  @Synchronized
  fun diffButtonChanges(newButtonMask: Int): List<Pair<RdpMouseButton, Boolean>> {
    val changed = lastButtonMask xor newButtonMask
    if (changed == 0) return emptyList()
    lastButtonMask = newButtonMask

    return buildList {
      BUTTON_MAP.forEach { (androidMask, rdpButton) ->
        if ((changed and androidMask) != 0) {
          val isDown = (newButtonMask and androidMask) != 0
          add(rdpButton to isDown)
        }
      }
    }
  }

  @Synchronized
  fun resetButtons(): List<RdpMouseButton> {
    if (lastButtonMask == 0) return emptyList()
    val released = buildList {
      BUTTON_MAP.forEach { (androidMask, rdpButton) ->
        if ((lastButtonMask and androidMask) != 0) {
          add(rdpButton)
        }
      }
    }
    lastButtonMask = 0
    return released
  }

  private fun clampCursor() {
    cursorXFloat = cursorXFloat.coerceIn(0f, (desktopWidth - 1).toFloat())
    cursorYFloat = cursorYFloat.coerceIn(0f, (desktopHeight - 1).toFloat())
  }

  companion object {
    private val BUTTON_MAP = listOf(
      MotionEvent.BUTTON_PRIMARY to RdpMouseButton.LEFT,
      MotionEvent.BUTTON_SECONDARY to RdpMouseButton.RIGHT,
      MotionEvent.BUTTON_TERTIARY to RdpMouseButton.MIDDLE,
      MotionEvent.BUTTON_BACK to RdpMouseButton.X1,
      MotionEvent.BUTTON_FORWARD to RdpMouseButton.X2,
    )
  }
}
