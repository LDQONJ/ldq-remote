package com.ldq.rdp.ui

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
}
