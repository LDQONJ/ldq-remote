package com.ldq.rdp.host

import android.os.Build
import androidx.core.content.ContextCompat
import com.ldq.rdp.tunnel.HostTrustedClient
import com.ldq.rdp.tunnel.RemoteControllerInfo
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class AndroidHostScreenModelTest {

  @Test
  fun buildAndroidHostClientsViewModelMergesConnectedControllersOntoTrustedRows() {
    val trustedHuaWei = HostTrustedClient(
      fingerprint = "464eed112233445566778899001122334455667788990011223344556646cfcb",
      shortFingerprint = "464EED...46CFCB",
      name = "HUAWEI",
    )
    val trustedTablet = HostTrustedClient(
      fingerprint = "98f0dd3e29444364aabbccddeeff001122334455667788990011223344f45f04",
      shortFingerprint = "98F0DD...F45F04",
      name = "SM-X800",
    )
    val liveTablet = RemoteControllerInfo(
      sessionId = "sess-tablet",
      clientFp = "98f0dd3e29444364",
      deviceName = "SM-X800",
      protocol = "stream",
    )
    val liveGuest = RemoteControllerInfo(
      sessionId = "sess-guest",
      clientFp = "aabbcc1122334455",
      deviceName = "TempGuest",
      protocol = "stream",
    )

    val vm = buildAndroidHostClientsViewModel(
      controllers = listOf(liveTablet, liveGuest),
      trustedClients = listOf(trustedHuaWei, trustedTablet),
    )

    assertEquals(2, vm.trustedRows.size)
    // Connected row is promoted ahead of idle rows so active devices stay at top.
    assertEquals("SM-X800", vm.trustedRows[0].client.name)
    assertTrue(vm.trustedRows[0].isConnected)
    assertEquals(listOf("sess-tablet"), vm.trustedRows[0].activeControllers.map { it.sessionId })

    assertEquals("HUAWEI", vm.trustedRows[1].client.name)
    assertFalse(vm.trustedRows[1].isConnected)
    assertTrue(vm.trustedRows[1].activeControllers.isEmpty())

    assertEquals(1, vm.unmatchedControllers.size)
    assertEquals("sess-guest", vm.unmatchedControllers[0].sessionId)
  }

  @Test
  fun summarizeAndroidHostPermissionsChecksCoreCountsAndAutoExpandCondition() {
    val allReadyState = AndroidHostUiState(
      configuredMode = AndroidHostMode.REMOTE_CONTROL,
      accessibilityReady = true,
      imeEnabled = true,
      imeSelected = false,
      overlayReady = true,
      notificationsEnabled = true,
      writeSettingsGranted = true,
      storageAllFilesGranted = true,
    )
    val allReady = summarizeAndroidHostPermissions(allReadyState, sdkInt = Build.VERSION_CODES.UPSIDE_DOWN_CAKE)
    assertEquals(6, allReady.grantedCount)
    assertEquals(6, allReady.totalCount)
    assertEquals(0, allReady.missingCriticalCount)
    assertFalse(allReady.shouldAutoExpand)
    assertTrue(allReady.summaryLine.contains("输入法已启用"))

    val missingNotifications = summarizeAndroidHostPermissions(
      allReadyState.copy(notificationsEnabled = false),
      sdkInt = Build.VERSION_CODES.UPSIDE_DOWN_CAKE,
    )
    assertEquals(5, missingNotifications.grantedCount)
    assertEquals(1, missingNotifications.missingCriticalCount)
    assertTrue(missingNotifications.shouldAutoExpand)
    assertTrue(missingNotifications.summaryLine.contains("通知权限"))

    val missingA11yRemote = summarizeAndroidHostPermissions(
      allReadyState.copy(accessibilityReady = false, autoDegradedFromControl = true),
      sdkInt = Build.VERSION_CODES.UPSIDE_DOWN_CAKE,
    )
    assertEquals(5, missingA11yRemote.grantedCount)
    assertEquals(1, missingA11yRemote.missingCriticalCount)
    assertTrue(missingA11yRemote.shouldAutoExpand)
    assertTrue(missingA11yRemote.summaryLine.contains("无障碍"))

    val missingA11yViewOnly = summarizeAndroidHostPermissions(
      allReadyState.copy(
        configuredMode = AndroidHostMode.VIEW_AND_GUIDE,
        accessibilityReady = false,
        autoDegradedFromControl = false,
      ),
      sdkInt = Build.VERSION_CODES.UPSIDE_DOWN_CAKE,
    )
    assertEquals(0, missingA11yViewOnly.missingCriticalCount)
    assertFalse(missingA11yViewOnly.shouldAutoExpand)

    val missingOverlay = summarizeAndroidHostPermissions(
      allReadyState.copy(overlayReady = false),
      sdkInt = Build.VERSION_CODES.UPSIDE_DOWN_CAKE,
    )
    assertTrue(missingOverlay.shouldAutoExpand)

    val android10Count = summarizeAndroidHostPermissions(
      allReadyState,
      sdkInt = Build.VERSION_CODES.Q,
    )
    assertEquals(5, android10Count.grantedCount)
    assertEquals(5, android10Count.totalCount)
  }

  @Test
  fun androidHostSettingsAndUiStateReflectUnlockedStandbyDefaults() {
    val defaultSettings = AndroidHostSettings()
    assertTrue(defaultSettings.standbyWhenUnlocked)
    assertFalse(defaultSettings.standbyExplicitlyEnabled)
    assertEquals(com.ldq.rdp.model.AndroidResolutionPolicy.MODE_NATIVE, defaultSettings.resolutionMode)
    assertEquals(3840, defaultSettings.maxLongEdge)

    val defaultState = AndroidHostUiState()
    assertFalse(defaultState.standbyActive)
    assertFalse(defaultState.standbyPausedLocked)
    assertFalse(defaultState.hasMediaProjection)
    assertEquals("", defaultState.awaitingConsentFrom)

    assertEquals(ContextCompat.RECEIVER_EXPORTED, AndroidHostStandbyService.SCREEN_LOCK_RECEIVER_FLAGS)

    assertEquals(
      AndroidHostCoordinator.ForegroundStandbyAction.START_SERVICE,
      AndroidHostCoordinator.resolveForegroundStandbyAction(
        settings = defaultSettings,
        hasActiveProjectionService = false,
        hasTrustedClientsOnDisk = true,
        standbyServiceRunning = false,
        uiState = defaultState,
      ),
    )
    assertEquals(
      AndroidHostCoordinator.ForegroundStandbyAction.SYNC_EXISTING,
      AndroidHostCoordinator.resolveForegroundStandbyAction(
        settings = defaultSettings,
        hasActiveProjectionService = false,
        hasTrustedClientsOnDisk = true,
        standbyServiceRunning = true,
        uiState = defaultState.copy(standbyActive = true, standbyPausedLocked = true, running = false),
      ),
    )
    assertEquals(
      AndroidHostCoordinator.ForegroundStandbyAction.NONE,
      AndroidHostCoordinator.resolveForegroundStandbyAction(
        settings = defaultSettings,
        hasActiveProjectionService = false,
        hasTrustedClientsOnDisk = true,
        standbyServiceRunning = true,
        uiState = defaultState.copy(standbyActive = true, standbyPausedLocked = false, running = true),
      ),
    )
  }

  @Test
  fun testConsentPromptCancelMatchingRejectsZeroAndMatchesExactReqId() {
    assertFalse(
      AndroidHostProjectionPromptActivity.shouldCancelConsentPrompt(
        currentReqId = 101L,
        cancelledReqId = 0L,
        responded = false,
      ),
    )
    assertFalse(
      AndroidHostProjectionPromptActivity.shouldCancelConsentPrompt(
        currentReqId = 0L,
        cancelledReqId = 101L,
        responded = false,
      ),
    )
    assertFalse(
      AndroidHostProjectionPromptActivity.shouldCancelConsentPrompt(
        currentReqId = 101L,
        cancelledReqId = 100L,
        responded = false,
      ),
    )
    assertFalse(
      AndroidHostProjectionPromptActivity.shouldCancelConsentPrompt(
        currentReqId = 101L,
        cancelledReqId = 101L,
        responded = true,
      ),
    )
    assertTrue(
      AndroidHostProjectionPromptActivity.shouldCancelConsentPrompt(
        currentReqId = 101L,
        cancelledReqId = 101L,
        responded = false,
      ),
    )
  }

  @Test
  fun testAccessibilityNeedsRestartFlagsCrashedUnboundService() {
    assertEquals(
      AndroidHostMode.VIEW_AND_GUIDE,
      AndroidHostCoordinator.resolveEffectiveMode(
        configured = AndroidHostMode.REMOTE_CONTROL,
        accessibilityEnabled = false,
      ),
    )
    val degradedCrashed = AndroidHostUiState(
      configuredMode = AndroidHostMode.REMOTE_CONTROL,
      effectiveMode = AndroidHostMode.VIEW_AND_GUIDE,
      autoDegradedFromControl = true,
      accessibilityReady = false,
      accessibilitySettingEnabled = true,
    )
    assertTrue(degradedCrashed.accessibilityNeedsRestart)

    val summary = summarizeAndroidHostPermissions(
      uiState = degradedCrashed,
      sdkInt = Build.VERSION_CODES.UPSIDE_DOWN_CAKE,
    )
    assertEquals(6, summary.totalCount)
    assertTrue(summary.summaryLine.contains("无障碍已失效"))
    assertTrue(summary.shouldAutoExpand)

    val healthy = degradedCrashed.copy(
      effectiveMode = AndroidHostMode.REMOTE_CONTROL,
      autoDegradedFromControl = false,
      accessibilityReady = true,
    )
    assertFalse(healthy.accessibilityNeedsRestart)
    assertEquals("", healthy.hostToken)
    assertEquals("token-1234567890", healthy.copy(hostToken = "token-1234567890").hostToken)
  }

  @Test
  fun testShouldUseDefaultDisplayCaptureConfigFromAndroid14() {
    assertFalse(AndroidHostCoordinator.shouldUseDefaultDisplayCaptureConfig(Build.VERSION_CODES.TIRAMISU))
    assertTrue(AndroidHostCoordinator.shouldUseDefaultDisplayCaptureConfig(Build.VERSION_CODES.UPSIDE_DOWN_CAKE))
    assertTrue(AndroidHostCoordinator.shouldUseDefaultDisplayCaptureConfig(Build.VERSION_CODES.VANILLA_ICE_CREAM))
  }

  @Test
  fun testRestoreDismissedWatchingNotificationPolicy() {
    val watchingState = AndroidHostUiState(
      streaming = true,
      controllers = listOf(
        RemoteControllerInfo(
          sessionId = "sess-1",
          clientFp = "fp-1",
          deviceName = "MacBook",
          protocol = "stream",
        ),
      ),
    )
    val idleState = AndroidHostUiState(streaming = false, controllers = emptyList())

    assertTrue(
      shouldRestoreDismissedWatchingNotification(
        hasOwner = true,
        state = watchingState,
        notificationsEnabled = true,
        channelEnabled = true,
        activeHostNotifPresent = false,
      ),
    )
    assertTrue(
      shouldRestoreDismissedWatchingNotification(
        hasOwner = true,
        state = watchingState,
        notificationsEnabled = true,
        channelEnabled = true,
        activeHostNotifPresent = null,
      ),
    )
    assertFalse(
      shouldRestoreDismissedWatchingNotification(
        hasOwner = true,
        state = watchingState,
        notificationsEnabled = true,
        channelEnabled = true,
        activeHostNotifPresent = true,
      ),
    )
    assertFalse(
      shouldRestoreDismissedWatchingNotification(
        hasOwner = true,
        state = idleState,
        notificationsEnabled = true,
        channelEnabled = true,
        activeHostNotifPresent = false,
      ),
    )
    assertFalse(
      shouldRestoreDismissedWatchingNotification(
        hasOwner = false,
        state = watchingState,
        notificationsEnabled = true,
        channelEnabled = true,
        activeHostNotifPresent = false,
      ),
    )
    assertFalse(
      shouldRestoreDismissedWatchingNotification(
        hasOwner = true,
        state = watchingState,
        notificationsEnabled = false,
        channelEnabled = true,
        activeHostNotifPresent = false,
      ),
    )
    assertFalse(
      shouldRestoreDismissedWatchingNotification(
        hasOwner = true,
        state = watchingState,
        notificationsEnabled = true,
        channelEnabled = false,
        activeHostNotifPresent = false,
      ),
    )

    assertTrue(
      shouldRefreshHostNotification(
        force = false,
        sigChanged = false,
        hasOwner = true,
        state = watchingState,
        notificationsEnabled = true,
        channelEnabled = true,
        activeHostNotifPresent = false,
      ),
    )
    assertFalse(
      shouldRefreshHostNotification(
        force = false,
        sigChanged = false,
        hasOwner = true,
        state = watchingState,
        notificationsEnabled = true,
        channelEnabled = true,
        activeHostNotifPresent = null,
      ),
    )
    assertFalse(
      shouldRefreshHostNotification(
        force = false,
        sigChanged = false,
        hasOwner = true,
        state = idleState,
        notificationsEnabled = true,
        channelEnabled = true,
        activeHostNotifPresent = false,
      ),
    )
  }

  @Test
  fun testResolveWatchingAlertActionTransitions() {
    assertEquals(
      WatchingAlertAction.NONE,
      resolveWatchingAlertAction(
        wasWatching = false,
        nowWatching = false,
        previousText = "",
        currentText = "亮屏在线中",
        alertNotificationCurrentlyActive = false,
      ),
    )
    assertEquals(
      WatchingAlertAction.POPUP_ALERT,
      resolveWatchingAlertAction(
        wasWatching = false,
        nowWatching = true,
        previousText = "",
        currentText = "控制端 正在查看本机屏幕",
        alertNotificationCurrentlyActive = false,
      ),
    )
    assertEquals(
      WatchingAlertAction.NONE,
      resolveWatchingAlertAction(
        wasWatching = true,
        nowWatching = true,
        previousText = "MacBook 正在查看本机屏幕",
        currentText = "MacBook 正在查看本机屏幕",
        alertNotificationCurrentlyActive = true,
      ),
    )
    assertEquals(
      WatchingAlertAction.UPDATE_ACTIVE_SILENTLY,
      resolveWatchingAlertAction(
        wasWatching = true,
        nowWatching = true,
        previousText = "控制端 正在查看本机屏幕",
        currentText = "MacBook 正在查看本机屏幕",
        alertNotificationCurrentlyActive = true,
      ),
    )
    assertEquals(
      WatchingAlertAction.NONE,
      resolveWatchingAlertAction(
        wasWatching = true,
        nowWatching = true,
        previousText = "控制端 正在查看本机屏幕",
        currentText = "MacBook 正在查看本机屏幕",
        alertNotificationCurrentlyActive = false,
      ),
    )
    assertEquals(
      WatchingAlertAction.DISMISS,
      resolveWatchingAlertAction(
        wasWatching = true,
        nowWatching = false,
        previousText = "MacBook 正在查看本机屏幕",
        currentText = "已提前授权录屏",
        alertNotificationCurrentlyActive = false,
      ),
    )
    assertEquals(
      WatchingAlertAction.DISMISS,
      resolveWatchingAlertAction(
        wasWatching = false,
        nowWatching = false,
        previousText = "",
        currentText = "已提前授权录屏",
        alertNotificationCurrentlyActive = true,
      ),
    )
  }

  @Test
  fun testShouldHydrateControllersForWatchingNotification() {
    val streamingWithoutControllers = AndroidHostUiState(streaming = true, controllers = emptyList())
    val streamingWithControllers = AndroidHostUiState(
      streaming = true,
      controllers = listOf(
        RemoteControllerInfo(
          sessionId = "sess-1",
          clientFp = "fp-1",
          deviceName = "HUAWEI",
          protocol = "stream",
        ),
      ),
    )
    val idleState = AndroidHostUiState(streaming = false, controllers = emptyList())

    assertTrue(shouldHydrateControllersForWatchingNotification(true, streamingWithoutControllers, handle = 1L))
    assertFalse(shouldHydrateControllersForWatchingNotification(true, streamingWithControllers, handle = 1L))
    assertFalse(shouldHydrateControllersForWatchingNotification(false, idleState, handle = 1L))
    assertFalse(shouldHydrateControllersForWatchingNotification(true, streamingWithoutControllers, handle = 0L))
  }

  @Test
  fun testStandbyLockDecisionAndHostStatusParsing() {
    assertEquals(
      AndroidHostStandbyService.StandbyLockDecision.SHUTDOWN_STANDBY,
      AndroidHostStandbyService.resolveStandbyLockDecision(
        standbyWhenUnlocked = false,
        hasMediaProjection = false,
        screenUnlockedAndInteractive = false,
        hasActiveConnections = true,
      ),
    )
    assertEquals(
      AndroidHostStandbyService.StandbyLockDecision.START_OR_ATTACH_UNLOCKED,
      AndroidHostStandbyService.resolveStandbyLockDecision(
        standbyWhenUnlocked = true,
        hasMediaProjection = false,
        screenUnlockedAndInteractive = true,
        hasActiveConnections = true,
      ),
    )
    assertEquals(
      AndroidHostStandbyService.StandbyLockDecision.KEEP_ALIVE_LOCKED_FOR_CONNECTIONS,
      AndroidHostStandbyService.resolveStandbyLockDecision(
        standbyWhenUnlocked = true,
        hasMediaProjection = false,
        screenUnlockedAndInteractive = false,
        hasActiveConnections = true,
      ),
    )
    assertEquals(
      AndroidHostStandbyService.StandbyLockDecision.PAUSE_FOR_SCREEN_LOCK,
      AndroidHostStandbyService.resolveStandbyLockDecision(
        standbyWhenUnlocked = true,
        hasMediaProjection = false,
        screenUnlockedAndInteractive = false,
        hasActiveConnections = false,
      ),
    )
    assertEquals(
      AndroidHostStandbyService.StandbyLockDecision.KEEP_PROJECTION_WITH_LOCKS,
      AndroidHostStandbyService.resolveStandbyLockDecision(
        standbyWhenUnlocked = true,
        hasMediaProjection = true,
        screenUnlockedAndInteractive = false,
        hasActiveConnections = true,
      ),
    )
    assertEquals(
      AndroidHostStandbyService.StandbyLockDecision.KEEP_PROJECTION_NO_LOCKS,
      AndroidHostStandbyService.resolveStandbyLockDecision(
        standbyWhenUnlocked = true,
        hasMediaProjection = true,
        screenUnlockedAndInteractive = true,
        hasActiveConnections = true,
      ),
    )

    val parsed = com.ldq.rdp.tunnel.TunnelClientManager.parseHostStatusResponse(
      """{"ok":true,"running":true,"room":"r1","activeServiceConnCount":2}""",
    ).getOrThrow()
    assertEquals(2, parsed.activeServiceConnCount)

    val parsedDefault = com.ldq.rdp.tunnel.TunnelClientManager.parseHostStatusResponse(
      """{"ok":true,"running":true,"room":"r1"}""",
    ).getOrThrow()
    assertEquals(0, parsedDefault.activeServiceConnCount)
  }
}
