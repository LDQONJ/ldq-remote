package com.ldq.rdp.ui.session

import android.content.Intent
import android.content.res.Configuration
import android.content.res.Resources
import android.graphics.BitmapFactory
import android.graphics.Color as AndroidColor
import android.net.Uri
import android.os.Bundle
import android.widget.Toast
import androidx.activity.ComponentActivity
import androidx.activity.SystemBarStyle
import androidx.activity.compose.BackHandler
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.displayCutout
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.systemBarsIgnoringVisibility
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.core.content.IntentCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.lifecycleScope
import com.ldq.rdp.data.ProfileRepository
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.FileConflictPolicy
import com.ldq.rdp.model.FileTransferTaskItem
import com.ldq.rdp.model.TransportMode
import com.ldq.rdp.model.normalizeHostOs
import com.ldq.rdp.model.resolveTargetDownloadsDir
import com.ldq.rdp.rdp.RemoteSessionCoordinator
import com.ldq.rdp.tunnel.HostProbeStatus
import com.ldq.rdp.tunnel.TunnelClientManager
import com.ldq.rdp.ui.MainActivity
import com.ldq.rdp.ui.components.DeviceWallpaperThumbnail
import com.ldq.rdp.ui.components.HostOsBadge
import com.ldq.rdp.ui.components.MinimalGlyph
import com.ldq.rdp.ui.components.MinimalTag
import com.ldq.rdp.ui.components.MinimalVectorIcon
import com.ldq.rdp.ui.home.canOpenStandaloneFileTransfer
import com.ldq.rdp.ui.home.formatDeviceListSummary
import com.ldq.rdp.ui.home.resolveStandaloneTunnelRouteLabel
import com.ldq.rdp.ui.theme.AccentOnWhite
import com.ldq.rdp.ui.theme.AccentWhite
import com.ldq.rdp.ui.theme.AppBackground
import com.ldq.rdp.ui.theme.AppThemePreferences
import com.ldq.rdp.ui.theme.HairlineBorder
import com.ldq.rdp.ui.theme.LdqRemoteTheme
import com.ldq.rdp.ui.theme.LocalLdqPalette
import com.ldq.rdp.ui.theme.StatusDanger
import com.ldq.rdp.ui.theme.StatusSuccess
import com.ldq.rdp.ui.theme.StatusWarning
import com.ldq.rdp.ui.theme.SurfaceBase
import com.ldq.rdp.ui.theme.SurfaceElevated
import com.ldq.rdp.ui.theme.SurfaceSubtle
import com.ldq.rdp.ui.theme.TextMuted
import com.ldq.rdp.ui.theme.TextPrimary
import com.ldq.rdp.ui.theme.TextSecondary
import com.ldq.rdp.ui.theme.resolveEffectiveLightTheme
import java.io.File
import java.util.concurrent.atomic.AtomicLong
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

internal enum class ShareSendStage {
  PICK_DEVICE,
  CONNECTING,
  UPLOADING,
  SUCCEEDED,
  FAILED,
  CANCELED,
}

private data class ShareBatchInput(
  val id: Long,
  val uris: List<Uri>,
  val hasTextOnlyFallback: Boolean,
)

/**
 * Receives Android system share intents (`ACTION_SEND` / `ACTION_SEND_MULTIPLE`) and lets the
 * user pick a paired remote device to upload the shared file(s) directly to its Downloads folder.
 */
class ShareSendActivity : ComponentActivity() {
  private var batchSeq = 1L
  private var currentBatch by mutableStateOf(
    ShareBatchInput(
      id = batchSeq,
      uris = emptyList(),
      hasTextOnlyFallback = false,
    ),
  )
  private var directHandoffOnly by mutableStateOf(false)
  private var isTransferBusy by mutableStateOf(false)

