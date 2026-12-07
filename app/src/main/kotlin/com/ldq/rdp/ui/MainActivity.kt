package com.ldq.rdp.ui

import android.content.Context
import android.content.Intent
import android.content.res.Configuration
import android.graphics.Color as AndroidColor
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.SystemBarStyle
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.ui.Modifier
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.ldq.rdp.tunnel.AndroidWifiNetworkHelper
import com.ldq.rdp.ui.home.HomeScreen
import com.ldq.rdp.ui.theme.AppThemePreferences
import com.ldq.rdp.ui.theme.LdqRemoteTheme
import com.ldq.rdp.ui.theme.LocalLdqPalette

class MainActivity : ComponentActivity() {
  override fun onCreate(savedInstanceState: Bundle?) {
    super.onCreate(savedInstanceState)
    AndroidWifiNetworkHelper.register(this)
    enableEdgeToEdge()
    restoreSystemBars()
    setContent {
      val themeMode by AppThemePreferences.themeFlow(applicationContext).collectAsStateWithLifecycle()
      LdqRemoteTheme(themeMode = themeMode) {
        val isLight = LocalLdqPalette.current.isLight
        LaunchedEffect(isLight) {
          val barStyle = if (isLight) {
            SystemBarStyle.light(AndroidColor.TRANSPARENT, AndroidColor.TRANSPARENT)
          } else {
            SystemBarStyle.dark(AndroidColor.TRANSPARENT)
          }
          enableEdgeToEdge(
            statusBarStyle = barStyle,
            navigationBarStyle = barStyle,
          )
        }
        Surface(
          modifier = Modifier.fillMaxSize(),
          color = MaterialTheme.colorScheme.background,
        ) {
          HomeScreen()
        }
      }
    }
  }

  override fun onNewIntent(intent: Intent) {
    super.onNewIntent(intent)
    setIntent(intent)
    restoreSystemBars()
  }

  override fun onResume() {
    super.onResume()
    restoreSystemBars()
  }

  override fun onConfigurationChanged(newConfig: Configuration) {
    super.onConfigurationChanged(newConfig)
    restoreSystemBars()
  }

  override fun onWindowFocusChanged(hasFocus: Boolean) {
    super.onWindowFocusChanged(hasFocus)
    if (hasFocus) {
      restoreSystemBars()
    }
  }

  private fun restoreSystemBars() {
    WindowInsetsControllerCompat(window, window.decorView)
      .show(WindowInsetsCompat.Type.systemBars())
  }

  companion object {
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
