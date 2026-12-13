package com.ldq.rdp.input

import com.ldq.rdp.rdp.DirectStreamProtocol
import kotlin.math.roundToInt

/**
 * Stateful direct-touch bounds filter for tablet-to-Android control sessions.
 *
 * Unlike a physical phone where lifting/sliding past the glass edge stops touch delivery, a floating
 * or letterboxed viewport on a tablet continues delivering `ACTION_MOVE` events outside `[0, viewW) x [0, viewH)`.
 * Clamping those out-of-bounds moves to the screen border makes Android Accessibility strokes stall at
 * the edge (`dw - 1`), ruining swipe fling velocity and causing launcher page-flip snapback.
 *
 * When an active pointer moves outside the video bounds, this filter clips the final segment to the
 * boundary, emits an immediate [DirectStreamProtocol.TOUCH_PHASE_UP], and drops further clamped move/up
 * packets for that pointer until a fresh down gesture begins.
 */
class DirectTouchBoundsFilter {
  data class RawPointer(
    val id: Int,
    val xPx: Float,
    val yPx: Float,
  )

  private val activePointers = HashMap<Int, Pair<Float, Float>>()
  private val pendingOutsidePointers = HashMap<Int, Pair<Float, Float>>()
  private val exitedPointerIds = HashSet<Int>()

  fun reset() {
    activePointers.clear()
    pendingOutsidePointers.clear()
    exitedPointerIds.clear()
  }

  /**
   * Emits [DirectStreamProtocol.TOUCH_PHASE_CANCEL] for every currently active native touch contact
   * and resets internal tracking state so remote touch slots cannot stay stuck when a gesture is
   * promoted to a local multi-finger shortcut or interrupted.
   */
  fun cancelAllActiveContacts(
    viewW: Int,
    viewH: Int,
    desktopW: Int,
    desktopH: Int,
  ): List<DirectStreamProtocol.TouchContact> {
    if (activePointers.isEmpty()) {
      reset()
      return emptyList()
    }
    val vw = viewW.coerceAtLeast(1).toFloat()
    val vh = viewH.coerceAtLeast(1).toFloat()
    val dw = desktopW.coerceAtLeast(1)
    val dh = desktopH.coerceAtLeast(1)
    val contacts = activePointers.entries.map { (id, pos) ->
      DirectStreamProtocol.TouchContact(
        id = id and 0xFF,
        phase = DirectStreamProtocol.TOUCH_PHASE_CANCEL,
        x = toStreamCoord(pos.first.coerceIn(0f, vw), vw, dw),
        y = toStreamCoord(pos.second.coerceIn(0f, vh), vh, dh),
      )
    }
    reset()
    return contacts
  }

  fun registerSynthesizedDown(
    pointerId: Int,
    xPx: Float,
    yPx: Float,
    viewW: Int,
    viewH: Int,
  ) {
    if (viewW <= 0 || viewH <= 0) return
    val id = pointerId and 0xFF
    val vw = viewW.toFloat()
    val vh = viewH.toFloat()
    pendingOutsidePointers.remove(id)
    exitedPointerIds.remove(id)
    activePointers[id] = xPx.coerceIn(0f, vw) to yPx.coerceIn(0f, vh)
  }

