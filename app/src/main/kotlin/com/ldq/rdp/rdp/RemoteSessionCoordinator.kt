package com.ldq.rdp.rdp

import android.content.Context
import android.content.res.Configuration
import android.graphics.Bitmap
import android.media.AudioManager
import android.os.Handler
import android.os.Looper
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
    val safeW = panelWidth.coerceAtMost((screenWidthPx - marginPx * 2).coerceAtLeast(120)).coerceAtLeast(120)
    val safeH = panelHeight.coerceAtMost((screenHeightPx - topInsetPx - bottomInsetPx).coerceAtLeast(120)).coerceAtLeast(80)
    val minX = marginPx.coerceAtLeast(0)
    val maxX = (screenWidthPx - safeW - minX).coerceAtLeast(minX)
    val minY = topInsetPx.coerceAtLeast(minX)
    val maxY = (screenHeightPx - safeH - bottomInsetPx.coerceAtLeast(minX)).coerceAtLeast(minY)

    val leftCandidateX = anchorWinBounds.x - gapPx - safeW
    val rightCandidateX = anchorWinBounds.x + anchorWinBounds.width + gapPx
    val fitsLeft = leftCandidateX >= minX
    val fitsRight = rightCandidateX + safeW <= screenWidthPx - minX
    val winCenterX = anchorWinBounds.x + anchorWinBounds.width / 2

    val chosenX = when {
      winCenterX > screenWidthPx / 2 && fitsLeft -> leftCandidateX
      winCenterX <= screenWidthPx / 2 && fitsRight -> rightCandidateX
      fitsLeft -> leftCandidateX
      fitsRight -> rightCandidateX
      anchorWinBounds.x - minX >= (screenWidthPx - minX) - (anchorWinBounds.x + anchorWinBounds.width) -> minX
      else -> maxX
    }.coerceIn(minX, maxX)

    val chosenY = anchorWinBounds.y.coerceIn(minY, maxY)
    return WindowBounds(x = chosenX, y = chosenY, width = safeW, height = safeH)
  }
}

/**
 * Application-scoped holder that keeps an active [SwitchableRdpEngine] alive when
 * [RemoteSessionActivity] transitions into the floating overlay mini-window and seamlessly
 * hands surfaces back and forth without dropping the PC connection.
 */
object RemoteSessionCoordinator {
  data class ActiveSession(
    var profile: ConnectionProfile,
    val engine: SwitchableRdpEngine,
    val pointerController: PointerCaptureController,
    val desktopSizeFlow: MutableStateFlow<Pair<Int, Int>>,
    val scope: CoroutineScope,
    val repository: ProfileRepository,
    val isExtendMode: Boolean = false,
  )

  data class TransitionSnapshot(
    val id: Long,
    val bitmap: Bitmap,
  )

  private val mainHandler = Handler(Looper.getMainLooper())
  private val lock = Any()

  @Volatile private var currentSession: ActiveSession? = null
  @Volatile private var overlay: FloatingOverlayHandle? = null
  @Volatile private var pendingHandoffOverlay: FloatingOverlayHandle? = null
  @Volatile private var fullscreenBridgeOverlay: FullscreenTransitionBridgeOverlay? = null
  @Volatile private var handoffSurfaceAttached = false
  @Volatile private var activityFinishCallback: (() -> Unit)? = null
  @Volatile private var stateForwardJob: Job? = null
  @Volatile private var statsForwardJob: Job? = null
  @Volatile private var mutedBySession = false
  private val transitionSnapshotSeq = AtomicLong(0L)
  private val handoffTimeoutRunnable = Runnable {
    forceFinalizeFloatingHandoff()
  }
  private val launchWatchdogRunnable = Runnable {
    if (_isFloatingMode.value) {
      dismissFullscreenTransitionBridge()
      overlay?.cancelFullscreenLaunch()
    }
  }

  private val _hasActiveSession = MutableStateFlow(false)
  val hasActiveSession: StateFlow<Boolean> = _hasActiveSession.asStateFlow()

  private val _activeProfile = MutableStateFlow<ConnectionProfile?>(null)
  val activeProfile: StateFlow<ConnectionProfile?> = _activeProfile.asStateFlow()

  private val _activeSessionState = MutableStateFlow<RdpSessionState?>(null)
  val activeSessionState: StateFlow<RdpSessionState?> = _activeSessionState.asStateFlow()

  private val _activeConnectionStats = MutableStateFlow<ConnectionStats?>(null)
  val activeConnectionStats: StateFlow<ConnectionStats?> = _activeConnectionStats.asStateFlow()

  private val _isFloatingMode = MutableStateFlow(false)
  val isFloatingMode: StateFlow<Boolean> = _isFloatingMode.asStateFlow()

