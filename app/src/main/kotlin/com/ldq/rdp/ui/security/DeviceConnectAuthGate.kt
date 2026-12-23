package com.ldq.rdp.ui.security

import android.content.Context
import android.content.ContextWrapper
import android.os.Build
import android.widget.Toast
import androidx.biometric.BiometricManager
import androidx.biometric.BiometricManager.Authenticators
import androidx.biometric.BiometricPrompt
import androidx.core.content.ContextCompat
import androidx.fragment.app.FragmentActivity
import androidx.lifecycle.DefaultLifecycleObserver
import androidx.lifecycle.LifecycleOwner
import java.lang.ref.WeakReference
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicLong

/**
 * Gates user-initiated new connections and security-toggle changes behind system biometric or
 * device-credential authentication (fingerprint, face, PIN, pattern, or password).
 */
object DeviceConnectAuthGate {
  private val authInProgress = AtomicBoolean(false)
  private val attemptSeq = AtomicLong(0L)
  @Volatile private var activeAttemptId: Long = 0L
  @Volatile private var activePromptRef: WeakReference<BiometricPrompt>? = null

  fun cancelPrompt(attemptId: Long) {
    if (attemptId <= 0L || activeAttemptId != attemptId) return
    val prompt = activePromptRef?.get()
    activePromptRef = null
    activeAttemptId = 0L
    authInProgress.set(false)
    if (prompt != null) {
      runCatching { prompt.cancelAuthentication() }
    }
  }