  fun filterFrame(
    actionMasked: Int,
    actionIndex: Int,
    pointers: List<RawPointer>,
    viewW: Int,
    viewH: Int,
    desktopW: Int,
    desktopH: Int,
  ): List<DirectStreamProtocol.TouchContact> {
    if (pointers.isEmpty() || viewW <= 0 || viewH <= 0 || desktopW <= 0 || desktopH <= 0) {
      if (actionMasked == ACTION_UP || actionMasked == ACTION_CANCEL) {
        reset()
      }
      return emptyList()
    }

    if (actionMasked == ACTION_DOWN) {
      reset()
    }

    val vw = viewW.toFloat()
    val vh = viewH.toFloat()
    val count = pointers.size.coerceAtMost(DirectStreamProtocol.MAX_TOUCH_CONTACTS)
    val contacts = ArrayList<DirectStreamProtocol.TouchContact>(count)

    for (i in 0 until count) {
      val p = pointers[i]
      val id = p.id and 0xFF
      val rawPhase = when (actionMasked) {
        ACTION_DOWN,
        ACTION_POINTER_DOWN ->
          if (i == actionIndex) DirectStreamProtocol.TOUCH_PHASE_DOWN else DirectStreamProtocol.TOUCH_PHASE_MOVE
        ACTION_UP,
        ACTION_POINTER_UP ->
          if (i == actionIndex) DirectStreamProtocol.TOUCH_PHASE_UP else DirectStreamProtocol.TOUCH_PHASE_MOVE
        ACTION_CANCEL -> DirectStreamProtocol.TOUCH_PHASE_CANCEL
        else -> DirectStreamProtocol.TOUCH_PHASE_MOVE
      }

      if (rawPhase == DirectStreamProtocol.TOUCH_PHASE_DOWN) {
        exitedPointerIds.remove(id)
        if (isOutOfBounds(p.xPx, p.yPx, vw, vh)) {
          activePointers.remove(id)
          pendingOutsidePointers[id] = p.xPx to p.yPx
          continue
        }
        pendingOutsidePointers.remove(id)
        val cx = p.xPx.coerceIn(0f, vw)
        val cy = p.yPx.coerceIn(0f, vh)
        activePointers[id] = cx to cy
        contacts.add(
          DirectStreamProtocol.TouchContact(
            id = id,
            phase = DirectStreamProtocol.TOUCH_PHASE_DOWN,
            x = toStreamCoord(cx, vw, desktopW),
            y = toStreamCoord(cy, vh, desktopH),
          ),
        )
        continue
      }

      if (id in exitedPointerIds) {
        if (rawPhase == DirectStreamProtocol.TOUCH_PHASE_UP || rawPhase == DirectStreamProtocol.TOUCH_PHASE_CANCEL) {
          exitedPointerIds.remove(id)
          activePointers.remove(id)
        }
        continue
      }

      val pendingOutside = pendingOutsidePointers[id]
      if (pendingOutside != null) {
        if (rawPhase == DirectStreamProtocol.TOUCH_PHASE_UP || rawPhase == DirectStreamProtocol.TOUCH_PHASE_CANCEL) {
          pendingOutsidePointers.remove(id)
          if (rawPhase == DirectStreamProtocol.TOUCH_PHASE_UP && !isOutOfBounds(p.xPx, p.yPx, vw, vh)) {
            val (entryX, entryY) = clipEntryToBounds(pendingOutside.first, pendingOutside.second, p.xPx, p.yPx, vw, vh)
            contacts.add(
              DirectStreamProtocol.TouchContact(
                id = id,
                phase = DirectStreamProtocol.TOUCH_PHASE_DOWN,
                x = toStreamCoord(entryX, vw, desktopW),
                y = toStreamCoord(entryY, vh, desktopH),
              ),
            )
            contacts.add(
              DirectStreamProtocol.TouchContact(
                id = id,
                phase = DirectStreamProtocol.TOUCH_PHASE_UP,
                x = toStreamCoord(p.xPx, vw, desktopW),
                y = toStreamCoord(p.yPx, vh, desktopH),
              ),
            )
          }
          continue
        }
        if (isOutOfBounds(p.xPx, p.yPx, vw, vh)) {
          pendingOutsidePointers[id] = p.xPx to p.yPx
          continue
        }
        pendingOutsidePointers.remove(id)
        val (entryX, entryY) = clipEntryToBounds(pendingOutside.first, pendingOutside.second, p.xPx, p.yPx, vw, vh)
        val entrySx = toStreamCoord(entryX, vw, desktopW)
        val entrySy = toStreamCoord(entryY, vh, desktopH)
        val curSx = toStreamCoord(p.xPx, vw, desktopW)
        val curSy = toStreamCoord(p.yPx, vh, desktopH)
        activePointers[id] = p.xPx to p.yPx
        contacts.add(
          DirectStreamProtocol.TouchContact(
            id = id,
            phase = DirectStreamProtocol.TOUCH_PHASE_DOWN,
            x = entrySx,
            y = entrySy,
          ),
        )
        if (curSx != entrySx || curSy != entrySy) {
          contacts.add(
            DirectStreamProtocol.TouchContact(
              id = id,
              phase = DirectStreamProtocol.TOUCH_PHASE_MOVE,
              x = curSx,
              y = curSy,
            ),
          )
        }
        continue
      }

      val prev = activePointers[id]
      if (rawPhase == DirectStreamProtocol.TOUCH_PHASE_UP || rawPhase == DirectStreamProtocol.TOUCH_PHASE_CANCEL) {
        activePointers.remove(id)
        val outOfBounds = p.xPx < 0f || p.xPx >= vw || p.yPx < 0f || p.yPx >= vh
        val (fx, fy) = if (rawPhase == DirectStreamProtocol.TOUCH_PHASE_UP && outOfBounds) {
          if (prev != null) {
            clipExitToBounds(prev.first, prev.second, p.xPx, p.yPx, vw, vh)
          } else {
            p.xPx.coerceIn(0f, vw) to p.yPx.coerceIn(0f, vh)
          }
        } else {
          p.xPx.coerceIn(0f, vw) to p.yPx.coerceIn(0f, vh)
        }
        contacts.add(
          DirectStreamProtocol.TouchContact(
            id = id,
            phase = rawPhase,
            x = toStreamCoord(fx, vw, desktopW),
            y = toStreamCoord(fy, vh, desktopH),
          ),
        )
        continue
      }

      val outOfBounds = p.xPx < 0f || p.xPx >= vw || p.yPx < 0f || p.yPx >= vh
      if (outOfBounds) {
        activePointers.remove(id)
        exitedPointerIds.add(id)
        val (exitX, exitY) = if (prev != null) {
          clipExitToBounds(prev.first, prev.second, p.xPx, p.yPx, vw, vh)
        } else {
          p.xPx.coerceIn(0f, vw) to p.yPx.coerceIn(0f, vh)
        }
        contacts.add(
          DirectStreamProtocol.TouchContact(
            id = id,
            phase = DirectStreamProtocol.TOUCH_PHASE_UP,
            x = toStreamCoord(exitX, vw, desktopW),
            y = toStreamCoord(exitY, vh, desktopH),
          ),
        )
      } else {
        activePointers[id] = p.xPx to p.yPx
        contacts.add(
          DirectStreamProtocol.TouchContact(
            id = id,
            phase = DirectStreamProtocol.TOUCH_PHASE_MOVE,
            x = toStreamCoord(p.xPx, vw, desktopW),
            y = toStreamCoord(p.yPx, vh, desktopH),
          ),
        )
      }
    }

    if ((actionMasked == ACTION_UP || actionMasked == ACTION_CANCEL) && pointers.size <= 1) {
      reset()
    }

    return contacts
  }