  private val _isMuted = MutableStateFlow(false)
  val isMuted: StateFlow<Boolean> = _isMuted.asStateFlow()

  private val _isViewOnly = MutableStateFlow(false)
  val isViewOnly: StateFlow<Boolean> = _isViewOnly.asStateFlow()

  private val _androidKeepUnlocked = MutableStateFlow(false)
  val androidKeepUnlocked: StateFlow<Boolean> = _androidKeepUnlocked.asStateFlow()

  private val _androidDimScreen = MutableStateFlow(false)
  val androidDimScreen: StateFlow<Boolean> = _androidDimScreen.asStateFlow()

  private val _fullscreenTransitionSnapshot = MutableStateFlow<TransitionSnapshot?>(null)
  val fullscreenTransitionSnapshot: StateFlow<TransitionSnapshot?> =
    _fullscreenTransitionSnapshot.asStateFlow()

  private val _pausedSessionBackdrop = MutableStateFlow<TransitionSnapshot?>(null)
  val pausedSessionBackdrop: StateFlow<TransitionSnapshot?> =
    _pausedSessionBackdrop.asStateFlow()

  fun setPausedSessionBackdrop(snapshot: Bitmap?) {
    if (snapshot != null && !snapshot.isRecycled) {
      _pausedSessionBackdrop.value = TransitionSnapshot(
        id = transitionSnapshotSeq.incrementAndGet(),
        bitmap = snapshot,
      )
    } else if (snapshot == null) {
      _pausedSessionBackdrop.value = null
    }
  }

  fun setDebugNetem(spec: String) {
    val normalized = spec.trim().ifBlank { "off" }
    currentSession?.engine?.setDebugNetem(normalized)
  }

  fun getActiveSession(): ActiveSession? = currentSession

