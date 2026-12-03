package com.ldq.rdp.ui.home

import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.pulltorefresh.PullToRefreshDefaults
import androidx.compose.material3.pulltorefresh.PullToRefreshState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.ui.Modifier
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.PointerType
import androidx.compose.ui.input.pointer.isSecondaryPressed
import androidx.compose.ui.input.pointer.isTertiaryPressed
import androidx.compose.ui.input.pointer.pointerInput
import kotlin.math.abs
import kotlin.math.pow
import kotlinx.coroutines.launch

internal const val MOUSE_PULL_DRAG_MULTIPLIER = 0.5f

/**
 * Tracks background/detail probes separately from explicit user pull-to-refresh runs so
 * overlapping periodic or card-detail probes never strand the pull-to-refresh spinner.
 */
internal class HomeProbeRefreshTracker {
  private var nextToken = 1L
  private val activeUserPullTokens = LinkedHashSet<Long>()
  private val activeBackgroundTokens = LinkedHashSet<Long>()

  val activeProbeCount: Int
    get() = activeUserPullTokens.size + activeBackgroundTokens.size

  val isProbing: Boolean
    get() = activeProbeCount > 0

  val isUserPullRefreshing: Boolean
    get() = activeUserPullTokens.isNotEmpty()

  fun begin(userPullRefresh: Boolean): Long {
    val token = nextToken++
    if (userPullRefresh) {
      activeUserPullTokens.add(token)
    } else {
      activeBackgroundTokens.add(token)
    }
    return token
  }

  fun finish(token: Long) {
    activeUserPullTokens.remove(token)
    activeBackgroundTokens.remove(token)
  }

  fun resetUserPulls() {
    activeUserPullTokens.clear()
  }
}

internal fun shouldTriggerMousePullRefresh(
  effectivePullDownPx: Float,
  thresholdPx: Float,
  dragMultiplier: Float = MOUSE_PULL_DRAG_MULTIPLIER,
): Boolean {
  if (thresholdPx <= 0f || effectivePullDownPx <= 0f) return false
  return effectivePullDownPx * dragMultiplier > thresholdPx
}

internal fun calculateMousePullDistanceFraction(
  effectivePullDownPx: Float,
  thresholdPx: Float,
  dragMultiplier: Float = MOUSE_PULL_DRAG_MULTIPLIER,
): Float {
  if (thresholdPx <= 0f || effectivePullDownPx <= 0f) return 0f
  val adjusted = effectivePullDownPx * dragMultiplier
  if (adjusted <= thresholdPx) {
    return (adjusted / thresholdPx).coerceAtLeast(0f)
  }
  val progress = adjusted / thresholdPx
  val overshoot = (abs(progress) - 1.0f).coerceIn(0f, 2f)
  val tension = overshoot - overshoot.pow(2) / 4f
  return (1f + tension).coerceAtLeast(1f)
}

/**
 * Compose Foundation's `LazyColumn` ignores `PointerType.Mouse` drags (`CanDragCalculation`),
 * preventing `PullToRefreshBox` from receiving nested scroll deltas when dragging down with a
 * physical mouse. Observe downward mouse drags at the top of the list and drive [pullRefreshState]
 * directly once vertical drag exceeds touch slop.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun Modifier.mousePullToRefresh(
  pullRefreshState: PullToRefreshState,
  isAtTop: () -> Boolean,
  isRefreshing: () -> Boolean,
  onRefresh: () -> Unit,
): Modifier {
  val coroutineScope = rememberCoroutineScope()
  val latestIsAtTop by rememberUpdatedState(isAtTop)
  val latestIsRefreshing by rememberUpdatedState(isRefreshing)
  val latestOnRefresh by rememberUpdatedState(onRefresh)

  return pointerInput(pullRefreshState) {
    val slop = viewConfiguration.touchSlop
    val thresholdPx = PullToRefreshDefaults.PositionalThreshold.toPx()

    awaitEachGesture {
      val down = awaitFirstDown(requireUnconsumed = false, pass = PointerEventPass.Initial)
      if (down.type != PointerType.Mouse || latestIsRefreshing() || !latestIsAtTop()) {
        return@awaitEachGesture
      }
      val initButtons = currentEvent.buttons
      if (initButtons.isSecondaryPressed || initButtons.isTertiaryPressed) {
        return@awaitEachGesture
      }

      var dragDeltaX = 0f
      var dragDeltaY = 0f
      var pulling = false

      while (true) {
        val event = awaitPointerEvent(PointerEventPass.Initial)
        val change = event.changes.firstOrNull { it.id == down.id } ?: break
        if (!change.pressed) {
          if (pulling) {
            change.consume()
            val effectivePullPx = (dragDeltaY - slop).coerceAtLeast(0f)
            val triggered = shouldTriggerMousePullRefresh(effectivePullPx, thresholdPx)
            coroutineScope.launch {
              if (triggered && !latestIsRefreshing()) {
                latestOnRefresh()
              }
              if (!latestIsRefreshing()) {
                pullRefreshState.animateToHidden()
              }
            }
          }
          break
        }

        if (event.buttons.isSecondaryPressed || event.buttons.isTertiaryPressed) {
          if (pulling) {
            coroutineScope.launch {
              if (!latestIsRefreshing()) {
                pullRefreshState.animateToHidden()
              }
            }
          }
          break
        }

        val delta = change.position - change.previousPosition
        dragDeltaX += delta.x
        dragDeltaY += delta.y

        if (!pulling) {
          if (dragDeltaY < -slop || (abs(dragDeltaX) > slop && abs(dragDeltaX) >= abs(dragDeltaY))) {
            break
          }
          if (dragDeltaY > slop && dragDeltaY > abs(dragDeltaX)) {
            if (!latestIsAtTop() || latestIsRefreshing()) {
              break
            }
            pulling = true
          }
        }

        if (pulling) {
          change.consume()
          val effectivePullPx = (dragDeltaY - slop).coerceAtLeast(0f)
          val fraction = calculateMousePullDistanceFraction(effectivePullPx, thresholdPx)
          coroutineScope.launch {
            if (!pullRefreshState.isAnimating) {
              pullRefreshState.snapTo(fraction)
            }
          }
        }
      }
    }
  }
}