  private fun isOutOfBounds(xPx: Float, yPx: Float, vw: Float, vh: Float): Boolean =
    xPx < 0f || xPx >= vw || yPx < 0f || yPx >= vh

  internal fun clipEntryToBounds(
    x0: Float,
    y0: Float,
    x1: Float,
    y1: Float,
    vw: Float,
    vh: Float,
  ): Pair<Float, Float> {
    var bestT = 0f
    val dx = x1 - x0
    val dy = y1 - y0
    if (x0 < 0f && dx > 0f) {
      val t = ((0f - x0) / dx).coerceIn(0f, 1f)
      if (t > bestT) bestT = t
    } else if (x0 >= vw && dx < 0f) {
      val t = ((vw - x0) / dx).coerceIn(0f, 1f)
      if (t > bestT) bestT = t
    }
    if (y0 < 0f && dy > 0f) {
      val t = ((0f - y0) / dy).coerceIn(0f, 1f)
      if (t > bestT) bestT = t
    } else if (y0 >= vh && dy < 0f) {
      val t = ((vh - y0) / dy).coerceIn(0f, 1f)
      if (t > bestT) bestT = t
    }
    val ex = (x0 + dx * bestT).coerceIn(0f, vw)
    val ey = (y0 + dy * bestT).coerceIn(0f, vh)
    return ex to ey
  }

  internal fun clipExitToBounds(
    x0: Float,
    y0: Float,
    x1: Float,
    y1: Float,
    vw: Float,
    vh: Float,
  ): Pair<Float, Float> {
    var bestT = 1f
    val dx = x1 - x0
    val dy = y1 - y0
    if (x1 < 0f) {
      val t = if (dx < 0f) ((0f - x0) / dx).coerceIn(0f, 1f) else 0f
      if (t < bestT) bestT = t
    } else if (x1 >= vw) {
      val t = if (dx > 0f) ((vw - x0) / dx).coerceIn(0f, 1f) else 0f
      if (t < bestT) bestT = t
    }
    if (y1 < 0f) {
      val t = if (dy < 0f) ((0f - y0) / dy).coerceIn(0f, 1f) else 0f
      if (t < bestT) bestT = t
    } else if (y1 >= vh) {
      val t = if (dy > 0f) ((vh - y0) / dy).coerceIn(0f, 1f) else 0f
      if (t < bestT) bestT = t
    }
    val ex = (x0 + dx * bestT).coerceIn(0f, vw)
    val ey = (y0 + dy * bestT).coerceIn(0f, vh)
    return ex to ey
  }

  private fun toStreamCoord(px: Float, viewSpan: Float, desktopSpan: Int): Int {
    val maxDest = (desktopSpan - 1).coerceAtLeast(0)
    return ((px / viewSpan) * desktopSpan).roundToInt().coerceIn(0, maxDest)
  }

  companion object {
    const val ACTION_DOWN = 0
    const val ACTION_UP = 1
    const val ACTION_MOVE = 2
    const val ACTION_CANCEL = 3
    const val ACTION_POINTER_DOWN = 5
    const val ACTION_POINTER_UP = 6
  }
}
