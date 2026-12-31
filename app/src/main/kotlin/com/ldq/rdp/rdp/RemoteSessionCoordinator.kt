package com.ldq.rdp.rdp

import android.content.Context
import android.content.res.Configuration
import android.graphics.Bitmap
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.provider.Settings
import android.widget.Toast
import com.ldq.rdp.data.ProfileRepository
import com.ldq.rdp.input.PointerCaptureController
import com.ldq.rdp.model.AndroidResolutionPolicy
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.PortForwardRule
import com.ldq.rdp.model.RelayServerEntry
import com.ldq.rdp.model.SessionProtocol
import com.ldq.rdp.model.TransportMode
import com.ldq.rdp.model.normalizeHostOs
import com.ldq.rdp.tunnel.TunnelClientManager
import com.ldq.rdp.ui.session.FloatingSessionOverlay
import com.ldq.rdp.ui.session.FloatingSessionService
import com.ldq.rdp.ui.session.FullscreenTransitionBridgeOverlay
import com.ldq.rdp.ui.session.InteractiveAndroidFloatingWindow
import com.ldq.rdp.ui.session.RemoteSessionActivity
import com.ldq.rdp.ui.session.hasLiveStreamResolutionMismatch
import java.util.concurrent.atomic.AtomicLong
import kotlin.math.abs
import kotlin.math.min
import kotlin.math.roundToInt
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch

/**
 * Pure sizing and boundary math for the draggable / double-tap-resizable floating session window.
 */
object FloatingWindowGeometry {
  enum class DockEdge {
    NONE,
    LEFT,
    RIGHT,
  }

  data class DockReleaseDecision(
    val targetX: Int,
    val targetY: Int,
    val dockEdge: DockEdge,
  )

  data class WindowBounds(
    val x: Int,
    val y: Int,
    val width: Int,
    val height: Int,
  )

  enum class ResizeCorner {
    TOP_LEFT,
    TOP_RIGHT,
    BOTTOM_LEFT,
    BOTTOM_RIGHT,
  }

  data class PopupWindowSize(
    val windowWidth: Int,
    val windowHeight: Int,
    val videoWidth: Int,
    val videoHeight: Int,
  )

  fun shouldDefaultOpenAndroidInPopup(
    isAndroidHost: Boolean,
    smallestScreenWidthDp: Int,
    hasOverlayPermission: Boolean,
  ): Boolean = isAndroidHost && smallestScreenWidthDp >= 600 && hasOverlayPermission

  fun computeAndroidPopupSize(
    screenWidthPx: Int,
    screenHeightPx: Int,
    density: Float,
    remoteWidth: Int,
    remoteHeight: Int,
    chromeHeightPx: Int,
    preferredHeightFraction: Float = 0.74f,
  ): PopupWindowSize {
    val safeScreenW = screenWidthPx.coerceAtLeast(320)
    val safeScreenH = screenHeightPx.coerceAtLeast(320)
    val safeDensity = density.coerceAtLeast(1f)
    val safeChrome = chromeHeightPx.coerceAtLeast(0)
    val aspect = remoteWidth.coerceAtLeast(1).toFloat() / remoteHeight.coerceAtLeast(1).toFloat()

    val minW = (200f * safeDensity).roundToInt().coerceAtMost((safeScreenW * 0.86f).roundToInt())
    val maxW = (safeScreenW * 0.86f).roundToInt().coerceAtLeast(minW)
    val usableH = (safeScreenH - (32f * safeDensity).roundToInt())
      .coerceAtLeast((260f * safeDensity).roundToInt())
      .coerceAtMost(safeScreenH)
    val minVideoH = (160f * safeDensity).roundToInt().coerceAtMost((usableH - safeChrome).coerceAtLeast(80))
    val maxVideoH = (usableH - safeChrome).coerceAtLeast(minVideoH)

    val effectiveFraction = if (safeScreenW >= safeScreenH) {
      preferredHeightFraction.coerceIn(0.38f, 0.90f)
    } else {
      preferredHeightFraction.coerceIn(0.38f, 0.78f)
    }
    val desiredTotalH = (safeScreenH * effectiveFraction).roundToInt().coerceIn(safeChrome + minVideoH, usableH)
    var videoH = (desiredTotalH - safeChrome).coerceIn(minVideoH, maxVideoH)
    var videoW = (videoH * aspect).roundToInt()

    if (videoW > maxW) {
      videoW = maxW
      videoH = (videoW / aspect).roundToInt().coerceIn(minVideoH, maxVideoH)
      videoW = (videoH * aspect).roundToInt().coerceIn(minW, maxW)
    } else if (videoW < minW) {
      videoW = minW
      videoH = (videoW / aspect).roundToInt()
      if (videoH > maxVideoH) {
        videoH = maxVideoH
        videoW = (videoH * aspect).roundToInt().coerceIn(120, maxW)
      }
    }
    val winW = videoW.coerceAtLeast(120)
    val winH = (videoH + safeChrome).coerceAtMost(usableH).coerceAtLeast(120)
    return PopupWindowSize(
      windowWidth = winW,
      windowHeight = winH,
      videoWidth = winW,
      videoHeight = (winH - safeChrome).coerceAtLeast(1),
    )
  }

  fun computeResizedPopupSize(
    startVideoWidthPx: Int,
    deltaXPx: Float,
    deltaYPx: Float,
    screenWidthPx: Int,
    screenHeightPx: Int,
    density: Float,
    remoteWidth: Int,
    remoteHeight: Int,
    chromeHeightPx: Int,
    minWindowWidthPx: Int? = null,
    minVideoHeightPx: Int? = null,
  ): PopupWindowSize {
    val safeScreenW = screenWidthPx.coerceAtLeast(320)
    val safeScreenH = screenHeightPx.coerceAtLeast(320)
    val safeDensity = density.coerceAtLeast(1f)
    val safeChrome = chromeHeightPx.coerceAtLeast(0)
    val aspect = remoteWidth.coerceAtLeast(1).toFloat() / remoteHeight.coerceAtLeast(1).toFloat()

    val defaultMinW = (200f * safeDensity).roundToInt().coerceAtMost((safeScreenW * 0.86f).roundToInt())
    val minW = (minWindowWidthPx ?: defaultMinW).coerceIn(88, (safeScreenW * 0.86f).roundToInt().coerceAtLeast(88))
    val maxW = (safeScreenW * 0.86f).roundToInt().coerceAtLeast(minW)
    val usableH = (safeScreenH - (32f * safeDensity).roundToInt())
      .coerceAtLeast((260f * safeDensity).roundToInt())
      .coerceAtMost(safeScreenH)
    val defaultMinVideoH = (160f * safeDensity).roundToInt().coerceAtMost((usableH - safeChrome).coerceAtLeast(80))
    val minVideoH = (minVideoHeightPx ?: defaultMinVideoH).coerceIn(60, (usableH - safeChrome).coerceAtLeast(60))
    val maxVideoH = (usableH - safeChrome).coerceAtLeast(minVideoH)

    val deltaFromH = deltaYPx * aspect
    val wAbs = abs(deltaXPx)
    val hAbs = abs(deltaFromH)
    val denom = wAbs + hAbs
    val effectiveDeltaW = if (denom < 0.001f) 0f else (deltaXPx * wAbs + deltaFromH * hAbs) / denom
    var videoW = (startVideoWidthPx + effectiveDeltaW).roundToInt().coerceIn(minW, maxW)
    var videoH = (videoW / aspect).roundToInt()
    if (videoH > maxVideoH) {
      videoH = maxVideoH
      videoW = (videoH * aspect).roundToInt().coerceIn(minW, maxW)
    } else if (videoH < minVideoH) {
      videoH = minVideoH
      videoW = (videoH * aspect).roundToInt().coerceIn(minW, maxW)
    }
    videoH = (videoW / aspect).roundToInt().coerceIn(minVideoH, maxVideoH)
    val winH = (videoH + safeChrome).coerceAtMost(usableH)
    return PopupWindowSize(
      windowWidth = videoW.coerceAtLeast(88),
      windowHeight = winH.coerceAtLeast(100),
      videoWidth = videoW.coerceAtLeast(88),
      videoHeight = (winH - safeChrome).coerceAtLeast(1),
    )
  }

  fun computeCompactDockBounds(
    edge: DockEdge,
    anchorCenterY: Int,
    screenWidthPx: Int,
    screenHeightPx: Int,
    topInsetPx: Int,
    bottomInsetPx: Int,
    density: Float,
  ): WindowBounds {
    val safeDensity = density.coerceAtLeast(1f)
    val pillW = (34f * safeDensity).roundToInt().coerceAtLeast(24)
    val pillH = (92f * safeDensity).roundToInt().coerceAtLeast(60)
    val marginY = (12f * safeDensity).roundToInt()
    val minY = topInsetPx.coerceAtLeast(marginY)
    val maxY = (screenHeightPx - pillH - bottomInsetPx.coerceAtLeast(marginY)).coerceAtLeast(minY)
    val targetX = if (edge == DockEdge.LEFT) 0 else (screenWidthPx - pillW).coerceAtLeast(0)
    val targetY = (anchorCenterY - pillH / 2).coerceIn(minY, maxY)
    return WindowBounds(x = targetX, y = targetY, width = pillW, height = pillH)
  }

  fun computeRestoredBoundsFromDock(
    edge: DockEdge,
    pillCenterY: Int,
    expandedWidth: Int,
    expandedHeight: Int,
    screenWidthPx: Int,
    screenHeightPx: Int,
    topInsetPx: Int,
    bottomInsetPx: Int,
    marginPx: Int,
  ): WindowBounds {
    val safeW = expandedWidth.coerceAtMost(screenWidthPx).coerceAtLeast(120)
    val safeH = expandedHeight.coerceAtMost(screenHeightPx).coerceAtLeast(120)
    val safeMargin = marginPx.coerceAtLeast(0)
    val minX = safeMargin
    val maxX = (screenWidthPx - safeW - safeMargin).coerceAtLeast(minX)
    val minY = topInsetPx.coerceAtLeast(safeMargin)
    val maxY = (screenHeightPx - safeH - bottomInsetPx.coerceAtLeast(safeMargin)).coerceAtLeast(minY)
    val targetX = if (edge == DockEdge.LEFT) minX else maxX
    val targetY = (pillCenterY - safeH / 2).coerceIn(minY, maxY)
    return WindowBounds(x = targetX, y = targetY, width = safeW, height = safeH)
  }

  fun defaultPeekWidthPx(density: Float): Int = (28f * density.coerceAtLeast(1f)).roundToInt()

  fun defaultPeekHeightPx(density: Float): Int = (84f * density.coerceAtLeast(1f)).roundToInt()

  fun computeDockedWindowSize(
    screenWidthPx: Int,
    screenHeightPx: Int,
    density: Float,
    curWidth: Int,
    curHeight: Int,
    peekWidthPx: Int = defaultPeekWidthPx(density),
  ): Pair<Int, Int> {
    val safeCurW = curWidth.coerceAtLeast(1)
    val safeCurH = curHeight.coerceAtLeast(1)
    val (_, refH) = computeWindowSize(
      screenWidthPx = screenWidthPx,
      screenHeightPx = screenHeightPx,
      density = density,
      remoteWidth = 16,
      remoteHeight = 9,
      large = false,
    )
    if (safeCurH <= refH) {
      return safeCurW to safeCurH
    }
    val scale = refH.toFloat() / safeCurH.toFloat()
    val minW = (peekWidthPx * 2).coerceAtLeast(80)
    return (safeCurW * scale).roundToInt().coerceAtLeast(minW) to refH
  }

  fun computeUniformDockTabBounds(
    edge: DockEdge,
    anchorCenterY: Int,
    screenWidthPx: Int,
    screenHeightPx: Int,
    topInsetPx: Int,
    bottomInsetPx: Int,
    density: Float,
    marginPx: Int = (12f * density.coerceAtLeast(1f)).roundToInt(),
  ): WindowBounds {
    val safeScreenW = screenWidthPx.coerceAtLeast(320)
    val safeScreenH = screenHeightPx.coerceAtLeast(320)
    val safeMargin = marginPx.coerceAtLeast(0)
    val peekW = defaultPeekWidthPx(density)
    val maxAvailH = (safeScreenH - topInsetPx.coerceAtLeast(safeMargin) - bottomInsetPx.coerceAtLeast(safeMargin))
      .coerceAtLeast(32)
    val peekH = defaultPeekHeightPx(density).coerceIn(32, maxAvailH)
    val minY = topInsetPx.coerceAtLeast(safeMargin)
    val maxY = (safeScreenH - peekH - bottomInsetPx.coerceAtLeast(safeMargin)).coerceAtLeast(minY)
    val targetY = (anchorCenterY - peekH / 2).coerceIn(minY, maxY)
    val targetX = if (edge == DockEdge.RIGHT) (safeScreenW - peekW) else 0
    return WindowBounds(x = targetX, y = targetY, width = peekW, height = peekH)
  }

  fun dockedX(
    edge: DockEdge,
    winWidth: Int,
    screenWidth: Int,
    peekWidthPx: Int,
  ): Int {
    val safePeek = peekWidthPx.coerceIn(16, (winWidth / 2).coerceAtLeast(16))
    return when (edge) {
      DockEdge.LEFT -> -(winWidth - safePeek)
      DockEdge.RIGHT -> screenWidth - safePeek
      DockEdge.NONE -> 0
    }
  }

  fun computeWindowSize(
    screenWidthPx: Int,
    screenHeightPx: Int,
    density: Float,
    remoteWidth: Int,
    remoteHeight: Int,
    large: Boolean,
  ): Pair<Int, Int> {
    val safeScreenW = screenWidthPx.coerceAtLeast(320)
    val safeScreenH = screenHeightPx.coerceAtLeast(320)
    val safeDensity = density.coerceAtLeast(1f)
    val isLandscape = safeScreenW >= safeScreenH

    val minW = ((if (large) 260f else 180f) * safeDensity).roundToInt()
    val maxW = if (isLandscape) {
      ((if (large) 660f else 420f) * safeDensity).roundToInt()
        .coerceAtMost((safeScreenW * if (large) 0.72f else 0.50f).roundToInt())
    } else {
      (safeScreenW * if (large) 0.92f else 0.74f).roundToInt()
    }
    val ratio = if (isLandscape) {
      if (large) 0.54f else 0.34f
    } else {
      if (large) 0.86f else 0.58f
    }

    var width = (safeScreenW * ratio).roundToInt().coerceIn(minW.coerceAtMost(maxW), maxW)
    val aspect = remoteWidth.coerceAtLeast(1).toFloat() / remoteHeight.coerceAtLeast(1).toFloat()
    var height = (width / aspect).roundToInt().coerceAtLeast(1)

    val maxH = (safeScreenH * if (large) 0.78f else 0.52f).roundToInt().coerceAtLeast(120)
    if (height > maxH) {
      height = maxH
      width = (height * aspect).roundToInt().coerceIn(120, safeScreenW)
    }
    return width.coerceAtLeast(120) to height.coerceAtLeast(80)
  }

