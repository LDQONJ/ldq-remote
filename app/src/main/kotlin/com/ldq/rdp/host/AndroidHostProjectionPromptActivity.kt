package com.ldq.rdp.host

import android.app.Activity
import android.content.Context
import android.content.Intent
import android.media.projection.MediaProjectionManager
import android.os.Build
import android.os.Bundle
import android.widget.Toast
import androidx.activity.ComponentActivity
import androidx.activity.result.contract.ActivityResultContracts
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.lifecycleScope
import androidx.lifecycle.repeatOnLifecycle
import kotlinx.coroutines.launch

/**
 * Transparent host consent Activity invoked when a trusted controller connects while Android is
 * running in low-power online standby without pre-granted `MediaProjection`. Launches Android's
 * system screen capture dialog and forwards the grant directly into [AndroidHostService].
 */
class AndroidHostProjectionPromptActivity : ComponentActivity() {
  private var reqId: Long = 0L
  private var callerName: String = ""
  private var responded: Boolean = false
  private var cancelledByRemote: Boolean = false
  private var promptLaunched: Boolean = false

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

    lifecycleScope.launch {
      repeatOnLifecycle(Lifecycle.State.CREATED) {
        if (!responded && !AndroidHostTunnelController.isConsentRequestPending(reqId)) {
          cancelledByRemote = true
          responded = true
          finishQuietly()
          return@repeatOnLifecycle
        }
        AndroidHostCoordinator.cancelledConsentReqIds.collect { cancelledId ->
          if (shouldCancelConsentPrompt(currentReqId = reqId, cancelledReqId = cancelledId, responded = responded)) {
            cancelledByRemote = true
            responded = true
            finishQuietly()
          }
        }
      }
    }

    if (!promptLaunched && !responded) {
      launchScreenCapturePrompt()
    }
  }

  override fun onNewIntent(intent: Intent) {
    super.onNewIntent(intent)
    setIntent(intent)
    val nextReqId = intent.getLongExtra(EXTRA_REQ_ID, 0L)
    val nextCaller = intent.getStringExtra(EXTRA_CALLER_NAME).orEmpty().ifBlank { "控制端" }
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
    reqId = nextReqId
    callerName = nextCaller
    responded = false
    cancelledByRemote = false
    promptLaunched = false
    AndroidHostTunnelController.dismissConsentNotification(this)
    launchScreenCapturePrompt()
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
    callerName = targetIntent?.getStringExtra(EXTRA_CALLER_NAME).orEmpty().ifBlank { "控制端" }
  }

  private fun launchScreenCapturePrompt() {
    promptLaunched = true
    val mpm = getSystemService(Context.MEDIA_PROJECTION_SERVICE) as MediaProjectionManager
    runCatching {
      projectionLauncher.launch(mpm.createScreenCaptureIntent())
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
