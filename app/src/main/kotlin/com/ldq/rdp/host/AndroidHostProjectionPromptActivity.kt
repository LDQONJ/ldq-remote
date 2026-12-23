package com.ldq.rdp.host

import android.app.Activity
import android.content.Context
import android.content.Intent
import android.os.Build
import android.os.Bundle
import android.widget.Toast
import androidx.activity.compose.setContent
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.fragment.app.FragmentActivity
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.lifecycleScope
import androidx.lifecycle.repeatOnLifecycle
import com.ldq.rdp.ui.security.DeviceConnectAuthGate
import com.ldq.rdp.ui.theme.AccentOnWhite
import com.ldq.rdp.ui.theme.AccentWhite
import com.ldq.rdp.ui.theme.AppThemePreferences
import com.ldq.rdp.ui.theme.LdqRemoteTheme
import com.ldq.rdp.ui.theme.SurfaceBase
import com.ldq.rdp.ui.theme.TextPrimary
import com.ldq.rdp.ui.theme.TextSecondary
import kotlinx.coroutines.launch

/**
 * Transparent host consent Activity invoked when a trusted controller connects while Android is
 * running in low-power online standby without pre-granted `MediaProjection`. If the host-level
 * `requireAuthBeforeProjection` setting is enabled, presents a confirmation dialog and runs
 * system identity verification before launching the system screen capture dialog.
 */
class AndroidHostProjectionPromptActivity : FragmentActivity() {
  private var reqId: Long = 0L
  private var callerName: String = ""
  private var responded: Boolean = false
  private var cancelledByRemote: Boolean = false
  private var promptLaunched: Boolean = false
  private var awaitingDialogOrAuth: Boolean = false
  private var activeAuthAttemptId: Long = 0L
  private var authGeneration: Long = 0L

  private val showConfirmDialogState = mutableStateOf(false)
  private val confirmCallerNameState = mutableStateOf("")

  private val projectionLauncher = registerForActivityResult(
    ActivityResultContracts.StartActivityForResult(),
  ) { result ->
    if (responded) {
      finishQuietly()
      return@registerForActivityResult
    }
    responded = true
    AndroidHostTunnelController.dismissConsentNotification(this)
    val data = result.data
    if (result.resultCode == Activity.RESULT_OK && data != null) {
      AndroidHostCoordinator.startWithMediaProjection(
        context = this,
        resultCode = result.resultCode,
        data = data,
        consentReqId = reqId,
      )
    } else if (!cancelledByRemote) {
      AndroidHostTunnelController.respondConsent(
        context = this,
        reqId = reqId,
        accept = false,
        reason = "consent_rejected",
      )
    }
    finishQuietly()
  }

  override fun onCreate(savedInstanceState: Bundle?) {
    super.onCreate(savedInstanceState)
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
      overrideActivityTransition(OVERRIDE_TRANSITION_OPEN, 0, 0)
      overrideActivityTransition(OVERRIDE_TRANSITION_CLOSE, 0, 0)
    }
    if (savedInstanceState != null) {
      reqId = savedInstanceState.getLong(STATE_REQ_ID, 0L)
      callerName = savedInstanceState.getString(STATE_CALLER_NAME).orEmpty()
      responded = savedInstanceState.getBoolean(STATE_RESPONDED, false)
      cancelledByRemote = savedInstanceState.getBoolean(STATE_CANCELLED_BY_REMOTE, false)
      promptLaunched = savedInstanceState.getBoolean(STATE_PROMPT_LAUNCHED, false)
    } else {
      bindIntentExtras(intent)
    }

    if (reqId <= 0L) {
      finishQuietly()
      return
    }
    if (!promptLaunched && !AndroidHostTunnelController.isConsentRequestPending(reqId)) {
      cancelledByRemote = true
      responded = true
      AndroidHostTunnelController.dismissConsentNotification(this)
      finishQuietly()
      return
    }
    AndroidHostTunnelController.dismissConsentNotification(this)