  fun clampPosition(
    x: Int,
    y: Int,
    winWidth: Int,
    winHeight: Int,
    screenWidth: Int,
    screenHeight: Int,
    marginPx: Int = 0,
  ): Pair<Int, Int> {
    val safeMargin = marginPx.coerceAtLeast(0)
    val maxX = (screenWidth - winWidth - safeMargin).coerceAtLeast(safeMargin)
    val maxY = (screenHeight - winHeight - safeMargin).coerceAtLeast(safeMargin)
    return x.coerceIn(safeMargin, maxX) to y.coerceIn(safeMargin, maxY)
  }

  fun clampDragPosition(
    x: Int,
    y: Int,
    winWidth: Int,
    winHeight: Int,
    screenWidth: Int,
    screenHeight: Int,
    peekWidthPx: Int,
    topInsetPx: Int = 0,
    bottomInsetPx: Int = 0,
  ): Pair<Int, Int> {
    val safePeek = peekWidthPx.coerceIn(16, (winWidth / 2).coerceAtLeast(16))
    val minX = -(winWidth - safePeek)
    val maxX = (screenWidth - safePeek).coerceAtLeast(minX)
    val minY = topInsetPx.coerceAtLeast(0)
    val maxY = (screenHeight - winHeight - bottomInsetPx.coerceAtLeast(0)).coerceAtLeast(minY)
    return x.coerceIn(minX, maxX) to y.coerceIn(minY, maxY)
  }

  fun decideReleaseTarget(
    currentX: Int,
    currentY: Int,
    velocityX: Float,
    wasDocked: DockEdge,
    winWidth: Int,
    winHeight: Int,
    screenWidth: Int,
    screenHeight: Int,
    peekWidthPx: Int,
    marginPx: Int,
    topInsetPx: Int,
    bottomInsetPx: Int,
    density: Float,
  ): DockReleaseDecision {
    val safeDensity = density.coerceAtLeast(1f)
    val safePeek = peekWidthPx.coerceIn(16, (winWidth / 2).coerceAtLeast(16))
    val minY = topInsetPx.coerceAtLeast(marginPx)
    val maxY = (screenHeight - winHeight - bottomInsetPx.coerceAtLeast(marginPx)).coerceAtLeast(minY)
    val clampedY = currentY.coerceIn(minY, maxY)

    val minInsideX = marginPx.coerceAtLeast(0)
    val maxInsideX = (screenWidth - winWidth - minInsideX).coerceAtLeast(minInsideX)
    val restLeftX = dockedX(DockEdge.LEFT, winWidth, screenWidth, safePeek)
    val restRightX = dockedX(DockEdge.RIGHT, winWidth, screenWidth, safePeek)
    val pullOutDist = (winWidth * 0.22f).roundToInt().coerceAtMost((56f * safeDensity).roundToInt())
    val popOutVelocity = 450f * safeDensity

    when (wasDocked) {
      DockEdge.LEFT -> {
        val pulledInward = currentX >= restLeftX + pullOutDist
        val flickedInward = velocityX >= popOutVelocity && currentX > restLeftX + (8f * safeDensity)
        if (pulledInward || flickedInward) {
          val targetX = currentX.coerceIn(minInsideX, maxInsideX)
          return DockReleaseDecision(targetX, clampedY, DockEdge.NONE)
        }
        return DockReleaseDecision(restLeftX, clampedY, DockEdge.LEFT)
      }
      DockEdge.RIGHT -> {
        val pulledInward = currentX <= restRightX - pullOutDist
        val flickedInward = velocityX <= -popOutVelocity && currentX < restRightX - (8f * safeDensity)
        if (pulledInward || flickedInward) {
          val targetX = currentX.coerceIn(minInsideX, maxInsideX)
          return DockReleaseDecision(targetX, clampedY, DockEdge.NONE)
        }
        return DockReleaseDecision(restRightX, clampedY, DockEdge.RIGHT)
      }
      DockEdge.NONE -> {
        val hideOverlap = (winWidth * 0.26f).roundToInt()
        val flickDockVel = 680f * safeDensity
        val dockLeft = currentX <= -hideOverlap || (velocityX <= -flickDockVel && currentX <= (screenWidth * 0.18f).roundToInt())
        if (dockLeft) {
          return DockReleaseDecision(restLeftX, clampedY, DockEdge.LEFT)
        }
        val dockRight = (currentX + winWidth) >= (screenWidth + hideOverlap) ||
          (velocityX >= flickDockVel && (currentX + winWidth) >= (screenWidth * 0.82f).roundToInt())
        if (dockRight) {
          return DockReleaseDecision(restRightX, clampedY, DockEdge.RIGHT)
        }

        // Subtle magnetic bezel snap when parked close to left or right screen edges.
        val snapThreshold = (24f * safeDensity).roundToInt()
        var targetX = currentX.coerceIn(minInsideX, maxInsideX)
        if (targetX - minInsideX <= snapThreshold) {
          targetX = minInsideX
        } else if (maxInsideX - targetX <= snapThreshold) {
          targetX = maxInsideX
        }
        return DockReleaseDecision(targetX, clampedY, DockEdge.NONE)
      }
    }
  }

  fun computeCornerResizedBounds(
    corner: ResizeCorner,
    startBounds: WindowBounds,
    deltaXPx: Float,
    deltaYPx: Float,
    screenWidthPx: Int,
    screenHeightPx: Int,
    topInsetPx: Int,
    bottomInsetPx: Int,
    density: Float,
    remoteWidth: Int,
    remoteHeight: Int,
    chromeHeightPx: Int,
    marginPx: Int,
  ): WindowBounds {
    val safeScreenW = screenWidthPx.coerceAtLeast(320)
    val safeScreenH = screenHeightPx.coerceAtLeast(320)
    val safeDensity = density.coerceAtLeast(1f)
    val safeChrome = chromeHeightPx.coerceAtLeast(0)
    val safeMargin = marginPx.coerceAtLeast(0)
    val aspect = remoteWidth.coerceAtLeast(1).toFloat() / remoteHeight.coerceAtLeast(1).toFloat()

    val isLeftCorner = (corner == ResizeCorner.TOP_LEFT || corner == ResizeCorner.BOTTOM_LEFT)
    val isTopCorner = (corner == ResizeCorner.TOP_LEFT || corner == ResizeCorner.TOP_RIGHT)
    val signedDx = if (isLeftCorner) -deltaXPx else deltaXPx
    val signedDy = if (isTopCorner) -deltaYPx else deltaYPx

    val defaultMinW = (200f * safeDensity).roundToInt().coerceAtMost((safeScreenW * 0.86f).roundToInt())
    val minAllowedW = min(defaultMinW, startBounds.width.coerceAtLeast(1))
      .coerceAtLeast((112f * safeDensity).roundToInt().coerceAtMost(defaultMinW))
    val usableH = (safeScreenH - (32f * safeDensity).roundToInt())
      .coerceAtLeast((260f * safeDensity).roundToInt())
      .coerceAtMost(safeScreenH)
    val defaultMinVideoH = (160f * safeDensity).roundToInt().coerceAtMost((usableH - safeChrome).coerceAtLeast(80))
    val minAllowedVideoH = min(defaultMinVideoH, (startBounds.height - safeChrome).coerceAtLeast(1))
      .coerceAtLeast((80f * safeDensity).roundToInt().coerceAtMost(defaultMinVideoH))

    val baseSize = computeResizedPopupSize(
      startVideoWidthPx = startBounds.width,
      deltaXPx = signedDx,
      deltaYPx = signedDy,
      screenWidthPx = safeScreenW,
      screenHeightPx = safeScreenH,
      density = safeDensity,
      remoteWidth = remoteWidth,
      remoteHeight = remoteHeight,
      chromeHeightPx = safeChrome,
      minWindowWidthPx = minAllowedW,
      minVideoHeightPx = minAllowedVideoH,
    )

    val minScreenX = safeMargin
    val maxScreenRight = (safeScreenW - safeMargin).coerceAtLeast(minScreenX + 120)
    val minScreenY = topInsetPx.coerceAtLeast(safeMargin)
    val maxScreenBottom = (screenHeightPx - bottomInsetPx.coerceAtLeast(safeMargin)).coerceAtLeast(minScreenY + 120)

    val fixedLeft = startBounds.x
    val fixedRight = startBounds.x + startBounds.width
    val fixedTop = startBounds.y
    val fixedBottom = startBounds.y + startBounds.height

    val minW = minAllowedW
    val safeUsableH = (maxScreenBottom - minScreenY).coerceAtLeast((220f * safeDensity).roundToInt().coerceAtMost(safeScreenH))
    val minVideoH = minAllowedVideoH.coerceAtMost((safeUsableH - safeChrome).coerceAtLeast(60))

    val availW = if (isLeftCorner) {
      (fixedRight - minScreenX).coerceAtLeast(minW)
    } else {
      (maxScreenRight - fixedLeft).coerceAtLeast(minW)
    }
    val availH = if (isTopCorner) {
      (fixedBottom - minScreenY).coerceAtLeast(safeChrome + minVideoH)
    } else {
      (maxScreenBottom - fixedTop).coerceAtLeast(safeChrome + minVideoH)
    }

    var finalVideoW = baseSize.windowWidth.coerceAtMost(availW)
    var finalVideoH = (finalVideoW / aspect).roundToInt()
    val maxVideoH = (availH - safeChrome).coerceAtLeast(minVideoH)
    if (finalVideoH > maxVideoH) {
      finalVideoH = maxVideoH
      finalVideoW = (finalVideoH * aspect).roundToInt().coerceIn(minW.coerceAtMost(availW), availW)
    } else if (finalVideoH < minVideoH) {
      finalVideoH = minVideoH
      finalVideoW = (finalVideoH * aspect).roundToInt().coerceIn(minW.coerceAtMost(availW), availW)
      finalVideoH = (finalVideoW / aspect).roundToInt().coerceIn(minVideoH, maxVideoH)
    }

    val winW = finalVideoW.coerceAtLeast(88)
    val winH = (finalVideoH + safeChrome).coerceIn(100, availH.coerceAtMost(safeUsableH))
    val rawX = if (isLeftCorner) fixedRight - winW else fixedLeft
    val rawY = if (isTopCorner) fixedBottom - winH else fixedTop

    val maxX = (maxScreenRight - winW).coerceAtLeast(minScreenX)
    val maxY = (maxScreenBottom - winH).coerceAtLeast(minScreenY)
    return WindowBounds(
      x = rawX.coerceIn(minScreenX, maxX),
      y = rawY.coerceIn(minScreenY, maxY),
      width = winW,
      height = winH,
    )
  }

  fun computeDockedMiniatureBounds(
    edge: DockEdge,
    anchorCenterY: Int,
    expandedWidth: Int,
    expandedHeight: Int,
    screenWidthPx: Int,
    screenHeightPx: Int,
    topInsetPx: Int,
    bottomInsetPx: Int,
    density: Float,
    remoteWidth: Int,
    remoteHeight: Int,
    chromeHeightPx: Int,
    scaleFactor: Float = 0.32f,
    peekWidthPx: Int = defaultPeekWidthPx(density),
  ): WindowBounds {
    val safeScreenW = screenWidthPx.coerceAtLeast(320)
    val safeScreenH = screenHeightPx.coerceAtLeast(320)
    val safeDensity = density.coerceAtLeast(1f)
    val safeChrome = chromeHeightPx.coerceAtLeast(0)
    val edgePadY = (12f * safeDensity).roundToInt()
    val aspect = remoteWidth.coerceAtLeast(1).toFloat() / remoteHeight.coerceAtLeast(1).toFloat()

    val minVideoW = (84f * safeDensity).roundToInt().coerceAtMost((safeScreenW * 0.36f).roundToInt())
    val maxVideoW = (148f * safeDensity).roundToInt().coerceAtLeast(minVideoW)
    val baseW = expandedWidth.coerceAtLeast(minVideoW)
    var videoW = (baseW * scaleFactor.coerceIn(0.28f, 0.70f)).roundToInt().coerceIn(minVideoW, maxVideoW)
    var videoH = (videoW / aspect).roundToInt().coerceAtLeast((68f * safeDensity).roundToInt())

    val usableScreenH = (safeScreenH - topInsetPx.coerceAtLeast(edgePadY) - bottomInsetPx.coerceAtLeast(edgePadY))
      .coerceAtLeast((140f * safeDensity).roundToInt())
    val maxTotalH = (safeScreenH * 0.29f).roundToInt()
      .coerceAtLeast((140f * safeDensity).roundToInt())
      .coerceAtMost(usableScreenH)
    val maxVideoH = (maxTotalH - safeChrome).coerceAtLeast(60)
    if (videoH > maxVideoH) {
      videoH = maxVideoH
      videoW = (videoH * aspect).roundToInt().coerceIn((72f * safeDensity).roundToInt().coerceAtMost(maxVideoW), maxVideoW)
    }

    val winW = videoW.coerceAtLeast(88)
    val winH = (videoH + safeChrome).coerceAtMost(usableScreenH).coerceAtLeast(100)
    val targetX = dockedX(edge, winW, safeScreenW, peekWidthPx)
    val minY = topInsetPx.coerceAtLeast(edgePadY)
    val maxY = (safeScreenH - winH - bottomInsetPx.coerceAtLeast(edgePadY)).coerceAtLeast(minY)
    val targetY = (anchorCenterY - winH / 2).coerceIn(minY, maxY)
    return WindowBounds(x = targetX, y = targetY, width = winW, height = winH)
  }

  fun detectPreviewDockEdge(
    currentX: Int,
    winWidth: Int,
    screenWidth: Int,
    density: Float,
  ): DockEdge {
    val threshold = (winWidth * 0.24f).roundToInt().coerceAtLeast((16f * density.coerceAtLeast(1f)).roundToInt())
    if (currentX <= -threshold) return DockEdge.LEFT
    if (currentX + winWidth >= screenWidth + threshold) return DockEdge.RIGHT
    return DockEdge.NONE
  }

  fun decideAndroidPopupReleaseTarget(
    currentX: Int,
    currentY: Int,
    velocityX: Float,
    wasDocked: DockEdge,
    winWidth: Int,
    winHeight: Int,
    screenWidth: Int,
    screenHeight: Int,
    peekWidthPx: Int,
    marginPx: Int,
    topInsetPx: Int,
    bottomInsetPx: Int,
    density: Float,
  ): DockReleaseDecision = decideReleaseTarget(
    currentX = currentX,
    currentY = currentY,
    velocityX = velocityX,
    wasDocked = wasDocked,
    winWidth = winWidth,
    winHeight = winHeight,
    screenWidth = screenWidth,
    screenHeight = screenHeight,
    peekWidthPx = peekWidthPx,
    marginPx = marginPx,
    topInsetPx = topInsetPx,
    bottomInsetPx = bottomInsetPx,
    density = density,
  )

