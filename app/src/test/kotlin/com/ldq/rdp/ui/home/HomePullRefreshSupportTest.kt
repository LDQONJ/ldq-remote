package com.ldq.rdp.ui.home

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class HomePullRefreshSupportTest {
  @Test
  fun overlappingBackgroundProbeDoesNotStrandUserPullSpinner() {
    val tracker = HomeProbeRefreshTracker()
    val bgToken = tracker.begin(userPullRefresh = false)
    assertFalse(tracker.isUserPullRefreshing)
    assertTrue(tracker.isProbing)

    val pullToken = tracker.begin(userPullRefresh = true)
    assertTrue(tracker.isUserPullRefreshing)
    assertEquals(2, tracker.activeProbeCount)

    // User pull finishes first while the periodic/detail background probe is still running.
    tracker.finish(pullToken)
    assertFalse(tracker.isUserPullRefreshing)
    assertTrue(tracker.isProbing)
    assertEquals(1, tracker.activeProbeCount)

    // Background probe finishes last; spinner state stays clear.
    tracker.finish(bgToken)
    assertFalse(tracker.isUserPullRefreshing)
    assertFalse(tracker.isProbing)
    assertEquals(0, tracker.activeProbeCount)
  }

  @Test
  fun duplicateFinishAndResetUserPullsRemainConsistent() {
    val tracker = HomeProbeRefreshTracker()
    val pull1 = tracker.begin(userPullRefresh = true)
    val pull2 = tracker.begin(userPullRefresh = true)
    assertTrue(tracker.isUserPullRefreshing)

    tracker.finish(pull1)
    tracker.finish(pull1)
    assertTrue(tracker.isUserPullRefreshing)

    tracker.finish(pull2)
    assertFalse(tracker.isUserPullRefreshing)

    val pull3 = tracker.begin(userPullRefresh = true)
    val bg = tracker.begin(userPullRefresh = false)
    tracker.resetUserPulls()
    assertFalse(tracker.isUserPullRefreshing)
    assertTrue(tracker.isProbing)
    tracker.finish(pull3)
    tracker.finish(bg)
    assertFalse(tracker.isProbing)
  }

  @Test
  fun mousePullThresholdAndFractionMatchMaterialCurve() {
    val thresholdPx = 100f
    assertFalse(shouldTriggerMousePullRefresh(effectivePullDownPx = 199f, thresholdPx = thresholdPx))
    assertTrue(shouldTriggerMousePullRefresh(effectivePullDownPx = 201f, thresholdPx = thresholdPx))

    assertEquals(0f, calculateMousePullDistanceFraction(0f, thresholdPx), 1e-4f)
    assertEquals(0.5f, calculateMousePullDistanceFraction(100f, thresholdPx), 1e-4f)
    assertEquals(1.0f, calculateMousePullDistanceFraction(200f, thresholdPx), 1e-4f)
    val overshoot = calculateMousePullDistanceFraction(400f, thresholdPx)
    assertTrue(overshoot > 1.0f && overshoot <= 2.0f)
  }
}