  private val activeOwnedHandle = AtomicLong(0L)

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
    if (tryHandleDirectShareHandoff(intent, fromCreate = true)) {
      directHandoffOnly = true
      setContent {
        Box(modifier = Modifier.fillMaxSize())
      }
      return
    }
    applyIncomingIntent(intent)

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
          ShareSendScreen(
            batch = currentBatch,
            activeOwnedHandle = activeOwnedHandle,
            onBusyChanged = { busy -> isTransferBusy = busy },
            onClose = { closeShareWindow() },
            onOpenMainApp = {
              startActivity(MainActivity.createHomeIntent(applicationContext))
              closeShareWindow()
            },
          )
        }
      }
    }
  }

  override fun onNewIntent(intent: Intent) {
    super.onNewIntent(intent)
    setIntent(intent)
    if (tryHandleDirectShareHandoff(intent, fromCreate = false)) {
      return
    }
    if (isTransferBusy) {
      Toast.makeText(this, "当前有文件正在发送，请等待完成或取消后再试", Toast.LENGTH_SHORT).show()
      return
    }
    applyIncomingIntent(intent)
    restoreSystemBars()
  }

  override fun onResume() {
    super.onResume()
    if (!directHandoffOnly) {
      restoreSystemBars()
    }
  }

  override fun onConfigurationChanged(newConfig: Configuration) {
    super.onConfigurationChanged(newConfig)
    if (directHandoffOnly) return
    val isLight = resolveEffectiveLightTheme(
      AppThemePreferences.themeFlow(applicationContext).value,
      newConfig.uiMode,
    )
    restoreSystemBars(isLight)
  }

  override fun onDestroy() {
    stopOwnedTunnelHandleAsync(activeOwnedHandle)
    super.onDestroy()
  }

  private fun tryHandleDirectShareHandoff(incoming: Intent?, fromCreate: Boolean): Boolean {
    val targetProfileId = ShareDirectShortcutManager.extractTargetProfileId(incoming) ?: return false
    val uris = extractSharedFileUris(incoming)
    if (uris.isEmpty()) return false
    val profile = runCatching { ProfileRepository(applicationContext).findById(targetProfileId) }.getOrNull()
    if (
      profile == null ||
      profile.transportMode == TransportMode.DIRECT_TCP ||
      profile.tunnelRoom.isBlank() ||
      profile.tunnelToken.isBlank()
    ) {
      return false
    }

    val deviceName = ShareDirectShortcutManager.resolveDeviceDisplayName(profile)
    lifecycleScope.launch {
      try {
        val sources = withContext(Dispatchers.IO) {
          FileTransferLocalRepository.prepareSharedSourcesForHandoff(applicationContext, uris)
        }
        ShareSendService.startTransfer(
          context = applicationContext,
          profile = profile,
          sources = sources,
        )
        Toast.makeText(applicationContext, "正在发送到「$deviceName」", Toast.LENGTH_SHORT).show()
      } catch (t: Throwable) {
        Toast.makeText(
          applicationContext,
          t.message?.takeIf { it.isNotBlank() } ?: "准备分享文件失败",
          Toast.LENGTH_SHORT,
        ).show()
      } finally {
        if (fromCreate) {
          finishDirectHandoffWithoutAnimation()
        }
      }
    }
    return true
  }

  @Suppress("DEPRECATION")
  private fun finishDirectHandoffWithoutAnimation() {
    finishAndRemoveTask()
    if (android.os.Build.VERSION.SDK_INT >= android.os.Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
      overrideActivityTransition(OVERRIDE_TRANSITION_CLOSE, 0, 0)
    } else {
      overridePendingTransition(0, 0)
    }
  }

  private fun applyIncomingIntent(incoming: Intent?) {
    val uris = extractSharedFileUris(incoming)
    val hasTextFallback = uris.isEmpty() && !incoming?.getCharSequenceExtra(Intent.EXTRA_TEXT).isNullOrBlank()
    batchSeq += 1L
    currentBatch = ShareBatchInput(
      id = batchSeq,
      uris = uris,
      hasTextOnlyFallback = hasTextFallback,
    )
  }

  private fun closeShareWindow() {
    stopOwnedTunnelHandleAsync(activeOwnedHandle)
    finishAndRemoveTask()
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
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun ShareSendScreen(
  batch: ShareBatchInput,
  activeOwnedHandle: AtomicLong,
  onBusyChanged: (Boolean) -> Unit,
  onClose: () -> Unit,
  onOpenMainApp: () -> Unit,
) {
  val context = androidx.compose.ui.platform.LocalContext.current
  val appContext = context.applicationContext
  val repository = remember(appContext) { ProfileRepository(appContext) }
  val tunnelManager = remember { TunnelClientManager() }
  val tunnelIdentityDir = remember(appContext) {
    File(appContext.filesDir, "ldq-tunnel").apply { mkdirs() }.absolutePath
  }
  val coroutineScope = rememberCoroutineScope()

  var profiles by remember { mutableStateOf<List<ConnectionProfile>>(emptyList()) }
  var hostStatuses by remember { mutableStateOf<Map<String, HostProbeStatus>>(emptyMap()) }
  var wallpapers by remember { mutableStateOf<Map<String, ImageBitmap>>(emptyMap()) }
  var probing by remember { mutableStateOf(false) }
  var probeSeq by remember { mutableIntStateOf(0) }

  var previews by remember(batch.id) { mutableStateOf<List<SharedUriPreview>>(emptyList()) }
  var stagedBatchId by remember { mutableStateOf(-1L) }
  var stagedPathsCache by remember { mutableStateOf<List<String>>(emptyList()) }
  var showAllFiles by remember(batch.id) { mutableStateOf(false) }
  var conflictPolicy by remember { mutableStateOf(FileConflictPolicy.RENAME) }

  var stage by remember(batch.id) { mutableStateOf(ShareSendStage.PICK_DEVICE) }
  var selectedProfile by remember(batch.id) { mutableStateOf<ConnectionProfile?>(null) }
  var activeHandle by remember(batch.id) { mutableStateOf(0L) }
  var ownsHandle by remember(batch.id) { mutableStateOf(false) }
  var routeBadge by remember(batch.id) { mutableStateOf("") }
  var destDownloadsDir by remember(batch.id) { mutableStateOf("") }
  var statusDetail by remember(batch.id) { mutableStateOf("") }
  var errorMessage by remember(batch.id) { mutableStateOf<String?>(null) }
  var transferTask by remember(batch.id) { mutableStateOf<FileTransferTaskItem?>(null) }
  var sendJob by remember { mutableStateOf<Job?>(null) }

  val activeSessions by RemoteSessionCoordinator.activeSessions.collectAsStateWithLifecycle()
  val liveSessionIds = remember(activeSessions) {
    activeSessions.map { it.sessionId }.toSet()
  }

  val isBusy = stage == ShareSendStage.CONNECTING || stage == ShareSendStage.UPLOADING
  LaunchedEffect(isBusy) {
    onBusyChanged(isBusy)
  }

  fun releaseCurrentTransferResources(cancelRemoteTask: Boolean) {
    val curTaskId = transferTask?.id.orEmpty()
    val curHandle = activeHandle
    val curOwns = ownsHandle
    sendJob?.cancel()
    sendJob = null
    activeHandle = 0L
    ownsHandle = false
    if (curHandle > 0L && cancelRemoteTask && curTaskId.isNotBlank()) {
      Thread({
        runCatching { tunnelManager.fileCancelTransfer(curHandle, curTaskId) }
        if (curOwns && activeOwnedHandle.compareAndSet(curHandle, 0L)) {
          runCatching { tunnelManager.stop(curHandle) }
        }
      }, "ldq-share-cancel").start()
    } else if (curOwns && curHandle > 0L && activeOwnedHandle.compareAndSet(curHandle, 0L)) {
      stopOwnedTunnelHandleAsync(AtomicLong(curHandle))
    }
  }

  DisposableEffect(batch.id) {
    onDispose {
      sendJob?.cancel()
      sendJob = null
      stopOwnedTunnelHandleAsync(activeOwnedHandle)
    }
  }

  LaunchedEffect(batch.id) {
    stagedBatchId = -1L
    stagedPathsCache = emptyList()
    previews = withContext(Dispatchers.IO) {
      FileTransferLocalRepository.inspectContentUris(context, batch.uris)
    }
  }

  LaunchedEffect(Unit) {
    val (loadedProfiles, loadedStatuses, loadedWallpapers) = withContext(Dispatchers.IO) {
      val list = repository.loadProfiles()
      val fp = repository.readCachedClientFingerprint()
        .ifBlank { tunnelManager.getLocalFingerprint(tunnelIdentityDir).getOrDefault("") }
      val cached = if (fp.isNotBlank()) {
        repository.loadCachedHostStatuses(list.map { it.id }.toSet(), fp)
      } else {
        emptyMap()
      }
      val thumbs = buildMap<String, ImageBitmap> {
        list.forEach { p ->
          val bytes = repository.loadWallpaperBytes(p.id) ?: return@forEach
          decodeShareWallpaperBitmap(bytes)?.let { bmp -> put(p.id, bmp) }
        }
      }
      Triple(list, cached, thumbs)
    }
    profiles = loadedProfiles
    hostStatuses = loadedStatuses
    wallpapers = loadedWallpapers
    probeSeq += 1
  }

  LaunchedEffect(probeSeq) {
    if (probeSeq <= 0) return@LaunchedEffect
    val targets = withContext(Dispatchers.IO) { repository.loadProfiles() }
    profiles = targets
    if (targets.isEmpty()) return@LaunchedEffect
    probing = true
    try {
      val (probed, readyRooms) = withContext(Dispatchers.IO) {
        val map = tunnelManager.probeHosts(targets, tunnelIdentityDir).getOrElse { emptyMap() }
        val ready = tunnelManager.listReadySharedRoomsDetailed()
        map to ready
      }
      if (probed.isNotEmpty() || readyRooms.isNotEmpty()) {
        val validIds = targets.map { it.id }.toSet()
        hostStatuses = TunnelClientManager.mergeReadySharedRoomsIntoStatuses(
          statuses = (hostStatuses + probed).filterKeys { it in validIds },
          profiles = targets,
          readyRooms = readyRooms,
        )
        withContext(Dispatchers.IO) {
          val fp = repository.readCachedClientFingerprint()
            .ifBlank { tunnelManager.getLocalFingerprint(tunnelIdentityDir).getOrDefault("") }
          if (fp.isNotBlank()) {
            repository.saveCachedHostStatuses(hostStatuses, fp)
          }
        }
      }
    } finally {
      probing = false
    }
  }

  fun startSendToProfile(profile: ConnectionProfile) {
    if (batch.uris.isEmpty()) return
    releaseCurrentTransferResources(cancelRemoteTask = false)
    selectedProfile = profile
    routeBadge = ""
    destDownloadsDir = ""
    errorMessage = null
    transferTask = null
    stage = ShareSendStage.CONNECTING
    statusDetail = "正在准备文件并连接目标设备..."

    val job = coroutineScope.launch {
      var localHandle = 0L
      var localOwnsHandle = false
      try {
        val batchSnapshot = batch
        val uris = batchSnapshot.uris
        val reusableStaged = if (
          stagedBatchId == batchSnapshot.id &&
          stagedPathsCache.isNotEmpty() &&
          stagedPathsCache.all { File(it).isFile }
        ) {
          stagedPathsCache
        } else {
          null
        }

        val (stagedPaths, connResult) = coroutineScope {
          val stageDeferred = async(Dispatchers.IO) {
            reusableStaged ?: FileTransferLocalRepository.stageContentUris(context, uris)
          }
          val connectDeferred = async(Dispatchers.IO) {
            RemoteShareTransferHelper.acquireShareTunnel(
              repository = repository,
              tunnelManager = tunnelManager,
              profile = profile,
              identityDir = tunnelIdentityDir,
            )
          }
          val paths = stageDeferred.await()
          val lease = connectDeferred.await()
          paths to lease
        }

        stagedBatchId = batchSnapshot.id
        stagedPathsCache = stagedPaths
        localHandle = connResult.handle
        localOwnsHandle = connResult.ownsHandle
        activeHandle = localHandle
        ownsHandle = localOwnsHandle
        if (localOwnsHandle) {
          activeOwnedHandle.set(localHandle)
        }
        routeBadge = connResult.routeBadge

        statusDetail = "正在获取目标设备下载目录..."
        val roots = withContext(Dispatchers.IO) {
          tunnelManager.fileRoots(localHandle).getOrThrow()
        }
        val downloadsDir = resolveTargetDownloadsDir(roots)
        if (downloadsDir.isBlank()) {
          throw IllegalStateException(
            roots.permissionHint.ifBlank { "无法定位目标设备的下载文件夹" },
          )
        }
        destDownloadsDir = downloadsDir

        statusDetail = "正在开始上传..."
        val peerName = profile.name.ifBlank { profile.tunnelRoom.ifBlank { profile.host } }
        val initialTask = withContext(Dispatchers.IO) {
          tunnelManager.fileStartUpload(
            handle = localHandle,
            paths = stagedPaths,
            destDir = downloadsDir,
            conflictPolicy = conflictPolicy,
            peerName = peerName,
          ).getOrThrow()
        }
        transferTask = initialTask
        stage = ShareSendStage.UPLOADING
        statusDetail = ""

        while (true) {
          val listRes = withContext(Dispatchers.IO) { tunnelManager.fileListTransfers(localHandle) }
          val latestTask = listRes.getOrNull()?.firstOrNull { it.id == initialTask.id }
          if (latestTask != null) {
            transferTask = latestTask
            when {
              latestTask.isCompleted -> {
                stage = ShareSendStage.SUCCEEDED
                break
              }
              latestTask.isCanceled -> {
                stage = ShareSendStage.CANCELED
                errorMessage = latestTask.error.ifBlank { "已取消发送" }
                break
              }
              latestTask.isFailed -> {
                stage = ShareSendStage.FAILED
                errorMessage = latestTask.error.ifBlank { "文件发送失败" }
                break
              }
            }
          } else if (listRes.isFailure) {
            val snap = withContext(Dispatchers.IO) { tunnelManager.getStatus(localHandle) }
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
      } catch (ce: CancellationException) {
        throw ce
      } catch (err: Throwable) {
        errorMessage = RemoteShareTransferHelper.formatTransferError(err)
        stage = ShareSendStage.FAILED
      } finally {
        if (localOwnsHandle && localHandle > 0L && activeOwnedHandle.compareAndSet(localHandle, 0L)) {
          withContext(Dispatchers.IO) { runCatching { tunnelManager.stop(localHandle) } }
        }
        if (activeHandle == localHandle) {
          activeHandle = 0L
          ownsHandle = false
        }
      }
    }
    sendJob = job
  }

  BackHandler {
    when (stage) {
      ShareSendStage.PICK_DEVICE, ShareSendStage.SUCCEEDED -> onClose()
      ShareSendStage.FAILED, ShareSendStage.CANCELED -> {
        stage = ShareSendStage.PICK_DEVICE
        errorMessage = null
      }
      ShareSendStage.CONNECTING, ShareSendStage.UPLOADING -> {
        Toast.makeText(context, "正在发送文件，点击「取消发送」可中止", Toast.LENGTH_SHORT).show()
      }
    }
  }

  val sortedProfiles = remember(profiles, liveSessionIds, hostStatuses) {
    sortProfilesForQuickShare(profiles, liveSessionIds, hostStatuses)
  }

  Box(
    modifier = Modifier
      .fillMaxSize()
      .background(AppBackground)
      .windowInsetsPadding(
        WindowInsets.systemBarsIgnoringVisibility
          .union(WindowInsets.displayCutout)
          .union(WindowInsets.ime),
      ),
    contentAlignment = Alignment.TopCenter,
  ) {
    Column(
      modifier = Modifier
        .fillMaxSize()
        .widthIn(max = 680.dp)
        .padding(horizontal = 18.dp, vertical = 14.dp),
      verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
      // Top header bar
      Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.SpaceBetween,
        verticalAlignment = Alignment.CenterVertically,
      ) {
        Row(
          verticalAlignment = Alignment.CenterVertically,
          horizontalArrangement = Arrangement.spacedBy(10.dp),
          modifier = Modifier.weight(1f),
        ) {
          Surface(
            modifier = Modifier
              .size(34.dp)
              .clip(RoundedCornerShape(10.dp))
              .clickable {
                when (stage) {
                  ShareSendStage.PICK_DEVICE, ShareSendStage.SUCCEEDED -> onClose()
                  ShareSendStage.FAILED, ShareSendStage.CANCELED -> {
                    stage = ShareSendStage.PICK_DEVICE
                    errorMessage = null
                  }
                  ShareSendStage.CONNECTING, ShareSendStage.UPLOADING -> {
                    releaseCurrentTransferResources(cancelRemoteTask = true)
                    onClose()
                  }
                }
              },
            shape = RoundedCornerShape(10.dp),
            color = SurfaceBase,
            border = BorderStroke(1.dp, HairlineBorder),
          ) {
            Box(contentAlignment = Alignment.Center) {
              MinimalVectorIcon(
                glyph = MinimalGlyph.CHEVRON_LEFT,
                tint = TextPrimary,
                modifier = Modifier.size(16.dp),
              )
            }
          }
          Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Text(
              text = if (stage == ShareSendStage.PICK_DEVICE) "发送到远程设备" else "发送至下载文件夹",
              style = MaterialTheme.typography.titleMedium,
              fontWeight = FontWeight.SemiBold,
              color = TextPrimary,
            )
            Text(
              text = "目标位置：对方设备的「下载」文件夹",
              style = MaterialTheme.typography.bodySmall,
              color = TextSecondary,
            )
          }
        }

        if (stage == ShareSendStage.PICK_DEVICE) {
          Surface(
            modifier = Modifier
              .clip(RoundedCornerShape(10.dp))
              .clickable(enabled = !probing) { probeSeq += 1 },
            shape = RoundedCornerShape(10.dp),
            color = SurfaceBase,
            border = BorderStroke(1.dp, HairlineBorder),
          ) {
            Row(
              modifier = Modifier.padding(horizontal = 10.dp, vertical = 7.dp),
              verticalAlignment = Alignment.CenterVertically,
              horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
              if (probing) {
                CircularProgressIndicator(
                  modifier = Modifier.size(13.dp),
                  strokeWidth = 1.8.dp,
                  color = TextPrimary,
                )
              } else {
                MinimalVectorIcon(
                  glyph = MinimalGlyph.REFRESH,
                  tint = TextPrimary,
                  modifier = Modifier.size(14.dp),
                )
              }
              Text(
                text = if (probing) "刷新中" else "刷新状态",
                style = MaterialTheme.typography.labelMedium,
                color = TextPrimary,
              )
            }
          }
        }
      }

      // Shared files summary card
      if (batch.uris.isEmpty()) {
        Surface(
          modifier = Modifier.fillMaxWidth(),
          shape = RoundedCornerShape(14.dp),
          color = SurfaceBase,
          border = BorderStroke(1.dp, HairlineBorder),
        ) {
          Column(
            modifier = Modifier.padding(18.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
          ) {
            Text(
              text = if (batch.hasTextOnlyFallback) {
                "当前分享内容为纯文本，没有文件附件"
              } else {
                "未检测到可发送的文件"
              },
              style = MaterialTheme.typography.titleSmall,
              fontWeight = FontWeight.SemiBold,
              color = TextPrimary,
            )
            Text(
              text = "请在相册、文件管理或其他应用内选择具体文件后再通过「LDQ远程」分享。",
              style = MaterialTheme.typography.bodySmall,
              color = TextSecondary,
            )
            Button(
              onClick = onClose,
              colors = ButtonDefaults.buttonColors(
                containerColor = AccentWhite,
                contentColor = AccentOnWhite,
              ),
              shape = RoundedCornerShape(10.dp),
            ) {
              Text("关闭")
            }
          }
        }
        return@Column
      }

      SharedFilesSummaryCard(
        previews = previews,
        totalUriCount = batch.uris.size,
        showAllFiles = showAllFiles,
        onToggleShowAll = { showAllFiles = !showAllFiles },
        conflictPolicy = conflictPolicy,
        allowChangePolicy = stage == ShareSendStage.PICK_DEVICE,
        onSelectConflictPolicy = { conflictPolicy = it },
      )

      if (stage == ShareSendStage.PICK_DEVICE) {
        if (sortedProfiles.isEmpty()) {
          Surface(
            modifier = Modifier.fillMaxWidth(),
            shape = RoundedCornerShape(14.dp),
            color = SurfaceBase,
            border = BorderStroke(1.dp, HairlineBorder),
          ) {
            Column(
              modifier = Modifier.padding(20.dp),
              verticalArrangement = Arrangement.spacedBy(10.dp),
              horizontalAlignment = Alignment.Start,
            ) {
              Text(
                text = "暂无已配对设备",
                style = MaterialTheme.typography.titleSmall,
                fontWeight = FontWeight.SemiBold,
                color = TextPrimary,
              )
              Text(
                text = "请先在「LDQ远程」主界面添加或配对目标设备，之后即可直接从系统分享菜单快速发送文件。",
                style = MaterialTheme.typography.bodySmall,
                color = TextSecondary,
              )
              Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                Button(
                  onClick = onOpenMainApp,
                  colors = ButtonDefaults.buttonColors(
                    containerColor = AccentWhite,
                    contentColor = AccentOnWhite,
                  ),
                  shape = RoundedCornerShape(10.dp),
                ) {
                  Text("打开 LDQ远程")
                }
                OutlinedButton(
                  onClick = onClose,
                  shape = RoundedCornerShape(10.dp),
                ) {
                  Text("取消")
                }
              }
            }
          }
        } else {
          Text(
            text = "选择接收设备（${sortedProfiles.size} 台）",
            style = MaterialTheme.typography.labelLarge,
            fontWeight = FontWeight.Medium,
            color = TextSecondary,
            modifier = Modifier.padding(horizontal = 2.dp),
          )
          LazyColumn(
            modifier = Modifier
              .fillMaxWidth()
              .weight(1f),
            verticalArrangement = Arrangement.spacedBy(10.dp),
            contentPadding = PaddingValues(bottom = 12.dp),
          ) {
            items(sortedProfiles, key = { it.id }) { profile ->
              val isLive = profile.id in liveSessionIds
              val status = hostStatuses[profile.id]
              QuickShareDeviceCard(
                profile = profile,
                isLiveSession = isLive,
                probeStatus = status,
                wallpaperBitmap = wallpapers[profile.id],
                onClick = { startSendToProfile(profile) },
              )
            }
          }
        }
      } else {
        val target = selectedProfile
        if (target != null) {
          ShareTransferProgressCard(
            profile = target,
            probeStatus = hostStatuses[target.id],
            isLiveSession = target.id in liveSessionIds,
            wallpaperBitmap = wallpapers[target.id],
            stage = stage,
            routeBadge = routeBadge,
            destDownloadsDir = destDownloadsDir,
            statusDetail = statusDetail,
            errorMessage = errorMessage,
            task = transferTask,
            onCancel = {
              releaseCurrentTransferResources(cancelRemoteTask = true)
              errorMessage = "已取消发送"
              stage = ShareSendStage.CANCELED
            },
            onRetry = { startSendToProfile(target) },
            onPickOtherDevice = {
              releaseCurrentTransferResources(cancelRemoteTask = true)
              stage = ShareSendStage.PICK_DEVICE
              errorMessage = null
              transferTask = null
            },
            onDone = onClose,
          )
        }
      }
    }
  }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun SharedFilesSummaryCard(
  previews: List<SharedUriPreview>,
  totalUriCount: Int,
  showAllFiles: Boolean,
  onToggleShowAll: () -> Unit,
  conflictPolicy: FileConflictPolicy,
  allowChangePolicy: Boolean,
  onSelectConflictPolicy: (FileConflictPolicy) -> Unit,
) {
  val totalKnownBytes = remember(previews) { previews.sumOf { it.sizeBytes.coerceAtLeast(0L) } }
  val headline = when {
    previews.size == 1 -> previews.first().displayName
    previews.isNotEmpty() -> "${previews.size} 个文件"
    else -> "$totalUriCount 个文件"
  }
  val subMeta = buildList {
    if (previews.size > 1) add("共 ${previews.size} 项")
    if (totalKnownBytes > 0L) add(formatByteCount(totalKnownBytes))
  }.joinToString(" · ")

  Surface(
    modifier = Modifier.fillMaxWidth(),
    shape = RoundedCornerShape(14.dp),
    color = SurfaceBase,
    border = BorderStroke(1.dp, HairlineBorder),
  ) {
    Column(
      modifier = Modifier.padding(14.dp),
      verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
      Row(
        modifier = Modifier.fillMaxWidth(),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
      ) {
        Surface(
          modifier = Modifier.size(36.dp),
          shape = RoundedCornerShape(10.dp),
          color = SurfaceElevated,
          border = BorderStroke(1.dp, HairlineBorder),
        ) {
          Box(contentAlignment = Alignment.Center) {
            MinimalVectorIcon(
              glyph = MinimalGlyph.NAV_FILES,
              tint = TextPrimary,
              modifier = Modifier.size(18.dp),
            )
          }
        }
        Column(
          modifier = Modifier.weight(1f),
          verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
          Text(
            text = headline,
            style = MaterialTheme.typography.titleSmall,
            fontWeight = FontWeight.SemiBold,
            color = TextPrimary,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
          )
          if (subMeta.isNotBlank()) {
            Text(
              text = subMeta,
              style = MaterialTheme.typography.bodySmall,
              color = TextSecondary,
            )
          }
        }
      }

      if (previews.size > 1) {
        val visibleItems = if (showAllFiles) previews else previews.take(3)
        Column(
          modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(10.dp))
            .background(SurfaceSubtle)
            .padding(horizontal = 10.dp, vertical = 8.dp),
          verticalArrangement = Arrangement.spacedBy(4.dp),
        ) {
          visibleItems.forEach { item ->
            Row(
              modifier = Modifier.fillMaxWidth(),
              horizontalArrangement = Arrangement.SpaceBetween,
              verticalAlignment = Alignment.CenterVertically,
            ) {
              Text(
                text = item.displayName,
                style = MaterialTheme.typography.bodySmall,
                color = TextPrimary,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
              )
              if (item.sizeBytes > 0L) {
                Spacer(modifier = Modifier.width(8.dp))
                Text(
                  text = formatByteCount(item.sizeBytes),
                  style = MaterialTheme.typography.labelSmall,
                  color = TextMuted,
                )
              }
            }
          }
          if (previews.size > 3) {
            Text(
              text = if (showAllFiles) "收起列表" else "展开其余 ${previews.size - 3} 个文件",
              style = MaterialTheme.typography.labelSmall,
              fontWeight = FontWeight.Medium,
              color = LocalLdqPalette.current.controlledAccent,
              modifier = Modifier
                .padding(top = 2.dp)
                .clickable(onClick = onToggleShowAll),
            )
          }
        }
      }

      if (allowChangePolicy) {
        FlowRow(
          modifier = Modifier.fillMaxWidth(),
          verticalArrangement = Arrangement.spacedBy(6.dp, Alignment.CenterVertically),
          horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
          Text(
            text = "同名文件：",
            style = MaterialTheme.typography.labelSmall,
            color = TextMuted,
          )
          FileConflictPolicy.entries.forEach { policy ->
            val selected = conflictPolicy == policy
            Surface(
              modifier = Modifier
                .clip(RoundedCornerShape(8.dp))
                .clickable { onSelectConflictPolicy(policy) },
              shape = RoundedCornerShape(8.dp),
              color = if (selected) AccentWhite else SurfaceElevated,
              border = BorderStroke(1.dp, if (selected) AccentWhite else HairlineBorder),
            ) {
              Text(
                text = policy.label,
                style = MaterialTheme.typography.labelSmall,
                fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Normal,
                color = if (selected) AccentOnWhite else TextSecondary,
                modifier = Modifier.padding(horizontal = 8.dp, vertical = 4.dp),
              )
            }
          }
        }
      }
    }
  }
}

@Composable
private fun QuickShareDeviceCard(
  profile: ConnectionProfile,
  isLiveSession: Boolean,
  probeStatus: HostProbeStatus?,
  wallpaperBitmap: ImageBitmap?,
  onClick: () -> Unit,
) {
  val supportsStandaloneFile = canOpenStandaloneFileTransfer(profile)
  val isProbed = isLiveSession || (probeStatus?.probed == true)
  val isOnline = isLiveSession || (probeStatus?.online == true)
  val isOffline = isProbed && !isOnline
  val controlDenied = !isLiveSession && isOnline && (probeStatus?.controlDenied == true)
  val idleAccessDenied = !isLiveSession && isOnline && (probeStatus?.controlDenied == true || probeStatus?.idleAccessDenied == true)
  val cardHostOs = normalizeHostOs(probeStatus?.hostOs).ifBlank { normalizeHostOs(profile.hostOs) }
  val clickable = supportsStandaloneFile && !controlDenied && !idleAccessDenied

  val palette = LocalLdqPalette.current
  val cardBg = if (isOffline || !supportsStandaloneFile) palette.cardOfflineBg else SurfaceBase
  val cardBorder = when {
    isLiveSession -> StatusSuccess.copy(alpha = 0.55f)
    isOffline || !supportsStandaloneFile -> palette.cardOfflineBorder
    else -> HairlineBorder
  }
  val thumbShape = RoundedCornerShape(
    topStart = 14.dp,
    bottomStart = 14.dp,
    topEnd = 0.dp,
    bottomEnd = 0.dp,
  )
  val summaryLine = if (!supportsStandaloneFile) {
    "IP 直连模式暂不支持直接发送文件"
  } else {
    formatDeviceListSummary(
      profile = profile,
      isOnline = isOnline,
      isOffline = isOffline,
      probeStatus = probeStatus,
    )
  }

  Surface(
    modifier = Modifier
      .fillMaxWidth()
      .clip(RoundedCornerShape(14.dp))
      .clickable(enabled = clickable, onClick = onClick),
    shape = RoundedCornerShape(14.dp),
    color = cardBg,
    border = BorderStroke(1.dp, cardBorder),
  ) {
    Row(
      modifier = Modifier
        .fillMaxWidth()
        .height(72.dp),
      verticalAlignment = Alignment.CenterVertically,
      horizontalArrangement = Arrangement.SpaceBetween,
    ) {
      Row(
        modifier = Modifier
          .weight(1f)
          .fillMaxHeight(),
        verticalAlignment = Alignment.CenterVertically,
      ) {
        val isHeadlessShare = if (probeStatus?.online == true) probeStatus.headless else (profile.hostHeadless || probeStatus?.headless == true)
        DeviceWallpaperThumbnail(
          bitmap = if (isHeadlessShare) null else wallpaperBitmap,
          isOnline = isOnline,
          isProbed = isProbed,
          modifier = Modifier
            .width(116.dp)
            .fillMaxHeight()
            .aspectRatio(16f / 9f),
          shape = thumbShape,
          showBorder = false,
          isHeadless = isHeadlessShare,
        )
        Column(
          modifier = Modifier
            .weight(1f)
            .padding(start = 12.dp, end = 8.dp),
          verticalArrangement = Arrangement.spacedBy(5.dp),
        ) {
          Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
          ) {
            Text(
              text = resolveDeviceDisplayTitle(profile, cardHostOs),
              style = MaterialTheme.typography.titleSmall,
              fontWeight = FontWeight.SemiBold,
              color = if (clickable) TextPrimary else TextSecondary.copy(alpha = 0.72f),
              maxLines = 1,
              overflow = TextOverflow.Ellipsis,
              modifier = Modifier.weight(1f, fill = false),
            )
            if (isLiveSession) {
              MinimalTag(
                text = "已连接",
                textColor = StatusSuccess,
                tinted = true,
              )
            } else if (controlDenied) {
              MinimalTag(
                text = "未允许控制",
                textColor = StatusWarning,
                tinted = true,
              )
            } else if (idleAccessDenied) {
              MinimalTag(
                text = "需先远控",
                textColor = StatusWarning,
                tinted = true,
              )
            }
          }
          Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(5.dp),
          ) {
            HostOsBadge(
              hostOs = cardHostOs,
              online = isOnline || !isOffline,
              modifier = Modifier.size(15.dp),
            )
            Text(
              text = summaryLine,
              style = MaterialTheme.typography.bodySmall,
              color = if (clickable && !isOffline) TextSecondary else TextMuted,
              maxLines = 1,
              overflow = TextOverflow.Ellipsis,
            )
          }
        }
      }

      if (clickable) {
        Surface(
          modifier = Modifier.padding(end = 12.dp),
          shape = RoundedCornerShape(9.dp),
          color = if (isOnline) AccentWhite else SurfaceElevated,
          border = BorderStroke(1.dp, if (isOnline) AccentWhite else HairlineBorder),
        ) {
          Text(
            text = "发送",
            style = MaterialTheme.typography.labelMedium,
            fontWeight = FontWeight.SemiBold,
            color = if (isOnline) AccentOnWhite else TextPrimary,
            modifier = Modifier.padding(horizontal = 12.dp, vertical = 6.dp),
          )
        }
      }
    }
  }
}