  fun resolveInitialRemoteSize(
    profile: ConnectionProfile,
    overrideWidth: Int = 0,
    overrideHeight: Int = 0,
  ): Pair<Int, Int> {
    if (overrideWidth > 0 && overrideHeight > 0) {
      return overrideWidth to overrideHeight
    }
    if (profile.width > 0 && profile.height > 0) {
      return profile.width to profile.height
    }
    if (profile.hostScreenWidth > 0 && profile.hostScreenHeight > 0) {
      return profile.hostScreenWidth to profile.hostScreenHeight
    }
    if (profile.isAndroidHost) {
      return 1080 to 2400
    }
    return 1920 to 1080
  }

  private data class PanelConstraintBounds(
    val safeW: Int,
    val safeH: Int,
    val minX: Int,
    val maxX: Int,
    val minY: Int,
    val maxY: Int,
  )

  private fun resolvePanelConstraintBounds(
    panelWidth: Int,
    panelHeight: Int,
    screenWidthPx: Int,
    screenHeightPx: Int,
    topInsetPx: Int,
    bottomInsetPx: Int,
    marginPx: Int,
  ): PanelConstraintBounds {
    val safeW = panelWidth.coerceAtMost((screenWidthPx - marginPx * 2).coerceAtLeast(120)).coerceAtLeast(120)
    val safeH = panelHeight.coerceAtMost((screenHeightPx - topInsetPx - bottomInsetPx).coerceAtLeast(120)).coerceAtLeast(80)
    val minX = marginPx.coerceAtLeast(0)
    val maxX = (screenWidthPx - safeW - minX).coerceAtLeast(minX)
    val minY = topInsetPx.coerceAtLeast(minX)
    val maxY = (screenHeightPx - safeH - bottomInsetPx.coerceAtLeast(minX)).coerceAtLeast(minY)
    return PanelConstraintBounds(safeW, safeH, minX, maxX, minY, maxY)
  }

  fun computeControlPanelBounds(
    anchorWinBounds: WindowBounds,
    panelWidth: Int,
    panelHeight: Int,
    screenWidthPx: Int,
    screenHeightPx: Int,
    topInsetPx: Int,
    bottomInsetPx: Int,
    gapPx: Int,
    marginPx: Int,
  ): WindowBounds {
    val c = resolvePanelConstraintBounds(
      panelWidth = panelWidth,
      panelHeight = panelHeight,
      screenWidthPx = screenWidthPx,
      screenHeightPx = screenHeightPx,
      topInsetPx = topInsetPx,
      bottomInsetPx = bottomInsetPx,
      marginPx = marginPx,
    )

    val leftCandidateX = anchorWinBounds.x - gapPx - c.safeW
    val rightCandidateX = anchorWinBounds.x + anchorWinBounds.width + gapPx
    val fitsLeft = leftCandidateX >= c.minX
    val fitsRight = rightCandidateX + c.safeW <= screenWidthPx - c.minX
    val winCenterX = anchorWinBounds.x + anchorWinBounds.width / 2

    val chosenX = when {
      winCenterX > screenWidthPx / 2 && fitsLeft -> leftCandidateX
      winCenterX <= screenWidthPx / 2 && fitsRight -> rightCandidateX
      fitsLeft -> leftCandidateX
      fitsRight -> rightCandidateX
      anchorWinBounds.x - c.minX >= (screenWidthPx - c.minX) - (anchorWinBounds.x + anchorWinBounds.width) -> c.minX
      else -> c.maxX
    }.coerceIn(c.minX, c.maxX)

    val chosenY = anchorWinBounds.y.coerceIn(c.minY, c.maxY)
    return WindowBounds(x = chosenX, y = chosenY, width = c.safeW, height = c.safeH)
  }

  /**
   * Computes bounds for the floating window's control panel opening directly below its top
   * handle bar ("小横条"). The panel keeps its full width (even wider than a narrow window)
   * and shifts horizontally away from nearby screen edges so it stays fully within safe margins.
   */
  fun computeHandleAnchoredControlPanelBounds(
    anchorWinBounds: WindowBounds,
    handleBarHeightPx: Int,
    panelWidth: Int,
    panelHeight: Int,
    screenWidthPx: Int,
    screenHeightPx: Int,
    topInsetPx: Int,
    bottomInsetPx: Int,
    gapPx: Int,
    marginPx: Int,
  ): WindowBounds {
    val c = resolvePanelConstraintBounds(
      panelWidth = panelWidth,
      panelHeight = panelHeight,
      screenWidthPx = screenWidthPx,
      screenHeightPx = screenHeightPx,
      topInsetPx = topInsetPx,
      bottomInsetPx = bottomInsetPx,
      marginPx = marginPx,
    )
    val anchorCenterX = anchorWinBounds.x + anchorWinBounds.width / 2
    val chosenX = (anchorCenterX - c.safeW / 2).coerceIn(c.minX, c.maxX)
    val handleBottomY = anchorWinBounds.y + handleBarHeightPx.coerceAtLeast(0)
    val chosenY = (handleBottomY + gapPx.coerceAtLeast(0)).coerceIn(c.minY, c.maxY)
    return WindowBounds(x = chosenX, y = chosenY, width = c.safeW, height = c.safeH)
  }

  /**
   * Computes a preferred initial (x, y) anchor for a newly demoted floating window so swapping
   * an existing undocked mini-window into fullscreen places the incoming mini-window smoothly in
   * the same region instead of jumping to a staggered offset.
   */
  fun computePreferredAnchorPosition(
    preferredBounds: WindowBounds?,
    fallbackDefaultX: Int,
    fallbackDefaultY: Int,
    winWidth: Int,
    winHeight: Int,
    screenWidthPx: Int,
    screenHeightPx: Int,
    topInsetPx: Int,
    bottomInsetPx: Int,
    marginPx: Int,
  ): Pair<Int, Int> {
    val safeW = winWidth.coerceAtLeast(1)
    val safeH = winHeight.coerceAtLeast(1)
    val safeMargin = marginPx.coerceAtLeast(0)
    val minX = safeMargin
    val maxX = (screenWidthPx - safeW - safeMargin).coerceAtLeast(minX)
    val minY = topInsetPx.coerceAtLeast(safeMargin)
    val maxY = (screenHeightPx - safeH - bottomInsetPx.coerceAtLeast(safeMargin)).coerceAtLeast(minY)
    if (preferredBounds == null || preferredBounds.width <= 0 || preferredBounds.height <= 0) {
      return fallbackDefaultX.coerceIn(minX, maxX) to fallbackDefaultY.coerceIn(minY, maxY)
    }
    val centerX = preferredBounds.x + preferredBounds.width / 2
    val centerY = preferredBounds.y + preferredBounds.height / 2
    val rawX = centerX - safeW / 2
    val rawY = centerY - safeH / 2
    return rawX.coerceIn(minX, maxX) to rawY.coerceIn(minY, maxY)
  }

  /**
   * Computes a cascaded initial position for a floating window so multiple open small windows do not
   * stack squarely on top of each other, minimizing overlap with existing windows while staying clamped.
   */
  fun computeStaggeredFloatingPosition(
    defaultX: Int,
    defaultY: Int,
    winWidth: Int,
    winHeight: Int,
    screenWidthPx: Int,
    screenHeightPx: Int,
    topInsetPx: Int,
    bottomInsetPx: Int,
    marginPx: Int,
    density: Float,
    occupiedBounds: List<WindowBounds>,
  ): Pair<Int, Int> {
    val safeW = winWidth.coerceAtLeast(1)
    val safeH = winHeight.coerceAtLeast(1)
    val minX = marginPx.coerceAtLeast(0)
    val maxX = (screenWidthPx - safeW - minX).coerceAtLeast(minX)
    val minY = topInsetPx.coerceAtLeast(minX)
    val maxY = (screenHeightPx - safeH - bottomInsetPx.coerceAtLeast(minX)).coerceAtLeast(minY)
    val baseX = defaultX.coerceIn(minX, maxX)
    val baseY = defaultY.coerceIn(minY, maxY)
    if (occupiedBounds.isEmpty()) return baseX to baseY

    val stepX = (56f * density.coerceAtLeast(1f)).roundToInt().coerceAtLeast(32)
    val stepY = (44f * density.coerceAtLeast(1f)).roundToInt().coerceAtLeast(24)

    val candidates = linkedSetOf<Pair<Int, Int>>()
    candidates += baseX to baseY
    // First try horizontal cascades along the top/center shelf, then opposite side & diagonal offsets.
    for (k in 1..6) {
      candidates += (baseX - stepX * k * 2).coerceIn(minX, maxX) to (baseY + (k % 2) * stepY).coerceIn(minY, maxY)
      candidates += (baseX - stepX * k).coerceIn(minX, maxX) to (baseY + stepY * k).coerceIn(minY, maxY)
      candidates += (baseX + stepX * k * 2).coerceIn(minX, maxX) to (baseY + (k % 2) * stepY).coerceIn(minY, maxY)
      candidates += (baseX - stepX * k).coerceIn(minX, maxX) to (baseY - stepY * k).coerceIn(minY, maxY)
    }
    candidates += minX to minY
    candidates += minX to maxY
    candidates += maxX to minY
    candidates += maxX to maxY

    fun overlapArea(cx: Int, cy: Int): Long {
      var total = 0L
      val cR = cx + safeW
      val cB = cy + safeH
      for (b in occupiedBounds) {
        val ix = min(cR, b.x + b.width) - maxOf(cx, b.x)
        val iy = min(cB, b.y + b.height) - maxOf(cy, b.y)
        if (ix > 0 && iy > 0) {
          total += ix.toLong() * iy.toLong()
        }
      }
      return total
    }

    var best = baseX to baseY
    var bestOverlap = Long.MAX_VALUE
    var bestDist = Long.MAX_VALUE
    for ((cx, cy) in candidates) {
      val ov = overlapArea(cx, cy)
      val dist = abs(cx - baseX).toLong() + abs(cy - baseY).toLong()
      if (ov < bestOverlap || (ov == bestOverlap && dist < bestDist)) {
        best = cx to cy
        bestOverlap = ov
        bestDist = dist
        if (ov == 0L && dist == 0L) break
      }
    }
    return best
  }

  /**
   * Resolves effective playback mute state for one session.
   * Classic Windows RDP cannot isolate per-window native AAudio, so it is forced audible (`false`).
   */
  fun resolveEffectiveSessionMute(
    protocol: SessionProtocol,
    manualMuted: Boolean,
    muteWhenUnfocused: Boolean,
    isFocused: Boolean,
  ): Boolean {
    if (protocol != SessionProtocol.DIRECT_STREAM) return false
    return manualMuted || (muteWhenUnfocused && !isFocused)
  }

  /**
   * Checks whether starting another session can safely transition existing fullscreen sessions
   * into floating overlays without losing access to them.
   */
  fun requiresOverlayPermissionForMultiSession(
    existingSessionCount: Int,
    hasOverlayPermission: Boolean,
  ): Boolean = existingSessionCount > 0 && !hasOverlayPermission
}

/**
 * Application-scoped holder that keeps an active [SwitchableRdpEngine] alive when
 * [RemoteSessionActivity] transitions into the floating overlay mini-window and seamlessly
 * hands surfaces back and forth without dropping the PC connection.
 */
object RemoteSessionCoordinator {
  data class ActiveSession(
    val sessionId: String,
    var profile: ConnectionProfile,
    val engine: SwitchableRdpEngine,
    val pointerController: PointerCaptureController,
    val desktopSizeFlow: MutableStateFlow<Pair<Int, Int>>,
    val scope: CoroutineScope,
    val repository: ProfileRepository,
    val isExtendMode: Boolean = false,
    val createdAtMs: Long = System.currentTimeMillis(),
    val connectedSinceElapsedMsFlow: MutableStateFlow<Long> = MutableStateFlow(0L),
    val profileFlow: MutableStateFlow<ConnectionProfile> = MutableStateFlow(profile),
    val isFloatingFlow: MutableStateFlow<Boolean> = MutableStateFlow(false),
    val isMutedFlow: MutableStateFlow<Boolean> = MutableStateFlow(false),
    val manualMutedFlow: MutableStateFlow<Boolean> = MutableStateFlow(false),
    val muteLockedFlow: MutableStateFlow<Boolean> = MutableStateFlow(!profile.supportsPerWindowMute),
    val isViewOnlyFlow: MutableStateFlow<Boolean> = MutableStateFlow(false),
    val androidKeepUnlockedFlow: MutableStateFlow<Boolean> = MutableStateFlow(false),
    val androidDimScreenFlow: MutableStateFlow<Boolean> = MutableStateFlow(false),
    val isFocusedFlow: MutableStateFlow<Boolean> = MutableStateFlow(false),
    val pendingFullscreenModalFlow: MutableStateFlow<PendingFullscreenModal> = MutableStateFlow(PendingFullscreenModal.NONE),
    val fullscreenTransitionSnapshotFlow: MutableStateFlow<TransitionSnapshot?> = MutableStateFlow(null),
    val pausedSessionBackdropFlow: MutableStateFlow<TransitionSnapshot?> = MutableStateFlow(null),
    val toastFlow: MutableStateFlow<SessionToastEvent?> = MutableStateFlow(null),
  )

  enum class SessionToastTone {
    INFO,
    WARNING,
    DANGER,
  }

  data class SessionToastEvent(
    val id: Long,
    val message: String,
    val tone: SessionToastTone = SessionToastTone.INFO,
    val durationMs: Long = 2600L,
  )

  data class ActiveSessionUiSummary(
    val sessionId: String,
    val profile: ConnectionProfile,
    val sessionState: RdpSessionState,
    val stats: ConnectionStats,
    val isFloating: Boolean,
    val isFullscreen: Boolean,
    val isMuted: Boolean,
    val manualMuted: Boolean,
    val muteLocked: Boolean,
    val isFocused: Boolean,
    val isExtendMode: Boolean,
    val createdAtMs: Long,
  )

  data class TransitionSnapshot(
    val id: Long,
    val bitmap: Bitmap,
  )

  interface FullscreenActivityHost {
    val sessionId: String
    fun isResumedForInPlaceSwitch(): Boolean = false
    fun switchToSessionInPlace(targetSessionId: String): Boolean = false
    fun finishHost()
    fun requestSnapshotForDemote(onCaptured: (Bitmap?) -> Unit)
    fun releasePointerCaptureForDemote() {}
  }

  private class SessionSlot(val session: ActiveSession) {
    @Volatile var overlay: FloatingOverlayHandle? = null
    @Volatile var pendingHandoffOverlay: FloatingOverlayHandle? = null
    @Volatile var handoffSurfaceAttached = false
    @Volatile var pendingFullscreenModal: PendingFullscreenModal = PendingFullscreenModal.NONE
    @Volatile var pendingPortForwardRule: PortForwardRule? = null
    @Volatile var stateForwardJob: Job? = null
    @Volatile var statsForwardJob: Job? = null
    lateinit var handoffTimeoutRunnable: Runnable
    lateinit var launchWatchdogRunnable: Runnable
  }

