package com.ldq.rdp.ui.session

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import android.os.SystemClock
import android.util.Log
import android.widget.Toast
import androidx.core.app.NotificationCompat
import androidx.core.content.ContextCompat
import com.ldq.rdp.R
import com.ldq.rdp.data.ProfileRepository
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.FileConflictPolicy
import com.ldq.rdp.model.FilePermissionDeniedException
import com.ldq.rdp.model.FileTransferTaskItem
import com.ldq.rdp.model.FileTransferUnsupportedException
import com.ldq.rdp.model.resolveTargetDownloadsDir
import com.ldq.rdp.rdp.RemoteSessionCoordinator
import com.ldq.rdp.tunnel.TunnelClientManager
import com.ldq.rdp.ui.MainActivity
import com.ldq.rdp.ui.home.resolveStandaloneTunnelRouteLabel
import java.io.File
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicLong
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch

internal data class ShareTunnelLease(
  val handle: Long,
  val ownsHandle: Boolean,
  val routeBadge: String,
)

internal data class ShareSendRequest(
  val transferId: String,
  val profile: ConnectionProfile,
  val sources: List<PreparedSharedSource>,
  val conflictPolicy: FileConflictPolicy = FileConflictPolicy.RENAME,
) {
  fun closeSources() {
    sources.forEach { it.close() }
  }
}

internal object ShareTransferHandoffRegistry {
  private val seq = AtomicLong(1L)
  private val pending = ConcurrentHashMap<String, ShareSendRequest>()

  fun enqueue(
    profile: ConnectionProfile,
    sources: List<PreparedSharedSource>,
    conflictPolicy: FileConflictPolicy = FileConflictPolicy.RENAME,
  ): String {
    val id = "share_${System.currentTimeMillis()}_${seq.getAndIncrement()}"
    pending[id] = ShareSendRequest(
      transferId = id,
      profile = profile,
      sources = sources,
      conflictPolicy = conflictPolicy,
    )
    return id
  }

  fun take(transferId: String?): ShareSendRequest? {
    val clean = transferId?.trim().orEmpty()
    if (clean.isEmpty()) return null
    return pending.remove(clean)
  }

  fun discard(transferId: String?) {
    take(transferId)?.closeSources()
  }

  fun clearAll() {
    val keys = pending.keys.toList()
    for (k in keys) {
      pending.remove(k)?.closeSources()
    }
  }
}

internal object RemoteShareTransferHelper {
  fun acquireShareTunnel(
    repository: ProfileRepository,
    tunnelManager: TunnelClientManager,
    profile: ConnectionProfile,
    identityDir: String,
  ): ShareTunnelLease {
    val liveHandle = RemoteSessionCoordinator.getSession(profile.id)
      ?.engine
      ?.activeTunnelHandle()
      ?: 0L
    if (liveHandle > 0L) {
      val snap = tunnelManager.getStatus(liveHandle)
      if (snap?.connected == true) {
        return ShareTunnelLease(
          handle = liveHandle,
          ownsHandle = false,
          routeBadge = resolveStandaloneTunnelRouteLabel(snap),
        )
      }
    }

    File(identityDir).mkdirs()
    val started = tunnelManager.start(
      profile = profile,
      identityDir = identityDir,
      includePortForwards = false,
    ).getOrThrow()

    if (started.peerFingerprint.isNotBlank() && profile.peerCertFingerprint.isBlank()) {
      repository.findById(profile.id)?.let { latest ->
        if (latest.peerCertFingerprint.isBlank()) {
          repository.upsertProfile(latest.copy(peerCertFingerprint = started.peerFingerprint))
        }
      }
    }

    val snap = tunnelManager.getStatus(started.handle)
    val route = resolveStandaloneTunnelRouteLabel(snap).ifBlank {
      when {
        started.activeRoute.startsWith("lan", ignoreCase = true) -> "LAN 直连"
        started.activeRoute.startsWith("overlay", ignoreCase = true) -> "vLAN 直连"
        started.mode.equals("relay", ignoreCase = true) ||
          TunnelClientManager.isRelayRoute(started.activeRoute) -> "中继"
        else -> "P2P 直连"
      }
    }
    return ShareTunnelLease(
      handle = started.handle,
      ownsHandle = true,
      routeBadge = route,
    )
  }

  fun formatTransferError(err: Throwable): String = when (err) {
    is FileTransferUnsupportedException -> err.message ?: "目标设备版本较旧，暂不支持文件传输"
    is FilePermissionDeniedException -> err.hint.ifBlank { err.message ?: "目标设备无文件写入权限" }
    else -> err.message?.takeIf { it.isNotBlank() } ?: "发送文件失败"
  }
}

