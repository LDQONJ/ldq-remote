package com.ldq.rdp.ui.session

import android.content.Context
import android.content.Intent
import android.content.res.Configuration
import android.content.res.Resources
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
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.ldq.rdp.rdp.RdpSessionState
import com.ldq.rdp.rdp.RemoteSessionCoordinator
import com.ldq.rdp.tunnel.TunnelClientManager
import com.ldq.rdp.ui.home.resolveStandaloneTunnelRouteLabel
import com.ldq.rdp.ui.theme.AppThemePreferences
import com.ldq.rdp.ui.theme.LdqRemoteTheme
import com.ldq.rdp.ui.theme.LocalLdqPalette
import com.ldq.rdp.ui.theme.resolveEffectiveLightTheme
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.withContext

/**
 * Standalone file-transfer container launched from floating Android sessions so opening file
 * transfer never promotes the floating remote window back into fullscreen mode.
 */
class FloatingFileTransferActivity : ComponentActivity() {
  private var sessionIdState by mutableStateOf("")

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
    sessionIdState = intent?.getStringExtra(EXTRA_SESSION_ID).orEmpty()
    if (sessionIdState.isBlank() || RemoteSessionCoordinator.getSession(sessionIdState) == null) {
      finish()
      return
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
          val activeSessions by RemoteSessionCoordinator.activeSessions.collectAsStateWithLifecycle()
          val currentSessionId = sessionIdState
          val session = remember(currentSessionId, activeSessions) {
            RemoteSessionCoordinator.getSession(currentSessionId)
          }
          LaunchedEffect(currentSessionId, session) {
            if (session == null) {
              finish()
            }
          }
          if (session != null) {
            val profile by session.profileFlow.collectAsStateWithLifecycle()
            val sessionState by session.engine.sessionState.collectAsStateWithLifecycle()
            val tunnelManager = remember { TunnelClientManager() }
            var refreshEpoch by remember(session.sessionId) { mutableIntStateOf(0) }
            var liveTunnelHandle by remember(session.sessionId) {
              mutableLongStateOf(session.engine.activeTunnelHandle())
            }
            var routeBadge by remember(session.sessionId) { mutableStateOf("") }
            var tunnelConnecting by remember(session.sessionId) {
              mutableStateOf(sessionState is RdpSessionState.Connecting)
            }
            var tunnelConnectError by remember(session.sessionId) { mutableStateOf<String?>(null) }

            LaunchedEffect(session.sessionId, sessionState, refreshEpoch) {
              while (true) {
                val handle = session.engine.activeTunnelHandle()
                liveTunnelHandle = handle
                if (handle > 0L) {
                  val snap = withContext(Dispatchers.IO) {
                    runCatching { tunnelManager.getStatus(handle) }.getOrNull()
                  }
                  if (snap?.connected == true) {
                    tunnelConnecting = false
                    tunnelConnectError = null
                    routeBadge = resolveStandaloneTunnelRouteLabel(snap)
                    delay(2000L)
                  } else {
                    tunnelConnecting = sessionState is RdpSessionState.Connecting
                    tunnelConnectError = snap?.error?.takeIf { it.isNotBlank() }
                    routeBadge = ""
                    delay(400L)
                  }
                } else {
                  tunnelConnecting = sessionState is RdpSessionState.Connecting
                  tunnelConnectError = if (tunnelConnecting) null else "当前远控会话通道尚未就绪"
                  routeBadge = ""
                  delay(350L)
                }
              }
            }

            FileTransferScreen(
              hostName = profile.name.ifBlank { profile.tunnelRoom.ifBlank { profile.host } },
              tunnelHandle = liveTunnelHandle,
              overlayRegistry = null,
              onBeforeExternalActivity = {},
              onClose = { finish() },
              closeButtonLabel = "返回",
              confirmCloseWhileActive = false,
              tunnelConnecting = tunnelConnecting,
              tunnelRouteBadge = routeBadge,
              tunnelConnectError = tunnelConnectError,
              onRetryTunnelConnect = { refreshEpoch += 1 },
            )
          }
        }
      }
    }
  }

  override fun onNewIntent(intent: Intent) {
    super.onNewIntent(intent)
    setIntent(intent)
    val nextSessionId = intent.getStringExtra(EXTRA_SESSION_ID).orEmpty()
    if (nextSessionId.isBlank() || RemoteSessionCoordinator.getSession(nextSessionId) == null) {
      finish()
      return
    }
    sessionIdState = nextSessionId
    restoreSystemBars()
  }

  override fun onResume() {
    super.onResume()
    restoreSystemBars()
  }

  override fun onConfigurationChanged(newConfig: Configuration) {
    super.onConfigurationChanged(newConfig)
    val isLight = resolveEffectiveLightTheme(
      AppThemePreferences.themeFlow(applicationContext).value,
      newConfig.uiMode,
    )
    restoreSystemBars(isLight)
  }

  private fun resolveCurrentIsLight(targetResources: Resources = resources): Boolean {
    val mode = AppThemePreferences.themeFlow(applicationContext).value
    return resolveEffectiveLightTheme(mode, targetResources.configuration.uiMode)
  }

  private fun applySystemBarAppearance(isLight: Boolean) {
    val barStyle = if (isLight) {
      SystemBarStyle.light(AndroidColor.TRANSPARENT, AndroidColor.TRANSPARENT)
    } else {
      SystemBarStyle.dark(AndroidColor.TRANSPARENT)
    }
    enableEdgeToEdge(
      statusBarStyle = barStyle,
      navigationBarStyle = barStyle,
    )
    WindowInsetsControllerCompat(window, window.decorView).apply {
      isAppearanceLightStatusBars = isLight
      isAppearanceLightNavigationBars = isLight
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
    const val EXTRA_SESSION_ID = "extra_session_id"

    fun createIntent(context: Context, sessionId: String): Intent =
      Intent(context, FloatingFileTransferActivity::class.java).apply {
        putExtra(EXTRA_SESSION_ID, sessionId)
        addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_NO_ANIMATION)
      }
  }
}