@Composable
private fun ShareTransferProgressCard(
  profile: ConnectionProfile,
  probeStatus: HostProbeStatus?,
  isLiveSession: Boolean,
  wallpaperBitmap: ImageBitmap?,
  stage: ShareSendStage,
  routeBadge: String,
  destDownloadsDir: String,
  statusDetail: String,
  errorMessage: String?,
  task: FileTransferTaskItem?,
  onCancel: () -> Unit,
  onRetry: () -> Unit,
  onPickOtherDevice: () -> Unit,
  onDone: () -> Unit,
) {
  val palette = LocalLdqPalette.current
  val hostOs = normalizeHostOs(probeStatus?.hostOs).ifBlank { normalizeHostOs(profile.hostOs) }
  val title = resolveDeviceDisplayTitle(profile, hostOs)
  val totalBytes = task?.totalBytes ?: 0L
  val doneBytes = task?.transferredBytes ?: 0L
  val progress = when {
    stage == ShareSendStage.SUCCEEDED -> 1f
    totalBytes > 0L -> (doneBytes.toFloat() / totalBytes.toFloat()).coerceIn(0f, 1f)
    else -> 0f
  }
  val pct = (progress * 100f).toInt().coerceIn(0, 100)

  Surface(
    modifier = Modifier.fillMaxWidth(),
    shape = RoundedCornerShape(16.dp),
    color = SurfaceBase,
    border = BorderStroke(
      1.dp,
      when (stage) {
        ShareSendStage.SUCCEEDED -> StatusSuccess.copy(alpha = 0.55f)
        ShareSendStage.FAILED -> StatusDanger.copy(alpha = 0.55f)
        ShareSendStage.CANCELED -> StatusWarning.copy(alpha = 0.55f)
        else -> HairlineBorder
      },
    ),
  ) {
    Column(
      modifier = Modifier.padding(16.dp),
      verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
      Row(
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
      ) {
        val isHeadlessProgress = if (probeStatus?.online == true) probeStatus.headless else (profile.hostHeadless || probeStatus?.headless == true)
        DeviceWallpaperThumbnail(
          bitmap = if (isHeadlessProgress) null else wallpaperBitmap,
          isOnline = true,
          isProbed = true,
          modifier = Modifier
            .width(72.dp)
            .height(42.dp),
          shape = RoundedCornerShape(8.dp),
          showBorder = true,
          isHeadless = isHeadlessProgress,
        )
        Column(
          modifier = Modifier.weight(1f),
          verticalArrangement = Arrangement.spacedBy(3.dp),
        ) {
          Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
          ) {
            HostOsBadge(hostOs = hostOs, online = true, modifier = Modifier.size(16.dp))
            Text(
              text = title,
              style = MaterialTheme.typography.titleMedium,
              fontWeight = FontWeight.SemiBold,
              color = TextPrimary,
              maxLines = 1,
              overflow = TextOverflow.Ellipsis,
              modifier = Modifier.weight(1f, fill = false),
            )
            if (routeBadge.isNotBlank()) {
              MinimalTag(
                text = routeBadge,
                textColor = if (isLiveSession) StatusSuccess else palette.controlledAccent,
                tinted = true,
              )
            }
          }
          if (destDownloadsDir.isNotBlank()) {
            Text(
              text = "保存目录：$destDownloadsDir",
              style = MaterialTheme.typography.bodySmall,
              color = TextSecondary,
              maxLines = 2,
              overflow = TextOverflow.Ellipsis,
            )
          }
        }
      }

      when (stage) {
        ShareSendStage.CONNECTING -> {
          Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(10.dp),
          ) {
            CircularProgressIndicator(
              modifier = Modifier.size(18.dp),
              strokeWidth = 2.dp,
              color = TextPrimary,
            )
            Text(
              text = statusDetail.ifBlank { "正在建立传输通道..." },
              style = MaterialTheme.typography.bodyMedium,
              color = TextPrimary,
            )
          }
          LinearProgressIndicator(
            modifier = Modifier
              .fillMaxWidth()
              .height(6.dp)
              .clip(RoundedCornerShape(3.dp)),
          )
        }

        ShareSendStage.UPLOADING -> {
          val statsLine = buildString {
            val totalFiles = task?.totalFiles ?: 0
            val doneFiles = task?.doneFiles ?: 0
            if (totalFiles > 0) {
              append("$doneFiles/$totalFiles 个文件 · ")
            }
            append("$pct%")
            if (totalBytes > 0L) {
              append(" · ${formatByteCount(doneBytes)} / ${formatByteCount(totalBytes)}")
            }
            val speed = task?.speedBytesPerSec ?: 0L
            if (speed > 0L) {
              append(" · ${formatByteCount(speed)}/s")
            }
          }
          Text(
            text = statsLine,
            style = MaterialTheme.typography.bodyMedium,
            fontWeight = FontWeight.Medium,
            color = TextPrimary,
          )
          if (totalBytes > 0L) {
            LinearProgressIndicator(
              progress = { progress },
              modifier = Modifier
                .fillMaxWidth()
                .height(6.dp)
                .clip(RoundedCornerShape(3.dp)),
            )
          } else {
            LinearProgressIndicator(
              modifier = Modifier
                .fillMaxWidth()
                .height(6.dp)
                .clip(RoundedCornerShape(3.dp)),
            )
          }
          val curFile = task?.currentFile.orEmpty()
          if (curFile.isNotBlank()) {
            Text(
              text = "正在上传：$curFile",
              style = MaterialTheme.typography.bodySmall,
              color = TextSecondary,
              maxLines = 1,
              overflow = TextOverflow.Ellipsis,
            )
          }
        }

        ShareSendStage.SUCCEEDED -> {
          val count = task?.doneFiles?.takeIf { it > 0 } ?: task?.totalFiles ?: 0
          val bytesText = if (totalBytes > 0L) formatByteCount(totalBytes) else ""
          val summary = buildList {
            if (count > 0) add("共 $count 个文件")
            if (bytesText.isNotBlank()) add(bytesText)
          }.joinToString(" · ")
          Surface(
            modifier = Modifier.fillMaxWidth(),
            shape = RoundedCornerShape(10.dp),
            color = StatusSuccess.copy(alpha = 0.12f),
          ) {
            Column(
              modifier = Modifier.padding(12.dp),
              verticalArrangement = Arrangement.spacedBy(3.dp),
            ) {
              Text(
                text = "发送完成",
                style = MaterialTheme.typography.titleSmall,
                fontWeight = FontWeight.SemiBold,
                color = StatusSuccess,
              )
              Text(
                text = if (summary.isNotBlank()) {
                  "已发送（$summary）至目标设备下载文件夹"
                } else {
                  "文件已发送至目标设备下载文件夹"
                },
                style = MaterialTheme.typography.bodySmall,
                color = TextPrimary,
              )
            }
          }
        }

        ShareSendStage.FAILED, ShareSendStage.CANCELED -> {
          val accent = if (stage == ShareSendStage.FAILED) StatusDanger else StatusWarning
          Surface(
            modifier = Modifier.fillMaxWidth(),
            shape = RoundedCornerShape(10.dp),
            color = accent.copy(alpha = 0.12f),
          ) {
            Column(
              modifier = Modifier.padding(12.dp),
              verticalArrangement = Arrangement.spacedBy(3.dp),
            ) {
              Text(
                text = if (stage == ShareSendStage.FAILED) "发送失败" else "已取消发送",
                style = MaterialTheme.typography.titleSmall,
                fontWeight = FontWeight.SemiBold,
                color = accent,
              )
              if (!errorMessage.isNullOrBlank()) {
                Text(
                  text = errorMessage,
                  style = MaterialTheme.typography.bodySmall,
                  color = TextPrimary,
                )
              }
            }
          }
        }

        ShareSendStage.PICK_DEVICE -> Unit
      }

      Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(10.dp, Alignment.End),
        verticalAlignment = Alignment.CenterVertically,
      ) {
        when (stage) {
          ShareSendStage.CONNECTING, ShareSendStage.UPLOADING -> {
            OutlinedButton(
              onClick = onPickOtherDevice,
              shape = RoundedCornerShape(10.dp),
            ) {
              Text("更换设备")
            }
            Button(
              onClick = onCancel,
              colors = ButtonDefaults.buttonColors(
                containerColor = StatusDanger,
                contentColor = AccentOnWhite,
              ),
              shape = RoundedCornerShape(10.dp),
            ) {
              Text("取消发送")
            }
          }

          ShareSendStage.SUCCEEDED -> {
            OutlinedButton(
              onClick = onPickOtherDevice,
              shape = RoundedCornerShape(10.dp),
            ) {
              Text("选择其他设备")
            }
            Button(
              onClick = onDone,
              colors = ButtonDefaults.buttonColors(
                containerColor = AccentWhite,
                contentColor = AccentOnWhite,
              ),
              shape = RoundedCornerShape(10.dp),
            ) {
              Text("完成")
            }
          }

          ShareSendStage.FAILED, ShareSendStage.CANCELED -> {
            TextButton(onClick = onDone) {
              Text("关闭")
            }
            OutlinedButton(
              onClick = onPickOtherDevice,
              shape = RoundedCornerShape(10.dp),
            ) {
              Text("更换设备")
            }
            Button(
              onClick = onRetry,
              colors = ButtonDefaults.buttonColors(
                containerColor = AccentWhite,
                contentColor = AccentOnWhite,
              ),
              shape = RoundedCornerShape(10.dp),
            ) {
              Text("重试")
            }
          }

          ShareSendStage.PICK_DEVICE -> Unit
        }
      }
    }
  }
}

