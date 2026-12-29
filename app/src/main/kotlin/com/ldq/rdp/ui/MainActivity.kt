package com.ldq.rdp.ui

import android.content.Context
import android.content.Intent
import android.content.res.Configuration
import android.content.res.Resources
import android.graphics.Color as AndroidColor
import android.os.Bundle
import android.view.KeyEvent
import android.view.MotionEvent
import androidx.fragment.app.FragmentActivity
import androidx.activity.SystemBarStyle
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.ldq.rdp.host.AndroidHostCoordinator
import com.ldq.rdp.model.AndroidDeviceNameResolver
import com.ldq.rdp.tunnel.AndroidWifiNetworkHelper
import com.ldq.rdp.tunnel.StandalonePortForwardManager
import com.ldq.rdp.ui.home.HomeScreen
import com.ldq.rdp.ui.theme.AppThemePreferences
import com.ldq.rdp.ui.theme.LdqRemoteTheme
import com.ldq.rdp.ui.theme.LocalLdqPalette
import com.ldq.rdp.ui.theme.resolveEffectiveLightTheme

internal object TerminalActivityInputBridge {
  @Volatile
  var onGenericMotionEvent: ((MotionEvent) -> Boolean)? = null

  @Volatile
  var onKeyEvent: ((KeyEvent) -> Boolean)? = null

  @Volatile
  var onWindowFocusChanged: ((Boolean) -> Unit)? = null

  @Volatile
  var onSelectNotificationTab: ((String) -> Unit)? = null

  @Volatile
  var systemBarsLightOverride: Boolean? = null
}

internal const val EXTRA_SELECT_TERMINAL_TAB = "extra_select_terminal_tab"

class MainActivity : FragmentActivity() {
  private var openAndroidHostSignal by mutableStateOf(false)

  // First enableEdgeToEdge call registers DecorView's permanent onConfigurationChanged hook,
  // so it must resolve dynamically against AppThemePreferences instead of plain system uiMode.
  private val dynamicBarStyle by lazy(LazyThreadSafetyMode.NONE) {
    SystemBarStyle.auto(
      lightScrim = AndroidColor.TRANSPARENT,
      darkScrim = AndroidColor.TRANSPARENT,
    ) { targetResources ->
      !resolveCurrentIsLight(targetResources)
    }
  }

  override fun onCreate(savedInstanceState: Bundle?) {
    super.onCreate(savedInstanceState)
    AndroidDeviceNameResolver.warmUp(applicationContext)
    AndroidWifiNetworkHelper.register(this)
    StandalonePortForwardManager.restoreIfNeeded(applicationContext)
    if (intent?.getBooleanExtra(EXTRA_OPEN_ANDROID_HOST, false) == true) {
      openAndroidHostSignal = true
    }
    enableEdgeToEdge(
      statusBarStyle = dynamicBarStyle,
      navigationBarStyle = dynamicBarStyle,
    )
    val initialIsLight = resolveCurrentIsLight()
    applySystemBarAppearance(initialIsLight)
    restoreSystemBars(initialIsLight)
    setContent {
      val themeMode by AppThemePreferences.themeFlow(applicationContext).collectAsStateWithLifecycle()
      LdqRemoteTheme(themeMode = themeMode) {
        val isLight = LocalLdqPalette.current.isLight
        LaunchedEffect(isLight) {
          applySystemBarAppearance(isLight)
        }
        Surface(
          modifier = Modifier.fillMaxSize(),
          color = MaterialTheme.colorScheme.background,
        ) {
          HomeScreen(
            initialOpenAndroidHost = openAndroidHostSignal,
            onConsumeOpenAndroidHost = { openAndroidHostSignal = false },
          )
        }
      }
    }
  }

  override fun onNewIntent(intent: Intent) {
    super.onNewIntent(intent)
    setIntent(intent)
    if (intent.getBooleanExtra(EXTRA_OPEN_ANDROID_HOST, false)) {
      openAndroidHostSignal = true
    }
    intent.getStringExtra(EXTRA_SELECT_TERMINAL_TAB)
      ?.takeIf { it.isNotBlank() }
      ?.let { tabLocalId -> TerminalActivityInputBridge.onSelectNotificationTab?.invoke(tabLocalId) }
    restoreSystemBars()
  }

  override fun onResume() {
    super.onResume()
    restoreSystemBars()
    AndroidHostCoordinator.syncStandbyOnForeground(applicationContext)
  }

  override fun onConfigurationChanged(newConfig: Configuration) {
    super.onConfigurationChanged(newConfig)
    val isLight = TerminalActivityInputBridge.systemBarsLightOverride
      ?: resolveEffectiveLightTheme(
        AppThemePreferences.themeFlow(applicationContext).value,
        newConfig.uiMode,
      )
    restoreSystemBars(isLight)
  }

  override fun onWindowFocusChanged(hasFocus: Boolean) {
    super.onWindowFocusChanged(hasFocus)
    TerminalActivityInputBridge.onWindowFocusChanged?.invoke(hasFocus)
    if (hasFocus) {
      restoreSystemBars()
    }
  }

  override fun dispatchGenericMotionEvent(ev: MotionEvent): Boolean {
    if (TerminalActivityInputBridge.onGenericMotionEvent?.invoke(ev) == true) {
      return true
    }
    return super.dispatchGenericMotionEvent(ev)
  }

  override fun dispatchKeyEvent(event: KeyEvent): Boolean {
    if (TerminalActivityInputBridge.onKeyEvent?.invoke(event) == true) {
      return true
    }
    return super.dispatchKeyEvent(event)
  }

  private fun resolveCurrentIsLight(targetResources: Resources = resources): Boolean {
    TerminalActivityInputBridge.systemBarsLightOverride?.let { return it }
    val mode = AppThemePreferences.themeFlow(applicationContext).value
    return resolveEffectiveLightTheme(mode, targetResources.configuration.uiMode)
  }

  private fun applySystemBarAppearance(isLight: Boolean) {
    val effectiveIsLight = TerminalActivityInputBridge.systemBarsLightOverride ?: isLight
    val barStyle = if (effectiveIsLight) {
      SystemBarStyle.light(AndroidColor.TRANSPARENT, AndroidColor.TRANSPARENT)
    } else {
      SystemBarStyle.dark(AndroidColor.TRANSPARENT)
    }
    enableEdgeToEdge(
      statusBarStyle = barStyle,
      navigationBarStyle = barStyle,
    )
    WindowInsetsControllerCompat(window, window.decorView).apply {
      isAppearanceLightStatusBars = effectiveIsLight
      isAppearanceLightNavigationBars = effectiveIsLight
    }
  }

  private fun restoreSystemBars(isLight: Boolean = resolveCurrentIsLight()) {
    WindowInsetsControllerCompat(window, window.decorView).apply {
      show(WindowInsetsCompat.Type.systemBars())
      isAppearanceLightStatusBars = isLight
      isAppearanceLightNavigationBars = isLight
    }
  }

  companion object {
    const val EXTRA_OPEN_ANDROID_HOST = "extra_open_android_host"

    fun createHomeIntent(context: Context): Intent =
      Intent(context, MainActivity::class.java).apply {
        addFlags(
          Intent.FLAG_ACTIVITY_NEW_TASK or
            Intent.FLAG_ACTIVITY_CLEAR_TOP or
            Intent.FLAG_ACTIVITY_SINGLE_TOP or
            Intent.FLAG_ACTIVITY_NO_ANIMATION
        )
      }
  }
}
