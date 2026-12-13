package com.ldq.rdp.input

import com.ldq.rdp.rdp.DirectStreamProtocol
import kotlin.math.atan2
import kotlin.math.cos
import kotlin.math.roundToInt
import kotlin.math.sin

/**
 * Pure-Kotlin state machine translating Android stylus/S Pen hover & stroke telemetry
 * into Windows native `MSG_PEN_INPUT` (`PT_PEN` / Windows Ink) events, with built-in
 * palm rejection while the stylus is hovering, touching, or within a brief post-lift cooldown.
 */
class WindowsNativeStylusController(
  enabled: Boolean = false,
  sideButtonAsEraser: Boolean = false,
  var palmRejectionCooldownMs: Long = DEFAULT_PALM_REJECTION_COOLDOWN_MS,
) {
  enum class StylusAction {
    HOVER_ENTER,
    HOVER_MOVE,
    HOVER_EXIT,
    DOWN,
    MOVE,
    UP,
    CANCEL,
  }

  data class StylusSample(
    val xPx: Float,
    val yPx: Float,
    val pressure: Float = 0f,
    val tiltRad: Float = 0f,
    val orientationRad: Float = 0f,
    val barrelPressed: Boolean = false,
    val isHardwareEraser: Boolean = false,
    val eventTimeMs: Long = 0L,
    val isHistorical: Boolean = false,
  )

  @Volatile
  var enabled: Boolean = enabled
    private set

  @Volatile
  var sideButtonAsEraser: Boolean = sideButtonAsEraser
    private set

  private var hovering: Boolean = false
  private var inContact: Boolean = false
  private var lastStylusActivityMs: Long = Long.MIN_VALUE

  private var lastHoverStreamX: Int = -1
  private var lastHoverStreamY: Int = -1
  private var lastHoverFlags: Int = -1
  private var lastHoverTiltX: Int = Int.MIN_VALUE
  private var lastHoverTiltY: Int = Int.MIN_VALUE

  private var lastContactStreamX: Int = 0
  private var lastContactStreamY: Int = 0
  private var lastContactFlags: Int = -1
  private var lastContactEventTimeMs: Long = Long.MIN_VALUE

  fun updateConfig(enabled: Boolean, sideButtonAsEraser: Boolean): DirectStreamProtocol.PenInputEvent? {
    this.sideButtonAsEraser = sideButtonAsEraser
    if (this.enabled != enabled) {
      this.enabled = enabled
      if (!enabled) {
        lastStylusActivityMs = Long.MIN_VALUE
        return cancelIfActive()
      }
    }
    return null
  }

  fun isStylusActive(): Boolean = enabled && (hovering || inContact)

  fun isInContact(): Boolean = enabled && inContact

  /**
   * Returns true when finger touch events should be suppressed because the stylus is hovering,
   * writing, or just lifted within [palmRejectionCooldownMs] (palm rejection).
   */
  fun shouldRejectFingerTouch(eventTimeMs: Long): Boolean {
    if (!enabled) return false
    if (hovering || inContact) return true
    val lastMs = lastStylusActivityMs
    if (lastMs == Long.MIN_VALUE) return false
    val elapsed = eventTimeMs - lastMs
    return elapsed in 0L until palmRejectionCooldownMs
  }

  fun onStylusEvent(
    action: StylusAction,
    sample: StylusSample,
    viewW: Int,
    viewH: Int,
    desktopW: Int,
    desktopH: Int,
  ): DirectStreamProtocol.PenInputEvent? {
    if (!enabled || viewW <= 0 || viewH <= 0 || desktopW <= 0 || desktopH <= 0) {
      return if (action == StylusAction.CANCEL || action == StylusAction.HOVER_EXIT) {
        cancelIfActive()
      } else {
        null
      }
    }

    if (action != StylusAction.CANCEL) {
      lastStylusActivityMs = sample.eventTimeMs
    }

    val useEraser = sample.isHardwareEraser || (sideButtonAsEraser && sample.barrelPressed)
    val useBarrel = sample.barrelPressed && !useEraser
    val hasTilt = sample.tiltRad.isFinite() && sample.tiltRad > 1e-4f
    val (tiltX, tiltY) = if (hasTilt) {
      convertTiltToWin32Degrees(sample.tiltRad, sample.orientationRad)
    } else {
      0 to 0
    }

    var baseFlags = 0
    if (useBarrel) baseFlags = baseFlags or DirectStreamProtocol.PEN_FLAG_BARREL
    if (useEraser) {
      baseFlags = baseFlags or DirectStreamProtocol.PEN_FLAG_INVERTED or DirectStreamProtocol.PEN_FLAG_ERASER
    }
    if (hasTilt) baseFlags = baseFlags or DirectStreamProtocol.PEN_FLAG_HAS_TILT

    val inBounds = sample.xPx >= 0f && sample.xPx < viewW && sample.yPx >= 0f && sample.yPx < viewH
    val sx = mapViewCoordToStream(sample.xPx, viewW, desktopW)
    val sy = mapViewCoordToStream(sample.yPx, viewH, desktopH)

    return when (action) {
      StylusAction.HOVER_ENTER,
      StylusAction.HOVER_MOVE -> {
        if (inContact) return null
        if (!inBounds) {
          return exitHoverIfHovering()
        }
        if (hovering &&
          sx == lastHoverStreamX &&
          sy == lastHoverStreamY &&
          baseFlags == lastHoverFlags &&
          tiltX == lastHoverTiltX &&
          tiltY == lastHoverTiltY
        ) {
          return null
        }
        hovering = true
        lastHoverStreamX = sx
        lastHoverStreamY = sy
        lastHoverFlags = baseFlags
        lastHoverTiltX = tiltX
        lastHoverTiltY = tiltY
        DirectStreamProtocol.PenInputEvent(
          phase = DirectStreamProtocol.PEN_PHASE_HOVER,
          flags = baseFlags,
          x = sx,
          y = sy,
          pressure = 0,
          tiltX = tiltX,
          tiltY = tiltY,
          eventTimeMs = sample.eventTimeMs and 0xFFFFFFFFL,
        )
      }

      StylusAction.HOVER_EXIT -> {
        // On Android / Samsung One UI, ACTION_HOVER_EXIT is emitted as part of hover->contact
        // transitions and can interleave with ACTION_DOWN. Never abort an active physical contact
        // stroke on HOVER_EXIT; contact ends only on UP or CANCEL.
        if (inContact) {
          null
        } else {
          exitHoverIfHovering()
        }
      }

      StylusAction.DOWN -> {
        if (!inBounds) return null
        val pressure = convertPressureToWin32(sample.pressure, inContact = true)
        val downFlags = baseFlags or DirectStreamProtocol.PEN_FLAG_HAS_PRESSURE
        hovering = true
        inContact = true
        clearHoverDedupe()
        lastContactStreamX = sx
        lastContactStreamY = sy
        lastContactFlags = downFlags
        lastContactEventTimeMs = if (sample.eventTimeMs > 0L) sample.eventTimeMs else Long.MIN_VALUE
        DirectStreamProtocol.PenInputEvent(
          phase = DirectStreamProtocol.PEN_PHASE_DOWN,
          flags = downFlags,
          x = sx,
          y = sy,
          pressure = pressure,
          tiltX = tiltX,
          tiltY = tiltY,
          eventTimeMs = sample.eventTimeMs and 0xFFFFFFFFL,
        )
      }

      StylusAction.MOVE -> {
        if (!inContact) return null
        val pressure = convertPressureToWin32(sample.pressure, inContact = true)
        val moveFlags = baseFlags or DirectStreamProtocol.PEN_FLAG_HAS_PRESSURE
        val dx = sx - lastContactStreamX
        val dy = sy - lastContactStreamY
        val distSq = dx * dx + dy * dy
        val flagsChanged = moveFlags != lastContactFlags
        val hasValidTime = lastContactEventTimeMs != Long.MIN_VALUE && sample.eventTimeMs > 0L
        val dtMs = if (hasValidTime) sample.eventTimeMs - lastContactEventTimeMs else Long.MAX_VALUE

        // Always suppress zero-displacement MOVE samples mid-stroke (even if pressure shifted):
        // emitting (dx=0, dy=0) tells Windows DirectInk velocity abruptly dropped to 0, causing
        // quadratic wet-ink predictors to whip backwards.
        if (distSq == 0 && !flagsChanged) {
          return null
        }
        // Only retain historical intermediate samples on very fast sweeping arcs (>= 20px and >= 6ms);
        // normal and brisk strokes stay 1 clean sample per VSYNC with zero burst jitter.
        if (sample.isHistorical && !flagsChanged && (distSq < 400 || (hasValidTime && dtMs < 6L))) {
          return null
        }
        // Never emit non-historical moves closer than 6ms apart unless the pen moved >= 20px,
        // and require >= 3px displacement when faster than 60Hz (< 16ms) to eliminate 1-2px
        // integer stair-step tangent oscillation on straight lines.
        if (!sample.isHistorical && !flagsChanged && hasValidTime) {
          if (dtMs in 0L until 6L && distSq < 400) {
            return null
          }
          if (dtMs in 0L until 16L && distSq < 9) {
            return null
          }
        }

        lastContactStreamX = sx
        lastContactStreamY = sy
        lastContactFlags = moveFlags
        if (sample.eventTimeMs > 0L) {
          lastContactEventTimeMs = sample.eventTimeMs
        }
        DirectStreamProtocol.PenInputEvent(
          phase = DirectStreamProtocol.PEN_PHASE_MOVE,
          flags = moveFlags,
          x = sx,
          y = sy,
          pressure = pressure,
          tiltX = tiltX,
          tiltY = tiltY,
          eventTimeMs = sample.eventTimeMs and 0xFFFFFFFFL,
        )
      }

      StylusAction.UP -> {
        if (!inContact) return null
        inContact = false
        hovering = true
        val cx = lastContactStreamX
        val cy = lastContactStreamY
        lastContactFlags = -1
        lastContactEventTimeMs = Long.MIN_VALUE
        clearHoverDedupe()
        lastHoverStreamX = cx
        lastHoverStreamY = cy
        DirectStreamProtocol.PenInputEvent(
          phase = DirectStreamProtocol.PEN_PHASE_UP,
          flags = baseFlags,
          x = cx,
          y = cy,
          pressure = 0,
          tiltX = tiltX,
          tiltY = tiltY,
          eventTimeMs = sample.eventTimeMs and 0xFFFFFFFFL,
        )
      }

      StylusAction.CANCEL -> cancelIfActive()
    }
  }

  fun exitHoverIfHovering(): DirectStreamProtocol.PenInputEvent? {
    if (!hovering || inContact) return null
    val hx = lastHoverStreamX.coerceAtLeast(0)
    val hy = lastHoverStreamY.coerceAtLeast(0)
    hovering = false
    clearHoverDedupe()
    return DirectStreamProtocol.PenInputEvent(
      phase = DirectStreamProtocol.PEN_PHASE_HOVER_EXIT,
      x = hx,
      y = hy,
    )
  }

  fun cancelIfActive(): DirectStreamProtocol.PenInputEvent? {
    if (!hovering && !inContact) return null
    val cx = if (inContact) lastContactStreamX else lastHoverStreamX.coerceAtLeast(0)
    val cy = if (inContact) lastContactStreamY else lastHoverStreamY.coerceAtLeast(0)
    hovering = false
    inContact = false
    lastContactFlags = -1
    lastContactEventTimeMs = Long.MIN_VALUE
    clearHoverDedupe()
    return DirectStreamProtocol.PenInputEvent(
      phase = DirectStreamProtocol.PEN_PHASE_CANCEL,
      x = cx,
      y = cy,
    )
  }

  fun resetLocalState() {
    hovering = false
    inContact = false
    lastStylusActivityMs = Long.MIN_VALUE
    lastContactFlags = -1
    lastContactEventTimeMs = Long.MIN_VALUE
    clearHoverDedupe()
  }

  private fun clearHoverDedupe() {
    lastHoverStreamX = -1
    lastHoverStreamY = -1
    lastHoverFlags = -1
    lastHoverTiltX = Int.MIN_VALUE
    lastHoverTiltY = Int.MIN_VALUE
  }

  companion object {
    const val DEFAULT_PALM_REJECTION_COOLDOWN_MS = 320L

    fun mapViewCoordToStream(px: Float, viewSpan: Int, desktopSpan: Int): Int {
      val vw = viewSpan.coerceAtLeast(1).toFloat()
      val maxDest = (desktopSpan - 1).coerceAtLeast(0)
      val clampedPx = px.coerceIn(0f, vw)
      return ((clampedPx / vw) * desktopSpan).roundToInt().coerceIn(0, maxDest)
    }

    fun convertPressureToWin32(rawPressure: Float, inContact: Boolean): Int {
      if (!inContact) return 0
      val norm = if (rawPressure.isFinite()) rawPressure.coerceIn(0f, 1f) else 0.5f
      val scaled = (norm * 1024f).roundToInt()
      return scaled.coerceIn(1, 1024)
    }

    /**
     * Converts Android `AXIS_TILT` (radians from surface normal, `0..PI/2`) and
     * `AXIS_ORIENTATION` (radians clockwise from negative Y / screen top, `-PI..PI`)
     * into Win32 `POINTER_PEN_INFO.tiltX` / `tiltY` planar degrees (`-90..90`).
     */
    fun convertTiltToWin32Degrees(tiltRad: Float, orientationRad: Float): Pair<Int, Int> {
      if (!tiltRad.isFinite() || tiltRad <= 1e-4f) return 0 to 0
      val clampedTilt = tiltRad.coerceIn(0f, (Math.PI / 2.0).toFloat()).toDouble()
      val ori = if (orientationRad.isFinite()) orientationRad.toDouble() else 0.0
      val r = sin(clampedTilt)
      val z = cos(clampedTilt)
      val x = sin(-ori) * r
      val y = cos(-ori) * r
      val tiltX = Math.toDegrees(atan2(x, z)).roundToInt().coerceIn(-90, 90)
      val tiltY = Math.toDegrees(atan2(y, z)).roundToInt().coerceIn(-90, 90)
      return tiltX to tiltY
    }
  }
}