private fun resolveDeviceDisplayTitle(profile: ConnectionProfile, cardHostOs: String): String =
  ShareDirectShortcutManager.resolveDeviceDisplayName(profile, cardHostOs)

private fun decodeShareWallpaperBitmap(bytes: ByteArray?): ImageBitmap? {
  if (bytes == null || bytes.isEmpty()) return null
  return runCatching {
    BitmapFactory.decodeByteArray(bytes, 0, bytes.size)?.asImageBitmap()
  }.getOrNull()
}

private fun stopOwnedTunnelHandleAsync(handleRef: AtomicLong) {
  val handle = handleRef.getAndSet(0L)
  if (handle <= 0L) return
  Thread({
    runCatching { TunnelClientManager().stop(handle) }
  }, "ldq-share-tunnel-stop").start()
}

internal fun extractSharedFileUris(intent: Intent?): List<Uri> {
  if (intent == null) return emptyList()
  val action = intent.action
  if (action != Intent.ACTION_SEND && action != Intent.ACTION_SEND_MULTIPLE) {
    return emptyList()
  }
  val streamUris = ArrayList<Uri?>()
  if (action == Intent.ACTION_SEND) {
    streamUris.add(IntentCompat.getParcelableExtra(intent, Intent.EXTRA_STREAM, Uri::class.java))
  } else {
    IntentCompat.getParcelableArrayListExtra(intent, Intent.EXTRA_STREAM, Uri::class.java)
      ?.let { streamUris.addAll(it) }
  }
  val clipUris = ArrayList<Uri?>()
  val clip = intent.clipData
  if (clip != null) {
    for (i in 0 until clip.itemCount) {
      clipUris.add(clip.getItemAt(i)?.uri)
    }
  }
  return mergeSharedUris(streamUris, clipUris)
}