  fun allowedAuthenticators(): Int =
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
      Authenticators.BIOMETRIC_STRONG or Authenticators.BIOMETRIC_WEAK or Authenticators.DEVICE_CREDENTIAL
    } else {
      // On API 26-29, BIOMETRIC_STRONG cannot be combined with DEVICE_CREDENTIAL.
      Authenticators.BIOMETRIC_WEAK or Authenticators.DEVICE_CREDENTIAL
    }

  fun canAuthenticate(context: Context): Int =
    BiometricManager.from(context).canAuthenticate(allowedAuthenticators())

  fun isHardwareOrCredentialMissing(status: Int): Boolean =
    status == BiometricManager.BIOMETRIC_ERROR_NONE_ENROLLED ||
      status == BiometricManager.BIOMETRIC_ERROR_NO_HARDWARE ||
      status == BiometricManager.BIOMETRIC_ERROR_HW_UNAVAILABLE

  fun describeUnavailableReason(status: Int): String = when (status) {
    BiometricManager.BIOMETRIC_ERROR_NONE_ENROLLED -> "请先在系统设置中录入指纹或设置锁屏密码"
    BiometricManager.BIOMETRIC_ERROR_NO_HARDWARE,
    BiometricManager.BIOMETRIC_ERROR_HW_UNAVAILABLE -> "当前设备暂不支持系统身份验证"
    BiometricManager.BIOMETRIC_ERROR_SECURITY_UPDATE_REQUIRED -> "系统安全组件需要更新后才能使用验证"
    else -> "当前设备无法使用系统身份验证，请检查锁屏设置"
  }

  fun toggleRequireAuthWithPrompt(
    context: Context,
    targetEnabled: Boolean,
    deviceLabel: String,
    customActionSubtitle: String? = null,
    onApply: (Boolean) -> Unit,
  ) {
    val appCtx = context.applicationContext
    val label = deviceLabel.trim().ifBlank { "此设备" }
    val actionText = customActionSubtitle?.takeIf { it.isNotBlank() } ?: if (targetEnabled) {
      "开启「$label」连接前验证"
    } else {
      "关闭「$label」连接前验证"
    }
    authenticate(
      context = context,
      title = "验证身份",
      subtitle = actionText,
      onSuccess = { onApply(targetEnabled) },
      onUnavailable = { status, msg ->
        if (!targetEnabled && isHardwareOrCredentialMissing(status)) {
          onApply(false)
          Toast.makeText(appCtx, "未检测到系统锁屏或指纹，已关闭连接前验证", Toast.LENGTH_LONG).show()
        } else {
          Toast.makeText(appCtx, msg, Toast.LENGTH_LONG).show()
        }
      },
      onCancelledOrFailed = { msg ->
        if (!msg.isNullOrBlank()) {
          Toast.makeText(appCtx, msg, Toast.LENGTH_SHORT).show()
        }
      },
    )
  }

  fun authenticate(
    context: Context,
    title: String,
    subtitle: String,
    onSuccess: () -> Unit,
    onUnavailable: (status: Int, message: String) -> Unit,
    onCancelledOrFailed: (message: String?) -> Unit,
  ) {
    val activity = findFragmentActivity(context)
    if (activity == null) {
      // Non-Activity host (e.g. floating overlay window): delegate via translucent FragmentActivity.
      val appCtx = context.applicationContext
      val status = canAuthenticate(appCtx)
      if (status != BiometricManager.BIOMETRIC_SUCCESS) {
        onUnavailable(status, describeUnavailableReason(status))
        return
      }
      DeviceConnectAuthPromptActivity.launch(
        context = appCtx,
        title = title,
        subtitle = subtitle,
        onSuccess = onSuccess,
        onUnavailable = onUnavailable,
        onCancelledOrFailed = onCancelledOrFailed,
      )
      return
    }
    val attemptId = authenticateWithActivity(
      activity = activity,
      title = title,
      subtitle = subtitle,
      onSuccess = onSuccess,
      onUnavailable = onUnavailable,
      onCancelledOrFailed = onCancelledOrFailed,
    )
    if (attemptId == 0L) {
      onCancelledOrFailed(null)
    }
  }

  internal fun authenticateWithActivity(
    activity: FragmentActivity,
    title: String,
    subtitle: String,
    onSuccess: () -> Unit,
    onUnavailable: (status: Int, message: String) -> Unit,
    onCancelledOrFailed: (message: String?) -> Unit,
  ): Long {
    if (activity.isFinishing || activity.isDestroyed) {
      onUnavailable(BiometricManager.BIOMETRIC_STATUS_UNKNOWN, "当前页面无法拉起身份验证")
      return 0L
    }

    val status = canAuthenticate(activity)
    if (status != BiometricManager.BIOMETRIC_SUCCESS) {
      onUnavailable(status, describeUnavailableReason(status))
      return 0L
    }

    if (!authInProgress.compareAndSet(false, true)) {
      return 0L
    }

    val attemptId = attemptSeq.incrementAndGet()
    activeAttemptId = attemptId

    val lifecycle = activity.lifecycle
    val destroyObserver = object : DefaultLifecycleObserver {
      override fun onDestroy(owner: LifecycleOwner) {
        if (activeAttemptId == attemptId) {
          activePromptRef = null
          activeAttemptId = 0L
          authInProgress.set(false)
        }
        owner.lifecycle.removeObserver(this)
      }
    }
    lifecycle.addObserver(destroyObserver)

    fun finishAttempt(): Boolean {
      lifecycle.removeObserver(destroyObserver)
      if (activeAttemptId != attemptId) {
        return false
      }
      activePromptRef = null
      activeAttemptId = 0L
      authInProgress.set(false)
      return true
    }

    try {
      val executor = ContextCompat.getMainExecutor(activity)
      val prompt = BiometricPrompt(
        activity,
        executor,
        object : BiometricPrompt.AuthenticationCallback() {
          override fun onAuthenticationSucceeded(result: BiometricPrompt.AuthenticationResult) {
            if (finishAttempt()) {
              onSuccess()
            }
          }

          override fun onAuthenticationError(errorCode: Int, errString: CharSequence) {
            if (!finishAttempt()) {
              return
            }
            val isUserCancel = errorCode == BiometricPrompt.ERROR_USER_CANCELED ||
              errorCode == BiometricPrompt.ERROR_NEGATIVE_BUTTON ||
              errorCode == BiometricPrompt.ERROR_CANCELED
            val msg = if (isUserCancel) null else errString.toString().takeIf { it.isNotBlank() } ?: "身份验证失败"
            onCancelledOrFailed(msg)
          }

          override fun onAuthenticationFailed() {
            // Single unrecognized attempt; keep the system prompt open for retry.
          }
        },
      )

      activePromptRef = WeakReference(prompt)
      val promptInfo = BiometricPrompt.PromptInfo.Builder()
        .setTitle(title)
        .setSubtitle(subtitle)
        .setAllowedAuthenticators(allowedAuthenticators())
        .build()

      prompt.authenticate(promptInfo)
      return attemptId
    } catch (t: Throwable) {
      if (finishAttempt()) {
        onUnavailable(
          BiometricManager.BIOMETRIC_STATUS_UNKNOWN,
          t.message?.takeIf { it.isNotBlank() } ?: "拉起身份验证失败",
        )
      }
      return 0L
    }
  }

  private fun findFragmentActivity(context: Context): FragmentActivity? {
    var current: Context? = context
    while (current is ContextWrapper) {
      if (current is FragmentActivity) return current
      current = current.baseContext
    }
    return null
  }
}
