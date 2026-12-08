package com.ldq.rdp.ui.session

import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class AndroidHostOrientationTest {

  @Test
  fun landscapeTabletConnectingPortraitAndroidPhoneStaysLandscape() {
    assertFalse(
      resolveInitialNormalOrientationPortrait(
        isAndroidHost = true,
        profileWidth = 1080,
        profileHeight = 2400,
        hasLaunchPortraitExtra = true,
        launchPortrait = false,
        currentConfigPortrait = true,
      ),
    )
  }

  @Test
  fun portraitControllerConnectingAndroidPhoneStaysPortrait() {
    assertTrue(
      resolveInitialNormalOrientationPortrait(
        isAndroidHost = true,
        profileWidth = 2400,
        profileHeight = 1080,
        hasLaunchPortraitExtra = true,
        launchPortrait = true,
        currentConfigPortrait = false,
      ),
    )
  }

  @Test
  fun missingLaunchExtraFallsBackToCurrentConfigurationOrientation() {
    assertFalse(
      resolveInitialNormalOrientationPortrait(
        isAndroidHost = true,
        profileWidth = 1080,
        profileHeight = 2400,
        hasLaunchPortraitExtra = false,
        launchPortrait = true,
        currentConfigPortrait = false,
      ),
    )
    assertTrue(
      resolveInitialNormalOrientationPortrait(
        isAndroidHost = true,
        profileWidth = 2400,
        profileHeight = 1080,
        hasLaunchPortraitExtra = false,
        launchPortrait = false,
        currentConfigPortrait = true,
      ),
    )
  }

  @Test
  fun nonAndroidHostsContinueFollowingProfileDimensions() {
    assertFalse(
      resolveInitialNormalOrientationPortrait(
        isAndroidHost = false,
        profileWidth = 1920,
        profileHeight = 1080,
        hasLaunchPortraitExtra = true,
        launchPortrait = true,
        currentConfigPortrait = true,
      ),
    )
    assertTrue(
      resolveInitialNormalOrientationPortrait(
        isAndroidHost = false,
        profileWidth = 1080,
        profileHeight = 1920,
        hasLaunchPortraitExtra = true,
        launchPortrait = false,
        currentConfigPortrait = false,
      ),
    )
  }
}
