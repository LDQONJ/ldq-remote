package com.ldq.rdp.ui.security

import android.content.Context
import android.content.Intent
import android.os.Bundle
import androidx.biometric.BiometricManager
import androidx.fragment.app.FragmentActivity
import java.util.UUID
import java.util.concurrent.ConcurrentHashMap

/**
 * Translucent FragmentActivity trampoline allowing floating overlay windows (which have a
 * non-Activity context) to display system BiometricPrompt dialogs cleanly.
 */
class DeviceConnectAuthPromptActivity : FragmentActivity() {
  private var pending: PendingRequest? = null

  override fun onCreate(savedInstanceState: Bundle?) {
    super.onCreate(savedInstanceState)
    val requestId = intent?.getStringExtra(EXTRA_REQUEST_ID).orEmpty()
    val req = pendingRequests.remove(requestId)
    if (req == null) {
      finishNoAnim()
      return
    }
    pending = req
    DeviceConnectAuthGate.authenticateWithActivity(
      activity = this,
      title = req.title,
      subtitle = req.subtitle,
      onSuccess = {
        val cb = pending ?: return@authenticateWithActivity
        pending = null
        cb.onSuccess()
        finishNoAnim()
      },
      onUnavailable = { status, msg ->
        val cb = pending ?: return@authenticateWithActivity
        pending = null
        cb.onUnavailable(status, msg)
        finishNoAnim()
      },
      onCancelledOrFailed = { msg ->
        val cb = pending ?: return@authenticateWithActivity
        pending = null
        cb.onCancelledOrFailed(msg)
        finishNoAnim()
      },
    )
  }

  override fun onDestroy() {
    val cb = pending
    pending = null
    cb?.onCancelledOrFailed(null)
    super.onDestroy()
  }

  @Suppress("DEPRECATION")
  private fun finishNoAnim() {
    finish()
    overridePendingTransition(0, 0)
  }

  companion object {
    private const val EXTRA_REQUEST_ID = "extra_request_id"

    private class PendingRequest(
      val title: String,
      val subtitle: String,
      val onSuccess: () -> Unit,
      val onUnavailable: (status: Int, message: String) -> Unit,
      val onCancelledOrFailed: (message: String?) -> Unit,
    )

    private val pendingRequests = ConcurrentHashMap<String, PendingRequest>()

    fun launch(
      context: Context,
      title: String,
      subtitle: String,
      onSuccess: () -> Unit,
      onUnavailable: (status: Int, message: String) -> Unit,
      onCancelledOrFailed: (message: String?) -> Unit,
    ) {
      val id = UUID.randomUUID().toString()
      pendingRequests[id] = PendingRequest(
        title = title,
        subtitle = subtitle,
        onSuccess = onSuccess,
        onUnavailable = onUnavailable,
        onCancelledOrFailed = onCancelledOrFailed,
      )
      val intent = Intent(context, DeviceConnectAuthPromptActivity::class.java).apply {
        putExtra(EXTRA_REQUEST_ID, id)
        addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_NO_ANIMATION)
      }
      runCatching {
        context.startActivity(intent)
      }.onFailure { err ->
        pendingRequests.remove(id)
        onUnavailable(
          BiometricManager.BIOMETRIC_STATUS_UNKNOWN,
          err.message?.takeIf { it.isNotBlank() } ?: "拉起身份验证失败",
        )
      }
    }
  }
}
