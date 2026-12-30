package com.ldq.rdp.ui.home

import android.content.Context
import android.content.Intent
import android.net.Uri
import android.provider.Settings
import androidx.activity.compose.BackHandler
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectVerticalDragGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.layout.positionInParent
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.zIndex
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.ldq.rdp.BuildConfig
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.RelayPoolEntry
import com.ldq.rdp.model.buildRelayPoolDisplayItems
import com.ldq.rdp.model.isRelayPoolDisplayItemSelected
import com.ldq.rdp.model.toggleRelayPoolDisplayItem
import com.ldq.rdp.update.AndroidUpdateInfo
import com.ldq.rdp.update.DEFAULT_RELEASE_REPO_URL
import com.ldq.rdp.ui.components.MinimalGlyph
import com.ldq.rdp.ui.components.MinimalSwitchRow
import com.ldq.rdp.ui.components.MinimalTag
import com.ldq.rdp.ui.components.MinimalVectorIcon
import com.ldq.rdp.ui.components.ReleaseNotesMarkdown
import com.ldq.rdp.ui.components.SegmentedControl
import com.ldq.rdp.ui.components.StatusDot
import com.ldq.rdp.ui.components.minimalTextFieldColors
import com.ldq.rdp.ui.theme.AccentOnWhite
import com.ldq.rdp.ui.theme.AccentWhite
import com.ldq.rdp.ui.theme.AppBackground
import com.ldq.rdp.ui.theme.AppThemeMode
import com.ldq.rdp.ui.theme.AppThemePreferences
import com.ldq.rdp.ui.theme.BorderStrong
import com.ldq.rdp.ui.theme.HairlineBorder
import com.ldq.rdp.ui.theme.StatusDanger
import com.ldq.rdp.ui.theme.StatusSuccess
import com.ldq.rdp.ui.theme.StatusWarning
import com.ldq.rdp.ui.theme.SurfaceBase
import com.ldq.rdp.ui.theme.SurfaceElevated
import com.ldq.rdp.ui.theme.TextMuted
import com.ldq.rdp.ui.theme.TextPrimary
import com.ldq.rdp.ui.theme.TextSecondary
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun RelayPoolChipSelector(
  title: String,
  subtitle: String? = null,
  pool: List<RelayPoolEntry>,
  selectedIds: List<String>,
  onSelectionChange: (List<String>) -> Unit,
  onManagePool: (() -> Unit)? = null,
  emptyHint: String = "暂无全局中转节点，请先前往「设置」添加",
  modifier: Modifier = Modifier,
) {
  Column(modifier = modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
    Row(
      modifier = Modifier.fillMaxWidth(),
      horizontalArrangement = Arrangement.SpaceBetween,
      verticalAlignment = Alignment.CenterVertically,
    ) {
      Column(modifier = Modifier.weight(1f).padding(end = 8.dp)) {
        Text(
          text = title,
          style = MaterialTheme.typography.labelLarge,
          color = TextSecondary,
        )
        if (!subtitle.isNullOrBlank()) {
          Text(
            text = subtitle,
            style = MaterialTheme.typography.bodySmall,
            color = TextMuted,
          )
        }
      }
      if (onManagePool != null) {
        TextButton(
          onClick = onManagePool,
          contentPadding = PaddingValues(horizontal = 6.dp, vertical = 0.dp),
        ) {
          Text(
            text = "管理中转节点",
            style = MaterialTheme.typography.labelMedium,
            color = TextSecondary,
            maxLines = 1,
            softWrap = false,
          )
        }
      }
    }

    val displayItems = buildRelayPoolDisplayItems(pool)
    if (displayItems.isEmpty()) {
      Surface(
        modifier = Modifier
          .fillMaxWidth()
          .let { base -> if (onManagePool != null) base.clickable(onClick = onManagePool) else base },
        shape = RoundedCornerShape(9.dp),
        color = SurfaceElevated,
        border = BorderStroke(1.dp, HairlineBorder),
      ) {
        Text(
          text = emptyHint,
          style = MaterialTheme.typography.bodySmall,
          color = TextMuted,
          modifier = Modifier.padding(horizontal = 12.dp, vertical = 10.dp),
        )
      }
    } else {
      FlowRow(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
      ) {
        displayItems.forEach { item ->
          val selected = isRelayPoolDisplayItemSelected(item, selectedIds)
          Surface(
            modifier = Modifier
              .clip(RoundedCornerShape(9.dp))
              .clickable { onSelectionChange(toggleRelayPoolDisplayItem(item, selectedIds)) },
            shape = RoundedCornerShape(9.dp),
            color = if (selected) SurfaceElevated else SurfaceBase,
            border = BorderStroke(1.dp, if (selected) AccentWhite.copy(alpha = 0.65f) else HairlineBorder),
          ) {
            Row(
              modifier = Modifier.padding(horizontal = 10.dp, vertical = 7.dp),
              verticalAlignment = Alignment.CenterVertically,
              horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
              Text(
                text = if (selected) "✓" else "+",
                style = MaterialTheme.typography.labelMedium,
                fontWeight = FontWeight.Bold,
                color = if (selected) StatusSuccess else TextMuted,
              )
              Text(
                text = item.name,
                style = MaterialTheme.typography.labelMedium,
                fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Normal,
                color = if (selected) TextPrimary else TextSecondary,
                maxLines = 1,
                softWrap = false,
                overflow = TextOverflow.Ellipsis,
              )
            }
          }
        }
      }
    }
  }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun SettingsScreen(
  relayPool: List<RelayPoolEntry>,
  profiles: List<ConnectionProfile>,
  accessibilityEnabled: Boolean,
  multiControlEnabled: Boolean,
  overlayEnabled: Boolean,
  startWithAddRelayDraft: Boolean = false,
  updateInfo: AndroidUpdateInfo? = null,
  updateChecking: Boolean = false,
  updateDownloading: Boolean = false,
  updateProgressPct: Int = 0,
  updateDownloadedBytes: Long = 0L,
  updateTotalBytes: Long = 0L,
  updateError: String? = null,
  hasDownloadedApk: Boolean = false,
  canInstallPackages: Boolean = true,
  updateMirrorPrefix: String = "",
  freeP2PSyncing: Boolean = false,
  freeP2PSyncStatus: String? = null,
  freeP2PSyncIsError: Boolean = false,
  onSyncFreeP2PNodes: () -> Unit = {},
  onDismissFreeP2PSyncStatus: () -> Unit = {},
  onCheckUpdate: () -> Unit = {},
  onDownloadOrInstallUpdate: () -> Unit = {},
  onOpenInstallPermissionSettings: () -> Unit = {},
  onSaveUpdateMirror: (String) -> Result<String> = { Result.success(it) },
  onSavePoolEntry: (RelayPoolEntry) -> Result<Unit>,
  onDeletePoolEntry: (String) -> Result<Unit>,
  onReorderPoolEntries: (List<String>) -> Result<Unit> = { Result.success(Unit) },
  onOpenAccessibilitySettings: () -> Unit,
  onOpenAppDetailsSettings: (() -> Unit)? = null,
  onOpenOverlaySettings: () -> Unit,
  onManualAddHost: () -> Unit,
  overlayDiscoveryEnabled: Boolean = true,
  onToggleOverlayDiscovery: (Boolean) -> Unit = {},
  meteredMode: String = "auto",
  onChangeMeteredMode: (String) -> Unit = {},
  scrollToHostOnOpen: Boolean = false,
  onConsumeScrollToHost: () -> Unit = {},
  onBack: () -> Unit,
) {
  BackHandler(onBack = onBack)
  val context = LocalContext.current
  val currentThemeMode by AppThemePreferences.themeFlow(context).collectAsStateWithLifecycle()
  val textFieldColors = minimalTextFieldColors()
  val scrollState = rememberScrollState()
  val coroutineScope = rememberCoroutineScope()
  var relayPoolTopY by remember { mutableIntStateOf(0) }

  var draftVisible by remember(startWithAddRelayDraft) { mutableStateOf(startWithAddRelayDraft) }
  var editingEntryId by remember { mutableStateOf("") }
  var draftName by remember { mutableStateOf("") }
  var draftAddr by remember { mutableStateOf("") }
  var draftToken by remember { mutableStateOf("") }
  var poolError by remember { mutableStateOf<String?>(null) }
  var poolListError by remember { mutableStateOf<String?>(null) }
  var pendingDeleteId by remember { mutableStateOf("") }
  var mirrorDraft by remember(updateMirrorPrefix) { mutableStateOf(updateMirrorPrefix) }
  var mirrorStatusMsg by remember { mutableStateOf<String?>(null) }
  var mirrorIsError by remember { mutableStateOf(false) }
  var showCustomMirror by remember { mutableStateOf(false) }

  LaunchedEffect(scrollToHostOnOpen) {
    if (scrollToHostOnOpen) {
      scrollState.animateScrollTo(0)
      onConsumeScrollToHost()
    }
  }
  LaunchedEffect(startWithAddRelayDraft, relayPoolTopY) {
    if (startWithAddRelayDraft && relayPoolTopY > 0) {
      scrollState.animateScrollTo(relayPoolTopY)
    }
  }

  fun resetDraft() {
    draftVisible = false
    editingEntryId = ""
    draftName = ""
    draftAddr = ""
    draftToken = ""
    poolError = null
  }

  BoxWithConstraints(
    modifier = Modifier
      .fillMaxSize()
      .background(AppBackground)
      .safeDrawingPadding(),
    contentAlignment = Alignment.TopCenter,
  ) {
    val compactLayout = maxWidth < 540.dp
    Column(
      modifier = Modifier
        .fillMaxSize()
        .widthIn(max = 1040.dp)
        .padding(
          horizontal = if (compactLayout) 18.dp else 24.dp,
          vertical = if (compactLayout) 16.dp else 20.dp,
        ),
      verticalArrangement = Arrangement.spacedBy(14.dp),
    ) {
      Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(10.dp),
        verticalAlignment = Alignment.CenterVertically,
      ) {
        OutlinedButton(
          onClick = onBack,
          modifier = Modifier.height(36.dp),
          shape = RoundedCornerShape(9.dp),
          border = BorderStroke(1.dp, HairlineBorder),
          contentPadding = PaddingValues(horizontal = 10.dp, vertical = 0.dp),
        ) {
          Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(4.dp),
          ) {
            MinimalVectorIcon(
              glyph = MinimalGlyph.CHEVRON_LEFT,
              tint = TextSecondary,
              modifier = Modifier.size(15.dp),
            )
            Text(
              text = "返回",
              style = MaterialTheme.typography.labelLarge,
              color = TextSecondary,
              maxLines = 1,
              softWrap = false,
            )
          }
        }
        Text(
          text = "设置",
          style = MaterialTheme.typography.headlineSmall,
          fontWeight = FontWeight.SemiBold,
          color = TextPrimary,
        )
      }

      Column(
        modifier = Modifier
          .fillMaxWidth()
          .weight(1f)
          .verticalScroll(scrollState),
        verticalArrangement = Arrangement.spacedBy(14.dp),
      ) {
        val launchAppDetails: () -> Unit = onOpenAppDetailsSettings ?: {
          runCatching {
            context.startActivity(
              Intent(
                Settings.ACTION_APPLICATION_DETAILS_SETTINGS,
                Uri.parse("package:${context.packageName}"),
              )
            )
          }.onFailure { onOpenAccessibilitySettings() }
          Unit
        }

        // Section 0: Embedded Android Host Control & System Permissions
        AndroidHostManagementSections(
          relayPool = relayPool,
          compactLayout = compactLayout,
          multiControlEnabled = multiControlEnabled,
          onManageRelayPool = {
            draftVisible = true
            if (relayPoolTopY > 0) {
              coroutineScope.launch {
                scrollState.animateScrollTo(relayPoolTopY)
              }
            }
          },
          onOpenAccessibilitySettings = onOpenAccessibilitySettings,
          onOpenAppDetailsSettings = launchAppDetails,
          onOpenOverlaySettings = onOpenOverlaySettings,
        )

        // Section 1: Appearance & Theme
        Surface(
          modifier = Modifier.fillMaxWidth(),
          shape = RoundedCornerShape(14.dp),
          color = SurfaceBase,
          border = BorderStroke(1.dp, HairlineBorder),
        ) {
          Column(
            modifier = Modifier.padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
          ) {
            Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
              Text(
                text = "外观与主题",
                style = MaterialTheme.typography.titleSmall,
                fontWeight = FontWeight.SemiBold,
                color = TextPrimary,
              )
              Text(
                text = "切换应用的浅色 / 深色界面，或自动跟随系统深浅色模式",
                style = MaterialTheme.typography.bodySmall,
                color = TextMuted,
              )
            }
            val themeModes = AppThemeMode.entries
            val selectedThemeIndex = themeModes.indexOf(currentThemeMode).coerceAtLeast(0)
            SegmentedControl(
              options = themeModes.map { it.displayLabel },
              selectedIndex = selectedThemeIndex,
              onSelect = { idx ->
                val target = themeModes.getOrElse(idx) { AppThemeMode.DARK }
                AppThemePreferences.setThemeMode(context, target)
              },
            )
          }
        }

        // Section 1: Global Named Relay Pool
        Surface(
          modifier = Modifier
            .fillMaxWidth()
            .onGloballyPositioned { coords ->
              relayPoolTopY = coords.positionInParent().y.toInt()
            },
          shape = RoundedCornerShape(14.dp),
          color = SurfaceBase,
          border = BorderStroke(1.dp, HairlineBorder),
        ) {
          Column(
            modifier = Modifier.padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
          ) {
            Column(
              modifier = Modifier.fillMaxWidth(),
              verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
              Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                Text(
                  text = "中转服务器列表",
                  style = MaterialTheme.typography.titleSmall,
                  fontWeight = FontWeight.SemiBold,
                  color = TextPrimary,
                )
                Text(
                  text = "统一配置中转服务器信息；可在本机被控、设备编辑与配对码配对中勾选使用",
                  style = MaterialTheme.typography.bodySmall,
                  color = TextMuted,
                )
              }
              val hasFreeP2PNodes = relayPool.any { it.presetKey.trim().isNotEmpty() }
              Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically,
              ) {
                if (!hasFreeP2PNodes) {
                  OutlinedButton(
                    onClick = onSyncFreeP2PNodes,
                    enabled = !freeP2PSyncing,
                    modifier = Modifier.weight(1f).height(36.dp),
                    shape = RoundedCornerShape(9.dp),
                    border = BorderStroke(1.dp, BorderStrong),
                    contentPadding = PaddingValues(horizontal = 12.dp, vertical = 0.dp),
                  ) {
                    Text(
                      text = if (freeP2PSyncing) "添加中..." else "添加LDQ免费P2P节点",
                      style = MaterialTheme.typography.labelMedium,
                      color = TextPrimary,
                      maxLines = 1,
                      overflow = TextOverflow.Ellipsis,
                    )
                  }
                } else {
                  Spacer(modifier = Modifier.weight(1f))
                }
                OutlinedButton(
                  onClick = {
                    pendingDeleteId = ""
                    editingEntryId = ""
                    draftName = ""
                    draftAddr = ""
                    draftToken = ""
                    poolError = null
                    poolListError = null
                    draftVisible = true
                  },
                  modifier = Modifier.widthIn(min = 84.dp).height(36.dp),
                  shape = RoundedCornerShape(9.dp),
                  border = BorderStroke(1.dp, BorderStrong),
                  contentPadding = PaddingValues(horizontal = 14.dp, vertical = 0.dp),
                ) {
                  Text(
                    text = "+ 添加",
                    style = MaterialTheme.typography.labelMedium,
                    color = TextPrimary,
                    maxLines = 1,
                    softWrap = false,
                  )
                }
              }
              AnimatedVisibility(
                visible = !freeP2PSyncStatus.isNullOrBlank(),
                enter = fadeIn() + expandVertically(),
                exit = fadeOut() + shrinkVertically(),
              ) {
                val statusColor = if (freeP2PSyncIsError) StatusDanger else StatusSuccess
                Surface(
                  modifier = Modifier.fillMaxWidth(),
                  shape = RoundedCornerShape(9.dp),
                  color = statusColor.copy(alpha = 0.10f),
                  border = BorderStroke(1.dp, statusColor.copy(alpha = 0.35f)),
                ) {
                  Row(
                    modifier = Modifier
                      .fillMaxWidth()
                      .padding(horizontal = 11.dp, vertical = 7.dp),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                  ) {
                    Text(
                      text = freeP2PSyncStatus.orEmpty(),
                      style = MaterialTheme.typography.bodySmall,
                      color = statusColor,
                      modifier = Modifier.weight(1f).padding(end = 8.dp),
                    )
                    Text(
                      text = "关闭",
                      style = MaterialTheme.typography.labelSmall,
                      color = statusColor,
                      modifier = Modifier
                        .clip(RoundedCornerShape(6.dp))
                        .clickable { onDismissFreeP2PSyncStatus() }
                        .padding(horizontal = 6.dp, vertical = 2.dp),
                    )
                  }
                }
              }
            }

            if (draftVisible) {
              Surface(
                modifier = Modifier.fillMaxWidth(),
                shape = RoundedCornerShape(10.dp),
                color = SurfaceElevated,
                border = BorderStroke(1.dp, BorderStrong),
              ) {
                Column(
                  modifier = Modifier.padding(12.dp),
                  verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                  Text(
                    text = if (editingEntryId.isNotBlank()) "编辑中转节点" else "新增中转节点",
                    style = MaterialTheme.typography.labelLarge,
                    color = TextPrimary,
                  )
                  OutlinedTextField(
                    value = draftName,
                    onValueChange = { draftName = it.take(32); poolError = null },
                    label = { Text("名称标签") },
                    placeholder = { Text("例如 广州节点 / 香港CN2") },
                    singleLine = true,
                    colors = textFieldColors,
                    modifier = Modifier.fillMaxWidth(),
                  )
                  Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    OutlinedTextField(
                      value = draftAddr,
                      onValueChange = { draftAddr = it; poolError = null },
                      label = { Text("中转地址") },
                      placeholder = { Text("relay.example.com:34880") },
                      singleLine = true,
                      colors = textFieldColors,
                      modifier = Modifier.weight(1.2f),
                    )
                    OutlinedTextField(
                      value = draftToken,
                      onValueChange = { draftToken = it; poolError = null },
                      label = { Text("服务端密钥 (可选)") },
                      placeholder = { Text("无鉴权留空") },
                      visualTransformation = PasswordVisualTransformation(),
                      singleLine = true,
                      colors = textFieldColors,
                      modifier = Modifier.weight(1f),
                    )
                  }
                  if (!poolError.isNullOrBlank()) {
                    Text(
                      text = poolError.orEmpty(),
                      style = MaterialTheme.typography.bodySmall,
                      color = StatusDanger,
                    )
                  }
                  Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.End),
                  ) {
                    TextButton(onClick = ::resetDraft) {
                      Text("取消", color = TextSecondary)
                    }
                    Button(
                      enabled = draftName.isNotBlank() && draftAddr.isNotBlank(),
                      shape = RoundedCornerShape(8.dp),
                      colors = ButtonDefaults.buttonColors(
                        containerColor = AccentWhite,
                        contentColor = AccentOnWhite,
                      ),
                      onClick = {
                        val candidate = RelayPoolEntry(
                          id = editingEntryId,
                          name = draftName.trim(),
                          addr = draftAddr.trim(),
                          token = draftToken.trim(),
                        )
                        onSavePoolEntry(candidate).onSuccess {
                          resetDraft()
                        }.onFailure { err ->
                          poolError = err.message ?: "保存中转节点失败"
                        }
                      },
                    ) {
                      Text("确认", fontWeight = FontWeight.SemiBold)
                    }
                  }
                }
              }
            }

            AnimatedVisibility(
              visible = !poolListError.isNullOrBlank(),
              enter = fadeIn() + expandVertically(),
              exit = fadeOut() + shrinkVertically(),
            ) {
              Surface(
                modifier = Modifier.fillMaxWidth(),
                shape = RoundedCornerShape(9.dp),
                color = StatusDanger.copy(alpha = 0.10f),
                border = BorderStroke(1.dp, StatusDanger.copy(alpha = 0.35f)),
              ) {
                Row(
                  modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 11.dp, vertical = 7.dp),
                  horizontalArrangement = Arrangement.SpaceBetween,
                  verticalAlignment = Alignment.CenterVertically,
                ) {
                  Text(
                    text = poolListError.orEmpty(),
                    style = MaterialTheme.typography.bodySmall,
                    color = StatusDanger,
                    modifier = Modifier.weight(1f).padding(end = 8.dp),
                  )
                  Text(
                    text = "关闭",
                    style = MaterialTheme.typography.labelSmall,
                    color = StatusDanger,
                    modifier = Modifier
                      .clip(RoundedCornerShape(6.dp))
                      .clickable { poolListError = null }
                      .padding(horizontal = 6.dp, vertical = 2.dp),
                  )
                }
              }
            }

            val displayPoolItems = buildRelayPoolDisplayItems(relayPool)
            val displayPoolById = remember(displayPoolItems) { displayPoolItems.associateBy { it.id } }
            val canonicalDisplayIds = remember(displayPoolItems) { displayPoolItems.map { it.id } }
            var localPoolOrder by remember { mutableStateOf(canonicalDisplayIds) }
            var draggingPoolId by remember { mutableStateOf<String?>(null) }
            var dragOffsetY by remember { mutableFloatStateOf(0f) }
            var poolItemHeights by remember { mutableStateOf<Map<String, Int>>(emptyMap()) }
            val poolItemSpacingPx = with(LocalDensity.current) { 8.dp.toPx() }
            LaunchedEffect(canonicalDisplayIds) {
              if (draggingPoolId == null) {
                localPoolOrder = canonicalDisplayIds
              }
            }
            val orderedDisplayItems = remember(localPoolOrder, displayPoolById, displayPoolItems) {
              val mapped = localPoolOrder.mapNotNull { displayPoolById[it] }
              if (mapped.size == displayPoolItems.size) mapped else displayPoolItems
            }
            val canReorderPool = orderedDisplayItems.size > 1 && !draftVisible
            val latestOrder by rememberUpdatedState(orderedDisplayItems.map { it.id })
            val latestHeights by rememberUpdatedState(poolItemHeights)
            val latestOnReorder by rememberUpdatedState(onReorderPoolEntries)
            if (orderedDisplayItems.isEmpty() && !draftVisible) {
              Surface(
                modifier = Modifier
                  .fillMaxWidth()
                  .clickable {
                    draftVisible = true
                    poolError = null
                  },
                shape = RoundedCornerShape(10.dp),
                color = SurfaceElevated,
                border = BorderStroke(1.dp, HairlineBorder),
              ) {
                Text(
                  text = "暂未配置全局中转节点，可点击「添加LDQ免费P2P节点」或「+ 添加」新建节点",
                  style = MaterialTheme.typography.bodySmall,
                  color = TextMuted,
                  modifier = Modifier.padding(horizontal = 12.dp, vertical = 12.dp),
                )
              }
            } else {
              Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                orderedDisplayItems.forEach { item ->
                  key(item.id) {
                    val memberSet = item.memberIds.toHashSet()
                    val usedBy = profiles
                      .filter { p -> p.relayPoolIds.any { memberSet.contains(it) } }
                      .map { it.name.ifBlank { it.tunnelRoom } }
                    val confirmingDel = pendingDeleteId == item.id
                    val manualEntry = item.manualEntry
                    val isDraggingThis = draggingPoolId == item.id
                    Surface(
                      modifier = Modifier
                        .fillMaxWidth()
                        .onSizeChanged { sz ->
                          if (poolItemHeights[item.id] != sz.height) {
                            poolItemHeights = poolItemHeights + (item.id to sz.height)
                          }
                        }
                        .zIndex(if (isDraggingThis) 10f else 0f)
                        .graphicsLayer {
                          translationY = if (isDraggingThis) dragOffsetY else 0f
                          shadowElevation = if (isDraggingThis) 12f else 0f
                          alpha = if (isDraggingThis) 0.96f else 1f
                        },
                      shape = RoundedCornerShape(10.dp),
                      color = SurfaceElevated,
                      border = BorderStroke(1.dp, if (isDraggingThis) BorderStrong else HairlineBorder),
                    ) {
                      Column(
                        modifier = Modifier.padding(horizontal = 14.dp, vertical = 11.dp),
                        verticalArrangement = Arrangement.spacedBy(8.dp),
                      ) {
                        Row(
                          modifier = Modifier.fillMaxWidth(),
                          verticalAlignment = Alignment.CenterVertically,
                          horizontalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                          if (canReorderPool) {
                            Box(
                              modifier = Modifier
                                .size(width = 24.dp, height = 32.dp)
                                .pointerInput(item.id) {
                                  var initialOrder = emptyList<String>()
                                  detectVerticalDragGestures(
                                    onDragStart = {
                                      pendingDeleteId = ""
                                      poolListError = null
                                      initialOrder = latestOrder
                                      draggingPoolId = item.id
                                      dragOffsetY = 0f
                                    },
                                    onVerticalDrag = { change, dragAmount ->
                                      change.consume()
                                      if (draggingPoolId != item.id) return@detectVerticalDragGestures
                                      dragOffsetY += dragAmount
                                      val curOrder = latestOrder.toMutableList()
                                      val myIdx = curOrder.indexOf(item.id)
                                      if (myIdx < 0) return@detectVerticalDragGestures
                                      if (myIdx > 0) {
                                        val prevId = curOrder[myIdx - 1]
                                        val prevStep = (latestHeights[prevId] ?: 0).toFloat() + poolItemSpacingPx
                                        if (prevStep > poolItemSpacingPx && dragOffsetY < -prevStep * 0.5f) {
                                          curOrder[myIdx] = prevId
                                          curOrder[myIdx - 1] = item.id
                                          localPoolOrder = curOrder
                                          dragOffsetY += prevStep
                                          return@detectVerticalDragGestures
                                        }
                                      }
                                      if (myIdx < curOrder.lastIndex) {
                                        val nextId = curOrder[myIdx + 1]
                                        val nextStep = (latestHeights[nextId] ?: 0).toFloat() + poolItemSpacingPx
                                        if (nextStep > poolItemSpacingPx && dragOffsetY > nextStep * 0.5f) {
                                          curOrder[myIdx] = nextId
                                          curOrder[myIdx + 1] = item.id
                                          localPoolOrder = curOrder
                                          dragOffsetY -= nextStep
                                        }
                                      }
                                    },
                                    onDragEnd = {
                                      val finalOrder = latestOrder
                                      draggingPoolId = null
                                      dragOffsetY = 0f
                                      if (finalOrder != initialOrder) {
                                        latestOnReorder(finalOrder)
                                          .onSuccess { poolListError = null }
                                          .onFailure { err ->
                                            localPoolOrder = initialOrder
                                            poolListError = err.message ?: "调整中转节点顺序失败"
                                          }
                                      }
                                    },
                                    onDragCancel = {
                                      draggingPoolId = null
                                      dragOffsetY = 0f
                                      if (initialOrder.isNotEmpty()) {
                                        localPoolOrder = initialOrder
                                      }
                                    },
                                  )
                                },
                              contentAlignment = Alignment.Center,
                            ) {
                              Column(verticalArrangement = Arrangement.spacedBy(3.dp)) {
                                repeat(3) {
                                  Box(
                                    modifier = Modifier
                                      .size(width = 14.dp, height = 1.6.dp)
                                      .clip(RoundedCornerShape(1.dp))
                                      .background(TextMuted.copy(alpha = if (isDraggingThis) 1f else 0.72f)),
                                  )
                                }
                              }
                            }
                          }
                          Column(
                            modifier = Modifier.weight(1f),
                            verticalArrangement = Arrangement.spacedBy(3.dp),
                          ) {
                            Text(
                              text = if (item.isFreeGroup) item.name else manualEntry!!.name.ifBlank { manualEntry.addr },
                              style = MaterialTheme.typography.titleSmall,
                              fontWeight = FontWeight.SemiBold,
                              color = TextPrimary,
                              maxLines = 1,
                              overflow = TextOverflow.Ellipsis,
                            )
                            if (!item.isFreeGroup && manualEntry != null) {
                              Text(
                                text = manualEntry.addr,
                                style = MaterialTheme.typography.bodySmall,
                                fontFamily = FontFamily.Monospace,
                                color = TextSecondary,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                              )
                            }
                          }
                        }
                      Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                      ) {
                        FlowRow(
                          modifier = Modifier.weight(1f).padding(end = 8.dp),
                          horizontalArrangement = Arrangement.spacedBy(6.dp),
                          verticalArrangement = Arrangement.spacedBy(4.dp),
                        ) {
                          if (item.isFreeGroup) {
                            MinimalTag(
                              text = "官方免费节点",
                              textColor = StatusSuccess,
                            )
                          } else if (manualEntry != null) {
                            MinimalTag(
                              text = if (manualEntry.token.isNotBlank()) "已设密钥" else "无密钥",
                              textColor = if (manualEntry.token.isNotBlank()) StatusSuccess else TextMuted,
                            )
                          }
                          if (item.p2pOnly) {
                            MinimalTag(
                              text = "仅P2P",
                              textColor = TextSecondary,
                            )
                          }
                        }
                        Row(
                          horizontalArrangement = Arrangement.spacedBy(6.dp),
                          verticalAlignment = Alignment.CenterVertically,
                        ) {
                          if (!item.isFreeGroup && manualEntry != null) {
                            Surface(
                              shape = RoundedCornerShape(7.dp),
                              color = SurfaceBase,
                              border = BorderStroke(1.dp, HairlineBorder),
                              modifier = Modifier
                                .clip(RoundedCornerShape(7.dp))
                                .clickable {
                                  pendingDeleteId = ""
                                  editingEntryId = manualEntry.id
                                  draftName = manualEntry.name
                                  draftAddr = manualEntry.addr
                                  draftToken = manualEntry.token
                                  poolError = null
                                  poolListError = null
                                  draftVisible = true
                                },
                            ) {
                              Text(
                                text = "编辑",
                                style = MaterialTheme.typography.labelSmall,
                                color = TextSecondary,
                                maxLines = 1,
                                softWrap = false,
                                modifier = Modifier.padding(horizontal = 10.dp, vertical = 4.dp),
                              )
                            }
                          }
                          Surface(
                            shape = RoundedCornerShape(7.dp),
                            color = if (confirmingDel) StatusDanger.copy(alpha = 0.12f) else SurfaceBase,
                            border = BorderStroke(
                              1.dp,
                              if (confirmingDel) StatusDanger.copy(alpha = 0.45f) else HairlineBorder,
                            ),
                            modifier = Modifier
                              .clip(RoundedCornerShape(7.dp))
                              .clickable {
                                if (!confirmingDel) {
                                  pendingDeleteId = item.id
                                  poolListError = null
                                } else {
                                  onDeletePoolEntry(item.id)
                                    .onSuccess {
                                      poolListError = null
                                    }
                                    .onFailure { err ->
                                      poolListError = err.message ?: "删除中转节点失败"
                                    }
                                  pendingDeleteId = ""
                                }
                              },
                          ) {
                            Text(
                              text = if (confirmingDel) "确认删除" else "删除",
                              style = MaterialTheme.typography.labelSmall,
                              color = StatusDanger,
                              maxLines = 1,
                              softWrap = false,
                              modifier = Modifier.padding(horizontal = 10.dp, vertical = 4.dp),
                            )
                          }
                        }
                      }
                      if (confirmingDel) {
                        Text(
                          text = if (usedBy.isNotEmpty()) {
                            "正被「${usedBy.joinToString("、")}」使用；再次点击「确认删除」将解除关联并移除"
                          } else if (item.isFreeGroup) {
                            "再次点击「确认删除」移除全部 LDQ免费P2P节点"
                          } else {
                            "再次点击「确认删除」移除此中转节点"
                          },
                          style = MaterialTheme.typography.bodySmall,
                          color = StatusWarning,
                        )
                      }
                    }
                  }
                }
                }
              }
            }
          }
        }

        // Section 3: Advanced Settings & Manual Add
        Surface(
          modifier = Modifier.fillMaxWidth(),
          shape = RoundedCornerShape(14.dp),
          color = SurfaceBase,
          border = BorderStroke(1.dp, HairlineBorder),
        ) {
          Column(
            modifier = Modifier.padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
          ) {
            Text(
              text = "高级设置",
              style = MaterialTheme.typography.titleSmall,
              fontWeight = FontWeight.SemiBold,
              color = TextPrimary,
            )
            HorizontalDivider(color = HairlineBorder)
            MinimalSwitchRow(
              title = "自动发现虚拟组网（EasyTier / WireGuard / Tailscale）",
              subtitle = "自动识别虚拟组网网卡并直连探测（不影响代理软件分流）",
              checked = overlayDiscoveryEnabled,
              onCheckedChange = onToggleOverlayDiscovery,
            )
            HorizontalDivider(color = HairlineBorder)
            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
              Text(
                text = "蜂窝 / 热点保守模式",
                style = MaterialTheme.typography.bodyMedium,
                color = TextPrimary,
              )
              Text(
                text = "检测到蜂窝流量或计费热点时限制后台预热扫端口与强力打洞速率",
                style = MaterialTheme.typography.bodySmall,
                color = TextMuted,
              )
              val meteredOptions = listOf("auto", "on", "off")
              com.ldq.rdp.ui.components.SegmentedControl(
                options = listOf("自动识别", "始终开启", "关闭"),
                selectedIndex = meteredOptions.indexOf(meteredMode).coerceAtLeast(0),
                onSelect = { idx -> onChangeMeteredMode(meteredOptions[idx]) },
                modifier = Modifier.fillMaxWidth(),
              )
            }
            HorizontalDivider(color = HairlineBorder)
            Row(
              modifier = Modifier.fillMaxWidth(),
              horizontalArrangement = Arrangement.SpaceBetween,
              verticalAlignment = Alignment.CenterVertically,
            ) {
              Column(modifier = Modifier.weight(1f).padding(end = 10.dp)) {
                Text(
                  text = "手动添加远程主机",
                  style = MaterialTheme.typography.bodyMedium,
                  color = TextPrimary,
                )
                Text(
                  text = "不使用二维码/配对码时，直接填写房间或直连 IP 创建主机",
                  style = MaterialTheme.typography.bodySmall,
                  color = TextMuted,
                )
              }
              OutlinedButton(
                onClick = onManualAddHost,
                shape = RoundedCornerShape(8.dp),
                border = BorderStroke(1.dp, BorderStrong),
                contentPadding = PaddingValues(horizontal = 12.dp, vertical = 4.dp),
              ) {
                Text("手动添加", style = MaterialTheme.typography.labelMedium, color = TextPrimary)
              }
            }
          }
        }

        // Section 4: Version & GitHub Release Update Check
        Surface(
          modifier = Modifier.fillMaxWidth(),
          shape = RoundedCornerShape(14.dp),
          color = SurfaceBase,
          border = BorderStroke(1.dp, HairlineBorder),
        ) {
          Column(
            modifier = Modifier.padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
          ) {
            Row(
              modifier = Modifier.fillMaxWidth(),
              horizontalArrangement = Arrangement.SpaceBetween,
              verticalAlignment = Alignment.CenterVertically,
            ) {
              Column(modifier = Modifier.weight(1f).padding(end = 10.dp)) {
                Text(
                  text = "版本与更新",
                  style = MaterialTheme.typography.titleSmall,
                  fontWeight = FontWeight.SemiBold,
                  color = TextPrimary,
                )
                Text(
                  text = "当前版本 v${BuildConfig.VERSION_NAME} (arm64-v8a)",
                  style = MaterialTheme.typography.bodySmall,
                  color = TextMuted,
                )
              }
              val tagLabel: String
              val tagColor = when {
                updateChecking -> StatusWarning
                !updateError.isNullOrBlank() -> StatusDanger
                updateInfo?.hasUpdate == true -> StatusSuccess
                updateInfo != null -> StatusSuccess
                else -> TextSecondary
              }
              tagLabel = when {
                updateChecking -> "检查中"
                updateDownloading -> "下载中 $updateProgressPct%"
                !updateError.isNullOrBlank() -> "检查失败"
                updateInfo?.hasUpdate == true -> "发现 v${updateInfo.latestVersion}"
                updateInfo != null -> "已是最新"
                else -> "待检查"
              }
              MinimalTag(text = tagLabel, textColor = tagColor)
            }

            if (!updateError.isNullOrBlank()) {
              Text(
                text = updateError,
                style = MaterialTheme.typography.bodySmall,
                color = StatusDanger,
              )
            } else if (updateInfo?.hasUpdate == true) {
              val dateSuffix = updateInfo.publishedAt.take(10).takeIf { it.isNotBlank() }?.let { " · $it" }.orEmpty()
              val apkName = updateInfo.apk?.name?.let { "（$it）" }.orEmpty()
              Text(
                text = "检测到新版本 v${updateInfo.latestVersion}$dateSuffix$apkName",
                style = MaterialTheme.typography.bodySmall,
                color = TextPrimary,
              )
              if (updateInfo.notes.isNotBlank()) {
                Surface(
                  modifier = Modifier.fillMaxWidth(),
                  shape = RoundedCornerShape(10.dp),
                  color = SurfaceElevated,
                  border = BorderStroke(1.dp, HairlineBorder),
                ) {
                  ReleaseNotesMarkdown(
                    markdown = updateInfo.notes,
                    modifier = Modifier
                      .fillMaxWidth()
                      .padding(10.dp),
                  )
                }
              }
            } else if (updateInfo != null) {
              Text(
                text = "当前已是最新版本",
                style = MaterialTheme.typography.bodySmall,
                color = TextMuted,
              )
            } else {
              Text(
                text = "已内置公共加速线路并自动切换，点击即可检查更新",
                style = MaterialTheme.typography.bodySmall,
                color = TextMuted,
              )
            }

            if (updateDownloading) {
              Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                LinearProgressIndicator(
                  progress = { (updateProgressPct.coerceIn(0, 100) / 100f) },
                  modifier = Modifier.fillMaxWidth(),
                  color = AccentWhite,
                  trackColor = SurfaceElevated,
                )
                val sizeInfo = if (updateTotalBytes > 0L) {
                  val dlMb = updateDownloadedBytes / (1024f * 1024f)
                  val totMb = updateTotalBytes / (1024f * 1024f)
                  String.format("%.1f MB / %.1f MB (%d%%)", dlMb, totMb, updateProgressPct)
                } else {
                  "$updateProgressPct%"
                }
                Text(
                  text = "正在下载并校验 APK：$sizeInfo",
                  style = MaterialTheme.typography.bodySmall,
                  fontFamily = FontFamily.Monospace,
                  color = TextMuted,
                )
              }
            }

            Row(
              modifier = Modifier.fillMaxWidth(),
              horizontalArrangement = Arrangement.spacedBy(8.dp),
              verticalAlignment = Alignment.CenterVertically,
            ) {
              OutlinedButton(
                onClick = onCheckUpdate,
                enabled = !updateChecking && !updateDownloading,
                shape = RoundedCornerShape(9.dp),
                border = BorderStroke(1.dp, BorderStrong),
                contentPadding = PaddingValues(horizontal = 12.dp, vertical = 6.dp),
              ) {
                Text(
                  text = if (updateChecking) "检查中..." else "检查更新",
                  style = MaterialTheme.typography.labelMedium,
                  color = TextPrimary,
                  maxLines = 1,
                  softWrap = false,
                )
              }

              if (updateInfo?.hasUpdate == true) {
                if (hasDownloadedApk && !canInstallPackages) {
                  Button(
                    onClick = onOpenInstallPermissionSettings,
                    shape = RoundedCornerShape(9.dp),
                    colors = ButtonDefaults.buttonColors(
                      containerColor = AccentWhite,
                      contentColor = AccentOnWhite,
                    ),
                    contentPadding = PaddingValues(horizontal = 12.dp, vertical = 6.dp),
                  ) {
                    Text(
                      text = "授权安装应用",
                      style = MaterialTheme.typography.labelMedium,
                      fontWeight = FontWeight.SemiBold,
                      maxLines = 1,
                      softWrap = false,
                    )
                  }
                } else {
                  Button(
                    onClick = onDownloadOrInstallUpdate,
                    enabled = !updateDownloading && !updateChecking && updateInfo.apk != null,
                    shape = RoundedCornerShape(9.dp),
                    colors = ButtonDefaults.buttonColors(
                      containerColor = AccentWhite,
                      contentColor = AccentOnWhite,
                    ),
                    contentPadding = PaddingValues(horizontal = 12.dp, vertical = 6.dp),
                  ) {
                    val btnText = when {
                      updateDownloading -> "下载中..."
                      hasDownloadedApk -> "安装更新"
                      else -> "下载并更新"
                    }
                    Text(
                      text = btnText,
                      style = MaterialTheme.typography.labelMedium,
                      fontWeight = FontWeight.SemiBold,
                      maxLines = 1,
                      softWrap = false,
                    )
                  }
                }
              }

              Spacer(modifier = Modifier.weight(1f))
              TextButton(
                onClick = { showCustomMirror = !showCustomMirror },
                contentPadding = PaddingValues(horizontal = 8.dp, vertical = 4.dp),
              ) {
                Text(
                  text = if (updateMirrorPrefix.isNotBlank()) "自定义源·已启用" else "自定义源",
                  style = MaterialTheme.typography.labelMedium,
                  color = TextMuted,
                  maxLines = 1,
                  softWrap = false,
                )
              }
              TextButton(
                onClick = {
                  val url = updateInfo?.releasePageUrl?.takeIf { it.isNotBlank() } ?: DEFAULT_RELEASE_REPO_URL
                  runCatching {
                    context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(url)))
                  }
                },
                contentPadding = PaddingValues(horizontal = 8.dp, vertical = 4.dp),
              ) {
                Text(
                  text = "发布页",
                  style = MaterialTheme.typography.labelMedium,
                  color = TextSecondary,
                  maxLines = 1,
                  softWrap = false,
                )
              }
            }

            AnimatedVisibility(
              visible = showCustomMirror,
              enter = expandVertically() + fadeIn(),
              exit = shrinkVertically() + fadeOut(),
            ) {
              Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                HorizontalDivider(color = HairlineBorder)
                Text(
                  text = "默认自动轮询多条免费加速源并回退直连，普通用户无需设置；仅在特殊网络环境下可填写自定义加速前缀。",
                  style = MaterialTheme.typography.bodySmall,
                  color = TextMuted,
                )
                Row(
                  modifier = Modifier.fillMaxWidth(),
                  horizontalArrangement = Arrangement.spacedBy(8.dp),
                  verticalAlignment = Alignment.CenterVertically,
                ) {
                  OutlinedTextField(
                    value = mirrorDraft,
                    onValueChange = {
                      mirrorDraft = it
                      mirrorStatusMsg = null
                    },
                    label = { Text("自定义加速前缀（可选）") },
                    placeholder = { Text("留空自动选择；如 https://ghfast.top/") },
                    singleLine = true,
                    colors = textFieldColors,
                    modifier = Modifier.weight(1f),
                  )
                  OutlinedButton(
                    onClick = {
                      onSaveUpdateMirror(mirrorDraft).onSuccess { saved ->
                        mirrorDraft = saved
                        mirrorIsError = false
                        mirrorStatusMsg = if (saved.isBlank()) "已恢复自动选择内置加速源" else "已优先使用：$saved"
                      }.onFailure { err ->
                        mirrorIsError = true
                        mirrorStatusMsg = err.message ?: "加速源格式无效"
                      }
                    },
                    shape = RoundedCornerShape(9.dp),
                    border = BorderStroke(1.dp, BorderStrong),
                    contentPadding = PaddingValues(horizontal = 12.dp, vertical = 8.dp),
                  ) {
                    Text(
                      text = "应用",
                      style = MaterialTheme.typography.labelMedium,
                      color = TextPrimary,
                      maxLines = 1,
                      softWrap = false,
                    )
                  }
                }
                if (updateMirrorPrefix.isNotBlank()) {
                  TextButton(
                    onClick = {
                      onSaveUpdateMirror("").onSuccess {
                        mirrorDraft = ""
                        mirrorIsError = false
                        mirrorStatusMsg = "已恢复自动选择内置加速源"
                      }
                    },
                    contentPadding = PaddingValues(horizontal = 4.dp, vertical = 2.dp),
                  ) {
                    Text(
                      text = "清除自定义并恢复自动切换",
                      style = MaterialTheme.typography.labelMedium,
                      color = TextSecondary,
                    )
                  }
                }
                if (!mirrorStatusMsg.isNullOrBlank()) {
                  Text(
                    text = mirrorStatusMsg.orEmpty(),
                    style = MaterialTheme.typography.bodySmall,
                    color = if (mirrorIsError) StatusDanger else StatusSuccess,
                  )
                }
              }
            }
          }
        }
      }
    }
  }
}