    setContent {
      val themeMode by AppThemePreferences.themeFlow(applicationContext).collectAsStateWithLifecycle()
      LdqRemoteTheme(themeMode = themeMode) {
        if (showConfirmDialogState.value) {
          val caller = confirmCallerNameState.value.ifBlank { "已配对控制端" }
          AlertDialog(
            onDismissRequest = {
              if (showConfirmDialogState.value) {
                showConfirmDialogState.value = false
                rejectAndFinish()
              }
            },
            containerColor = SurfaceBase,
            titleContentColor = TextPrimary,
            textContentColor = TextSecondary,
            shape = RoundedCornerShape(16.dp),
            title = {
              Text(
                text = "$caller 请求连接此设备",
                style = MaterialTheme.typography.titleMedium,
                fontWeight = FontWeight.SemiBold,
              )
            },
            text = {
              Text(
                text = "确认后将验证身份并打开系统屏幕录制权限授权。",
                style = MaterialTheme.typography.bodyMedium,
              )
            },
            dismissButton = {
              TextButton(
                onClick = {
                  showConfirmDialogState.value = false
                  rejectAndFinish()
                },
              ) {
                Text("取消", color = TextSecondary)
              }
            },
            confirmButton = {
              Button(
                shape = RoundedCornerShape(9.dp),
                colors = ButtonDefaults.buttonColors(
                  containerColor = AccentWhite,
                  contentColor = AccentOnWhite,
                ),
                onClick = {
                  showConfirmDialogState.value = false
                  beginIdentityVerification()
                },
              ) {
                Text("确认", fontWeight = FontWeight.SemiBold)
              }
            },
          )
        }
      }
    }

    lifecycleScope.launch {
      repeatOnLifecycle(Lifecycle.State.CREATED) {
        if (!responded && !AndroidHostTunnelController.isConsentRequestPending(reqId)) {
          cancelledByRemote = true
          responded = true
          cancelPendingAuth()
          showConfirmDialogState.value = false
          finishQuietly()
          return@repeatOnLifecycle
        }
        AndroidHostCoordinator.cancelledConsentReqIds.collect { cancelledId ->
          if (shouldCancelConsentPrompt(currentReqId = reqId, cancelledReqId = cancelledId, responded = responded)) {
            cancelledByRemote = true
            responded = true
            cancelPendingAuth()
            showConfirmDialogState.value = false
            finishQuietly()
          }
        }
      }
    }