internal fun mergeSharedUris(
  streamUris: List<Uri?>,
  clipUris: List<Uri?>,
): List<Uri> {
  val out = LinkedHashSet<Uri>()
  streamUris.forEach { uri -> if (uri != null && uri != Uri.EMPTY) out.add(uri) }
  clipUris.forEach { uri -> if (uri != null && uri != Uri.EMPTY) out.add(uri) }
  return out.toList()
}

internal fun sortProfilesForQuickShare(
  profiles: List<ConnectionProfile>,
  liveSessionIds: Set<String>,
  hostStatuses: Map<String, HostProbeStatus>,
): List<ConnectionProfile> =
  profiles.withIndex()
    .sortedWith(
      compareBy<IndexedValue<ConnectionProfile>>(
        { (_, profile) ->
          val supports = profile.transportMode != TransportMode.DIRECT_TCP
          val isLive = profile.id in liveSessionIds
          val status = hostStatuses[profile.id]
          val isOnline = isLive || (status?.online == true)
          val isProbed = isLive || (status?.probed == true)
          val controlDenied = !isLive && isOnline && (status?.controlDenied == true)
          val idleAccessDenied = !isLive && isOnline && (status?.controlDenied == true || status?.idleAccessDenied == true)
          when {
            !supports -> 5
            isLive -> 0
            isOnline && !controlDenied && !idleAccessDenied -> 1
            isOnline -> 2
            !isProbed -> 3
            else -> 4
          }
        },
        { it.index },
      ),
    )
    .map { it.value }