  private val mainHandler = Handler(Looper.getMainLooper())
  private val lock = Any()
  private val sessions = linkedMapOf<String, SessionSlot>()
  private val transitionSnapshotSeq = AtomicLong(0L)
  private val fullscreenSwitchSeq = AtomicLong(0L)
  private val toastSeq = AtomicLong(0L)

  @Volatile private var fullscreenHost: FullscreenActivityHost? = null
  @Volatile private var fullscreenBridgeOverlay: FullscreenTransitionBridgeOverlay? = null
  @Volatile private var preferredFocusedSessionId: String? = null
  @Volatile private var appHasAnyFocusedRemoteWindow: Boolean = false

  private val _activeSessions = MutableStateFlow<List<ActiveSessionUiSummary>>(emptyList())
  val activeSessions: StateFlow<List<ActiveSessionUiSummary>> = _activeSessions.asStateFlow()

  private val _fullscreenSessionId = MutableStateFlow<String?>(null)
  val fullscreenSessionId: StateFlow<String?> = _fullscreenSessionId.asStateFlow()

  private val _focusedSessionId = MutableStateFlow<String?>(null)
  val focusedSessionId: StateFlow<String?> = _focusedSessionId.asStateFlow()

  private val _hasFloatingSessions = MutableStateFlow(false)
  val hasFloatingSessions: StateFlow<Boolean> = _hasFloatingSessions.asStateFlow()

  fun emitSessionToast(
    context: Context,
    sessionId: String,
    message: String,
    tone: SessionToastTone = SessionToastTone.INFO,
    durationMs: Long = 2600L,
  ) {
    val trimmed = message.trim()
    if (trimmed.isEmpty()) return
    val deliveredInFullscreen = synchronized(lock) {
      val slot = sessions[sessionId]
      val host = fullscreenHost
      if (slot != null && host != null && host.sessionId == sessionId && !slot.session.isFloatingFlow.value) {
        slot.session.toastFlow.value = SessionToastEvent(
          id = toastSeq.incrementAndGet(),
          message = trimmed,
          tone = tone,
          durationMs = durationMs.coerceIn(1500L, 6000L),
        )
        true
      } else {
        false
      }
    }
    if (!deliveredInFullscreen) {
      val appCtx = context.applicationContext
      val androidDuration = if (durationMs >= 3200L) Toast.LENGTH_LONG else Toast.LENGTH_SHORT
      if (Looper.myLooper() == Looper.getMainLooper()) {
        Toast.makeText(appCtx, trimmed, androidDuration).show()
      } else {
        mainHandler.post {
          Toast.makeText(appCtx, trimmed, androidDuration).show()
        }
      }
    }
  }

  fun consumeSessionToast(sessionId: String, eventId: Long) {
    synchronized(lock) {
      val flow = sessions[sessionId]?.session?.toastFlow ?: return
      if (flow.value?.id == eventId) {
        flow.value = null
      }
    }
  }

  fun setPausedSessionBackdrop(sessionId: String, snapshot: Bitmap?) {
    val session = synchronized(lock) { sessions[sessionId]?.session } ?: return
    if (snapshot != null && !snapshot.isRecycled) {
      session.pausedSessionBackdropFlow.value = TransitionSnapshot(
        id = transitionSnapshotSeq.incrementAndGet(),
        bitmap = snapshot,
      )
    } else if (snapshot == null) {
      session.pausedSessionBackdropFlow.value = null
    }
  }

  fun setDebugNetem(spec: String, sessionId: String? = null) {
    val normalized = spec.trim().ifBlank { "off" }
    val target = synchronized(lock) {
      when {
        sessionId != null -> sessions[sessionId]?.session
        _fullscreenSessionId.value != null -> sessions[_fullscreenSessionId.value]?.session
        else -> sessions.values.lastOrNull()?.session
      }
    }
    target?.engine?.setDebugNetem(normalized)
  }

  fun getSession(sessionId: String): ActiveSession? = synchronized(lock) { sessions[sessionId]?.session }

  fun getFullscreenSession(): ActiveSession? = synchronized(lock) {
    val fsId = _fullscreenSessionId.value
    if (fsId != null) sessions[fsId]?.session else null
  }

  fun getFallbackActiveSession(): ActiveSession? = synchronized(lock) {
    val fsId = _fullscreenSessionId.value
    (if (fsId != null) sessions[fsId]?.session else null)
      ?: sessions.values.lastOrNull()?.session
  }

  fun getActiveSessionCount(): Int = synchronized(lock) { sessions.size }

  fun requiresOverlayForNewFullscreen(hasOverlayPermission: Boolean, excludeProfileId: String? = null): Boolean {
    val otherCount = synchronized(lock) {
      sessions.keys.count { it != excludeProfileId }
    }
    return FloatingWindowGeometry.requiresOverlayPermissionForMultiSession(
      existingSessionCount = otherCount,
      hasOverlayPermission = hasOverlayPermission,
    )
  }

  fun startOrAttach(
    context: Context,
    requestedProfile: ConnectionProfile,
    resumeExistingOnly: Boolean = false,
    extendOptions: ExtendSessionOptions? = null,
    assignFullscreen: Boolean = true,
  ): ActiveSession {
    val appCtx = context.applicationContext
    val activeExtend = extendOptions?.takeIf { it.enabled }
    val extendEnabled = activeExtend != null
    val sessionKey = requestedProfile.id

    synchronized(lock) {
      if (resumeExistingOnly && !extendEnabled) {
        val resumed = sessions[sessionKey] ?: _fullscreenSessionId.value?.let { sessions[it] }
        if (resumed != null && !resumed.session.isExtendMode) {
          if (assignFullscreen) {
            demoteOtherSessionsToFloatingLocked(appCtx, keepSessionId = resumed.session.sessionId)
            _fullscreenSessionId.value = resumed.session.sessionId
            preferredFocusedSessionId = resumed.session.sessionId
            appHasAnyFocusedRemoteWindow = true
          }
          recomputeFocusAndAudioLocked(appCtx)
          publishActiveSessionsLocked(appCtx)
          return resumed.session
        }
      }

      val existingSlot = sessions[sessionKey]
      if (!extendEnabled &&
        existingSlot != null &&
        !existingSlot.session.isExtendMode &&
        existingSlot.session.engine.sessionState.value !is RdpSessionState.Error &&
        existingSlot.session.engine.sessionState.value !is RdpSessionState.Disconnected
      ) {
        if (assignFullscreen) {
          demoteOtherSessionsToFloatingLocked(appCtx, keepSessionId = sessionKey)
          _fullscreenSessionId.value = sessionKey
        }
        preferredFocusedSessionId = sessionKey
        appHasAnyFocusedRemoteWindow = true
        recomputeFocusAndAudioLocked(appCtx)
        publishActiveSessionsLocked(appCtx)
        return existingSlot.session
      }

      if (existingSlot != null) {
        releaseSessionLocked(appCtx, sessionKey)
      }

      if (assignFullscreen) {
        demoteOtherSessionsToFloatingLocked(appCtx, keepSessionId = sessionKey)
      }

      val (initW, initH) = FloatingWindowGeometry.resolveInitialRemoteSize(
        profile = requestedProfile,
        overrideWidth = activeExtend?.width ?: 0,
        overrideHeight = activeExtend?.height ?: 0,
      )
      val effectiveProto = if (extendEnabled) SessionProtocol.DIRECT_STREAM else requestedProfile.sessionProtocol
      val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
      val repository = ProfileRepository(appCtx)
      val desktopSizeFlow = MutableStateFlow(initW to initH)
      val pointerController = PointerCaptureController(
        desktopWidth = initW,
        desktopHeight = initH,
        sensitivity = requestedProfile.physicalMouseSensitivity.coerceIn(0.2f, 2.5f),
        touchpadSensitivity = requestedProfile.mouseSensitivity.coerceIn(0.2f, 2.5f),
      )

      lateinit var sessionRef: ActiveSession
      lateinit var slotRef: SessionSlot

      val onPinFingerprint: (String) -> Unit = { pinnedFp ->
        mainHandler.post {
          val current = sessionRef.profile
          if (current.peerCertFingerprint.isBlank()) {
            val updated = current.copy(peerCertFingerprint = pinnedFp)
            sessionRef.profile = updated
            sessionRef.profileFlow.value = updated
            repository.upsertProfile(updated)
            publishSessionMutation(appCtx)
          }
        }
      }
      val onDirectCertFingerprintTrusted: (String) -> Unit = { trustedFp ->
        mainHandler.post {
          val current = sessionRef.profile
          if (!current.directCertFingerprint.equals(trustedFp, ignoreCase = true)) {
            val updated = current.copy(directCertFingerprint = trustedFp)
            sessionRef.profile = updated
            sessionRef.profileFlow.value = updated
            repository.upsertProfile(updated)
            publishSessionMutation(appCtx)
          }
        }
      }
      val onDesktopResize: (Int, Int) -> Unit = { width, height ->
        pointerController.updateDesktopSize(width, height)
        mainHandler.post {
          val size = width.coerceAtLeast(1) to height.coerceAtLeast(1)
          desktopSizeFlow.value = size
          slotRef.overlay?.updateRemoteAspect(size.first, size.second)
        }
      }

      val onTunnelHandleReady: (Long) -> Unit = { handle ->
        scope.launch(Dispatchers.IO) {
          val curProfile = sessionRef.profile
          val tunnelMgr = TunnelClientManager()
          val tunnelSt = tunnelMgr.getStatus(handle)
          val discoveredHostOs = normalizeHostOs(tunnelSt?.peerHostOs)
          val discoveredSW = tunnelSt?.peerScreenWidth?.coerceAtLeast(0) ?: 0
          val discoveredSH = tunnelSt?.peerScreenHeight?.coerceAtLeast(0) ?: 0
          val osChanged = discoveredHostOs.isNotBlank() && discoveredHostOs != normalizeHostOs(curProfile.hostOs)
          val screenChanged = discoveredSW > 0 && discoveredSH > 0 &&
            (discoveredSW != curProfile.hostScreenWidth || discoveredSH != curProfile.hostScreenHeight)
          val discoveredOverlayIps = tunnelSt?.overlayIps.orEmpty()
          if (discoveredOverlayIps.isNotEmpty()) {
            repository.updateOverlayHintIps(curProfile.id, discoveredOverlayIps)
          }
          if (osChanged || screenChanged) {
            repository.updateHostMetadata(curProfile.id, discoveredHostOs, discoveredSW, discoveredSH)
            mainHandler.post {
              val persisted = repository.findById(curProfile.id)
              val latest = sessionRef.profile
              val updated = if (persisted != null) {
                latest.copy(
                  hostOs = persisted.hostOs,
                  hostScreenWidth = persisted.hostScreenWidth,
                  hostScreenHeight = persisted.hostScreenHeight,
                  hostVideoEncoders = if (persisted.hostVideoEncoders.detected) persisted.hostVideoEncoders else latest.hostVideoEncoders,
                  androidResolutionMode = persisted.androidResolutionMode,
                  linuxScaleMode = persisted.linuxScaleMode,
                  sessionProtocol = persisted.sessionProtocol,
                  width = persisted.width,
                  height = persisted.height,
                )
              } else {
                val effOs = discoveredHostOs.ifBlank { normalizeHostOs(latest.hostOs) }
                val isStreamOnly = effOs == "darwin" || effOs == "android" || effOs == "linux"
                latest.copy(
                  hostOs = effOs,
                  hostScreenWidth = if (discoveredSW > 0) discoveredSW else latest.hostScreenWidth,
                  hostScreenHeight = if (discoveredSH > 0) discoveredSH else latest.hostScreenHeight,
                  sessionProtocol = if (isStreamOnly) SessionProtocol.DIRECT_STREAM else latest.sessionProtocol,
                )
              }
              sessionRef.profile = updated
              sessionRef.profileFlow.value = updated
              if (
                discoveredSW > 0 &&
                discoveredSH > 0 &&
                updated.width <= 0 &&
                updated.height <= 0 &&
                sessionRef.engine.sessionState.value !is RdpSessionState.Connected
              ) {
                desktopSizeFlow.value = discoveredSW to discoveredSH
                slotRef.overlay?.updateRemoteAspect(discoveredSW, discoveredSH)
              }
              publishSessionMutation(appCtx)
            }
          }
          val hasCachedThumb = repository.loadWallpaperBytes(curProfile.id)?.isNotEmpty() == true
          val knownHash = if (hasCachedThumb) curProfile.wallpaperHash else ""
          val wp = tunnelMgr
            .fetchSessionWallpaper(handle, knownHash)
            .getOrNull() ?: return@launch
          if (wp.unchanged) {
            if (wp.hash.isNotBlank() && wp.hash != curProfile.wallpaperHash) {
              repository.updateWallpaperHash(curProfile.id, wp.hash)
              mainHandler.post {
                val updated = sessionRef.profile.copy(wallpaperHash = wp.hash)
                sessionRef.profile = updated
                sessionRef.profileFlow.value = updated
                publishSessionMutation(appCtx)
              }
            }
          } else if (wp.jpegBytes.isNotEmpty()) {
            if (repository.saveWallpaperBytes(curProfile.id, wp.hash, wp.jpegBytes)) {
              mainHandler.post {
                val updated = sessionRef.profile.copy(wallpaperHash = wp.hash)
                sessionRef.profile = updated
                sessionRef.profileFlow.value = updated
                publishSessionMutation(appCtx)
              }
            }
          }
        }
      }

      val engine = SwitchableRdpEngine(
        scope = scope,
        freeRdpEngine = FreeRdpEngine(
          context = appCtx,
          onPeerFingerprintPinned = onPinFingerprint,
          onDirectCertFingerprintTrusted = onDirectCertFingerprintTrusted,
          onTunnelHandleReady = onTunnelHandleReady,
          onRemoteDesktopResized = onDesktopResize,
        ),
        directStreamEngine = DirectStreamEngine(
          context = appCtx,
          onPeerFingerprintPinned = onPinFingerprint,
          onTunnelHandleReady = onTunnelHandleReady,
          onRemoteDesktopResized = onDesktopResize,
        ),
        initialProtocol = effectiveProto,
      )

      val initKeepUnlocked = requestedProfile.isAndroidHost && !extendEnabled && requestedProfile.androidKeepUnlocked
      val initDimScreen = requestedProfile.isAndroidHost && !extendEnabled && requestedProfile.androidDimScreen
      sessionRef = ActiveSession(
        sessionId = sessionKey,
        profile = requestedProfile,
        engine = engine,
        pointerController = pointerController,
        desktopSizeFlow = desktopSizeFlow,
        scope = scope,
        repository = repository,
        isExtendMode = extendEnabled,
        androidKeepUnlockedFlow = MutableStateFlow(initKeepUnlocked),
        androidDimScreenFlow = MutableStateFlow(initDimScreen),
      )
      slotRef = SessionSlot(sessionRef).apply {
        handoffTimeoutRunnable = Runnable {
          forceFinalizeFloatingHandoff(sessionKey)
        }
        launchWatchdogRunnable = Runnable {
          val liveSlot = synchronized(lock) { sessions[sessionKey] } ?: return@Runnable
          if (liveSlot.session.isFloatingFlow.value) {
            dismissFullscreenTransitionBridge()
            liveSlot.overlay?.cancelFullscreenLaunch()
          }
        }
      }

      sessions[sessionKey] = slotRef
      if (assignFullscreen) {
        _fullscreenSessionId.value = sessionKey
      }
      preferredFocusedSessionId = sessionKey
      appHasAnyFocusedRemoteWindow = true

      var appliedTogglesForConnection = false
      slotRef.statsForwardJob = scope.launch {
        engine.connectionStats.collect {
          val snap = engine.currentTunnelStatus()
          if (snap != null && !sessionRef.isExtendMode && snap.punchStrengthUpdatedAtMs > 0L) {
            val nextStrength = when (snap.punchStrength.trim().lowercase()) {
              "auto" -> com.ldq.rdp.model.PunchStrength.AUTO
              "gentle", "standard" -> com.ldq.rdp.model.PunchStrength.GENTLE
              "aggressive" -> com.ldq.rdp.model.PunchStrength.AGGRESSIVE
              else -> null
            }
            if (nextStrength != null && snap.punchStrengthUpdatedAtMs > sessionRef.profile.punchStrengthUpdatedAtMs) {
              val cur = sessionRef.profile
              val adopted = cur.copy(
                punchStrength = nextStrength,
                aggressivePunch = nextStrength != com.ldq.rdp.model.PunchStrength.GENTLE,
                punchStrengthUpdatedAtMs = snap.punchStrengthUpdatedAtMs,
              )
              sessionRef.profile = adopted
              sessionRef.profileFlow.value = adopted
              if (cur.id.isNotBlank()) {
                scope.launch(Dispatchers.IO) {
                  runCatching {
                    repository.applySyncedPunchStrength(cur.id, nextStrength.wireValue, snap.punchStrengthUpdatedAtMs)
                  }
                }
              }
            }
          }
          publishSessionMutation(appCtx)
        }
      }
      scope.launch {
        engine.encoderList.collect { encList ->
          val caps = encList.caps
          if (!caps.detected || sessionRef.isExtendMode || sessionRef.profile.isAndroidHost) {
            return@collect
          }
          val cur = sessionRef.profile
          if (cur.hostVideoEncoders == caps) {
            return@collect
          }
          val updated = cur.copy(hostVideoEncoders = caps)
          sessionRef.profile = updated
          sessionRef.profileFlow.value = updated
          publishSessionMutation(appCtx)
          if (cur.id.isNotBlank()) {
            scope.launch(Dispatchers.IO) {
              runCatching {
                repository.updateHostMetadata(
                  profileId = cur.id,
                  hostOs = cur.hostOs,
                  screenWidth = 0,
                  screenHeight = 0,
                  hostVideoEncoders = caps,
                )
              }
            }
          }
        }
      }
      slotRef.stateForwardJob = scope.launch {
        engine.sessionState.collect { st ->
          if (st is RdpSessionState.Connected) {
            if (sessionRef.connectedSinceElapsedMsFlow.value <= 0L) {
              sessionRef.connectedSinceElapsedMsFlow.value = SystemClock.elapsedRealtime()
            }
            if (!appliedTogglesForConnection) {
              appliedTogglesForConnection = true
              syncPersistedAndroidHostTogglesIfNeeded(sessionRef)
            }
          } else {
            sessionRef.connectedSinceElapsedMsFlow.value = 0L
            appliedTogglesForConnection = false
          }
          if (sessionRef.isFloatingFlow.value) {
            syncFloatingOverlayStatusText(slotRef.overlay, sessionRef, st)
          }
          publishSessionMutation(appCtx)
        }
      }

      recomputeFocusAndAudioLocked(appCtx)
      publishActiveSessionsLocked(appCtx)

      if (activeExtend != null) {
        engine.connectExtend(requestedProfile, activeExtend)
      } else {
        engine.connect(requestedProfile)
      }
      return sessionRef
    }
  }