/**
 * Background foreground service (`dataSync`) executing Direct Share file uploads silently via
 * notification progress + completion toast without keeping a full-screen UI open.
 */
class ShareSendService : Service() {
  private val serviceScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
  private val mainHandler = Handler(Looper.getMainLooper())
  private val queue = Channel<ShareSendRequest>(Channel.UNLIMITED)
  private val queuedCount = AtomicInteger(0)

  private var workerJob: Job? = null
  @Volatile private var activeJob: Job? = null
  @Volatile private var activeHandle: Long = 0L
  @Volatile private var activeTaskId: String = ""
  @Volatile private var cancelRequested: Boolean = false
  @Volatile private var foregroundStarted: Boolean = false
  @Volatile private var lastProgressNotifyAtMs: Long = 0L
  @Volatile private var lastNotifiedPercent: Int = -1

  override fun onBind(intent: Intent?): IBinder? = null

  override fun onCreate() {
    super.onCreate()
    ensureChannels()
    workerJob = serviceScope.launch {
      processQueue()
    }
  }

  override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
    when (intent?.action) {
      ACTION_CANCEL_CURRENT -> {
        if (!foregroundStarted && activeJob == null && queuedCount.get() <= 0) {
          stopSelf()
          return START_NOT_STICKY
        }
        cancelRequested = true
        val handle = activeHandle
        val taskId = activeTaskId
        activeJob?.cancel()
        if (handle > 0L && taskId.isNotBlank()) {
          serviceScope.launch {
            runCatching { TunnelClientManager().fileCancelTransfer(handle, taskId) }
          }
        }
        return START_NOT_STICKY
      }

      ACTION_START_TRANSFER -> {
        val transferId = intent.getStringExtra(EXTRA_TRANSFER_ID)
        val req = ShareTransferHandoffRegistry.take(transferId)
        if (req == null) {
          if (!foregroundStarted && activeJob == null && queuedCount.get() <= 0) {
            ensureForeground(
              buildProgressNotification(
                title = "LDQ远程 快速发送",
                content = "正在准备分享任务...",
                progressPercent = 0,
                indeterminate = true,
                allowCancel = false,
              ),
            )
            stopForegroundCompat()
            stopSelf()
          }
          return START_NOT_STICKY
        }

        val deviceName = ShareDirectShortcutManager.resolveDeviceDisplayName(req.profile)
        val summary = formatFileBatchSummary(req.sources)
        if (!foregroundStarted) {
          ensureForeground(
            buildProgressNotification(
              title = "发送到 $deviceName（$summary）",
              content = "正在准备文件...",
              progressPercent = 0,
              indeterminate = true,
              allowCancel = true,
            ),
          )
        }
        queuedCount.incrementAndGet()
        queue.trySend(req)
        return START_NOT_STICKY
      }

      else -> {
        if (!foregroundStarted && activeJob == null && queuedCount.get() <= 0) {
          ensureForeground(
            buildProgressNotification(
              title = "LDQ远程 快速发送",
              content = "正在清理后台任务...",
              progressPercent = 0,
              indeterminate = true,
              allowCancel = false,
            ),
          )
          stopForegroundCompat()
          stopSelf()
        }
        return START_NOT_STICKY
      }
    }
  }

  override fun onDestroy() {
    workerJob?.cancel()
    activeJob?.cancel()
    while (true) {
      val leftover = queue.tryReceive().getOrNull() ?: break
      leftover.closeSources()
    }
    queue.close()
    ShareTransferHandoffRegistry.clearAll()
    serviceScope.cancel()
    foregroundStarted = false
    super.onDestroy()
  }

  private suspend fun processQueue() {
    for (req in queue) {
      queuedCount.updateAndGet { (it - 1).coerceAtLeast(0) }
      cancelRequested = false
      lastProgressNotifyAtMs = 0L
      lastNotifiedPercent = -1
      val job = serviceScope.launch {
        executeSingleRequest(req)
      }
      activeJob = job
      job.join()
      activeJob = null
      activeHandle = 0L
      activeTaskId = ""

      if (queuedCount.get() <= 0) {
        stopForegroundCompat()
        stopSelf()
        break
      }
    }
  }

  private suspend fun executeSingleRequest(req: ShareSendRequest) {
    val deviceName = ShareDirectShortcutManager.resolveDeviceDisplayName(req.profile)
    val fileSummary = formatFileBatchSummary(req.sources)
    val title = "发送到 $deviceName（$fileSummary）"
    val tunnelManager = TunnelClientManager()
    val repository = ProfileRepository(applicationContext)
    val identityDir = File(applicationContext.filesDir, "ldq-tunnel").apply { mkdirs() }.absolutePath

    var stagedBatchDir: File? = null
    var localHandle = 0L
    var localOwnsHandle = false
    var routeBadge = ""
    var completedBytes = req.sources.sumOf { it.sizeBytes.coerceAtLeast(0L) }

    try {
      notifyProgress(
        title = title,
        content = appendQueueSuffix("正在准备文件..."),
        progressPercent = 0,
        indeterminate = true,
        force = true,
      )
      val (batchDir, stagedPaths) = FileTransferLocalRepository.stagePreparedSharedSources(
        context = applicationContext,
        sources = req.sources,
      )
      stagedBatchDir = batchDir
      if (stagedPaths.isEmpty()) {
        throw IllegalStateException("未检测到可发送的文件")
      }
      val measuredTotal = stagedPaths.sumOf { path -> File(path).length().coerceAtLeast(0L) }
      if (measuredTotal > 0L) {
        completedBytes = measuredTotal
      }

      notifyProgress(
        title = title,
        content = appendQueueSuffix("正在连接 $deviceName..."),
        progressPercent = 0,
        indeterminate = true,
        force = true,
      )

      val lease = RemoteShareTransferHelper.acquireShareTunnel(
        repository = repository,
        tunnelManager = tunnelManager,
        profile = req.profile,
        identityDir = identityDir,
      )
      localHandle = lease.handle
      localOwnsHandle = lease.ownsHandle
      routeBadge = lease.routeBadge
      activeHandle = localHandle

      notifyProgress(
        title = title,
        content = appendQueueSuffix("${routeBadge.ifBlank { "已连接" }} · 正在获取下载目录..."),
        progressPercent = 0,
        indeterminate = true,
        force = true,
      )

      val roots = tunnelManager.fileRoots(localHandle).getOrThrow()
      val downloadsDir = resolveTargetDownloadsDir(roots)
      if (downloadsDir.isBlank()) {
        throw IllegalStateException(
          roots.permissionHint.ifBlank { "无法定位目标设备的下载文件夹" },
        )
      }

      val initialTask = tunnelManager.fileStartUpload(
        handle = localHandle,
        paths = stagedPaths,
        destDir = downloadsDir,
        conflictPolicy = req.conflictPolicy,
        peerName = deviceName,
      ).getOrThrow()
      activeTaskId = initialTask.id

      notifyTaskProgress(title, routeBadge, initialTask, force = true)

      while (serviceScope.isActive) {
        if (cancelRequested) {
          throw CancellationException("用户已取消发送")
        }
        val listRes = tunnelManager.fileListTransfers(localHandle)
        val latestTask = listRes.getOrNull()?.firstOrNull { it.id == initialTask.id }
        if (latestTask != null) {
          notifyTaskProgress(title, routeBadge, latestTask, force = false)
          when {
            latestTask.isCompleted -> {
              if (latestTask.totalBytes > 0L) {
                completedBytes = latestTask.totalBytes
              }
              val sizeText = if (completedBytes > 0L) " · ${formatCompactBytes(completedBytes)}" else ""
              val routeSuffix = routeBadge.takeIf { it.isNotBlank() }?.let { "（$it）" } ?: ""
              postResultNotification(
                title = "已发送至「$deviceName」",
                content = "$fileSummary$sizeText · 已保存到下载文件夹$routeSuffix",
                isError = false,
              )
              showToast("已发送 $fileSummary 到 $deviceName")
              return
            }
            latestTask.isCanceled -> {
              postResultNotification(
                title = "已取消发送到「$deviceName」",
                content = latestTask.error.ifBlank { fileSummary },
                isError = false,
              )
              showToast("已取消发送到 $deviceName")
              return
            }
            latestTask.isFailed -> {
              throw IllegalStateException(latestTask.error.ifBlank { "文件发送失败" })
            }
          }
        } else if (listRes.isFailure) {
          val snap = tunnelManager.getStatus(localHandle)
          if (snap == null || !snap.connected) {
            throw IllegalStateException(
              snap?.error?.takeIf { it.isNotBlank() }
                ?: listRes.exceptionOrNull()?.message
                ?: "与目标设备的连接已断开",
            )
          }
        }
        delay(250L)
      }
    } catch (_: CancellationException) {
      if (localHandle > 0L && activeTaskId.isNotBlank()) {
        runCatching { tunnelManager.fileCancelTransfer(localHandle, activeTaskId) }
      }
      postResultNotification(
        title = "已取消发送到「$deviceName」",
        content = fileSummary,
        isError = false,
      )
      showToast("已取消发送到 $deviceName")
    } catch (err: Throwable) {
      val msg = RemoteShareTransferHelper.formatTransferError(err)
      Log.w(TAG, "Direct share transfer failed for $deviceName: $msg", err)
      postResultNotification(
        title = "发送到「$deviceName」失败",
        content = "$fileSummary · $msg",
        isError = true,
      )
      showToast("发送失败: $msg")
    } finally {
      req.closeSources()
      stagedBatchDir?.let { dir -> runCatching { dir.deleteRecursively() } }
      if (localOwnsHandle && localHandle > 0L) {
        runCatching { tunnelManager.stop(localHandle) }
      }
    }
  }

  private fun notifyTaskProgress(
    title: String,
    routeBadge: String,
    task: FileTransferTaskItem,
    force: Boolean,
  ) {
    val total = task.totalBytes.coerceAtLeast(0L)
    val done = task.transferredBytes.coerceAtLeast(0L)
    val indeterminate = total <= 0L
    val percent = if (total > 0L) ((done * 100L) / total).toInt().coerceIn(0, 100) else 0
    val progressPart = if (total > 0L) {
      "${formatCompactBytes(done)} / ${formatCompactBytes(total)} · $percent%"
    } else if (done > 0L) {
      "已传 ${formatCompactBytes(done)}"
    } else {
      "传输中..."
    }
    val speedPart = if (task.speedBytesPerSec > 0L) {
      " · ${formatCompactBytes(task.speedBytesPerSec)}/s"
    } else {
      ""
    }
    val prefix = if (routeBadge.isNotBlank()) "$routeBadge · " else ""
    val content = appendQueueSuffix("$prefix$progressPart$speedPart")
    notifyProgress(
      title = title,
      content = content,
      progressPercent = percent,
      indeterminate = indeterminate,
      force = force,
    )
  }

  private fun appendQueueSuffix(base: String): String {
    val extra = queuedCount.get()
    return if (extra > 0) "$base（另有 $extra 项排队）" else base
  }

  private fun notifyProgress(
    title: String,
    content: String,
    progressPercent: Int,
    indeterminate: Boolean,
    force: Boolean,
  ) {
    val now = SystemClock.elapsedRealtime()
    val pctDelta = kotlin.math.abs(progressPercent - lastNotifiedPercent)
    if (!force && pctDelta < 2 && (now - lastProgressNotifyAtMs) < PROGRESS_THROTTLE_MS) {
      return
    }
    lastProgressNotifyAtMs = now
    lastNotifiedPercent = progressPercent
    val notif = buildProgressNotification(
      title = title,
      content = content,
      progressPercent = progressPercent,
      indeterminate = indeterminate,
      allowCancel = true,
    )
    ensureForeground(notif)
  }

  private fun ensureForeground(notification: Notification) {
    if (!foregroundStarted) {
      if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
        startForeground(
          FOREGROUND_NOTIF_ID,
          notification,
          ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC,
        )
      } else {
        startForeground(FOREGROUND_NOTIF_ID, notification)
      }
      foregroundStarted = true
    } else {
      val nm = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
      nm.notify(FOREGROUND_NOTIF_ID, notification)
    }
  }

  private fun stopForegroundCompat() {
    if (!foregroundStarted) return
    foregroundStarted = false
    runCatching { stopForeground(STOP_FOREGROUND_REMOVE) }
  }

  private fun ensureChannels() {
    val nm = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
    if (nm.getNotificationChannel(PROGRESS_CHANNEL_ID) == null) {
      nm.createNotificationChannel(
        NotificationChannel(
          PROGRESS_CHANNEL_ID,
          "快捷分享传输进度",
          NotificationManager.IMPORTANCE_LOW,
        ).apply {
          setShowBadge(false)
          description = "通过系统分享菜单直接发送文件时显示后台传输进度"
        },
      )
    }
    if (nm.getNotificationChannel(RESULT_CHANNEL_ID) == null) {
      nm.createNotificationChannel(
        NotificationChannel(
          RESULT_CHANNEL_ID,
          "快捷分享完成提示",
          NotificationManager.IMPORTANCE_DEFAULT,
        ).apply {
          setShowBadge(true)
          setSound(null, null)
          enableVibration(false)
          description = "快捷分享传输完成或失败时给出结果提示"
        },
      )
    }
  }

  private fun buildProgressNotification(
    title: String,
    content: String,
    progressPercent: Int,
    indeterminate: Boolean,
    allowCancel: Boolean,
  ): Notification {
    val openHomePending = PendingIntent.getActivity(
      this,
      1,
      MainActivity.createHomeIntent(this),
      PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
    )
    val builder = NotificationCompat.Builder(this, PROGRESS_CHANNEL_ID)
      .setSmallIcon(R.drawable.ic_stat_ldq_logo)
      .setColor(0xFF0078FF.toInt())
      .setContentTitle(title)
      .setContentText(content)
      .setOngoing(true)
      .setOnlyAlertOnce(true)
      .setSilent(true)
      .setCategory(NotificationCompat.CATEGORY_PROGRESS)
      .setProgress(100, progressPercent.coerceIn(0, 100), indeterminate)
      .setContentIntent(openHomePending)

    if (allowCancel) {
      val cancelPending = PendingIntent.getService(
        this,
        2,
        Intent(this, ShareSendService::class.java).apply { action = ACTION_CANCEL_CURRENT },
        PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
      )
      builder.addAction(0, "取消发送", cancelPending)
    }
    return builder.build()
  }

  private fun postResultNotification(
    title: String,
    content: String,
    isError: Boolean,
  ) {
    val nm = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
    val openHomePending = PendingIntent.getActivity(
      this,
      3,
      MainActivity.createHomeIntent(this),
      PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
    )
    val id = RESULT_NOTIF_BASE_ID + (resultNotifSeq.getAndIncrement() % 32)
    val notif = NotificationCompat.Builder(this, RESULT_CHANNEL_ID)
      .setSmallIcon(R.drawable.ic_stat_ldq_logo)
      .setColor(if (isError) 0xFFDC2626.toInt() else 0xFF16A34A.toInt())
      .setContentTitle(title)
      .setContentText(content)
      .setStyle(NotificationCompat.BigTextStyle().bigText(content))
      .setAutoCancel(true)
      .setSilent(true)
      .setContentIntent(openHomePending)
      .build()
    nm.notify(id, notif)
  }

  private fun showToast(message: String) {
    mainHandler.post {
      Toast.makeText(applicationContext, message, Toast.LENGTH_SHORT).show()
    }
  }

  private fun formatFileBatchSummary(sources: List<PreparedSharedSource>): String = when {
    sources.isEmpty() -> "0 个文件"
    sources.size == 1 -> sources.first().displayName
    else -> "${sources.size} 个文件"
  }

  private fun formatCompactBytes(bytes: Long): String {
    val v = bytes.coerceAtLeast(0L).toDouble()
    return when {
      v >= 1024.0 * 1024.0 * 1024.0 -> String.format("%.2f GB", v / (1024.0 * 1024.0 * 1024.0))
      v >= 1024.0 * 1024.0 -> String.format("%.1f MB", v / (1024.0 * 1024.0))
      v >= 1024.0 -> String.format("%.0f KB", v / 1024.0)
      else -> "${bytes.coerceAtLeast(0L)} B"
    }
  }

  companion object {
    private const val TAG = "ShareSendService"
    private const val PROGRESS_CHANNEL_ID = "ldq_share_send_progress"
    private const val RESULT_CHANNEL_ID = "ldq_share_send_result"
    private const val FOREGROUND_NOTIF_ID = 43051
    private const val RESULT_NOTIF_BASE_ID = 43100
    private const val PROGRESS_THROTTLE_MS = 350L

    private const val ACTION_START_TRANSFER = "com.ldq.rdp.action.SHARE_START_TRANSFER"
    private const val ACTION_CANCEL_CURRENT = "com.ldq.rdp.action.SHARE_CANCEL_CURRENT"
    private const val EXTRA_TRANSFER_ID = "transfer_id"

    private val resultNotifSeq = AtomicInteger(0)

    fun startTransfer(
      context: Context,
      profile: ConnectionProfile,
      sources: List<PreparedSharedSource>,
      conflictPolicy: FileConflictPolicy = FileConflictPolicy.RENAME,
    ): String {
      val appCtx = context.applicationContext
      val transferId = ShareTransferHandoffRegistry.enqueue(
        profile = profile,
        sources = sources,
        conflictPolicy = conflictPolicy,
      )
      val intent = Intent(appCtx, ShareSendService::class.java).apply {
        action = ACTION_START_TRANSFER
        putExtra(EXTRA_TRANSFER_ID, transferId)
      }
      try {
        ContextCompat.startForegroundService(appCtx, intent)
      } catch (t: Throwable) {
        ShareTransferHandoffRegistry.discard(transferId)
        throw t
      }
      return transferId
    }
  }
}