  fun startOrAttach(
    context: Context,
    requestedProfile: ConnectionProfile,
    resumeExistingOnly: Boolean = false,
    extendOptions: ExtendSessionOptions? = null,
  ): ActiveSession {
    val appCtx = context.applicationContext
    val activeExtend = extendOptions?.takeIf { it.enabled }
    val extendEnabled = activeExtend != null
    synchronized(lock) {
      val existing = currentSession
      if (!extendEnabled &&
        existing != null &&
        !existing.isExtendMode && (
          resumeExistingOnly ||
            (existing.profile.id == requestedProfile.id &&
              existing.engine.sessionState.value !is RdpSessionState.Error &&
              existing.engine.sessionState.value !is RdpSessionState.Disconnected)
        )
      ) {
        return existing
      }
      releaseSessionLocked(appCtx)

      val initW = activeExtend?.width ?: requestedProfile.width
      val initH = activeExtend?.height ?: requestedProfile.height
      val effectiveProto = if (extendEnabled) SessionProtocol.DIRECT_STREAM else requestedProfile.sessionProtocol
      val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
      val repository = ProfileRepository(appCtx)
      val desktopSizeFlow = MutableStateFlow(
        initW.coerceAtLeast(1) to initH.coerceAtLeast(1)
      )
      val pointerController = PointerCaptureController(
        desktopWidth = initW,
        desktopHeight = initH,
        sensitivity = requestedProfile.mouseSensitivity,
      )

      lateinit var sessionRef: ActiveSession
      val onPinFingerprint: (String) -> Unit = { pinnedFp ->
        mainHandler.post {
          val current = sessionRef.profile
          if (current.peerCertFingerprint.isBlank()) {
            val updated = current.copy(peerCertFingerprint = pinnedFp)
            sessionRef.profile = updated
            _activeProfile.value = updated
            repository.upsertProfile(updated)
          }
        }
      }
      val onDirectCertFingerprintTrusted: (String) -> Unit = { trustedFp ->
        mainHandler.post {
          val current = sessionRef.profile
          if (!current.directCertFingerprint.equals(trustedFp, ignoreCase = true)) {
            val updated = current.copy(directCertFingerprint = trustedFp)
            sessionRef.profile = updated
            _activeProfile.value = updated
            repository.upsertProfile(updated)
          }
        }
      }
      val onDesktopResize: (Int, Int) -> Unit = { width, height ->
        pointerController.updateDesktopSize(width, height)
        mainHandler.post {
          val size = width.coerceAtLeast(1) to height.coerceAtLeast(1)
          desktopSizeFlow.value = size
          overlay?.updateRemoteAspect(size.first, size.second)
        }
      }

      val onTunnelHandleReady: (Long) -> Unit = { handle ->
        scope.launch(Dispatchers.IO) {
          val curProfile = sessionRef.profile
          val tunnelMgr = com.ldq.rdp.tunnel.TunnelClientManager()
          val tunnelSt = tunnelMgr.getStatus(handle)
          val discoveredHostOs = normalizeHostOs(tunnelSt?.peerHostOs)
          val discoveredSW = tunnelSt?.peerScreenWidth?.coerceAtLeast(0) ?: 0
          val discoveredSH = tunnelSt?.peerScreenHeight?.coerceAtLeast(0) ?: 0
          val osChanged = discoveredHostOs.isNotBlank() && discoveredHostOs != normalizeHostOs(curProfile.hostOs)
          val screenChanged = discoveredSW > 0 && discoveredSH > 0 &&
            (discoveredSW != curProfile.hostScreenWidth || discoveredSH != curProfile.hostScreenHeight)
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
                  androidResolutionMode = persisted.androidResolutionMode,
                  sessionProtocol = persisted.sessionProtocol,
                  width = persisted.width,
                  height = persisted.height,
                )
              } else {
                val effOs = discoveredHostOs.ifBlank { normalizeHostOs(latest.hostOs) }
                val isStreamOnly = effOs == "darwin" || effOs == "android"
                latest.copy(
                  hostOs = effOs,
                  hostScreenWidth = if (discoveredSW > 0) discoveredSW else latest.hostScreenWidth,
                  hostScreenHeight = if (discoveredSH > 0) discoveredSH else latest.hostScreenHeight,
                  sessionProtocol = if (isStreamOnly) SessionProtocol.DIRECT_STREAM else latest.sessionProtocol,
                )
              }
              sessionRef.profile = updated
              _activeProfile.value = updated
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
                _activeProfile.value = updated
              }
            }
          } else if (wp.jpegBytes.isNotEmpty()) {
            if (repository.saveWallpaperBytes(curProfile.id, wp.hash, wp.jpegBytes)) {
              mainHandler.post {
                val updated = sessionRef.profile.copy(wallpaperHash = wp.hash)
                sessionRef.profile = updated
                _activeProfile.value = updated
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

      sessionRef = ActiveSession(
        profile = requestedProfile,
        engine = engine,
        pointerController = pointerController,
        desktopSizeFlow = desktopSizeFlow,
        scope = scope,
        repository = repository,
        isExtendMode = extendEnabled,
      )
      currentSession = sessionRef
      _hasActiveSession.value = true
      _activeProfile.value = requestedProfile
      _activeSessionState.value = engine.sessionState.value
      _activeConnectionStats.value = engine.connectionStats.value
      val initKeepUnlocked = requestedProfile.isAndroidHost && !extendEnabled && requestedProfile.androidKeepUnlocked
      val initDimScreen = requestedProfile.isAndroidHost && !extendEnabled && requestedProfile.androidDimScreen
      _androidKeepUnlocked.value = initKeepUnlocked
      _androidDimScreen.value = initDimScreen
      if (effectiveProto == SessionProtocol.DIRECT_STREAM) {
        _isMuted.value = false
        mutedBySession = false
        engine.setClientAudioMuted(false)
      } else {
        syncMuteStateFromSystem(appCtx)
      }

      var appliedTogglesForConnection = false
      statsForwardJob?.cancel()
      statsForwardJob = scope.launch {
        engine.connectionStats.collect { stats ->
          _activeConnectionStats.value = stats
        }
      }
      stateForwardJob?.cancel()
      stateForwardJob = scope.launch {
        engine.sessionState.collect { st ->
          _activeSessionState.value = st
          if (st is RdpSessionState.Connected) {
            if (!appliedTogglesForConnection) {
              appliedTogglesForConnection = true
              syncPersistedAndroidHostTogglesIfNeeded(sessionRef)
            }
          } else {
            appliedTogglesForConnection = false
          }
          if (_isFloatingMode.value) {
            when (st) {
              is RdpSessionState.Connecting -> {
                val msg = when {
                  st.isReconnecting -> "连接中断，正在重连…"
                  st.detail.isNotBlank() -> st.detail
                  else -> "正在连接 ${requestedProfile.name}…"
                }
                overlay?.updateHostLabel(if (st.isReconnecting) "自动重连中" else "正在连接")
                overlay?.updateConnectionStatus(connecting = true, statusText = msg, canReconnect = false)
              }
              is RdpSessionState.HostUpdating -> {
                val msg = "被控端更新中 (${st.waitSeconds}s)…"
                overlay?.updateHostLabel("被控端更新中 (${st.waitSeconds}s)")
                overlay?.updateConnectionStatus(connecting = true, statusText = msg, canReconnect = false)
              }
              is RdpSessionState.Error -> {
                overlay?.updateHostLabel("连接已中断")
                overlay?.updateConnectionStatus(connecting = false, statusText = st.message, canReconnect = true)
              }
              is RdpSessionState.Disconnected -> {
                val title = if (st.isTakeoverOrKick) {
                  when (st.endKind) {
                    "taken_over" -> "连接已被接管"
                    "consent_rejected" -> "未获屏幕共享授权"
                    "consent_timeout" -> "等待确认超时"
                    "host_locked" -> "被控端已锁屏"
                    "control_denied" -> "对方未允许控制"
                    else -> "连接已被断开"
                  }
                } else {
                  "会话已断开"
                }
                overlay?.updateHostLabel(title)
                overlay?.updateConnectionStatus(
                  connecting = false,
                  statusText = st.reason ?: title,
                  canReconnect = !st.isTakeoverOrKick || st.endKind != "control_denied",
                )
              }
              is RdpSessionState.Connected -> {
                if (st.captureWidth > 0 && st.captureHeight > 0) {
                  val latest = sessionRef.profile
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
                    sessionRef.profile = updated
                    _activeProfile.value = updated
                    scope.launch(Dispatchers.IO) {
                      repository.updateHostMetadata(
                        profileId = latest.id,
                        hostOs = latest.hostOs,
                        screenWidth = st.captureWidth,
                        screenHeight = st.captureHeight,
                      )
                    }
                  }
                }
                overlay?.updateHostLabel(requestedProfile.name)
                overlay?.updateConnectionStatus(connecting = false, statusText = null, canReconnect = false)
              }
              else -> Unit
            }
          }
        }
      }

      if (activeExtend != null) {
        engine.connectExtend(requestedProfile, activeExtend)
      } else {
        engine.connect(requestedProfile)
      }
      return sessionRef
    }
  }

  fun updateProfile(updated: ConnectionProfile) {
    currentSession?.let {
      val synced = if (updated.isAndroidHost && !it.isExtendMode && updated.id == it.profile.id) {
        updated.copy(
          androidKeepUnlocked = _androidKeepUnlocked.value,
          androidDimScreen = _androidDimScreen.value,
        )
      } else {
        updated
      }
      it.profile = synced
      _activeProfile.value = synced
      it.engine.setClientAudioMuted(_isMuted.value)
      it.engine.setAutoSwitchRelay(synced.autoSwitchRelay)
      it.engine.setAggressivePunch(synced.aggressivePunch)
    }
  }

  fun attachActivityFinishCallback(callback: () -> Unit) {
    activityFinishCallback = callback
  }

  fun detachActivityFinishCallback(callback: () -> Unit) {
    if (activityFinishCallback === callback) {
      activityFinishCallback = null
    }
  }

  fun setAndroidKeepUnlocked(enabled: Boolean) {
    updateAndroidHostToggles(keepUnlocked = enabled)
  }

  fun setAndroidDimScreen(enabled: Boolean) {
    updateAndroidHostToggles(dimScreen = enabled)
  }

  private fun syncPersistedAndroidHostTogglesIfNeeded(session: ActiveSession) {
    if (!session.profile.isAndroidHost || session.isExtendMode) return
    if (_androidKeepUnlocked.value) {
      session.engine.sendSpecialAction(DirectStreamProtocol.SPECIAL_ANDROID_KEEP_UNLOCKED_ON)
    }
    if (_androidDimScreen.value) {
      session.engine.sendSpecialAction(DirectStreamProtocol.SPECIAL_ANDROID_DIM_SCREEN_ON)
    }
  }

  private fun updateAndroidHostToggles(
    keepUnlocked: Boolean? = null,
    dimScreen: Boolean? = null,
  ) {
    val nextKeep = keepUnlocked ?: _androidKeepUnlocked.value
    val nextDim = dimScreen ?: _androidDimScreen.value
    _androidKeepUnlocked.value = nextKeep
    _androidDimScreen.value = nextDim

    val active = currentSession
    if (keepUnlocked != null) {
      active?.engine?.sendSpecialAction(
        if (keepUnlocked) DirectStreamProtocol.SPECIAL_ANDROID_KEEP_UNLOCKED_ON
        else DirectStreamProtocol.SPECIAL_ANDROID_KEEP_UNLOCKED_OFF,
      )
    }
    if (dimScreen != null) {
      active?.engine?.sendSpecialAction(
        if (dimScreen) DirectStreamProtocol.SPECIAL_ANDROID_DIM_SCREEN_ON
        else DirectStreamProtocol.SPECIAL_ANDROID_DIM_SCREEN_OFF,
      )
    }
    if (active != null && active.profile.isAndroidHost && !active.isExtendMode) {
      val updated = active.profile.copy(
        androidKeepUnlocked = nextKeep,
        androidDimScreen = nextDim,
      )
      active.profile = updated
      _activeProfile.value = updated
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
    overlay?.updateAndroidHostToggles(keepUnlocked = nextKeep, dimScreen = nextDim)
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
    )
    session.engine.setForeground(true)
    return enterFloatingWindow(appCtx)
  }

  fun revealFloatingPopupIfDocked() {
    overlay?.revealIfDocked()
  }

  fun enterFloatingWindow(
    context: Context,
    initialSnapshot: Bitmap? = null,
  ): Boolean {
    val appCtx = context.applicationContext
    if (!Settings.canDrawOverlays(appCtx)) {
      return false
    }
    val session = currentSession ?: return false
    if (_isFloatingMode.value && overlay?.isShowing == true) {
      overlay?.revealIfDocked()
      return true
    }

    mainHandler.removeCallbacks(launchWatchdogRunnable)
    dismissFullscreenTransitionBridge()
    forceFinalizeFloatingHandoff()
    _fullscreenTransitionSnapshot.value = null
    _isFloatingMode.value = true
    val hostTitle = session.profile.name.ifBlank {
      session.profile.tunnelRoom.ifBlank { session.profile.host }
    }

    val createdOverlay: FloatingOverlayHandle = overlay ?: if (session.profile.isAndroidHost && !session.isExtendMode) {
      InteractiveAndroidFloatingWindow(
        context = appCtx,
        onCloseSession = { disconnectAndClose(appCtx) },
        onToggleMute = { toggleMute(appCtx) },
        onReturnFullscreen = { launchFullscreenFromFloating(appCtx) },
        onToggleKeepUnlocked = { enabled -> setAndroidKeepUnlocked(enabled) },
        onToggleDimScreen = { enabled -> setAndroidDimScreen(enabled) },
        onReconnect = {
          currentSession?.let { active ->
            active.engine.disconnect(lockRemoteIfEnabled = false)
            active.engine.connect(active.profile)
          }
        },
      )
    } else {
      FloatingSessionOverlay(
        context = appCtx,
        onCloseSession = { disconnectAndClose(appCtx) },
        onToggleMute = { toggleMute(appCtx) },
        onReturnFullscreen = { launchFullscreenFromFloating(appCtx) },
      )
    }.also { overlay = it }

    val (rw, rh) = session.desktopSizeFlow.value
    createdOverlay.show(
      engine = session.engine,
      hostTitle = hostTitle,
      remoteWidth = rw,
      remoteHeight = rh,
      muted = _isMuted.value,
      initialSnapshot = initialSnapshot,
    )
    createdOverlay.updateAndroidHostToggles(
      keepUnlocked = _androidKeepUnlocked.value,
      dimScreen = _androidDimScreen.value,
    )
    when (val st = session.engine.sessionState.value) {
      is RdpSessionState.Connecting -> {
        val msg = if (st.isReconnecting) "连接中断，正在重连…" else "正在连接 ${hostTitle}…"
        createdOverlay.updateConnectionStatus(connecting = true, statusText = msg, canReconnect = false)
      }
      is RdpSessionState.HostUpdating -> {
        createdOverlay.updateConnectionStatus(
          connecting = true,
          statusText = "被控端更新中 (${st.waitSeconds}s)…",
          canReconnect = false,
        )
      }
      is RdpSessionState.Error -> {
        createdOverlay.updateConnectionStatus(connecting = false, statusText = st.message, canReconnect = true)
      }
      is RdpSessionState.Disconnected -> {
        createdOverlay.updateConnectionStatus(
          connecting = false,
          statusText = st.reason ?: "会话已断开",
          canReconnect = true,
        )
      }
      else -> {
        createdOverlay.updateConnectionStatus(connecting = false, statusText = null, canReconnect = false)
      }
    }
    FloatingSessionService.start(appCtx, hostTitle)
    return true
  }

  enum class PendingFullscreenModal {
    NONE,
    FILE_TRANSFER,
    PORT_FORWARD_ADD,
    ACCESSIBILITY_GUIDE,
    TOUCHPAD_GUIDE,
  }

  private val _pendingFullscreenModal = MutableStateFlow(PendingFullscreenModal.NONE)
  val pendingFullscreenModal: StateFlow<PendingFullscreenModal> = _pendingFullscreenModal.asStateFlow()
  @Volatile
  private var _pendingPortForwardRule: PortForwardRule? = null

  fun consumePendingFullscreenModal(): PendingFullscreenModal {
    val cur = _pendingFullscreenModal.value
    _pendingFullscreenModal.value = PendingFullscreenModal.NONE
    return cur
  }

  fun consumePendingPortForwardRule(): PortForwardRule? {
    val cur = _pendingPortForwardRule
    _pendingPortForwardRule = null
    return cur
  }

  fun launchFullscreenFromFloating(
    context: Context,
    pendingModal: PendingFullscreenModal = PendingFullscreenModal.NONE,
    portForwardRule: PortForwardRule? = null,
  ) {
    _pendingPortForwardRule = portForwardRule
    _pendingFullscreenModal.value = pendingModal
    val appCtx = context.applicationContext
    val existingOverlay = overlay ?: pendingHandoffOverlay
    val captured = existingOverlay?.captureSnapshot()?.takeIf { !it.isRecycled }
      ?: _pausedSessionBackdrop.value?.bitmap?.takeIf { !it.isRecycled }
    if (captured != null) {
      _fullscreenTransitionSnapshot.value = TransitionSnapshot(
        id = transitionSnapshotSeq.incrementAndGet(),
        bitmap = captured,
      )
    }
    val session = currentSession
    if (captured != null && session != null && !session.isExtendMode && Settings.canDrawOverlays(appCtx)) {
      val (rw, rh) = session.desktopSizeFlow.value
      val targetPortrait = if (session.profile.isAndroidHost) {
        appCtx.resources.configuration.orientation == Configuration.ORIENTATION_PORTRAIT
      } else {
        session.profile.height > session.profile.width
      }
      val bridge = fullscreenBridgeOverlay ?: FullscreenTransitionBridgeOverlay(appCtx)
      if (bridge.show(captured, rw, rh, targetPortrait)) {
        fullscreenBridgeOverlay = bridge
      } else {
        fullscreenBridgeOverlay = null
      }
    }
    if (existingOverlay != null && existingOverlay === overlay) {
      existingOverlay.prepareForFullscreenLaunch()
      mainHandler.removeCallbacks(launchWatchdogRunnable)
      mainHandler.postDelayed(launchWatchdogRunnable, FULLSCREEN_LAUNCH_WATCHDOG_MS)
    }
    appCtx.startActivity(
      RemoteSessionActivity.createResumeIntent(appCtx),
      RemoteSessionActivity.createSmoothTransitionBundle(appCtx),
    )
  }

  fun updateFloatingTransitionCover(snapshot: Bitmap?) {
    if (_isFloatingMode.value) {
      overlay?.updateTransitionCover(snapshot)
    }
  }

  fun beginRestoreFromFloatingToFullscreen(context: Context) {
    val appCtx = context.applicationContext
    mainHandler.removeCallbacks(launchWatchdogRunnable)
    val existingOverlay = overlay ?: pendingHandoffOverlay
    val existingSnapshot = _fullscreenTransitionSnapshot.value?.takeIf { !it.bitmap.isRecycled }
    if (existingSnapshot == null) {
      val captured = existingOverlay?.captureSnapshot()?.takeIf { !it.isRecycled }
        ?: _pausedSessionBackdrop.value?.bitmap?.takeIf { !it.isRecycled }
      if (captured != null) {
        _fullscreenTransitionSnapshot.value = TransitionSnapshot(
          id = transitionSnapshotSeq.incrementAndGet(),
          bitmap = captured,
        )
      }
    }
    _pausedSessionBackdrop.value = null
    overlay = null
    _isFloatingMode.value = false
    FloatingSessionService.stop(appCtx)
    if (existingOverlay != null && existingOverlay !== pendingHandoffOverlay) {
      pendingHandoffOverlay = existingOverlay
      handoffSurfaceAttached = false
      mainHandler.removeCallbacks(handoffTimeoutRunnable)
      mainHandler.postDelayed(handoffTimeoutRunnable, FLOATING_HANDOFF_TIMEOUT_MS)
      existingOverlay.hideImmediatelyForFullscreenHandoff()
    } else if (pendingHandoffOverlay != null) {
      mainHandler.removeCallbacks(handoffTimeoutRunnable)
      mainHandler.postDelayed(handoffTimeoutRunnable, FLOATING_HANDOFF_TIMEOUT_MS)
      pendingHandoffOverlay?.hideImmediatelyForFullscreenHandoff()
    }
    currentSession?.engine?.setForeground(true)
  }

  fun completeFloatingOverlayHandoff() {
    handoffSurfaceAttached = true
    forceFinalizeFloatingHandoff()
  }

  fun exitFloatingOverlayToFullscreen(context: Context) {
    beginRestoreFromFloatingToFullscreen(context)
    forceFinalizeFloatingHandoff()
  }

  private fun forceFinalizeFloatingHandoff() {
    mainHandler.removeCallbacks(handoffTimeoutRunnable)
    val pending = pendingHandoffOverlay ?: return
    pendingHandoffOverlay = null
    handoffSurfaceAttached = false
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

  fun clearFullscreenTransitionSnapshot(expectedId: Long? = null) {
    val cur = _fullscreenTransitionSnapshot.value ?: return
    if (expectedId == null || cur.id == expectedId) {
      _fullscreenTransitionSnapshot.value = null
    }
  }

  fun toggleMute(context: Context): Boolean {
    val nextMuted = !_isMuted.value
    setMuted(context, nextMuted)
    return nextMuted
  }

  fun setViewOnly(enabled: Boolean) {
    _isViewOnly.value = enabled
  }

  fun toggleViewOnly(): Boolean {
    val next = !_isViewOnly.value
    _isViewOnly.value = next
    return next
  }

  fun setMuted(context: Context, muted: Boolean) {
    val appCtx = context.applicationContext
    val session = currentSession
    if (session?.profile?.sessionProtocol == SessionProtocol.DIRECT_STREAM) {
      session.engine.setClientAudioMuted(muted)
      mutedBySession = false
      _isMuted.value = muted
      overlay?.updateMuted(muted)
      return
    }
    val am = appCtx.getSystemService(Context.AUDIO_SERVICE) as? AudioManager
    if (am != null) {
      val currentlyMuted = am.isStreamMute(AudioManager.STREAM_MUSIC)
      if (muted && !currentlyMuted) {
        am.adjustStreamVolume(AudioManager.STREAM_MUSIC, AudioManager.ADJUST_MUTE, 0)
        mutedBySession = true
      } else if (!muted && currentlyMuted) {
        am.adjustStreamVolume(AudioManager.STREAM_MUSIC, AudioManager.ADJUST_UNMUTE, 0)
        mutedBySession = false
      } else if (!muted) {
        mutedBySession = false
      }
    }
    _isMuted.value = muted
    overlay?.updateMuted(muted)
  }

  private fun syncMuteStateFromSystem(context: Context) {
    val am = context.getSystemService(Context.AUDIO_SERVICE) as? AudioManager
    val muted = am?.isStreamMute(AudioManager.STREAM_MUSIC) == true
    _isMuted.value = muted
    mutedBySession = false
  }

  fun sendAndroidNavAction(action: Int) {
    if (_isViewOnly.value) return
    currentSession?.engine?.sendSpecialAction(action)
  }

  fun syncClipboardToRemote(context: Context) {
    val eng = currentSession?.engine ?: return
    eng.forceSyncClipboardToRemote()
    Toast.makeText(context.applicationContext, "已同步本机剪贴板到远端设备", Toast.LENGTH_SHORT).show()
  }

  fun reconnectActiveSession() {
    val active = currentSession ?: return
    active.engine.disconnect(lockRemoteIfEnabled = active.profile.lockOnDisconnect)
    active.engine.connect(active.profile)
  }

  fun switchTransportMode(context: Context, targetMode: TransportMode): Boolean {
    val appCtx = context.applicationContext
    val active = currentSession ?: return false
    val curSession = active.engine.sessionState.value
    val isLive = curSession is RdpSessionState.Connected || curSession is RdpSessionState.Connecting
    val relayUnavailable =
      TunnelClientManager.shouldBlockSwitchToRelay(active.engine.currentTunnelStatus(), isLive) ||
        (isLive && active.engine.connectionStats.value.relayDisabled)
    if (targetMode == TransportMode.RELAY_ONLY && relayUnavailable) {
      Toast.makeText(
        appCtx,
        TunnelClientManager.ERR_RELAY_DISABLED_BY_SERVER,
        Toast.LENGTH_LONG,
      ).show()
      return false
    }
    val updated = active.profile.copy(
      transportMode = targetMode,
      tunnelServer = active.profile.tunnelServer.ifBlank { active.profile.host },
    )
    active.profile = updated
    _activeProfile.value = updated
    active.scope.launch(Dispatchers.IO) {
      active.repository.upsertProfile(updated)
    }
    active.engine.disconnect(lockRemoteIfEnabled = false)
    active.engine.connect(updated)
    return true
  }

  fun applyProfileSettings(
    context: Context,
    updated: ConnectionProfile,
    reconnectNow: Boolean,
  ): Boolean {
    val appCtx = context.applicationContext
    val active = currentSession ?: return false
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
      Toast.makeText(
        appCtx,
        TunnelClientManager.ERR_RELAY_DISABLED_BY_SERVER,
        Toast.LENGTH_LONG,
      ).show()
      return false
    }
    val mergedUpdated = if (
      updated.isAndroidHost &&
      !active.isExtendMode
    ) {
      updated.copy(
        androidKeepUnlocked = _androidKeepUnlocked.value,
        androidDimScreen = _androidDimScreen.value,
      )
    } else {
      updated
    }
    updateProfile(mergedUpdated)
    active.scope.launch(Dispatchers.IO) {
      runCatching { active.repository.upsertProfile(mergedUpdated) }
    }
    val streamResolutionMismatch = !mergedUpdated.isAndroidHost && hasLiveStreamResolutionMismatch(
      sessionState = curSession,
      targetWidth = mergedUpdated.width,
      targetHeight = mergedUpdated.height,
    )
    val androidResChanged = mergedUpdated.isAndroidHost &&
      (mergedUpdated.androidResolutionMode != prevProfile.androidResolutionMode ||
        mergedUpdated.width != prevProfile.width ||
        mergedUpdated.height != prevProfile.height)
    val streamParamsChanged =
      androidResChanged ||
        (!mergedUpdated.isAndroidHost && (mergedUpdated.width != prevProfile.width || mergedUpdated.height != prevProfile.height)) ||
        streamResolutionMismatch ||
        mergedUpdated.streamFps != prevProfile.streamFps ||
        mergedUpdated.targetBitrateMbps != prevProfile.targetBitrateMbps ||
        mergedUpdated.streamScalePercent != prevProfile.streamScalePercent ||
        (!mergedUpdated.isAndroidHost && mergedUpdated.useVirtualDisplay != prevProfile.useVirtualDisplay) ||
        (!mergedUpdated.isAndroidHost && mergedUpdated.privacyScreen != prevProfile.privacyScreen) ||
        mergedUpdated.redirectAudio != prevProfile.redirectAudio ||
        (!mergedUpdated.isAndroidHost && mergedUpdated.lockOnDisconnect != prevProfile.lockOnDisconnect) ||
        mergedUpdated.blockHostInput != prevProfile.blockHostInput
    val portForwardsChanged = mergedUpdated.portForwards != prevProfile.portForwards
    if (mergedUpdated.sessionProtocol != prevProtocol || reconnectNow) {
      active.engine.disconnect(lockRemoteIfEnabled = false)
      active.engine.connect(mergedUpdated)
    } else {
      if (portForwardsChanged) {
        active.engine.setPortForwards(mergedUpdated.portForwards) { res ->
          res.onFailure { err ->
            mainHandler.post {
              Toast.makeText(
                appCtx,
                err.message ?: "端口映射生效失败",
                Toast.LENGTH_LONG,
              ).show()
            }
          }
        }
      }
      if (mergedUpdated.sessionProtocol == SessionProtocol.DIRECT_STREAM && streamParamsChanged) {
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
          hostScreenWidth = mergedUpdated.hostScreenWidth,
          hostScreenHeight = mergedUpdated.hostScreenHeight,
        )
      }
    }
    return true
  }

  fun disconnectAndClose(context: Context) {
    val appCtx = context.applicationContext
    val finishCb = activityFinishCallback
    synchronized(lock) {
      releaseSessionLocked(appCtx)
    }
    finishCb?.invoke()
  }

  fun releaseSession(context: Context) {
    val appCtx = context.applicationContext
    synchronized(lock) {
      releaseSessionLocked(appCtx)
    }
  }

  private fun releaseSessionLocked(appCtx: Context) {
    mainHandler.removeCallbacks(launchWatchdogRunnable)
    mainHandler.removeCallbacks(handoffTimeoutRunnable)
    dismissFullscreenTransitionBridge()
    overlay?.dismiss()
    overlay = null
    pendingHandoffOverlay?.dismiss()
    pendingHandoffOverlay = null
    _fullscreenTransitionSnapshot.value = null
    _pausedSessionBackdrop.value = null
    _isFloatingMode.value = false
    FloatingSessionService.stop(appCtx)

    if (mutedBySession) {
      val am = appCtx.getSystemService(Context.AUDIO_SERVICE) as? AudioManager
      if (am?.isStreamMute(AudioManager.STREAM_MUSIC) == true) {
        am.adjustStreamVolume(AudioManager.STREAM_MUSIC, AudioManager.ADJUST_UNMUTE, 0)
      }
      mutedBySession = false
    }
    _isMuted.value = false
    _isViewOnly.value = false
    _androidKeepUnlocked.value = false
    _androidDimScreen.value = false

    stateForwardJob?.cancel()
    stateForwardJob = null
    statsForwardJob?.cancel()
    statsForwardJob = null

    val session = currentSession
    currentSession = null
    _hasActiveSession.value = false
    _activeProfile.value = null
    _activeSessionState.value = null
    _activeConnectionStats.value = null

    if (session != null) {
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
    }
  }
}

interface FloatingOverlayHandle {
  val isShowing: Boolean

  fun show(
    engine: RdpEngine,
    hostTitle: String,
    remoteWidth: Int,
    remoteHeight: Int,
    muted: Boolean,
    initialSnapshot: Bitmap? = null,
  )

  fun updateTransitionCover(snapshot: Bitmap?)

  fun prepareForFullscreenLaunch()

  fun hideImmediatelyForFullscreenHandoff()

  fun cancelFullscreenLaunch()

  fun captureSnapshot(): Bitmap?

  fun updateMuted(muted: Boolean)

  fun updateHostLabel(title: String)

  fun updateRemoteAspect(width: Int, height: Int)

  fun updateConnectionStatus(connecting: Boolean, statusText: String?, canReconnect: Boolean)

  fun updateAndroidHostToggles(keepUnlocked: Boolean, dimScreen: Boolean)

  fun revealIfDocked()

  fun dismiss()
}