  private fun publishSessionMutation(appCtx: Context) {
    synchronized(lock) {
      publishActiveSessionsLocked(appCtx)
    }
  }

  private fun syncFloatingOverlayStatusText(
    overlay: FloatingOverlayHandle?,
    session: ActiveSession,
    st: RdpSessionState,
  ) {
    overlay ?: return
    val hostTitle = session.profile.name.ifBlank {
      session.profile.tunnelRoom.ifBlank { session.profile.host }
    }
    when (st) {
      is RdpSessionState.Connecting -> {
        val msg = when {
          st.isReconnecting -> "连接中断，正在重连…"
          st.detail.isNotBlank() -> st.detail
          else -> "正在连接 $hostTitle…"
        }
        overlay.updateHostLabel(if (st.isReconnecting) "自动重连中" else "正在连接")
        overlay.updateConnectionStatus(connecting = true, statusText = msg, canReconnect = false)
      }
      is RdpSessionState.HostUpdating -> {
        val msg = "被控端更新中 (${st.waitSeconds}s)…"
        overlay.updateHostLabel("被控端更新中 (${st.waitSeconds}s)")
        overlay.updateConnectionStatus(connecting = true, statusText = msg, canReconnect = false)
      }
      is RdpSessionState.Error -> {
        overlay.updateHostLabel("连接已中断")
        overlay.updateConnectionStatus(connecting = false, statusText = st.message, canReconnect = true)
      }
      is RdpSessionState.Disconnected -> {
        val title = if (st.isTakeoverOrKick) {
          when (st.endKind) {
            "taken_over" -> "连接已被接管"
            "consent_rejected" -> "未获屏幕共享授权"
            "consent_timeout" -> "等待确认超时"
            "host_locked" -> "被控端已锁屏"
            "control_denied" -> "对方未允许控制"
            "peer_unpaired" -> "对方已解除配对"
            else -> "连接已被断开"
          }
        } else {
          "会话已断开"
        }
        overlay.updateHostLabel(title)
        overlay.updateConnectionStatus(
          connecting = false,
          statusText = st.reason ?: title,
          canReconnect = !st.isTakeoverOrKick || (st.endKind != "control_denied" && st.endKind != "peer_unpaired"),
        )
      }
      is RdpSessionState.Connected -> {
        if (st.captureWidth > 0 && st.captureHeight > 0) {
          val latest = session.profile
          if (latest.isAndroidHost &&
            (latest.hostScreenWidth != st.captureWidth || latest.hostScreenHeight != st.captureHeight)
          ) {
            val nextW: Int
            val nextH: Int
            if (latest.androidResolutionMode == AndroidResolutionPolicy.MODE_AUTO) {
              nextW = 0
              nextH = 0
            } else {
              val (cw, ch) = AndroidResolutionPolicy.computeTierDimensions(
                st.captureWidth,
                st.captureHeight,
                latest.androidResolutionMode,
              )
              nextW = cw
              nextH = ch
            }
            val updated = latest.copy(
              hostScreenWidth = st.captureWidth,
              hostScreenHeight = st.captureHeight,
              width = nextW,
              height = nextH,
            )
            session.profile = updated
            session.profileFlow.value = updated
            session.scope.launch(Dispatchers.IO) {
              session.repository.updateHostMetadata(
                profileId = latest.id,
                hostOs = latest.hostOs,
                screenWidth = st.captureWidth,
                screenHeight = st.captureHeight,
              )
            }
          }
        }
        overlay.updateHostLabel(session.profile.name.ifBlank { hostTitle })
        overlay.updateConnectionStatus(connecting = false, statusText = null, canReconnect = false)
      }
      else -> Unit
    }
  }

  fun updateProfile(sessionId: String, updated: ConnectionProfile) {
    synchronized(lock) {
      val slot = sessions[sessionId] ?: return
      val active = slot.session
      val prev = active.profile
      val synced = if (updated.isAndroidHost && !active.isExtendMode && updated.id == active.profile.id) {
        updated.copy(
          androidKeepUnlocked = active.androidKeepUnlockedFlow.value,
          androidDimScreen = active.androidDimScreenFlow.value,
        )
      } else {
        updated
      }
      active.profile = synced
      active.profileFlow.value = synced
      if (!active.isExtendMode) {
        active.pointerController.touchpadSensitivity = synced.mouseSensitivity.coerceIn(0.2f, 2.5f)
        active.pointerController.sensitivity = synced.physicalMouseSensitivity.coerceIn(0.2f, 2.5f)
      }
      if (synced.audioVolume != prev.audioVolume) {
        active.engine.setClientAudioVolume(synced.audioVolume)
      }
      if (com.ldq.rdp.model.normalizeMicrophoneCodec(synced.microphoneCodec) !=
        com.ldq.rdp.model.normalizeMicrophoneCodec(prev.microphoneCodec)
      ) {
        active.engine.setMicrophoneCodec(synced.microphoneCodec)
      }
      active.engine.setAutoSwitchRelay(synced.autoSwitchRelay)
      if (synced.punchStrength != prev.punchStrength || synced.punchStrengthUpdatedAtMs > prev.punchStrengthUpdatedAtMs) {
        active.engine.setPunchStrength(synced.punchStrength, synced.punchStrengthUpdatedAtMs)
      } else if (synced.transportMode != prev.transportMode) {
        active.engine.setAggressivePunch(
          synced.transportMode == com.ldq.rdp.model.TransportMode.P2P_FIRST &&
            synced.punchStrength != com.ldq.rdp.model.PunchStrength.GENTLE,
        )
      }
      recomputeFocusAndAudioLocked(active.scope.coroutineContext.let { null })
      publishActiveSessionsLocked(null)
    }
  }

  fun attachFullscreenHost(host: FullscreenActivityHost) {
    synchronized(lock) {
      fullscreenHost = host
    }
  }

  fun detachFullscreenHost(host: FullscreenActivityHost) {
    synchronized(lock) {
      if (fullscreenHost === host) {
        fullscreenHost = null
      }
    }
  }

  fun setAndroidKeepUnlocked(sessionId: String, enabled: Boolean) {
    updateAndroidHostToggles(sessionId = sessionId, keepUnlocked = enabled)
  }

  fun setAndroidDimScreen(sessionId: String, enabled: Boolean) {
    updateAndroidHostToggles(sessionId = sessionId, dimScreen = enabled)
  }

  private fun syncPersistedAndroidHostTogglesIfNeeded(session: ActiveSession) {
    if (!session.profile.isAndroidHost || session.isExtendMode) return
    if (session.androidKeepUnlockedFlow.value) {
      session.engine.sendSpecialAction(DirectStreamProtocol.SPECIAL_ANDROID_KEEP_UNLOCKED_ON)
    }
    if (session.androidDimScreenFlow.value) {
      session.engine.sendSpecialAction(DirectStreamProtocol.SPECIAL_ANDROID_DIM_SCREEN_ON)
    }
  }

  private fun updateAndroidHostToggles(
    sessionId: String,
    keepUnlocked: Boolean? = null,
    dimScreen: Boolean? = null,
  ) {
    val slot = synchronized(lock) { sessions[sessionId] } ?: return
    val active = slot.session
    val nextKeep = keepUnlocked ?: active.androidKeepUnlockedFlow.value
    val nextDim = dimScreen ?: active.androidDimScreenFlow.value
    active.androidKeepUnlockedFlow.value = nextKeep
    active.androidDimScreenFlow.value = nextDim

    if (keepUnlocked != null) {
      active.engine.sendSpecialAction(
        if (keepUnlocked) DirectStreamProtocol.SPECIAL_ANDROID_KEEP_UNLOCKED_ON
        else DirectStreamProtocol.SPECIAL_ANDROID_KEEP_UNLOCKED_OFF,
      )
    }
    if (dimScreen != null) {
      active.engine.sendSpecialAction(
        if (dimScreen) DirectStreamProtocol.SPECIAL_ANDROID_DIM_SCREEN_ON
        else DirectStreamProtocol.SPECIAL_ANDROID_DIM_SCREEN_OFF,
      )
    }
    if (active.profile.isAndroidHost && !active.isExtendMode) {
      val updated = active.profile.copy(
        androidKeepUnlocked = nextKeep,
        androidDimScreen = nextDim,
      )
      active.profile = updated
      active.profileFlow.value = updated
      if (updated.id.isNotBlank()) {
        active.scope.launch(Dispatchers.IO) {
          active.repository.updateAndroidHostToggles(
            profileId = updated.id,
            keepUnlocked = nextKeep,
            dimScreen = nextDim,
          )
        }
      }
    }
    slot.overlay?.updateAndroidHostToggles(keepUnlocked = nextKeep, dimScreen = nextDim)
  }

  fun startInFloatingWindow(context: Context, requestedProfile: ConnectionProfile): Boolean {
    val appCtx = context.applicationContext
    if (!Settings.canDrawOverlays(appCtx)) {
      return false
    }
    val session = startOrAttach(
      context = appCtx,
      requestedProfile = requestedProfile,
      resumeExistingOnly = false,
      extendOptions = null,
      assignFullscreen = false,
    )
    session.engine.setForeground(true)
    return enterFloatingWindow(appCtx, session.sessionId)
  }

  fun revealFloatingPopupIfDocked(sessionId: String) {
    synchronized(lock) {
      val slot = sessions[sessionId] ?: return
      slot.overlay?.revealIfDocked()
      preferredFocusedSessionId = sessionId
      appHasAnyFocusedRemoteWindow = true
      recomputeFocusAndAudioLocked(null)
      publishActiveSessionsLocked(null)
    }
  }

  fun revealAllFloatingPopups() {
    synchronized(lock) {
      for (slot in sessions.values) {
        if (slot.session.isFloatingFlow.value) {
          slot.overlay?.revealIfDocked()
        }
      }
    }
  }

  fun enterFloatingWindow(
    context: Context,
    sessionId: String,
    initialSnapshot: Bitmap? = null,
  ): Boolean {
    val appCtx = context.applicationContext
    if (!Settings.canDrawOverlays(appCtx)) {
      return false
    }
    val hostToRelease: FullscreenActivityHost?
    val entered: Boolean
    synchronized(lock) {
      val slot = sessions[sessionId] ?: return false
      hostToRelease = fullscreenHost?.takeIf { it.sessionId == sessionId }
      entered = enterFloatingWindowLocked(appCtx, slot, initialSnapshot, focusIfNewlyShown = true)
    }
    if (entered) {
      hostToRelease?.releasePointerCaptureForDemote()
    }
    return entered
  }

  fun demoteFullscreenSessionToFloating(
    context: Context,
    keepFullscreenSessionId: String? = null,
    snapshotBySessionId: Map<String, Bitmap?> = emptyMap(),
    preferredAnchorBounds: FloatingWindowGeometry.WindowBounds? = null,
  ) {
    val appCtx = context.applicationContext
    synchronized(lock) {
      demoteOtherSessionsToFloatingLocked(
        appCtx = appCtx,
        keepSessionId = keepFullscreenSessionId,
        snapshotBySessionId = snapshotBySessionId,
        preferredAnchorBounds = preferredAnchorBounds,
      )
      if (keepFullscreenSessionId != null) {
        _fullscreenSessionId.value = keepFullscreenSessionId
      }
      recomputeFocusAndAudioLocked(appCtx)
      publishActiveSessionsLocked(appCtx)
    }
  }