    if (!promptLaunched && !responded && !awaitingDialogOrAuth) {
      startConsentFlow()
    }
  }

  override fun onNewIntent(intent: Intent) {
    super.onNewIntent(intent)
    setIntent(intent)
    val nextReqId = intent.getLongExtra(EXTRA_REQ_ID, 0L)
    val nextCaller = intent.getStringExtra(EXTRA_CALLER_NAME).orEmpty().ifBlank { "已配对控制端" }
    if (nextReqId <= 0L || nextReqId == reqId) return

    if (isFinishing || isDestroyed) {
      if (AndroidHostTunnelController.isConsentRequestPending(nextReqId)) {
        launch(this, nextReqId, nextCaller)
      }
      return
    }
    if (!AndroidHostTunnelController.isConsentRequestPending(nextReqId)) {
      return
    }
    cancelPendingAuth()
    showConfirmDialogState.value = false
    reqId = nextReqId
    callerName = nextCaller
    responded = false
    cancelledByRemote = false
    promptLaunched = false
    awaitingDialogOrAuth = false
    AndroidHostTunnelController.dismissConsentNotification(this)
    startConsentFlow()
  }

  override fun onSaveInstanceState(outState: Bundle) {
    super.onSaveInstanceState(outState)
    outState.putLong(STATE_REQ_ID, reqId)
    outState.putString(STATE_CALLER_NAME, callerName)
    outState.putBoolean(STATE_RESPONDED, responded)
    outState.putBoolean(STATE_CANCELLED_BY_REMOTE, cancelledByRemote)
    outState.putBoolean(STATE_PROMPT_LAUNCHED, promptLaunched)
  }

  override fun onDestroy() {
    cancelPendingAuth()
    if (!responded && reqId > 0L && !cancelledByRemote && isFinishing) {
      responded = true
      AndroidHostTunnelController.respondConsent(
        context = this,
        reqId = reqId,
        accept = false,
        reason = "consent_rejected",
      )
    }
    super.onDestroy()
  }

  private fun bindIntentExtras(targetIntent: Intent?) {
    reqId = targetIntent?.getLongExtra(EXTRA_REQ_ID, 0L) ?: 0L
    callerName = targetIntent?.getStringExtra(EXTRA_CALLER_NAME).orEmpty().ifBlank { "已配对控制端" }
  }

  private fun startConsentFlow() {
    val requiresAuth = runCatching {
      AndroidHostPreferences.load(applicationContext).requireAuthBeforeProjection
    }.getOrDefault(false)
    if (requiresAuth) {
      awaitingDialogOrAuth = true
      confirmCallerNameState.value = callerName.ifBlank { "已配对控制端" }
      showConfirmDialogState.value = true
      return
    }
    launchScreenCapturePrompt()
  }

  private fun beginIdentityVerification() {
    if (responded || cancelledByRemote) return
    val gen = ++authGeneration
    val caller = confirmCallerNameState.value.ifBlank { callerName.ifBlank { "已配对控制端" } }
    val attemptId = DeviceConnectAuthGate.authenticateWithActivity(
      activity = this,
      title = "验证身份",
      subtitle = "允许「$caller」连接并授予屏幕录制权限",
      onSuccess = {
        activeAuthAttemptId = 0L
        if (gen != authGeneration || responded || cancelledByRemote) return@authenticateWithActivity
        awaitingDialogOrAuth = false
        launchScreenCapturePrompt()
      },
      onUnavailable = { _, msg ->
        activeAuthAttemptId = 0L
        if (gen != authGeneration || responded || cancelledByRemote) return@authenticateWithActivity
        Toast.makeText(
          this,
          "$msg，已拒绝本次屏幕共享请求",
          Toast.LENGTH_LONG,
        ).show()
        rejectAndFinish()
      },
      onCancelledOrFailed = { msg ->
        activeAuthAttemptId = 0L
        if (gen != authGeneration || responded || cancelledByRemote) return@authenticateWithActivity
        if (!msg.isNullOrBlank()) {
          Toast.makeText(this, msg, Toast.LENGTH_SHORT).show()
        }
        rejectAndFinish()
      },
    )
    activeAuthAttemptId = attemptId
    if (attemptId == 0L && gen == authGeneration && !responded && !cancelledByRemote) {
      Toast.makeText(this, "当前正在进行身份验证，请稍后重试", Toast.LENGTH_SHORT).show()
      rejectAndFinish()
    }
  }

  private fun cancelPendingAuth() {
    authGeneration++
    val id = activeAuthAttemptId
    activeAuthAttemptId = 0L
    if (id > 0L) {
      DeviceConnectAuthGate.cancelPrompt(id)
    }
  }

  private fun rejectAndFinish() {
    if (responded) {
      finishQuietly()
      return
    }
    responded = true
    awaitingDialogOrAuth = false
    cancelPendingAuth()
    AndroidHostTunnelController.dismissConsentNotification(this)
    if (!cancelledByRemote && reqId > 0L) {
      AndroidHostTunnelController.respondConsent(
        context = this,
        reqId = reqId,
        accept = false,
        reason = "consent_rejected",
      )
    }
    finishQuietly()
  }

  private fun launchScreenCapturePrompt() {
    promptLaunched = true
    runCatching {
      projectionLauncher.launch(AndroidHostCoordinator.createEntireScreenCaptureIntent(this))
    }.onFailure { err ->
      responded = true
      AndroidHostTunnelController.respondConsent(
        context = this,
        reqId = reqId,
        accept = false,
        reason = "consent_rejected",
      )
      Toast.makeText(this, "无法弹出系统屏幕共享授权: ${err.message}", Toast.LENGTH_SHORT).show()
      finishQuietly()
    }
  }

  private fun finishQuietly() {
    if (isFinishing || isDestroyed) return
    finish()
    if (Build.VERSION.SDK_INT < Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
      @Suppress("DEPRECATION")
      overridePendingTransition(0, 0)
    }
  }

  companion object {
    private const val EXTRA_REQ_ID = "extra_req_id"
    private const val EXTRA_CALLER_NAME = "extra_caller_name"
    private const val STATE_REQ_ID = "state_req_id"
    private const val STATE_CALLER_NAME = "state_caller_name"
    private const val STATE_RESPONDED = "state_responded"
    private const val STATE_CANCELLED_BY_REMOTE = "state_cancelled_by_remote"
    private const val STATE_PROMPT_LAUNCHED = "state_prompt_launched"

    internal fun shouldCancelConsentPrompt(
      currentReqId: Long,
      cancelledReqId: Long,
      responded: Boolean,
    ): Boolean = !responded && currentReqId > 0L && cancelledReqId > 0L && cancelledReqId == currentReqId

    fun createLaunchIntent(context: Context, reqId: Long, callerName: String): Intent =
      Intent(context.applicationContext, AndroidHostProjectionPromptActivity::class.java).apply {
        putExtra(EXTRA_REQ_ID, reqId)
        putExtra(EXTRA_CALLER_NAME, callerName)
        addFlags(
          Intent.FLAG_ACTIVITY_NEW_TASK or
            Intent.FLAG_ACTIVITY_NO_ANIMATION or
            Intent.FLAG_ACTIVITY_EXCLUDE_FROM_RECENTS,
        )
      }

    fun launch(context: Context, reqId: Long, callerName: String): Boolean =
      runCatching {
        context.applicationContext.startActivity(createLaunchIntent(context, reqId, callerName))
        true
      }.getOrDefault(false)
  }
}