  private fun demoteOtherSessionsToFloatingLocked(
    appCtx: Context,
    keepSessionId: String?,
    snapshotBySessionId: Map<String, Bitmap?> = emptyMap(),
    preferredAnchorBounds: FloatingWindowGeometry.WindowBounds? = null,
  ) {
    val otherIds = sessions.keys.filter { it != keepSessionId }
    var remainingAnchor = preferredAnchorBounds
    for (otherId in otherIds) {
      val slot = sessions[otherId] ?: continue
      if (slot.session.isExtendMode) {
        releaseSessionLocked(appCtx, otherId)
        continue
      }
      val needsFloating = !slot.session.isFloatingFlow.value || slot.overlay?.isShowing != true
      if (needsFloating && Settings.canDrawOverlays(appCtx)) {
        val snap = snapshotBySessionId[otherId]?.takeIf { !it.isRecycled }
          ?: slot.session.pausedSessionBackdropFlow.value?.bitmap?.takeIf { !it.isRecycled }
        val anchorForThis = remainingAnchor
        remainingAnchor = null
        enterFloatingWindowLocked(
          appCtx = appCtx,
          slot = slot,
          initialSnapshot = snap,
          focusIfNewlyShown = false,
          excludeOccupiedSessionId = keepSessionId,
          preferredAnchorBounds = anchorForThis,
        )
      }
    }
  }

  private fun enterFloatingWindowLocked(
    appCtx: Context,
    slot: SessionSlot,
    initialSnapshot: Bitmap?,
    focusIfNewlyShown: Boolean = true,
    excludeOccupiedSessionId: String? = null,
    preferredAnchorBounds: FloatingWindowGeometry.WindowBounds? = null,
  ): Boolean {
    if (!Settings.canDrawOverlays(appCtx)) return false
    val session = slot.session
    if (session.isFloatingFlow.value && slot.overlay?.isShowing == true) {
      slot.overlay?.revealIfDocked()
      if (focusIfNewlyShown) {
        preferredFocusedSessionId = session.sessionId
        appHasAnyFocusedRemoteWindow = true
        recomputeFocusAndAudioLocked(appCtx)
      }
      return true
    }

    mainHandler.removeCallbacks(slot.launchWatchdogRunnable)
    forceFinalizeFloatingHandoffLocked(slot)
    session.fullscreenTransitionSnapshotFlow.value = null
    session.isFloatingFlow.value = true
    if (_fullscreenSessionId.value == session.sessionId) {
      _fullscreenSessionId.value = null
    }
    session.engine.setForeground(true)

    val hostTitle = session.profile.name.ifBlank {
      session.profile.tunnelRoom.ifBlank { session.profile.host }
    }
    val sid = session.sessionId
    val createdOverlay: FloatingOverlayHandle = slot.overlay ?: if (session.profile.isAndroidHost && !session.isExtendMode) {
      InteractiveAndroidFloatingWindow(
        context = appCtx,
        session = session,
        onCloseSession = { disconnectAndClose(appCtx, sid) },
        onToggleMute = { toggleMute(appCtx, sid) },
        onReturnFullscreen = { launchFullscreenFromFloating(appCtx, sid) },
        onToggleKeepUnlocked = { enabled -> setAndroidKeepUnlocked(sid, enabled) },
        onToggleDimScreen = { enabled -> setAndroidDimScreen(sid, enabled) },
        onReconnect = { reconnectSession(sid) },
        onFocusChanged = { focused ->
          if (focused) onFloatingWindowFocused(sid) else onFloatingWindowUnfocused(sid)
        },
      )
    } else {
      FloatingSessionOverlay(
        context = appCtx,
        onCloseSession = { disconnectAndClose(appCtx, sid) },
        onToggleMute = { toggleMute(appCtx, sid) },
        onReturnFullscreen = { launchFullscreenFromFloating(appCtx, sid) },
        onReconnect = { reconnectSession(sid) },
        onFocusChanged = { focused ->
          if (focused) onFloatingWindowFocused(sid) else onFloatingWindowUnfocused(sid)
        },
      )
    }.also { slot.overlay = it }

    val occupiedBounds = sessions.values
      .filter {
        it !== slot &&
          it.session.sessionId != excludeOccupiedSessionId &&
          it.session.isFloatingFlow.value &&
          it.overlay?.isShowing == true
      }
      .mapNotNull { it.overlay?.currentWindowBounds() }

    if (focusIfNewlyShown) {
      preferredFocusedSessionId = sid
      appHasAnyFocusedRemoteWindow = true
    }
    recomputeFocusAndAudioLocked(appCtx)

    val (rw, rh) = session.desktopSizeFlow.value
    createdOverlay.show(
      engine = session.engine,
      hostTitle = hostTitle,
      remoteWidth = rw,
      remoteHeight = rh,
      muted = session.isMutedFlow.value,
      muteLocked = !session.profile.supportsPerWindowMute,
      initialSnapshot = initialSnapshot,
      occupiedBounds = occupiedBounds,
      preferredBounds = preferredAnchorBounds,
    )
    createdOverlay.setVisualFocus(session.isFocusedFlow.value)
    createdOverlay.updateAndroidHostToggles(
      keepUnlocked = session.androidKeepUnlockedFlow.value,
      dimScreen = session.androidDimScreenFlow.value,
    )
    syncFloatingOverlayStatusText(createdOverlay, session, session.engine.sessionState.value)
    publishActiveSessionsLocked(appCtx)
    return true
  }

  enum class PendingFullscreenModal {
    NONE,
    FILE_TRANSFER,
    PORT_FORWARD_ADD,
    ACCESSIBILITY_GUIDE,
    TOUCHPAD_GUIDE,
  }

  fun consumePendingFullscreenModal(sessionId: String): PendingFullscreenModal {
    val slot = synchronized(lock) { sessions[sessionId] } ?: return PendingFullscreenModal.NONE
    val cur = slot.pendingFullscreenModal
    slot.pendingFullscreenModal = PendingFullscreenModal.NONE
    slot.session.pendingFullscreenModalFlow.value = PendingFullscreenModal.NONE
    return cur
  }

  fun consumePendingPortForwardRule(sessionId: String): PortForwardRule? {
    val slot = synchronized(lock) { sessions[sessionId] } ?: return null
    val cur = slot.pendingPortForwardRule
    slot.pendingPortForwardRule = null
    return cur
  }

  fun launchFullscreenFromFloating(
    context: Context,
    sessionId: String,
    pendingModal: PendingFullscreenModal = PendingFullscreenModal.NONE,
    portForwardRule: PortForwardRule? = null,
  ) {
    val appCtx = context.applicationContext
    val slotB = synchronized(lock) { sessions[sessionId] } ?: return
    val switchSeq = fullscreenSwitchSeq.incrementAndGet()
    slotB.pendingPortForwardRule = portForwardRule
    slotB.pendingFullscreenModal = pendingModal
    slotB.session.pendingFullscreenModalFlow.value = pendingModal

    val existingOverlay = slotB.overlay ?: slotB.pendingHandoffOverlay
    val capturedB = existingOverlay?.captureSnapshot()?.takeIf { !it.isRecycled }
      ?: slotB.session.pausedSessionBackdropFlow.value?.bitmap?.takeIf { !it.isRecycled }
    val curScreenPortrait = appCtx.resources.configuration.orientation == Configuration.ORIENTATION_PORTRAIT
    val targetPortrait = if (slotB.session.profile.isAndroidHost) {
      curScreenPortrait
    } else {
      slotB.session.profile.height > slotB.session.profile.width
    }
    val reusableAnchorBounds = if (curScreenPortrait == targetPortrait) {
      existingOverlay?.currentUndockedWindowBounds()
    } else {
      null
    }

    val currentHost = synchronized(lock) { fullscreenHost }
    val otherId = currentHost?.sessionId?.takeIf { it != sessionId }
    val otherSlot = if (otherId != null) synchronized(lock) { sessions[otherId] } else null
    val canInPlaceSwap =
      currentHost != null &&
      otherSlot != null &&
      currentHost.isResumedForInPlaceSwitch() &&
      !slotB.session.isExtendMode &&
      !otherSlot.session.isExtendMode &&
      !otherSlot.session.isFloatingFlow.value

    if (canInPlaceSwap && otherId != null) {
      // RemoteSessionActivity is already foreground & resumed: capture the outgoing session's
      // snapshot first, then swap both sessions atomically in-place without a bridge overlay,
      // startActivity(), or Activity.recreate().
      currentHost.releasePointerCaptureForDemote()
      val capturedTargetId = otherSlot.session.sessionId
      currentHost.requestSnapshotForDemote { snapA ->
        mainHandler.post {
          completeInPlaceFullscreenSwap(
            appCtx = appCtx,
            switchSeq = switchSeq,
            targetSessionId = sessionId,
            expectedOldSessionId = capturedTargetId,
            capturedTargetSnapshot = capturedB,
            demoteSnapshot = snapA,
            preferredAnchorBounds = reusableAnchorBounds,
          )
        }
      }
      return
    }

    if (capturedB != null) {
      slotB.session.fullscreenTransitionSnapshotFlow.value = TransitionSnapshot(
        id = transitionSnapshotSeq.incrementAndGet(),
        bitmap = capturedB,
      )
    }

    showFullscreenBridgeIfEligible(appCtx, slotB.session, capturedB, targetPortrait)

    if (
      currentHost != null &&
      otherSlot != null &&
      !otherSlot.session.isExtendMode &&
      !otherSlot.session.isFloatingFlow.value
    ) {
      currentHost.releasePointerCaptureForDemote()
      val capturedTargetId = otherSlot.session.sessionId
      currentHost.requestSnapshotForDemote { snapA ->
        mainHandler.post {
          if (fullscreenSwitchSeq.get() != switchSeq) return@post
          val snaps = if (snapA != null) mapOf(capturedTargetId to snapA) else emptyMap()
          finishLaunchFullscreenFromFloating(appCtx, sessionId, snaps, reusableAnchorBounds)
        }
      }
      return
    }
    if (currentHost != null && otherId != null) {
      currentHost.releasePointerCaptureForDemote()
    }
    finishLaunchFullscreenFromFloating(appCtx, sessionId, emptyMap(), reusableAnchorBounds)
  }

  private fun showFullscreenBridgeIfEligible(
    appCtx: Context,
    targetSession: ActiveSession,
    capturedSnapshot: Bitmap?,
    targetPortrait: Boolean,
  ) {
    if (capturedSnapshot != null && !capturedSnapshot.isRecycled && !targetSession.isExtendMode && Settings.canDrawOverlays(appCtx)) {
      val (rw, rh) = targetSession.desktopSizeFlow.value
      val bridge = fullscreenBridgeOverlay ?: FullscreenTransitionBridgeOverlay(appCtx)
      if (bridge.show(capturedSnapshot, rw, rh, targetPortrait)) {
        fullscreenBridgeOverlay = bridge
      } else {
        fullscreenBridgeOverlay = null
      }
    }
  }

  private fun completeInPlaceFullscreenSwap(
    appCtx: Context,
    switchSeq: Long,
    targetSessionId: String,
    expectedOldSessionId: String,
    capturedTargetSnapshot: Bitmap?,
    demoteSnapshot: Bitmap?,
    preferredAnchorBounds: FloatingWindowGeometry.WindowBounds?,
  ) {
    if (fullscreenSwitchSeq.get() != switchSeq) return
    val snaps = if (demoteSnapshot != null && !demoteSnapshot.isRecycled) {
      mapOf(expectedOldSessionId to demoteSnapshot)
    } else {
      emptyMap()
    }
    val hostToSwitch: FullscreenActivityHost?
    synchronized(lock) {
      val slotB = sessions[targetSessionId] ?: return
      val liveHost = fullscreenHost
      val stillEligible =
        liveHost != null &&
        liveHost.isResumedForInPlaceSwitch() &&
        liveHost.sessionId == expectedOldSessionId &&
        !slotB.session.isExtendMode
      if (!stillEligible) {
        hostToSwitch = null
      } else {
        val validTargetSnap = capturedTargetSnapshot?.takeIf { !it.isRecycled }
          ?: slotB.overlay?.captureSnapshot()?.takeIf { !it.isRecycled }
          ?: slotB.session.pausedSessionBackdropFlow.value?.bitmap?.takeIf { !it.isRecycled }
        if (validTargetSnap != null) {
          slotB.session.fullscreenTransitionSnapshotFlow.value = TransitionSnapshot(
            id = transitionSnapshotSeq.incrementAndGet(),
            bitmap = validTargetSnap,
          )
        }
        // Hide and release slotB's floating overlay BEFORE demoting session A so the old overlay
        // never lingers alongside the new one and never pushes session A out of its slot.
        prepareSlotForFullscreenRestoreLocked(slotB)
        demoteOtherSessionsToFloatingLocked(
          appCtx = appCtx,
          keepSessionId = targetSessionId,
          snapshotBySessionId = snaps,
          preferredAnchorBounds = preferredAnchorBounds,
        )
        _fullscreenSessionId.value = targetSessionId
        slotB.session.engine.setForeground(true)
        preferredFocusedSessionId = targetSessionId
        appHasAnyFocusedRemoteWindow = true
        recomputeFocusAndAudioLocked(appCtx)
        publishActiveSessionsLocked(appCtx)
        hostToSwitch = liveHost
      }
    }

    if (hostToSwitch != null) {
      if (hostToSwitch.switchToSessionInPlace(targetSessionId)) {
        return
      }
      appCtx.startActivity(
        RemoteSessionActivity.createResumeIntent(appCtx, targetSessionId),
        RemoteSessionActivity.createSmoothTransitionBundle(appCtx),
      )
      return
    }

    // Activity paused/backgrounded while capturing snapshot; fall back to cross-task launch.
    val slotB = synchronized(lock) { sessions[targetSessionId] } ?: return
    val validTargetSnap = capturedTargetSnapshot?.takeIf { !it.isRecycled }
    if (validTargetSnap != null) {
      slotB.session.fullscreenTransitionSnapshotFlow.value = TransitionSnapshot(
        id = transitionSnapshotSeq.incrementAndGet(),
        bitmap = validTargetSnap,
      )
    }
    val curScreenPortrait = appCtx.resources.configuration.orientation == Configuration.ORIENTATION_PORTRAIT
    val targetPortrait = if (slotB.session.profile.isAndroidHost) {
      curScreenPortrait
    } else {
      slotB.session.profile.height > slotB.session.profile.width
    }
    showFullscreenBridgeIfEligible(appCtx, slotB.session, validTargetSnap, targetPortrait)
    finishLaunchFullscreenFromFloating(appCtx, targetSessionId, snaps, preferredAnchorBounds)
  }

  private fun finishLaunchFullscreenFromFloating(
    appCtx: Context,
    sessionId: String,
    demoteSnapshots: Map<String, Bitmap?>,
    preferredAnchorBounds: FloatingWindowGeometry.WindowBounds? = null,
  ) {
    val slotB = synchronized(lock) { sessions[sessionId] } ?: run {
      dismissFullscreenTransitionBridge()
      return
    }
    synchronized(lock) {
      val existingOverlay = slotB.overlay
      if (existingOverlay != null && slotB.session.isFloatingFlow.value) {
        existingOverlay.prepareForFullscreenLaunch()
        mainHandler.removeCallbacks(slotB.launchWatchdogRunnable)
        mainHandler.postDelayed(slotB.launchWatchdogRunnable, FULLSCREEN_LAUNCH_WATCHDOG_MS)
      }
      demoteOtherSessionsToFloatingLocked(
        appCtx = appCtx,
        keepSessionId = sessionId,
        snapshotBySessionId = demoteSnapshots,
        preferredAnchorBounds = preferredAnchorBounds,
      )
      _fullscreenSessionId.value = sessionId
      preferredFocusedSessionId = sessionId
      appHasAnyFocusedRemoteWindow = true
      recomputeFocusAndAudioLocked(appCtx)
      publishActiveSessionsLocked(appCtx)
    }
    appCtx.startActivity(
      RemoteSessionActivity.createResumeIntent(appCtx, sessionId),
      RemoteSessionActivity.createSmoothTransitionBundle(appCtx),
    )
  }

  fun updateFloatingTransitionCover(sessionId: String, snapshot: Bitmap?) {
    val slot = synchronized(lock) { sessions[sessionId] } ?: return
    if (slot.session.isFloatingFlow.value) {
      slot.overlay?.updateTransitionCover(snapshot)
    }
  }

  private fun prepareSlotForFullscreenRestoreLocked(slot: SessionSlot): FloatingWindowGeometry.WindowBounds? {
    mainHandler.removeCallbacks(slot.launchWatchdogRunnable)
    val existingOverlay = slot.overlay ?: slot.pendingHandoffOverlay
    val reusableAnchor = existingOverlay?.currentUndockedWindowBounds()
    val existingSnapshot = slot.session.fullscreenTransitionSnapshotFlow.value?.takeIf { !it.bitmap.isRecycled }
    if (existingSnapshot == null) {
      val captured = existingOverlay?.captureSnapshot()?.takeIf { !it.isRecycled }
        ?: slot.session.pausedSessionBackdropFlow.value?.bitmap?.takeIf { !it.isRecycled }
      if (captured != null) {
        slot.session.fullscreenTransitionSnapshotFlow.value = TransitionSnapshot(
          id = transitionSnapshotSeq.incrementAndGet(),
          bitmap = captured,
        )
      }
    }
    slot.session.pausedSessionBackdropFlow.value = null
    slot.overlay = null
    slot.session.isFloatingFlow.value = false
    if (existingOverlay != null && existingOverlay !== slot.pendingHandoffOverlay) {
      slot.pendingHandoffOverlay = existingOverlay
      slot.handoffSurfaceAttached = false
      mainHandler.removeCallbacks(slot.handoffTimeoutRunnable)
      mainHandler.postDelayed(slot.handoffTimeoutRunnable, FLOATING_HANDOFF_TIMEOUT_MS)
      existingOverlay.hideImmediatelyForFullscreenHandoff()
    } else if (slot.pendingHandoffOverlay != null) {
      mainHandler.removeCallbacks(slot.handoffTimeoutRunnable)
      mainHandler.postDelayed(slot.handoffTimeoutRunnable, FLOATING_HANDOFF_TIMEOUT_MS)
      slot.pendingHandoffOverlay?.hideImmediatelyForFullscreenHandoff()
    }
    return reusableAnchor
  }

  fun beginRestoreFromFloatingToFullscreen(context: Context, sessionId: String) {
    val appCtx = context.applicationContext
    synchronized(lock) {
      val slot = sessions[sessionId] ?: return
      val reusableAnchor = prepareSlotForFullscreenRestoreLocked(slot)
      demoteOtherSessionsToFloatingLocked(
        appCtx = appCtx,
        keepSessionId = sessionId,
        preferredAnchorBounds = reusableAnchor,
      )
      _fullscreenSessionId.value = sessionId
      slot.session.engine.setForeground(true)
      preferredFocusedSessionId = sessionId
      appHasAnyFocusedRemoteWindow = true
      recomputeFocusAndAudioLocked(appCtx)
      publishActiveSessionsLocked(appCtx)
    }
  }

  fun completeFloatingOverlayHandoff(sessionId: String) {
    synchronized(lock) {
      val slot = sessions[sessionId] ?: return
      slot.handoffSurfaceAttached = true
      forceFinalizeFloatingHandoffLocked(slot)
    }
  }

  fun exitFloatingOverlayToFullscreen(context: Context, sessionId: String) {
    beginRestoreFromFloatingToFullscreen(context, sessionId)
    forceFinalizeFloatingHandoff(sessionId)
  }

  private fun forceFinalizeFloatingHandoff(sessionId: String) {
    synchronized(lock) {
      val slot = sessions[sessionId] ?: return
      forceFinalizeFloatingHandoffLocked(slot)
    }
  }

  private fun forceFinalizeFloatingHandoffLocked(slot: SessionSlot) {
    mainHandler.removeCallbacks(slot.handoffTimeoutRunnable)
    val pending = slot.pendingHandoffOverlay ?: return
    slot.pendingHandoffOverlay = null
    slot.handoffSurfaceAttached = false
    pending.dismiss()
  }

  private const val FLOATING_HANDOFF_TIMEOUT_MS = 600L
  private const val FULLSCREEN_LAUNCH_WATCHDOG_MS = 650L

  fun hasPendingFullscreenBridge(): Boolean = fullscreenBridgeOverlay?.isShowing == true

  fun dismissFullscreenTransitionBridge() {
    val bridge = fullscreenBridgeOverlay ?: return
    fullscreenBridgeOverlay = null
    bridge.dismiss()
  }

  fun clearFullscreenTransitionSnapshot(sessionId: String, expectedId: Long? = null) {
    val session = synchronized(lock) { sessions[sessionId]?.session } ?: return
    val cur = session.fullscreenTransitionSnapshotFlow.value ?: return
    if (expectedId == null || cur.id == expectedId) {
      session.fullscreenTransitionSnapshotFlow.value = null
    }
  }

  fun onFloatingWindowFocused(sessionId: String) {
    synchronized(lock) {
      if (!sessions.containsKey(sessionId)) return
      preferredFocusedSessionId = sessionId
      appHasAnyFocusedRemoteWindow = true
      recomputeFocusAndAudioLocked(null)
      publishActiveSessionsLocked(null)
    }
  }

  fun onFloatingWindowUnfocused(sessionId: String) {
    synchronized(lock) {
      if (preferredFocusedSessionId == sessionId) {
        appHasAnyFocusedRemoteWindow = false
        recomputeFocusAndAudioLocked(null)
        publishActiveSessionsLocked(null)
      }
    }
  }

  fun onFullscreenSessionFocused(sessionId: String, hasFocus: Boolean) {
    synchronized(lock) {
      if (!sessions.containsKey(sessionId)) return
      if (hasFocus) {
        preferredFocusedSessionId = sessionId
        appHasAnyFocusedRemoteWindow = true
      } else if (preferredFocusedSessionId == sessionId) {
        appHasAnyFocusedRemoteWindow = false
      }
      recomputeFocusAndAudioLocked(null)
      publishActiveSessionsLocked(null)
    }
  }

  private fun recomputeFocusAndAudioLocked(appCtx: Context?) {
    val activeFocusId = if (appHasAnyFocusedRemoteWindow) preferredFocusedSessionId else null
    _focusedSessionId.value = activeFocusId
    for (slot in sessions.values) {
      val s = slot.session
      val isFocused = activeFocusId == s.sessionId
      s.isFocusedFlow.value = isFocused
      slot.overlay?.setVisualFocus(isFocused)
      s.engine.setHostFocusActive(isFocused)

      val supportsMute = s.profile.supportsPerWindowMute
      s.muteLockedFlow.value = !supportsMute
      if (!supportsMute) {
        s.manualMutedFlow.value = false
      }
      val effectiveMuted = FloatingWindowGeometry.resolveEffectiveSessionMute(
        protocol = s.profile.sessionProtocol,
        manualMuted = s.manualMutedFlow.value,
        muteWhenUnfocused = s.profile.muteWhenUnfocused,
        isFocused = isFocused,
      )
      s.isMutedFlow.value = effectiveMuted
      if (supportsMute) {
        s.engine.setClientAudioVolume(s.profile.audioVolume)
        s.engine.setClientAudioMuted(effectiveMuted)
      }
      slot.overlay?.updateMuteLocked(!supportsMute)
      slot.overlay?.updateMuted(effectiveMuted)
    }
  }

  fun toggleMute(context: Context, sessionId: String): Boolean {
    val slot = synchronized(lock) { sessions[sessionId] } ?: return false
    if (!slot.session.profile.supportsPerWindowMute) {
      emitSessionToast(
        context,
        sessionId,
        "传统 RDP 模式受底层限制不支持单窗静音，已锁定播放；串流模式可单窗静音",
        SessionToastTone.WARNING,
        3200L,
      )
      return false
    }
    val nextManual = !slot.session.manualMutedFlow.value
    setMuted(context, sessionId, nextManual)
    return slot.session.isMutedFlow.value
  }

  fun setMuted(context: Context, sessionId: String, muted: Boolean) {
    synchronized(lock) {
      val slot = sessions[sessionId] ?: return
      if (!slot.session.profile.supportsPerWindowMute) {
        slot.session.manualMutedFlow.value = false
        recomputeFocusAndAudioLocked(context.applicationContext)
        publishActiveSessionsLocked(context.applicationContext)
        return
      }
      slot.session.manualMutedFlow.value = muted
      recomputeFocusAndAudioLocked(context.applicationContext)
      publishActiveSessionsLocked(context.applicationContext)
    }
  }

  fun setAudioVolumeLive(sessionId: String, volumePercent: Int) {
    val clamped = com.ldq.rdp.model.clampAudioVolume(volumePercent)
    val active = synchronized(lock) { sessions[sessionId]?.session } ?: return
    if (!active.profile.supportsPerWindowMute) return
    active.engine.setClientAudioVolume(clamped)
  }

  fun setMuteWhenUnfocused(context: Context, sessionId: String, enabled: Boolean) {
    val slot = synchronized(lock) { sessions[sessionId] } ?: return
    if (!slot.session.profile.supportsPerWindowMute) {
      emitSessionToast(
        context,
        sessionId,
        "传统 RDP 模式暂不支持失焦静音，串流模式可用",
        SessionToastTone.WARNING,
        3000L,
      )
      return
    }
    val updated = slot.session.profile.copy(muteWhenUnfocused = enabled)
    slot.session.profile = updated
    slot.session.profileFlow.value = updated
    slot.session.scope.launch(Dispatchers.IO) {
      runCatching { slot.session.repository.upsertProfile(updated) }
    }
    synchronized(lock) {
      recomputeFocusAndAudioLocked(context.applicationContext)
      publishActiveSessionsLocked(context.applicationContext)
    }
  }

  fun setRedirectClipboard(context: Context, sessionId: String, enabled: Boolean) {
    val slot = synchronized(lock) { sessions[sessionId] } ?: return
    val updated = slot.session.profile.copy(redirectClipboard = enabled)
    slot.session.profile = updated
    slot.session.profileFlow.value = updated
    slot.session.engine.setRedirectClipboard(enabled)
    slot.session.scope.launch(Dispatchers.IO) {
      runCatching { slot.session.repository.upsertProfile(updated) }
    }
    synchronized(lock) {
      publishActiveSessionsLocked(context.applicationContext)
    }
  }

  fun setViewOnly(sessionId: String, enabled: Boolean) {
    synchronized(lock) {
      sessions[sessionId]?.session?.isViewOnlyFlow?.value = enabled
    }
  }

  fun toggleViewOnly(sessionId: String): Boolean {
    return synchronized(lock) {
      val session = sessions[sessionId]?.session ?: return false
      val next = !session.isViewOnlyFlow.value
      session.isViewOnlyFlow.value = next
      next
    }
  }

  fun sendAndroidNavAction(sessionId: String, action: Int) {
    val session = synchronized(lock) { sessions[sessionId]?.session } ?: return
    if (session.isViewOnlyFlow.value) return
    session.engine.sendSpecialAction(action)
  }

  fun syncClipboardToRemote(context: Context, sessionId: String) {
    val eng = synchronized(lock) { sessions[sessionId]?.session?.engine } ?: return
    eng.forceSyncClipboardToRemote()
    emitSessionToast(context, sessionId, "已同步本机剪贴板到远端设备", SessionToastTone.INFO, 2600L)
  }

  fun reconnectSession(sessionId: String) {
    val active = synchronized(lock) { sessions[sessionId]?.session } ?: return
    active.engine.disconnect(lockRemoteIfEnabled = active.profile.lockOnDisconnect)
    active.engine.connect(active.profile)
  }

  fun switchTransportMode(context: Context, sessionId: String, targetMode: TransportMode): Boolean {
    val appCtx = context.applicationContext
    val active = synchronized(lock) { sessions[sessionId]?.session } ?: return false
    val curSession = active.engine.sessionState.value
    val isLive = curSession is RdpSessionState.Connected || curSession is RdpSessionState.Connecting
    val relayUnavailable =
      TunnelClientManager.shouldBlockSwitchToRelay(active.engine.currentTunnelStatus(), isLive) ||
        (isLive && active.engine.connectionStats.value.relayDisabled)
    if (targetMode == TransportMode.RELAY_ONLY && relayUnavailable) {
      emitSessionToast(
        appCtx,
        sessionId,
        TunnelClientManager.ERR_RELAY_DISABLED_BY_SERVER,
        SessionToastTone.WARNING,
        3800L,
      )
      return false
    }
    val updated = active.profile.copy(
      transportMode = targetMode,
      tunnelServer = active.profile.tunnelServer.ifBlank { active.profile.host },
    ).retainRdpMicrophoneFrom(active.profile)
    active.profile = updated
    active.profileFlow.value = updated
    active.scope.launch(Dispatchers.IO) {
      active.repository.upsertProfile(updated)
    }
    active.engine.disconnect(lockRemoteIfEnabled = false)
    active.engine.connect(updated)
    publishSessionMutation(appCtx)
    return true
  }

  fun applyProfileSettings(
    context: Context,
    sessionId: String,
    updated: ConnectionProfile,
    reconnectNow: Boolean,
  ): Boolean {
    val appCtx = context.applicationContext
    val active = synchronized(lock) { sessions[sessionId]?.session } ?: return false
    val prevProfile = active.profile
    val prevProtocol = prevProfile.sessionProtocol
    val curSession = active.engine.sessionState.value
    val isLive = curSession is RdpSessionState.Connected || curSession is RdpSessionState.Connecting
    val relayUnavailable =
      TunnelClientManager.shouldBlockSwitchToRelay(active.engine.currentTunnelStatus(), isLive) ||
        (isLive && active.engine.connectionStats.value.relayDisabled)
    if (updated.transportMode == TransportMode.RELAY_ONLY &&
      prevProfile.transportMode != TransportMode.RELAY_ONLY &&
      relayUnavailable
    ) {
      emitSessionToast(
        appCtx,
        sessionId,
        TunnelClientManager.ERR_RELAY_DISABLED_BY_SERVER,
        SessionToastTone.WARNING,
        3800L,
      )
      return false
    }
    val mergedUpdated = if (
      updated.isAndroidHost &&
      !active.isExtendMode
    ) {
      updated.copy(
        androidKeepUnlocked = active.androidKeepUnlockedFlow.value,
        androidDimScreen = active.androidDimScreenFlow.value,
      )
    } else {
      updated
    }
    val portForwardsChanged = mergedUpdated.portForwards != prevProfile.portForwards
    if (portForwardsChanged) {
      val conflictMsg = com.ldq.rdp.tunnel.StandalonePortForwardManager.checkForwardPortConflict(
        excludeProfileId = mergedUpdated.id,
        rules = mergedUpdated.portForwards,
      )
      if (conflictMsg != null) {
        emitSessionToast(appCtx, sessionId, conflictMsg, SessionToastTone.DANGER, 3800L)
        return false
      }
    }
    updateProfile(sessionId, mergedUpdated)
    active.scope.launch(Dispatchers.IO) {
      runCatching { active.repository.upsertProfile(mergedUpdated) }
    }
    com.ldq.rdp.tunnel.StandalonePortForwardManager.syncProfileUpdate(appCtx, mergedUpdated)
    val activeDispForApply = active.engine.displayList.value.findActive()
    val isCurrentlyPhysical = !mergedUpdated.isAndroidHost &&
      activeDispForApply != null &&
      !activeDispForApply.isVirtual &&
      !(mergedUpdated.useVirtualDisplay && mergedUpdated.privacyScreen) &&
      !(!prevProfile.useVirtualDisplay && mergedUpdated.useVirtualDisplay)
    val streamResolutionMismatch = !mergedUpdated.isAndroidHost && !isCurrentlyPhysical && hasLiveStreamResolutionMismatch(
      sessionState = curSession,
      targetWidth = mergedUpdated.width,
      targetHeight = mergedUpdated.height,
      isLinuxProportionalScale = mergedUpdated.isLinuxHost &&
        mergedUpdated.useVirtualDisplay &&
        com.ldq.rdp.model.normalizeLinuxScaleMode(mergedUpdated.linuxScaleMode) == com.ldq.rdp.model.LINUX_SCALE_MODE_PROPORTIONAL,
      scalePercent = mergedUpdated.streamScalePercent,
    )
    val androidResChanged = mergedUpdated.isAndroidHost &&
      (mergedUpdated.androidResolutionMode != prevProfile.androidResolutionMode ||
        mergedUpdated.width != prevProfile.width ||
        mergedUpdated.height != prevProfile.height)
    val linuxScaleModeChanged = mergedUpdated.isLinuxHost &&
      com.ldq.rdp.model.normalizeLinuxScaleMode(mergedUpdated.linuxScaleMode) !=
      com.ldq.rdp.model.normalizeLinuxScaleMode(prevProfile.linuxScaleMode)
    val displaySelectionChanged = !mergedUpdated.isAndroidHost &&
      (mergedUpdated.selectedDisplayId != prevProfile.selectedDisplayId ||
        mergedUpdated.displayOverrides != prevProfile.displayOverrides)
    val streamParamsChanged =
      androidResChanged ||
        linuxScaleModeChanged ||
        (!mergedUpdated.isAndroidHost && (mergedUpdated.width != prevProfile.width || mergedUpdated.height != prevProfile.height)) ||
        streamResolutionMismatch ||
        mergedUpdated.streamFps != prevProfile.streamFps ||
        mergedUpdated.preferHevc != prevProfile.preferHevc ||
        mergedUpdated.targetBitrateMbps != prevProfile.targetBitrateMbps ||
        mergedUpdated.streamScalePercent != prevProfile.streamScalePercent ||
        (!mergedUpdated.isAndroidHost && mergedUpdated.useVirtualDisplay != prevProfile.useVirtualDisplay) ||
        (!mergedUpdated.isAndroidHost && mergedUpdated.privacyScreen != prevProfile.privacyScreen) ||
        mergedUpdated.redirectAudio != prevProfile.redirectAudio ||
        (!mergedUpdated.isAndroidHost && mergedUpdated.lockOnDisconnect != prevProfile.lockOnDisconnect) ||
        mergedUpdated.blockHostInput != prevProfile.blockHostInput
    if (mergedUpdated.sessionProtocol != prevProtocol || reconnectNow) {
      active.engine.disconnect(lockRemoteIfEnabled = false)
      active.engine.connect(mergedUpdated)
    } else {
      if (portForwardsChanged) {
        active.engine.setPortForwards(mergedUpdated.portForwards) { res ->
          res.onFailure { err ->
            emitSessionToast(
              appCtx,
              sessionId,
              err.message ?: "端口映射生效失败",
              SessionToastTone.DANGER,
              3800L,
            )
          }
        }
      }
      if (mergedUpdated.sessionProtocol == SessionProtocol.DIRECT_STREAM) {
        if (streamParamsChanged) {
          active.engine.updateDirectStreamConfig(
            width = mergedUpdated.width,
            height = mergedUpdated.height,
            fps = mergedUpdated.streamFps,
            bitrateMbps = mergedUpdated.targetBitrateMbps,
            useVirtualDisplay = mergedUpdated.useVirtualDisplay,
            privacyScreen = mergedUpdated.privacyScreen,
            redirectAudio = mergedUpdated.redirectAudio,
            lockOnDisconnect = mergedUpdated.lockOnDisconnect,
            streamScalePercent = mergedUpdated.streamScalePercent,
            blockHostInput = mergedUpdated.blockHostInput,
            androidResolutionMode = mergedUpdated.androidResolutionMode,
            linuxScaleMode = mergedUpdated.linuxScaleMode,
            hostScreenWidth = mergedUpdated.hostScreenWidth,
            hostScreenHeight = mergedUpdated.hostScreenHeight,
            preferHevc = mergedUpdated.preferHevc,
          )
        }
        if (displaySelectionChanged || (!mergedUpdated.isAndroidHost && mergedUpdated.useVirtualDisplay != prevProfile.useVirtualDisplay)) {
          val effDispId = when {
            mergedUpdated.useVirtualDisplay && mergedUpdated.privacyScreen -> "vdd"
            !prevProfile.useVirtualDisplay && mergedUpdated.useVirtualDisplay -> "vdd"
            prevProfile.useVirtualDisplay && !mergedUpdated.useVirtualDisplay && mergedUpdated.selectedDisplayId == "vdd" -> ""
            else -> mergedUpdated.selectedDisplayId.ifBlank { activeDispForApply?.id.orEmpty() }
          }
          val (selW, selH, selSc) = if (effDispId == "vdd" || (effDispId.isEmpty() && mergedUpdated.useVirtualDisplay)) {
            Triple(mergedUpdated.width, mergedUpdated.height, mergedUpdated.streamScalePercent)
          } else {
            val ov = mergedUpdated.overrideForDisplay(effDispId)
            Triple(ov.width, ov.height, ov.scalePercent)
          }
          active.engine.selectDirectStreamDisplay(effDispId, selW, selH, selSc)
        }
        val nextEncoder = com.ldq.rdp.model.normalizeVideoEncoderPreference(mergedUpdated.videoEncoder)
        val prevEncoder = com.ldq.rdp.model.normalizeVideoEncoderPreference(prevProfile.videoEncoder)
        if (mergedUpdated.supportsHostVideoEncoderSelection && !active.isExtendMode && nextEncoder != prevEncoder) {
          active.engine.setDirectStreamVideoEncoder(nextEncoder)
        }
      }
    }
    return true
  }

  fun selectDirectStreamDisplay(context: Context, sessionId: String, displayId: String): Boolean {
    val active = synchronized(lock) { sessions[sessionId]?.session } ?: return false
    val cur = active.profile
    if (cur.isAndroidHost || active.isExtendMode) return false
    val cleanId = displayId.trim().take(256)
    val updated = cur.copy(selectedDisplayId = cleanId)
    updateProfile(sessionId, updated)
    active.scope.launch(Dispatchers.IO) {
      runCatching { active.repository.upsertProfile(updated) }
    }
    if (updated.sessionProtocol == SessionProtocol.DIRECT_STREAM) {
      val (w, h, sc) = if (cleanId == "vdd") {
        Triple(updated.width, updated.height, updated.streamScalePercent)
      } else {
        val ov = updated.overrideForDisplay(cleanId)
        Triple(ov.width, ov.height, ov.scalePercent)
      }
      active.engine.selectDirectStreamDisplay(cleanId, w, h, sc)
    }
    return true
  }

  fun disconnectAndClose(context: Context, sessionId: String) {
    val appCtx = context.applicationContext
    val hostToFinish: FullscreenActivityHost?
    synchronized(lock) {
      val host = fullscreenHost
      hostToFinish = if (host != null && host.sessionId == sessionId) host else null
      releaseSessionLocked(appCtx, sessionId)
    }
    hostToFinish?.finishHost()
  }

  fun disconnectAll(context: Context) {
    val appCtx = context.applicationContext
    val hostToFinish: FullscreenActivityHost?
    synchronized(lock) {
      hostToFinish = fullscreenHost
      val ids = sessions.keys.toList()
      for (id in ids) {
        releaseSessionLocked(appCtx, id)
      }
    }
    hostToFinish?.finishHost()
  }

  fun releaseSession(context: Context, sessionId: String) {
    val appCtx = context.applicationContext
    synchronized(lock) {
      releaseSessionLocked(appCtx, sessionId)
    }
  }

  private fun releaseSessionLocked(appCtx: Context, sessionId: String) {
    val slot = sessions.remove(sessionId) ?: return
    val session = slot.session
    mainHandler.removeCallbacks(slot.launchWatchdogRunnable)
    mainHandler.removeCallbacks(slot.handoffTimeoutRunnable)
    slot.overlay?.dismiss()
    slot.overlay = null
    slot.pendingHandoffOverlay?.dismiss()
    slot.pendingHandoffOverlay = null
    session.fullscreenTransitionSnapshotFlow.value = null
    session.pausedSessionBackdropFlow.value = null
    session.isFloatingFlow.value = false

    if (_fullscreenSessionId.value == sessionId) {
      _fullscreenSessionId.value = null
      dismissFullscreenTransitionBridge()
    }
    if (preferredFocusedSessionId == sessionId) {
      preferredFocusedSessionId = _fullscreenSessionId.value
        ?: sessions.values.lastOrNull()?.session?.sessionId
      if (preferredFocusedSessionId == null) {
        appHasAnyFocusedRemoteWindow = false
      }
    }

    slot.stateForwardJob?.cancel()
    slot.stateForwardJob = null
    slot.statsForwardJob?.cancel()
    slot.statsForwardJob = null

    runCatching { session.engine.setCursorListener(null) }
    runCatching {
      if (session.isExtendMode) {
        session.engine.disconnectExtendDisplay()
      } else {
        session.engine.disconnect(lockRemoteIfEnabled = session.profile.lockOnDisconnect)
      }
    }
    runCatching { session.engine.release() }
    runCatching { session.scope.cancel() }

    recomputeFocusAndAudioLocked(appCtx)
    publishActiveSessionsLocked(appCtx)
  }

  private fun publishActiveSessionsLocked(appCtx: Context?) {
    val fsId = _fullscreenSessionId.value
    val list = sessions.values.map { slot ->
      val s = slot.session
      val floating = s.isFloatingFlow.value
      ActiveSessionUiSummary(
        sessionId = s.sessionId,
        profile = s.profile,
        sessionState = s.engine.sessionState.value,
        stats = s.engine.connectionStats.value,
        isFloating = floating,
        isFullscreen = fsId == s.sessionId && !floating,
        isMuted = s.isMutedFlow.value,
        manualMuted = s.manualMutedFlow.value,
        muteLocked = s.muteLockedFlow.value,
        isFocused = s.isFocusedFlow.value,
        isExtendMode = s.isExtendMode,
        createdAtMs = s.createdAtMs,
      )
    }.sortedBy { it.createdAtMs }
    _activeSessions.value = list
    val floatingList = list.filter { it.isFloating }
    _hasFloatingSessions.value = floatingList.isNotEmpty()
    if (appCtx != null) {
      if (floatingList.isEmpty()) {
        FloatingSessionService.stop(appCtx)
      } else {
        val primary = floatingList.last()
        val primaryTitle = primary.profile.name.ifBlank {
          primary.profile.tunnelRoom.ifBlank { primary.profile.host.ifBlank { "LDQ 远控" } }
        }
        val namesJoined = floatingList.joinToString("、") { sum ->
          sum.profile.name.ifBlank { sum.profile.tunnelRoom.ifBlank { sum.profile.host.ifBlank { "远端" } } }
        }
        FloatingSessionService.start(
          context = appCtx,
          floatingCount = floatingList.size,
          primarySessionId = primary.sessionId,
          primaryHostTitle = primaryTitle,
          summaryHosts = namesJoined,
        )
      }
    }
  }
}

interface FloatingOverlayHandle {
  val isShowing: Boolean

  fun currentWindowBounds(): FloatingWindowGeometry.WindowBounds? = null

  fun currentUndockedWindowBounds(): FloatingWindowGeometry.WindowBounds? = currentWindowBounds()

  fun show(
    engine: RdpEngine,
    hostTitle: String,
    remoteWidth: Int,
    remoteHeight: Int,
    muted: Boolean,
    muteLocked: Boolean = false,
    initialSnapshot: Bitmap? = null,
    occupiedBounds: List<FloatingWindowGeometry.WindowBounds> = emptyList(),
    preferredBounds: FloatingWindowGeometry.WindowBounds? = null,
  )

  fun setVisualFocus(focused: Boolean) = Unit

  fun updateTransitionCover(snapshot: Bitmap?)

  fun prepareForFullscreenLaunch()

  fun hideImmediatelyForFullscreenHandoff()

  fun cancelFullscreenLaunch()

  fun captureSnapshot(): Bitmap?

  fun updateMuted(muted: Boolean)

  fun updateMuteLocked(locked: Boolean) = Unit

  fun updateHostLabel(title: String)

  fun updateRemoteAspect(width: Int, height: Int)

  fun updateConnectionStatus(connecting: Boolean, statusText: String?, canReconnect: Boolean)

  fun updateAndroidHostToggles(keepUnlocked: Boolean, dimScreen: Boolean)

  fun revealIfDocked()

  fun dismiss()
}
