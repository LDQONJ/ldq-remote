package com.ldq.rdp.ui.session

import android.annotation.SuppressLint
import android.app.Activity
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.ContextWrapper
import android.content.Intent
import android.graphics.Bitmap
import android.graphics.Canvas as AndroidCanvas
import android.graphics.Typeface
import android.net.Uri
import android.os.SystemClock
import android.provider.Settings
import android.text.Editable
import android.text.InputType
import android.text.TextWatcher
import android.util.TypedValue
import android.view.Gravity
import android.view.HapticFeedbackConstants
import android.view.InputDevice
import android.view.KeyEvent
import android.view.MotionEvent
import android.view.View
import android.view.ViewGroup
import android.view.WindowManager
import android.view.inputmethod.EditorInfo
import android.view.inputmethod.InputMethodManager
import android.widget.EditText
import android.widget.Toast
import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.spring
import androidx.compose.animation.core.tween
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.gestures.detectDragGesturesAfterLongPress
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.imeAnimationSource
import androidx.compose.foundation.layout.imeAnimationTarget
import androidx.compose.foundation.layout.mandatorySystemGestures
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBars
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.Checkbox
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.snapshots.SnapshotStateList
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.geometry.Rect as ComposeRect
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.input.pointer.PointerEventType
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.boundsInWindow
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.platform.LocalView
import androidx.core.view.WindowCompat
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.compose.ui.zIndex
import com.termux.terminal.TerminalEmulator
import com.termux.terminal.TerminalSession
import com.termux.terminal.TerminalSessionClient
import com.termux.view.TerminalView
import com.termux.view.TerminalViewClient
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.ldq.rdp.R
import com.ldq.rdp.input.AccessoryKeyController
import com.ldq.rdp.input.ActiveScreenKeyboardMode
import com.ldq.rdp.input.CustomShortcutCatalog
import com.ldq.rdp.input.CustomShortcutItem
import com.ldq.rdp.input.ImeViewportPanCalculator
import com.ldq.rdp.input.PcKeyboardVisualState
import com.ldq.rdp.input.PointerCaptureController
import com.ldq.rdp.input.PreferredScreenKeyboard
import com.ldq.rdp.input.RdpAccessibilityService
import com.ldq.rdp.input.RdpInputSessionBridge
import com.ldq.rdp.input.SoftKeyboardHeldModifiers
import com.ldq.rdp.input.TerminalScancodeTranslator
import com.ldq.rdp.input.VirtualPcKeyboardController
import com.ldq.rdp.input.VirtualTouchpadController
import com.ldq.rdp.input.WindowsScancodeMap
import com.ldq.rdp.input.rememberConnectedPeripherals
import com.ldq.rdp.input.resolveTargetScreenKeyboardMode
import com.ldq.rdp.input.rime.NativeRimeBridge
import com.ldq.rdp.input.rime.RimeAssetManager
import com.ldq.rdp.input.rime.RimeKeyResult
import com.ldq.rdp.input.rime.RimeKeysym
import com.ldq.rdp.input.rime.TerminalRimeInputController
import com.ldq.rdp.input.rime.TerminalRimeUiState
import com.ldq.rdp.model.AndroidDeviceNameResolver
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.TouchInputMode
import com.ldq.rdp.rdp.DirectStreamProtocol
import com.ldq.rdp.rdp.RdpMouseButton
import com.ldq.rdp.rdp.RemoteSessionCoordinator
import com.ldq.rdp.tunnel.RemoteTerminalSessionInfo
import com.ldq.rdp.tunnel.RemoteTerminalShellOption
import com.ldq.rdp.tunnel.TunnelClientManager
import com.ldq.rdp.tunnel.TunnelStatusSnapshot
import com.ldq.rdp.ui.TerminalActivityInputBridge
import com.ldq.rdp.ui.components.AccessibilityPermissionGuideDialog
import com.ldq.rdp.ui.components.MinimalChip
import com.ldq.rdp.ui.components.MinimalGlyph
import com.ldq.rdp.ui.components.MinimalVectorIcon
import com.ldq.rdp.ui.components.StatusDot
import com.ldq.rdp.ui.home.resolveStandaloneTunnelRouteLabel
import com.ldq.rdp.ui.theme.AppThemeMode
import com.ldq.rdp.ui.theme.AppThemePreferences
import com.ldq.rdp.ui.theme.BorderStrong
import com.ldq.rdp.ui.theme.HairlineBorder
import com.ldq.rdp.ui.theme.StatusWarning
import com.ldq.rdp.ui.theme.SurfaceBase
import com.ldq.rdp.ui.theme.TextPrimary
import java.io.File
import java.nio.charset.StandardCharsets
import java.util.Base64
import java.util.UUID
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicLong
import kotlin.math.roundToInt
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import kotlin.coroutines.coroutineContext

private const val KEY_TERMINAL_CUSTOM_SHORTCUTS = "custom_ime_shortcuts_v1"
private const val KEY_TERMINAL_PREFERRED_KEYBOARD = "preferred_screen_keyboard"
private const val KEY_TERMINAL_PC_KB_EXPANDED = "pc_keyboard_portrait_expanded"
private const val KEY_TERMINAL_PC_KB_SIDE_NUMPAD = "pc_keyboard_tablet_side_numpad"
private const val KEY_TERMINAL_PC_KB_HEIGHT_PREFIX = "pc_keyboard_height_px_v1_"
private const val KEY_TERMINAL_CUSTOM_TITLES_PREFIX = "terminal_custom_titles_v1_"
private const val MAX_STORED_CUSTOM_TITLES = 64

private fun loadTerminalCustomTitles(
  prefs: android.content.SharedPreferences,
  profileId: String,
): Map<String, String> {
  val raw = prefs.getString(KEY_TERMINAL_CUSTOM_TITLES_PREFIX + profileId, null).orEmpty()
  if (raw.isBlank()) return emptyMap()
  return runCatching {
    val obj = org.json.JSONObject(raw)
    buildMap {
      val keys = obj.keys()
      while (keys.hasNext()) {
        val k = keys.next()
        val v = obj.optString(k).trim()
        if (k.isNotBlank() && v.isNotBlank()) put(k, v)
      }
    }
  }.getOrDefault(emptyMap())
}

private fun saveTerminalCustomTitle(
  prefs: android.content.SharedPreferences,
  profileId: String,
  sessionId: String,
  customTitle: String?,
) {
  if (sessionId.isBlank()) return
  val key = KEY_TERMINAL_CUSTOM_TITLES_PREFIX + profileId
  val map = loadTerminalCustomTitles(prefs, profileId).toMutableMap()
  val cleaned = customTitle?.trim().orEmpty()
  if (cleaned.isEmpty()) {
    map.remove(sessionId)
  } else {
    map.remove(sessionId)
    map[sessionId] = cleaned
    while (map.size > MAX_STORED_CUSTOM_TITLES) {
      val oldest = map.keys.firstOrNull() ?: break
      map.remove(oldest)
    }
  }
  val obj = org.json.JSONObject()
  map.forEach { (k, v) -> obj.put(k, v) }
  prefs.edit().putString(key, obj.toString()).apply()
}

private fun normalizeTerminalAutoTitle(raw: String): String {
  val s = raw.trim()
  if (s.isEmpty()) return ""
  var prefix = ""
  var rest = s
  when {
    rest.startsWith("管理员:") -> {
      prefix = "管理员:"
      rest = rest.removePrefix("管理员:").trimStart(' ', '\t')
    }
    rest.startsWith("管理员：") -> {
      prefix = "管理员:"
      rest = rest.removePrefix("管理员：").trimStart(' ', '\t')
    }
    rest.startsWith("Administrator:") -> {
      prefix = "Administrator:"
      rest = rest.removePrefix("Administrator:").trimStart(' ', '\t')
    }
  }
  val dashIdx = rest.indexOf(" - ")
  var exePart = if (dashIdx >= 0) rest.substring(0, dashIdx).trim() else rest
  val suffix = if (dashIdx >= 0) rest.substring(dashIdx) else ""
  if (exePart.length >= 2 && exePart.startsWith('"') && exePart.endsWith('"')) {
    exePart = exePart.substring(1, exePart.length - 1).trim()
  }
  val isDrivePath = exePart.length >= 7 &&
    ((exePart[0] in 'A'..'Z') || (exePart[0] in 'a'..'z')) &&
    exePart[1] == ':' && (exePart[2] == '\\' || exePart[2] == '/')
  val isUncPath = exePart.length >= 7 && exePart.startsWith("\\\\")
  if ((!isDrivePath && !isUncPath) || !exePart.endsWith(".exe", ignoreCase = true)) {
    return s
  }
  val sepIdx = maxOf(exePart.lastIndexOf('\\'), exePart.lastIndexOf('/'))
  if (sepIdx < 0 || sepIdx + 1 >= exePart.length) return s
  val base = exePart.substring(sepIdx + 1)
  if (base.length <= 4) return s
  val shortName = when (base.lowercase()) {
    "pwsh.exe", "pwsh-preview.exe" -> "PowerShell"
    "powershell.exe" -> "Windows PowerShell"
    "cmd.exe" -> "命令提示符"
    else -> base.dropLast(4)
  }
  return prefix + shortName + suffix
}

@Composable
private fun SystemImeTabRenameField(
  tabLocalId: String,
  editingTabId: String?,
  titleText: String,
  clearNonce: Int,
  textPrimaryArgb: Int,
  highlightArgb: Int,
  onTitleChange: (String) -> Unit,
  onFinishEdit: (Boolean) -> Unit,
  modifier: Modifier = Modifier,
) {
  val latestTabLocalId by rememberUpdatedState(tabLocalId)
  val latestEditingTabId by rememberUpdatedState(editingTabId)
  val latestFinishEdit by rememberUpdatedState(onFinishEdit)
  val latestTitleChange by rememberUpdatedState(onTitleChange)
  AndroidView(
    modifier = modifier.fillMaxHeight(),
    factory = { ctx ->
      EditText(ctx).apply {
        layoutParams = ViewGroup.LayoutParams(
          ViewGroup.LayoutParams.MATCH_PARENT,
          ViewGroup.LayoutParams.MATCH_PARENT,
        )
        background = null
        isSingleLine = true
        maxLines = 1
        gravity = Gravity.CENTER_VERTICAL
        includeFontPadding = false
        setPadding(0, 0, 0, 0)
        setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
        setTextColor(textPrimaryArgb)
        highlightColor = highlightArgb
        imeOptions = EditorInfo.IME_ACTION_DONE or EditorInfo.IME_FLAG_NO_EXTRACT_UI
        inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS
        showSoftInputOnFocus = true
        tag = 0
        setText(titleText)

        var hadFocus = false
        setOnFocusChangeListener { _, hasFocus ->
          if (hasFocus) {
            hadFocus = true
          } else if (hadFocus && latestEditingTabId == latestTabLocalId) {
            latestFinishEdit(true)
          }
        }
        addTextChangedListener(object : TextWatcher {
          override fun beforeTextChanged(s: CharSequence?, start: Int, count: Int, after: Int) = Unit
          override fun onTextChanged(s: CharSequence?, start: Int, before: Int, count: Int) = Unit
          override fun afterTextChanged(s: Editable?) {
            val str = s?.toString().orEmpty()
            if (str.contains('\n') || str.contains('\r')) {
              val cleaned = str.replace("\r", "").replace("\n", "")
              setText(cleaned)
              setSelection(cleaned.length)
              latestTitleChange(cleaned)
            } else {
              latestTitleChange(str)
            }
          }
        })
        setOnEditorActionListener { _, actionId, _ ->
          if (actionId == EditorInfo.IME_ACTION_DONE) {
            latestFinishEdit(true)
            true
          } else {
            false
          }
        }
        setOnKeyListener { _, keyCode, event ->
          when (keyCode) {
            KeyEvent.KEYCODE_ENTER, KeyEvent.KEYCODE_NUMPAD_ENTER -> {
              if (event.action == KeyEvent.ACTION_DOWN) latestFinishEdit(true)
              true
            }
            KeyEvent.KEYCODE_ESCAPE -> {
              if (event.action == KeyEvent.ACTION_DOWN) latestFinishEdit(false)
              true
            }
            else -> false
          }
        }
        post {
          if (latestEditingTabId == latestTabLocalId) {
            requestFocus()
            selectAll()
            val imm = ctx.getSystemService(Context.INPUT_METHOD_SERVICE) as? InputMethodManager
            imm?.showSoftInput(this, InputMethodManager.SHOW_IMPLICIT)
          }
        }
      }
    },
    update = { et ->
      et.setTextColor(textPrimaryArgb)
      et.highlightColor = highlightArgb
      et.showSoftInputOnFocus = true
      if (et.tag != clearNonce) {
        et.tag = clearNonce
        et.setText("")
        et.requestFocus()
      }
    },
  )
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun TerminalTopTabStrip(
  tabs: SnapshotStateList<AndroidTerminalTab>,
  activeTabId: String?,
  editingTabId: String?,
  editingTabTitleText: String,
  editingTabClearNonce: Int,
  inlineTitleCursor: Int,
  inlineTitleAnchor: Int,
  useSystemImeForTabRename: Boolean,
  isCompactTabBar: Boolean,
  isLightTheme: Boolean,
  paneBg: Color,
  dividerCol: Color,
  textPrimaryCol: Color,
  textMutedCol: Color,
  accentArgb: Int,
  settings: TerminalUiSettings,
  rimeUiState: TerminalRimeUiState,
  onActivateTab: (String) -> Unit,
  onBeginEditTab: (AndroidTerminalTab) -> Unit,
  onEditingTitleChange: (String) -> Unit,
  onFinishEditTab: (Boolean) -> Unit,
  onSetInlineCursor: (Int, Boolean) -> Unit,
  onSelectInlineWordAt: (Int) -> Unit,
  onSelectInlineAll: () -> Unit,
  onCancelRimeComposition: () -> Unit,
  onClearInlineTitle: () -> Unit,
  onCursorWindowAnchorChanged: (Int, Int, Int) -> Unit,
  onCloseTab: (String) -> Unit,
  onTabsReordered: () -> Unit,
  onDraggingTabChange: (Boolean) -> Unit,
  newTabButton: @Composable () -> Unit,
  modifier: Modifier = Modifier,
) {
  val scope = rememberCoroutineScope()
  val haptic = LocalHapticFeedback.current
  val tabScroll = rememberScrollState()
  val tabWidthsPx = remember { mutableStateMapOf<String, Int>() }
  var draggingTabId by remember { mutableStateOf<String?>(null) }
  var dragTabOffsetX by remember { mutableFloatStateOf(0f) }
  var dragTabReordered by remember { mutableStateOf(false) }
  val tabOverflow = !isCompactTabBar && tabScroll.maxValue > 0
  val tabScrollStepPx = with(LocalDensity.current) { 220.dp.toPx() }
  LaunchedEffect(tabs.size, activeTabId) {
    val activeIdx = tabs.indexOfFirst { it.localId == activeTabId }
    if (activeIdx == tabs.lastIndex && tabs.size > 1) {
      tabScroll.animateScrollTo(tabScroll.maxValue)
    }
  }
  Row(
    modifier = modifier
      .fillMaxHeight()
      .pointerInput(Unit) {
        awaitPointerEventScope {
          while (true) {
            val event = awaitPointerEvent()
            if (event.type == PointerEventType.Scroll && tabScroll.maxValue > 0) {
              val sd = event.changes.firstOrNull()?.scrollDelta ?: continue
              val raw = if (kotlin.math.abs(sd.x) > kotlin.math.abs(sd.y)) sd.x else sd.y
              if (raw != 0f) {
                tabScroll.dispatchRawDelta(raw * 64f)
                event.changes.forEach { it.consume() }
              }
            }
          }
        }
      },
    verticalAlignment = Alignment.Bottom,
  ) {
    if (tabOverflow) {
      Box(
        modifier = Modifier
          .width(24.dp)
          .fillMaxHeight()
          .padding(bottom = 4.dp)
          .clickable(enabled = tabScroll.canScrollBackward) {
            scope.launch {
              val target = (tabScroll.value - tabScrollStepPx).toInt().coerceAtLeast(0)
              tabScroll.animateScrollTo(target)
            }
          },
        contentAlignment = Alignment.Center,
      ) {
        Text(
          text = "◀",
          color = textPrimaryCol.copy(alpha = if (tabScroll.canScrollBackward) 0.86f else 0.28f),
          fontSize = 10.sp,
        )
      }
    }
    Box(
      modifier = Modifier
        .weight(1f, fill = false)
        .fillMaxHeight(),
      contentAlignment = Alignment.BottomStart,
    ) {
      Row(
        modifier = Modifier
          .fillMaxHeight()
          .horizontalScroll(tabScroll),
        verticalAlignment = Alignment.Bottom,
      ) {
        tabs.forEachIndexed { idx, tab ->
          key(tab.localId) {
            val isActive = tab.localId == activeTabId
            val isEditing = tab.localId == editingTabId
            val isDragged = tab.localId == draggingTabId
            val prevActive = idx > 0 && tabs[idx - 1].localId == activeTabId
            if (idx > 0 && !isActive && !prevActive && !isDragged && tabs[idx - 1].localId != draggingTabId) {
              Box(
                modifier = Modifier
                  .padding(vertical = 10.dp)
                  .width(1.dp)
                  .fillMaxHeight()
                  .background(dividerCol),
              )
            }
            Row(
              modifier = Modifier
                .zIndex(if (isDragged) 10f else 0f)
                .graphicsLayer {
                  if (isDragged) {
                    translationX = dragTabOffsetX
                    alpha = 0.94f
                    scaleX = 1.02f
                    scaleY = 1.02f
                  }
                }
                .onSizeChanged { tabWidthsPx[tab.localId] = it.width }
                .fillMaxHeight()
                .widthIn(
                  min = when {
                    isEditing && isCompactTabBar -> 136.dp
                    isEditing -> 148.dp
                    isCompactTabBar -> 72.dp
                    else -> 106.dp
                  },
                  max = when {
                    isEditing && isCompactTabBar -> 188.dp
                    isEditing -> 236.dp
                    isCompactTabBar -> 132.dp
                    else -> 188.dp
                  },
                )
                .clip(RoundedCornerShape(topStart = 8.dp, topEnd = 8.dp))
                .background(if (isActive || isDragged) paneBg else Color.Transparent)
                .pointerInput(tab.localId, isEditing) {
                  if (!isEditing) {
                    detectDragGesturesAfterLongPress(
                      onDragStart = {
                        if (tabs.size > 1) {
                          draggingTabId = tab.localId
                          onDraggingTabChange(true)
                          dragTabOffsetX = 0f
                          dragTabReordered = false
                          haptic.performHapticFeedback(HapticFeedbackType.LongPress)
                        }
                      },
                      onDrag = { change, dragAmount ->
                        if (draggingTabId == tab.localId) {
                          change.consume()
                          dragTabOffsetX += dragAmount.x
                          val curIdx = tabs.indexOfFirst { it.localId == tab.localId }
                          if (curIdx >= 0) {
                            val myW = (tabWidthsPx[tab.localId] ?: 120).toFloat()
                            if (curIdx > 0) {
                              val prevW = (tabWidthsPx[tabs[curIdx - 1].localId] ?: myW.toInt()).toFloat()
                              if (dragTabOffsetX < -prevW * 0.5f) {
                                val moved = tabs.removeAt(curIdx)
                                tabs.add(curIdx - 1, moved)
                                dragTabOffsetX += prevW
                                dragTabReordered = true
                              }
                            }
                            val afterLeftIdx = tabs.indexOfFirst { it.localId == tab.localId }
                            if (afterLeftIdx >= 0 && afterLeftIdx + 1 < tabs.size) {
                              val nextW = (tabWidthsPx[tabs[afterLeftIdx + 1].localId] ?: myW.toInt()).toFloat()
                              if (dragTabOffsetX > nextW * 0.5f) {
                                val moved = tabs.removeAt(afterLeftIdx)
                                tabs.add(afterLeftIdx + 1, moved)
                                dragTabOffsetX -= nextW
                                dragTabReordered = true
                              }
                            }
                          }
                        }
                      },
                      onDragEnd = {
                        if (draggingTabId == tab.localId) {
                          val didReorder = dragTabReordered
                          draggingTabId = null
                          onDraggingTabChange(false)
                          dragTabOffsetX = 0f
                          dragTabReordered = false
                          if (didReorder) onTabsReordered()
                        }
                      },
                      onDragCancel = {
                        if (draggingTabId == tab.localId) {
                          draggingTabId = null
                          onDraggingTabChange(false)
                          dragTabOffsetX = 0f
                          dragTabReordered = false
                        }
                      },
                    )
                  }
                }
                .combinedClickable(
                  enabled = !isEditing,
                  onClick = { onActivateTab(tab.localId) },
                  onDoubleClick = { onBeginEditTab(tab) },
                )
                .padding(
                  start = 10.dp,
                  end = if (isCompactTabBar && !isActive) 10.dp else 6.dp,
                ),
              verticalAlignment = Alignment.CenterVertically,
              horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
              if (!isCompactTabBar) {
                Icon(
                  painter = painterResource(R.drawable.ic_nav_terminal),
                  contentDescription = null,
                  tint = if (isActive) textPrimaryCol else textMutedCol,
                  modifier = Modifier.size(14.dp),
                )
              }
              if (isEditing) {
                val accentColor = Color(accentArgb)
                val editorBg = if (isLightTheme) Color(0xFFFFFFFF) else Color(0xFF1F1F1F)
                val editorBorder = if (isLightTheme) Color(0x24000000) else Color(0x2EFFFFFF)
                Box(
                  modifier = Modifier
                    .weight(1f)
                    .height(26.dp)
                    .clip(RoundedCornerShape(4.dp))
                    .background(editorBg),
                ) {
                  Box(
                    modifier = Modifier
                      .matchParentSize()
                      .pointerInput(Unit) { detectTapGestures(onTap = {}) },
                  )
                  Surface(
                    modifier = Modifier.matchParentSize(),
                    shape = RoundedCornerShape(4.dp),
                    color = Color.Transparent,
                    border = BorderStroke(0.5.dp, editorBorder),
                  ) {}
                  Row(
                    modifier = Modifier
                      .matchParentSize()
                      .padding(start = 6.dp, end = 2.dp, bottom = 2.dp),
                    verticalAlignment = Alignment.CenterVertically,
                  ) {
                    if (useSystemImeForTabRename) {
                      SystemImeTabRenameField(
                        tabLocalId = tab.localId,
                        editingTabId = editingTabId,
                        titleText = editingTabTitleText,
                        clearNonce = editingTabClearNonce,
                        textPrimaryArgb = textPrimaryCol.toArgb(),
                        highlightArgb = accentColor.copy(alpha = 0.35f).toArgb(),
                        onTitleChange = onEditingTitleChange,
                        onFinishEdit = onFinishEditTab,
                        modifier = Modifier.weight(1f),
                      )
                    } else {
                      val preeditDisplay = if (settings.builtinChineseImeEnabled && rimeUiState.isComposing) {
                        formatInlinePreedit(rimeUiState.preedit, rimeUiState.rawInput)
                      } else {
                        ""
                      }
                      InlineTabTitleEditor(
                        text = editingTabTitleText,
                        cursor = inlineTitleCursor,
                        anchor = inlineTitleAnchor,
                        preeditDisplay = preeditDisplay,
                        preeditCursorUtf8Bytes = rimeUiState.cursorPos,
                        textColor = textPrimaryCol,
                        selectionColor = accentColor.copy(alpha = 0.35f),
                        caretColor = textPrimaryCol,
                        onSetCursor = onSetInlineCursor,
                        onSelectWordAt = onSelectInlineWordAt,
                        onSelectAll = onSelectInlineAll,
                        onCancelCompositionIfActive = onCancelRimeComposition,
                        onCursorWindowAnchorChanged = onCursorWindowAnchorChanged,
                        modifier = Modifier.weight(1f),
                      )
                    }
                    if (editingTabTitleText.isNotEmpty() || (!useSystemImeForTabRename && rimeUiState.isComposing)) {
                      Box(
                        modifier = Modifier
                          .size(18.dp)
                          .clip(RoundedCornerShape(3.dp))
                          .clickable { onClearInlineTitle() },
                        contentAlignment = Alignment.Center,
                      ) {
                        Text(
                          text = "×",
                          color = textMutedCol,
                          fontSize = 12.sp,
                          lineHeight = 12.sp,
                        )
                      }
                    }
                  }
                  Box(
                    modifier = Modifier
                      .align(Alignment.BottomCenter)
                      .fillMaxWidth()
                      .height(2.dp)
                      .background(accentColor),
                  )
                }
              } else {
                Text(
                  text = tab.title,
                  color = if (isActive) textPrimaryCol else textMutedCol,
                  fontSize = 12.sp,
                  fontWeight = if (isActive) FontWeight.Medium else FontWeight.Normal,
                  maxLines = 1,
                  overflow = TextOverflow.Ellipsis,
                  modifier = Modifier.weight(1f, fill = false),
                )
              }
              if (tab.status == "reconnecting" || tab.status == "exited" || tab.status == "detached") {
                Box(
                  modifier = Modifier
                    .size(6.dp)
                    .clip(CircleShape)
                    .background(
                      when (tab.status) {
                        "reconnecting" -> Color(0xFFF59E0B)
                        "detached" -> Color(0xFF22C55E).copy(alpha = 0.75f)
                        else -> textMutedCol
                      },
                    ),
                )
              } else if (!isActive && tab.hasNotification && settings.notifyEnabled && settings.notifyTabBadge) {
                Box(
                  modifier = Modifier
                    .size(6.dp)
                    .clip(CircleShape)
                    .background(Color(0xFFF59E0B).copy(alpha = 0.96f)),
                )
              }
              if (!isCompactTabBar || isActive) {
                Box(
                  modifier = Modifier
                    .size(22.dp)
                    .clip(RoundedCornerShape(4.dp))
                    .clickable { onCloseTab(tab.localId) },
                  contentAlignment = Alignment.Center,
                ) {
                  Text(
                    text = "×",
                    color = if (isActive) textPrimaryCol.copy(alpha = 0.8f) else textMutedCol,
                    fontSize = 15.sp,
                    lineHeight = 15.sp,
                  )
                }
              }
            }
          }
        }
      }
    }
    if (tabOverflow) {
      Box(
        modifier = Modifier
          .width(24.dp)
          .fillMaxHeight()
          .padding(bottom = 4.dp)
          .clickable(enabled = tabScroll.canScrollForward) {
            scope.launch {
              val target = (tabScroll.value + tabScrollStepPx).toInt().coerceAtMost(tabScroll.maxValue)
              tabScroll.animateScrollTo(target)
            }
          },
        contentAlignment = Alignment.Center,
      ) {
        Text(
          text = "▶",
          color = textPrimaryCol.copy(alpha = if (tabScroll.canScrollForward) 0.86f else 0.28f),
          fontSize = 10.sp,
        )
      }
    }
    newTabButton()
  }
}

private data class AndroidTerminalTab(
  val localId: String,
  val sessionId: String = "",
  val title: String = "管理员:PowerShell",
  val autoTitle: String = title,
  val customTitle: String? = null,
  val shell: String = "",
  val elevated: Boolean = true,
  val status: String = "connecting", // connecting | connected | reconnecting | exited | error
  val lastSeq: Long = 0L,
  val replayEndSeq: Long = 0L,
  val hasNotification: Boolean = false,
  val termHandle: Long = 0L,
  val exitCode: Int = 0,
)

private data class PendingTerminalCreate(
  val shell: String = "",
  val elevated: Boolean = true,
  val forceLogon: Boolean = false,
)

private fun cursorStyleToTermuxInt(cursorStyle: String): Int = when (cursorStyle) {
  "block" -> TerminalEmulator.TERMINAL_CURSOR_STYLE_BLOCK
  "underline" -> TerminalEmulator.TERMINAL_CURSOR_STYLE_UNDERLINE
  else -> TerminalEmulator.TERMINAL_CURSOR_STYLE_BAR
}

private val HARDWARE_TERMINAL_SPECIAL_KEYS = setOf(
  KeyEvent.KEYCODE_ESCAPE,
  KeyEvent.KEYCODE_TAB,
  KeyEvent.KEYCODE_INSERT,
  KeyEvent.KEYCODE_FORWARD_DEL,
  KeyEvent.KEYCODE_MOVE_HOME,
  KeyEvent.KEYCODE_MOVE_END,
  KeyEvent.KEYCODE_PAGE_UP,
  KeyEvent.KEYCODE_PAGE_DOWN,
  KeyEvent.KEYCODE_DPAD_UP,
  KeyEvent.KEYCODE_DPAD_DOWN,
  KeyEvent.KEYCODE_DPAD_LEFT,
  KeyEvent.KEYCODE_DPAD_RIGHT,
  KeyEvent.KEYCODE_F1,
  KeyEvent.KEYCODE_F2,
  KeyEvent.KEYCODE_F3,
  KeyEvent.KEYCODE_F4,
  KeyEvent.KEYCODE_F5,
  KeyEvent.KEYCODE_F6,
  KeyEvent.KEYCODE_F7,
  KeyEvent.KEYCODE_F8,
  KeyEvent.KEYCODE_F9,
  KeyEvent.KEYCODE_F10,
  KeyEvent.KEYCODE_F11,
  KeyEvent.KEYCODE_F12,
)

private fun shouldForwardHardwareTerminalKey(event: KeyEvent): Boolean {
  if (event.device?.isVirtual != false) return false
  if (event.keyCode == KeyEvent.KEYCODE_BACK ||
    event.keyCode == KeyEvent.KEYCODE_VOLUME_UP ||
    event.keyCode == KeyEvent.KEYCODE_VOLUME_DOWN ||
    event.keyCode == KeyEvent.KEYCODE_VOLUME_MUTE
  ) {
    return false
  }
  return event.isCtrlPressed || event.isAltPressed || event.keyCode in HARDWARE_TERMINAL_SPECIAL_KEYS
}

private fun formatTerminalRouteBadge(snapshot: TunnelStatusSnapshot?): String {
  val base = resolveStandaloneTunnelRouteLabel(snapshot)
  if (base.isBlank()) return ""
  val rttMs = when {
    snapshot != null && snapshot.rttMs > 0.0 -> snapshot.rttMs
    snapshot != null -> snapshot.candidateStats.firstOrNull {
      it.kind == snapshot.activeRoute &&
        (snapshot.activeAddr.isBlank() || it.addr == snapshot.activeAddr) &&
        it.rttMs > 0.0
    }?.rttMs ?: 0.0
    else -> 0.0
  }
  return if (rttMs > 0.5) "$base · ${rttMs.roundToInt()}ms" else base
}

@Composable
internal fun StandaloneRemoteTerminalRoute(
  profile: ConnectionProfile,
  relayPool: List<com.ldq.rdp.model.RelayPoolEntry> = emptyList(),
  identityDir: String,
  onUpdateProfile: (ConnectionProfile) -> Unit = {},
  onSaveCredentials: (username: String, password: String, domain: String) -> Unit,
  onPinPeerFingerprint: (String) -> Unit,
  onOverlayIpsDiscovered: (List<String>) -> Unit,
  onClose: () -> Unit,
) {
  val context = LocalContext.current
  val tunnelManager = remember { TunnelClientManager() }
  val latestOnPin by rememberUpdatedState(onPinPeerFingerprint)
  val latestOnOverlayIps by rememberUpdatedState(onOverlayIpsDiscovered)
  val latestOnSaveCreds by rememberUpdatedState(onSaveCredentials)
  val latestOnUpdateProfile by rememberUpdatedState(onUpdateProfile)
  val latestProfile by rememberUpdatedState(profile)

  var tunnelHandle by remember(profile.id) { mutableLongStateOf(0L) }
  var ownsHandle by remember(profile.id) { mutableStateOf(false) }
  var connecting by remember(profile.id) { mutableStateOf(true) }
  var connectError by remember(profile.id) { mutableStateOf<String?>(null) }
  var routeBadge by remember(profile.id) { mutableStateOf("") }
  var retrySeq by remember(profile.id) { mutableIntStateOf(0) }
  var hasConnectedOnce by remember(profile.id) { mutableStateOf(false) }
  var tunnelRetryAttempt by remember(profile.id) { mutableIntStateOf(0) }
  var preferredRoute by remember(profile.id) { mutableStateOf("") }
  var preferredAddr by remember(profile.id) { mutableStateOf("") }
  var networkSnapshot by remember(profile.id) { mutableStateOf<com.ldq.rdp.tunnel.TunnelStatusSnapshot?>(null) }
  var networkRxBps by remember(profile.id) { mutableLongStateOf(0L) }
  var networkTxBps by remember(profile.id) { mutableLongStateOf(0L) }
  var networkStartedAtMs by remember(profile.id) { mutableLongStateOf(0L) }
  var networkNotice by remember(profile.id) { mutableStateOf<String?>(null) }

  val disposedRef = remember(profile.id) { AtomicBoolean(false) }
  val activeOwnedHandleRef = remember(profile.id) { AtomicLong(0L) }
  val suspectChannel = remember(profile.id) { Channel<Unit>(Channel.CONFLATED) }

  DisposableEffect(profile.id) {
    onDispose {
      disposedRef.set(true)
      suspectChannel.close()
      val owned = activeOwnedHandleRef.getAndSet(0L)
      if (owned > 0L) {
        kotlinx.coroutines.CoroutineScope(Dispatchers.IO).launch {
          runCatching { tunnelManager.stop(owned) }
        }
      }
    }
  }

  LaunchedEffect(profile.id, retrySeq) {
    val prevOwned = activeOwnedHandleRef.getAndSet(0L)
    if (prevOwned > 0L) {
      withContext(Dispatchers.IO) { runCatching { tunnelManager.stop(prevOwned) } }
    }
    tunnelHandle = 0L
    ownsHandle = false
    connectError = null
    connecting = true

    val liveHandle = if (preferredRoute.isBlank() && preferredAddr.isBlank()) {
      RemoteSessionCoordinator.getSession(profile.id)?.engine?.activeTunnelHandle() ?: 0L
    } else {
      0L
    }
    if (liveHandle > 0L) {
      val snap = withContext(Dispatchers.IO) { tunnelManager.getStatus(liveHandle) }
      if (snap?.connected == true) {
        tunnelHandle = liveHandle
        ownsHandle = false
        connecting = false
        hasConnectedOnce = true
        tunnelRetryAttempt = 0
        connectError = null
        networkSnapshot = snap
        if (networkStartedAtMs <= 0L) networkStartedAtMs = System.currentTimeMillis()
        routeBadge = formatTerminalRouteBadge(snap)
        return@LaunchedEffect
      }
    }

    connecting = true
    val dialProf = latestProfile
    val pRoute = preferredRoute
    val pAddr = preferredAddr
    val startRes = withContext(Dispatchers.IO) {
      File(identityDir).mkdirs()
      tunnelManager.start(
        profile = dialProf,
        identityDir = identityDir,
        preferredRoute = pRoute,
        preferredAddr = pAddr,
      )
    }

    startRes.onSuccess { started ->
      if (disposedRef.get()) {
        withContext(Dispatchers.IO) { runCatching { tunnelManager.stop(started.handle) } }
        return@onSuccess
      }
      activeOwnedHandleRef.set(started.handle)
      tunnelHandle = started.handle
      ownsHandle = true
      connecting = false
      hasConnectedOnce = true
      tunnelRetryAttempt = 0
      connectError = null
      networkNotice = null
      if (networkStartedAtMs <= 0L) networkStartedAtMs = System.currentTimeMillis()
      if (started.peerFingerprint.isNotBlank() &&
        !started.peerFingerprint.equals(dialProf.peerCertFingerprint, ignoreCase = true)
      ) {
        latestOnPin(started.peerFingerprint)
      }
      if (started.overlayIps.isNotEmpty()) {
        latestOnOverlayIps(started.overlayIps)
      }
      val snap = withContext(Dispatchers.IO) { tunnelManager.getStatus(started.handle) }
      if (snap != null) networkSnapshot = snap
      routeBadge = formatTerminalRouteBadge(snap).ifBlank {
        when {
          started.activeRoute.startsWith("lan", ignoreCase = true) -> "LAN 直连"
          started.activeRoute.startsWith("overlay", ignoreCase = true) -> "vLAN 直连"
          started.mode.equals("relay", ignoreCase = true) ||
            TunnelClientManager.isRelayRoute(started.activeRoute) -> "中继"
          else -> "P2P 直连"
        }
      }
    }.onFailure { err ->
      if (!disposedRef.get()) {
        tunnelHandle = 0L
        ownsHandle = false
        connecting = false
        if (hasConnectedOnce) {
          routeBadge = "重连中"
        }
        connectError = err.message?.takeIf { it.isNotBlank() } ?: "连接主机终端通道失败"
      }
    }
  }

  LaunchedEffect(hasConnectedOnce, tunnelHandle, connecting, connectError) {
    if (!TerminalReconnectPolicy.shouldAutoRetryTunnelFailure(hasConnectedOnce, disposedRef.get())) {
      return@LaunchedEffect
    }
    if (tunnelHandle > 0L || connecting) {
      return@LaunchedEffect
    }
    val waitMs = TerminalReconnectPolicy.nextTunnelRetryDelayMs(tunnelRetryAttempt, connectError)
    tunnelRetryAttempt = (tunnelRetryAttempt + 1).coerceAtMost(10)
    delay(waitMs)
    if (!disposedRef.get() && tunnelHandle <= 0L && !connecting) {
      retrySeq++
    }
  }

  LaunchedEffect(tunnelHandle, ownsHandle) {
    val curHandle = tunnelHandle
    if (curHandle <= 0L) {
      networkRxBps = 0L
      networkTxBps = 0L
      return@LaunchedEffect
    }
    while (suspectChannel.tryReceive().isSuccess) {
      // Drain stale suspect notifications from the previous handle.
    }
    var prevSampleMs = 0L
    var prevRxBytes = 0L
    var prevTxBytes = 0L
    while (true) {
      withTimeoutOrNull(1500L) {
        suspectChannel.receive()
      }
      val snap = withContext(Dispatchers.IO) { tunnelManager.getStatus(curHandle) }
      if (snap == null || !snap.connected) {
        if (ownsHandle && activeOwnedHandleRef.compareAndSet(curHandle, 0L)) {
          withContext(Dispatchers.IO) { runCatching { tunnelManager.stop(curHandle) } }
        }
        // Reset state and let the dedicated auto-retry LaunchedEffect schedule retrySeq++
        // (calling delay/retrySeq++ here would be cancelled as soon as tunnelHandle changes to 0L).
        connectError = null
        tunnelRetryAttempt = 0
        routeBadge = "重连中"
        networkRxBps = 0L
        networkTxBps = 0L
        ownsHandle = false
        tunnelHandle = 0L
        break
      }
      val nowMs = System.currentTimeMillis()
      if (prevSampleMs > 0L && nowMs > prevSampleMs) {
        val dtSec = (nowMs - prevSampleMs) / 1000.0
        if (dtSec >= 0.15) {
          networkRxBps = ((snap.bytesReceived - prevRxBytes).coerceAtLeast(0L) / dtSec).toLong()
          networkTxBps = ((snap.bytesSent - prevTxBytes).coerceAtLeast(0L) / dtSec).toLong()
        }
      }
      prevSampleMs = nowMs
      prevRxBytes = snap.bytesReceived
      prevTxBytes = snap.bytesSent
      networkSnapshot = snap
      val nextLabel = formatTerminalRouteBadge(snap)
      if (nextLabel.isNotBlank()) routeBadge = nextLabel
    }
  }

  RemoteTerminalScreen(
    profile = profile,
    tunnelHandle = tunnelHandle,
    tunnelConnecting = connecting,
    tunnelConnectError = connectError,
    routeBadge = routeBadge,
    network = TerminalNetworkUiBridge(
      relayPool = relayPool,
      snapshot = networkSnapshot,
      rxBps = networkRxBps,
      txBps = networkTxBps,
      startedAtMs = networkStartedAtMs,
      notice = networkNotice,
      onSwitchRoute = { kind, addr ->
        val lowerKind = kind.lowercase()
        val isRelayTarget = TunnelClientManager.isRelayRoute(kind)
        if (isRelayTarget && networkSnapshot?.relayDisabled == true) {
          networkNotice = TunnelClientManager.ERR_RELAY_DISABLED_BY_SERVER
        } else {
          networkNotice = "正在切换通信线路..."
          val activeRc = RemoteSessionCoordinator.getSession(profile.id)
          if (!ownsHandle && activeRc != null) {
            val targetMode = if (isRelayTarget) com.ldq.rdp.model.TransportMode.RELAY_ONLY else com.ldq.rdp.model.TransportMode.P2P_FIRST
            if (!RemoteSessionCoordinator.switchTransportMode(context, profile.id, targetMode)) {
              networkNotice = TunnelClientManager.ERR_RELAY_DISABLED_BY_SERVER
            } else {
              networkNotice = null
            }
          } else {
            if (profile.transportMode == com.ldq.rdp.model.TransportMode.RELAY_ONLY &&
              (lowerKind.startsWith("p2p") || lowerKind.startsWith("lan") || lowerKind.startsWith("overlay") || lowerKind.startsWith("direct"))
            ) {
              val updated = profile.copy(transportMode = com.ldq.rdp.model.TransportMode.P2P_FIRST)
              latestOnUpdateProfile(updated.retainRdpMicrophoneFrom(profile))
            }
            preferredRoute = kind
            preferredAddr = addr
            tunnelRetryAttempt = 0
            retrySeq++
          }
        }
      },
      onQuickSwitchTransport = { targetMode ->
        if (targetMode == com.ldq.rdp.model.TransportMode.RELAY_ONLY && networkSnapshot?.relayDisabled == true) {
          networkNotice = TunnelClientManager.ERR_RELAY_DISABLED_BY_SERVER
          false
        } else {
          networkNotice = "正在切换通道模式..."
          val activeRc = RemoteSessionCoordinator.getSession(profile.id)
          if (!ownsHandle && activeRc != null) {
            val ok = RemoteSessionCoordinator.switchTransportMode(context, profile.id, targetMode)
            if (!ok) networkNotice = TunnelClientManager.ERR_RELAY_DISABLED_BY_SERVER else networkNotice = null
            ok
          } else {
            val updated = profile.copy(transportMode = targetMode).retainRdpMicrophoneFrom(profile)
            latestOnUpdateProfile(updated)
            preferredRoute = if (targetMode == com.ldq.rdp.model.TransportMode.RELAY_ONLY) "relay-v4" else ""
            preferredAddr = ""
            tunnelRetryAttempt = 0
            retrySeq++
            true
          }
        }
      },
      onApplyNetworkConfig = { nextMode, autoSwitchRelay, nextPoolIds, reconnectNow ->
        val expanded = com.ldq.rdp.model.expandRelayPoolIds(relayPool, nextPoolIds)
        val serverStr = expanded.joinToString(",") { it.addr }
        val uniformTok = expanded.map { it.token.trim() }.distinct().singleOrNull().orEmpty()
        val updated = latestProfile.copy(
          transportMode = nextMode,
          autoSwitchRelay = autoSwitchRelay,
          relayPoolIds = nextPoolIds,
          relayServers = expanded,
          tunnelServer = serverStr,
          tunnelServerToken = uniformTok,
        ).retainRdpMicrophoneFrom(latestProfile)
        latestOnUpdateProfile(updated)
        val activeRc = RemoteSessionCoordinator.getSession(profile.id)
        if (!ownsHandle && activeRc != null) {
          RemoteSessionCoordinator.updateProfile(profile.id, updated)
          if (reconnectNow) {
            RemoteSessionCoordinator.reconnectSession(profile.id)
          }
        } else {
          if (tunnelHandle > 0L) {
            tunnelManager.setAutoSwitchRelay(tunnelHandle, autoSwitchRelay)
          }
          if (reconnectNow) {
            networkNotice = "已应用新通道参数，正在重新连接..."
            preferredRoute = ""
            preferredAddr = ""
            tunnelRetryAttempt = 0
            retrySeq++
          } else {
            networkNotice = null
          }
        }
      },
    ),
    onRetryTunnel = {
      networkNotice = "正在重新建立连接..."
      tunnelRetryAttempt = 0
      preferredRoute = ""
      preferredAddr = ""
      val activeRc = RemoteSessionCoordinator.getSession(profile.id)
      if (!ownsHandle && activeRc != null) {
        RemoteSessionCoordinator.reconnectSession(profile.id)
      } else {
        retrySeq++
      }
    },
    onTunnelSuspect = {
      suspectChannel.trySend(Unit)
    },
    onSaveCredentials = latestOnSaveCreds,
    onClose = onClose,
  )
}

internal data class TerminalNetworkUiBridge(
  val relayPool: List<com.ldq.rdp.model.RelayPoolEntry> = emptyList(),
  val snapshot: com.ldq.rdp.tunnel.TunnelStatusSnapshot? = null,
  val rxBps: Long = 0L,
  val txBps: Long = 0L,
  val startedAtMs: Long = 0L,
  val notice: String? = null,
  val onSwitchRoute: (kind: String, addr: String) -> Unit = { _, _ -> },
  val onQuickSwitchTransport: (com.ldq.rdp.model.TransportMode) -> Boolean = { false },
  val onApplyNetworkConfig: (
    transportMode: com.ldq.rdp.model.TransportMode,
    autoSwitchRelay: Boolean,
    relayPoolIds: List<String>,
    reconnectNow: Boolean,
  ) -> Unit = { _, _, _, _ -> },
)

@OptIn(ExperimentalFoundationApi::class, ExperimentalLayoutApi::class)
@SuppressLint("SetJavaScriptEnabled")
@Composable
internal fun RemoteTerminalScreen(
  profile: ConnectionProfile,
  tunnelHandle: Long,
  tunnelConnecting: Boolean,
  tunnelConnectError: String?,
  routeBadge: String,
  onRetryTunnel: () -> Unit,
  onTunnelSuspect: () -> Unit = {},
  onSaveCredentials: (username: String, password: String, domain: String) -> Unit,
  onClose: () -> Unit,
  network: TerminalNetworkUiBridge = TerminalNetworkUiBridge(),
) {
  val context = LocalContext.current
  val density = LocalDensity.current
  val scope = rememberCoroutineScope()
  val tunnelManager = remember { TunnelClientManager() }
  val localDeviceName = remember(context) { AndroidDeviceNameResolver.resolve(context) }
  val uiPrefs = remember(context) { context.getSharedPreferences("ldq_ui_prefs", Context.MODE_PRIVATE) }
  val overlayRegistry = remember { OverlayBoundsRegistry() }

  var settings by remember { mutableStateOf(TerminalUiSettingsPrefs.load(uiPrefs)) }
  fun updateSettings(next: TerminalUiSettings) {
    settings = next
    TerminalUiSettingsPrefs.save(uiPrefs, next)
  }
  var fontCatalogVersion by remember { mutableIntStateOf(0) }
  var fontImporting by remember { mutableStateOf(false) }
  var pendingFontImportIsLatin by remember { mutableStateOf(true) }
  val fontImportScope = rememberCoroutineScope()
  val fontPickerLauncher = rememberLauncherForActivityResult(
    contract = ActivityResultContracts.OpenDocument(),
  ) { uri ->
    if (uri == null) return@rememberLauncherForActivityResult
    val forLatin = pendingFontImportIsLatin
    fontImporting = true
    fontImportScope.launch {
      val result = withContext(Dispatchers.IO) {
        TerminalFontManager.importFontFromUri(context, uri, forLatin)
      }
      fontImporting = false
      if (result.success) {
        fontCatalogVersion += 1
        val next = if (forLatin) {
          settings.copy(termFontLatin = result.selectedSpec)
        } else {
          settings.copy(termFontCjk = result.selectedSpec)
        }
        updateSettings(next)
        Toast.makeText(context, "已导入并切换字体：${result.displayName}", Toast.LENGTH_SHORT).show()
      } else {
        Toast.makeText(context, result.errorMessage.ifBlank { "导入字体失败" }, Toast.LENGTH_SHORT).show()
      }
    }
  }

  val appThemeMode by AppThemePreferences.themeFlow(context).collectAsStateWithLifecycle()
  val isSystemDark = isSystemInDarkTheme()
  val appIsLight = when (appThemeMode) {
    AppThemeMode.LIGHT -> true
    AppThemeMode.DARK -> false
    AppThemeMode.SYSTEM -> !isSystemDark
  }
  val activeColorScheme = remember(settings.colorSchemeId, settings.themeOverride, appIsLight) {
    TerminalColorSchemes.resolve(
      colorSchemeId = settings.colorSchemeId,
      themeOverride = settings.themeOverride,
      appIsLight = appIsLight,
    )
  }
  val isLightTheme = activeColorScheme.isLight

  val stripBg = activeColorScheme.stripBgCompose
  val paneBg = activeColorScheme.bgCompose
  val tabHoverBg = activeColorScheme.tabHoverBgCompose
  val dividerCol = if (isLightTheme) Color(0x26000000) else Color(0x24FFFFFF)
  val textPrimaryCol = activeColorScheme.textPrimaryCompose
  val textMutedCol = activeColorScheme.textMutedCompose

  val hostView = LocalView.current
  val hostWindow = remember(hostView, context) {
    generateSequence(hostView.context) { (it as? ContextWrapper)?.baseContext }
      .filterIsInstance<Activity>()
      .firstOrNull()?.window
      ?: (context as? Activity)?.window
  }
  val latestAppIsLight by rememberUpdatedState(appIsLight)
  // Match RemoteSessionActivity (adjustNothing) so MainActivity's adjustResize never injects
  // pre-animation full-height IME spikes or fights Compose's WindowInsetsAnimation pipeline.
  DisposableEffect(hostWindow) {
    val w = hostWindow ?: return@DisposableEffect onDispose {}
    val prevMode = w.attributes?.softInputMode ?: WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE
    val stateBits = prevMode and WindowManager.LayoutParams.SOFT_INPUT_MASK_STATE
    w.setSoftInputMode(stateBits or WindowManager.LayoutParams.SOFT_INPUT_ADJUST_NOTHING)
    onDispose {
      w.setSoftInputMode(prevMode)
    }
  }
  LaunchedEffect(hostWindow, hostView, isLightTheme) {
    TerminalActivityInputBridge.systemBarsLightOverride = isLightTheme
    val win = hostWindow ?: return@LaunchedEffect
    WindowCompat.getInsetsController(win, hostView).apply {
      isAppearanceLightStatusBars = isLightTheme
      isAppearanceLightNavigationBars = isLightTheme
    }
  }
  DisposableEffect(hostWindow, hostView) {
    onDispose {
      TerminalActivityInputBridge.systemBarsLightOverride = null
      val win = hostWindow ?: return@onDispose
      WindowCompat.getInsetsController(win, hostView).apply {
        isAppearanceLightStatusBars = latestAppIsLight
        isAppearanceLightNavigationBars = latestAppIsLight
      }
    }
  }

  val tabs = remember { mutableStateListOf<AndroidTerminalTab>() }
  val notifyDispatcher = remember(context) { TerminalNotificationDispatcher(context) }
  DisposableEffect(notifyDispatcher) {
    onDispose { notifyDispatcher.cancelAll() }
  }
  var isDraggingTab by remember { mutableStateOf(false) }
  var activeTabId by remember { mutableStateOf<String?>(null) }
  var availableShells by remember { mutableStateOf<List<RemoteTerminalShellOption>>(emptyList()) }
  var remoteHostOs by remember(profile.id) { mutableStateOf(profile.hostOs.trim().lowercase()) }
  val isDarwinHost = remoteHostOs == "darwin"
  val isLinuxHost = remoteHostOs == "linux"
  val isUnixHost = isDarwinHost || isLinuxHost
  val hostOsLabel = when {
    isDarwinHost -> "macOS"
    isLinuxHost -> "Linux"
    else -> "Windows"
  }
  val defaultElevated = !isDarwinHost
  fun defaultShellLabel() = availableShells.firstOrNull()?.label ?: when {
    isDarwinHost -> "Zsh"
    isLinuxHost -> "Bash"
    else -> "PowerShell"
  }
  fun formatDefaultTitle(label: String, elevated: Boolean) =
    if (isUnixHost) {
      if (elevated) "root:$label" else label
    } else {
      if (elevated) "管理员:$label" else label
    }
  fun normalizeAutoTitle(raw: String): String = normalizeTerminalAutoTitle(raw)
  var initSyncDone by remember { mutableStateOf(false) }
  var fatalError by remember { mutableStateOf<String?>(null) }
  var termViewReady by remember { mutableStateOf(false) }
  var termViewRef by remember { mutableStateOf<TerminalView?>(null) }
  var viewportWindowBounds by remember { mutableStateOf(ComposeRect.Zero) }
  var touchOverlayRef by remember { mutableStateOf<TerminalTouchOverlayView?>(null) }
  var cursorOverlayRef by remember { mutableStateOf<CursorOverlayView?>(null) }
  var menuExpanded by remember { mutableStateOf(false) }
  var editingTabId by remember { mutableStateOf<String?>(null) }
  var editingTabTitleText by remember { mutableStateOf("") }
  var editingTabClearNonce by remember { mutableIntStateOf(0) }
  var imeWasVisibleWhileEditingTab by remember { mutableStateOf(false) }
  val inlineTitleEditor = remember { InlineTitleEditorState() }
  var inlineTitleCursor by remember { mutableIntStateOf(0) }
  var inlineTitleAnchor by remember { mutableIntStateOf(0) }
  var openedPcKeyboardForTabRename by remember { mutableStateOf(false) }
  var titleEditorCursorLeftWinPx by remember { mutableIntStateOf(0) }
  var titleEditorCursorTopWinPx by remember { mutableIntStateOf(0) }
  var titleEditorCursorBottomWinPx by remember { mutableIntStateOf(0) }
  var rootWindowBounds by remember { mutableStateOf(ComposeRect.Zero) }
  var suppressViewportMouseUpAfterTitleDismiss by remember { mutableStateOf(false) }
  val softwareKeyboardController = LocalSoftwareKeyboardController.current
  val customTitleCache = remember(profile.id) { loadTerminalCustomTitles(uiPrefs, profile.id).toMutableMap() }

  // Control panel state & anchor (matches RemoteSessionActivity floating button dock reveal)
  var toolbarExpanded by remember { mutableStateOf(false) }
  var panelAnchorXFraction by remember { mutableFloatStateOf(1.0f) }
  var panelAnchorYFraction by remember { mutableFloatStateOf(0.38f) }
  val panelRevealAnim = remember { Animatable(0f) }
  var panelClosingAnim by remember { mutableStateOf(false) }
  LaunchedEffect(toolbarExpanded) {
    if (toolbarExpanded) {
      panelClosingAnim = false
      panelRevealAnim.animateTo(
        targetValue = 1f,
        animationSpec = spring(
          dampingRatio = 0.74f,
          stiffness = 480f,
          visibilityThreshold = 0.002f,
        ),
      )
    } else if (panelRevealAnim.value > 0f) {
      panelClosingAnim = true
      panelRevealAnim.animateTo(
        targetValue = 0f,
        animationSpec = tween(durationMillis = 185, easing = FastOutSlowInEasing),
      )
      panelClosingAnim = false
    }
  }
  val panelVisible = toolbarExpanded || panelRevealAnim.value > 0.005f

  // Keyboard & accessory / VirtualPcKeyboard states
  var preferredScreenKeyboard by remember {
    mutableStateOf(PreferredScreenKeyboard.fromStorage(uiPrefs.getString(KEY_TERMINAL_PREFERRED_KEYBOARD, null)))
  }
  var activeKeyboardMode by remember { mutableStateOf(ActiveScreenKeyboardMode.NONE) }
  var pcKeyboardPortraitExpanded by remember {
    mutableStateOf(uiPrefs.getBoolean(KEY_TERMINAL_PC_KB_EXPANDED, false))
  }
  var pcKeyboardTabletSideNumpad by remember {
    mutableStateOf(uiPrefs.getBoolean(KEY_TERMINAL_PC_KB_SIDE_NUMPAD, true))
  }
  var customShortcuts by remember {
    mutableStateOf(CustomShortcutCatalog.decode(uiPrefs.getString(KEY_TERMINAL_CUSTOM_SHORTCUTS, null)))
  }
  var pcKeyboardVisualState by remember { mutableStateOf(PcKeyboardVisualState()) }
  var heldModifiers by remember { mutableStateOf(SoftKeyboardHeldModifiers()) }
  var canPanUp by remember { mutableStateOf(false) }
  var canPanDown by remember { mutableStateOf(false) }

  // Selection action pill, context bar & pinch-zoom feedback
  var selectionText by remember { mutableStateOf("") }
  var showQuickActionPill by remember { mutableStateOf(false) }
  var pendingUnsafePasteText by remember { mutableStateOf<String?>(null) }
  var pinchFontBadgePt by remember { mutableFloatStateOf(0f) }
  var pinchHideNonce by remember { mutableIntStateOf(0) }
  val connectedPeripherals by rememberConnectedPeripherals()
  val hasPhysicalMouse = connectedPeripherals.mice.isNotEmpty()
  val useSystemImeForTabRename =
    editingTabId != null &&
      (activeKeyboardMode == ActiveScreenKeyboardMode.SYSTEM_IME ||
        (settings.tapOpensKeyboard &&
          activeKeyboardMode == ActiveScreenKeyboardMode.NONE &&
          preferredScreenKeyboard == PreferredScreenKeyboard.SYSTEM))
  val isUnifiedInlineTitleEditing = editingTabId != null && !useSystemImeForTabRename
  val latestIsUnifiedInlineTitleEditing by rememberUpdatedState(isUnifiedInlineTitleEditing)
  val latestUseSystemImeForTabRename by rememberUpdatedState(useSystemImeForTabRename)
  var pointerCaptured by remember { mutableStateOf(false) }
  var cursorSuppressedByFinger by remember(hasPhysicalMouse) { mutableStateOf(!hasPhysicalMouse) }

  LaunchedEffect(pinchHideNonce) {
    if (pinchFontBadgePt > 0f) {
      delay(1100L)
      pinchFontBadgePt = 0f
    }
  }

  // Modals
  var showShortcutEditor by remember { mutableStateOf(false) }
  var showGestureGuide by remember { mutableStateOf(false) }
  var showAccessibilityGuide by remember { mutableStateOf(false) }
  var showCredDialog by remember { mutableStateOf(false) }
  var credDialogTitle by remember { mutableStateOf("登录凭证") }
  var credDialogHint by remember { mutableStateOf("") }
  var credUserInput by remember { mutableStateOf("") }
  var credPassInput by remember { mutableStateOf("") }
  var credDomainInput by remember { mutableStateOf("") }
  var credElevatedChecked by remember { mutableStateOf(true) }
  var credSaveChecked by remember { mutableStateOf(true) }
  var pendingCreateAfterCred by remember { mutableStateOf<PendingTerminalCreate?>(null) }

  val pollJobs = remember { mutableMapOf<String, Job>() }
  val activeStreamHandle = remember { mutableMapOf<String, Long>() }
  val writeQueues = remember { mutableMapOf<String, Channel<Pair<Long, ByteArray>>>() }
  val writeJobs = remember { mutableMapOf<String, Job>() }
  val recentlyKilledSessionIds = remember { mutableSetOf<String>() }
  val paneDims = remember { mutableMapOf<String, Pair<Int, Int>>() }
  val sentDims = remember { mutableMapOf<String, Pair<Int, Int>>() }
  val lastClaimSizeMs = remember { LongArray(1) }
  val sessionMap = remember { mutableMapOf<String, TerminalSession>() }
  val latestProfile by rememberUpdatedState(profile)
  val latestTunnelHandle by rememberUpdatedState(tunnelHandle)
  val latestSettings by rememberUpdatedState(settings)
  val latestActiveTabId by rememberUpdatedState(activeTabId)
  var pinchStartFontSizePt by remember { mutableFloatStateOf(0f) }
  var pinchLastShownFontSizePt by remember { mutableFloatStateOf(0f) }
  val pointerController = remember { PointerCaptureController(desktopWidth = 1080, desktopHeight = 1920) }
  val scancodeTranslator = remember { TerminalScancodeTranslator() }

  val a11yEnabled by RdpInputSessionBridge.accessibilityServiceRunning.collectAsStateWithLifecycle()
  val a11yBypassed by RdpInputSessionBridge.accessibilityBypassed.collectAsStateWithLifecycle()
  var multiControlEnabled by remember { mutableStateOf(false) }
  val lifecycleOwner = LocalLifecycleOwner.current
  DisposableEffect(lifecycleOwner, context) {
    fun refreshA11y() {
      RdpInputSessionBridge.setAccessibilityServiceRunning(RdpAccessibilityService.isServiceEnabled(context))
      multiControlEnabled = RdpAccessibilityService.isSamsungMultiControlEnabled(context)
    }
    refreshA11y()
    val observer = LifecycleEventObserver { _, event ->
      if (event == Lifecycle.Event.ON_RESUME) {
        refreshA11y()
        termViewRef?.setTerminalCursorBlinkerState(true, true)
      } else if (event == Lifecycle.Event.ON_PAUSE) {
        termViewRef?.setTerminalCursorBlinkerState(false, false)
      }
    }
    lifecycleOwner.lifecycle.addObserver(observer)
    onDispose {
      lifecycleOwner.lifecycle.removeObserver(observer)
    }
  }

  fun enqueueTerminalWrite(localId: String, termHandle: Long, bytes: ByteArray) {
    if (termHandle <= 0L || bytes.isEmpty()) return
    val existing = writeQueues[localId]
    val queue = if (existing != null && writeJobs[localId]?.isActive == true) {
      existing
    } else {
      existing?.close()
      writeJobs.remove(localId)?.cancel()
      Channel<Pair<Long, ByteArray>>(Channel.UNLIMITED).also { ch ->
        writeQueues[localId] = ch
        writeJobs[localId] = scope.launch(Dispatchers.IO) {
          for ((th, payload) in ch) {
            tunnelManager.terminalWriteBytes(th, payload)
          }
        }
      }
    }
    queue.trySend(termHandle to bytes)
  }

  fun closeTerminalWriteQueue(localId: String) {
    writeQueues.remove(localId)?.close()
    writeJobs.remove(localId)?.cancel()
  }

  fun clearAllTerminalWriteQueues() {
    writeQueues.values.forEach { it.close() }
    writeQueues.clear()
    writeJobs.values.forEach { it.cancel() }
    writeJobs.clear()
  }

  val preOpenDirtyRef = remember { java.util.concurrent.atomic.AtomicBoolean(false) }
  val preOpenGuardReadyAtMsRef = remember { java.util.concurrent.atomic.AtomicLong(Long.MAX_VALUE) }

  fun interceptGhostInputBytes(localId: String, raw: ByteArray): ByteArray {
    val emu = sessionMap[localId]?.emulator ?: return raw
    if (raw.isEmpty()) return raw
    val suggestOn = latestSettings.inlineSuggestEnabled
    val isRightArrow = raw.size == 3 &&
      raw[0] == 0x1b.toByte() &&
      (raw[1] == '['.code.toByte() || raw[1] == 'O'.code.toByte()) &&
      raw[2] == 'C'.code.toByte()
    val isCtrlRightArrow = raw.size == 6 &&
      raw[0] == 0x1b.toByte() &&
      raw[1] == '['.code.toByte() &&
      raw[2] == '1'.code.toByte() &&
      raw[3] == ';'.code.toByte() &&
      raw[4] == '5'.code.toByte() &&
      raw[5] == 'C'.code.toByte()
    if (suggestOn && (isRightArrow || isCtrlRightArrow) &&
      (termViewRef?.topRow ?: 0) == 0 && emu.canAcceptGhostAtCursor()
    ) {
      val accepted = if (isCtrlRightArrow) emu.consumeGhostNextWord() else emu.consumeGhostAll()
      if (accepted.isNotEmpty()) {
        termViewRef?.invalidate()
        return accepted.toByteArray(StandardCharsets.UTF_8)
      }
    }
    if (raw.size == 1) {
      val b = raw[0].toInt() and 0xFF
      if (b == 0x0D || b == 0x0A || b == 0x09 || b == 0x1B || b == 0x03) {
        emu.clearGhostSuggestion()
        termViewRef?.invalidate()
        return raw
      }
    } else if (raw.size >= 6 && raw[0] == 0x1b.toByte() && raw[1] == '['.code.toByte() && raw[raw.lastIndex] == '_'.code.toByte()) {
      val s = String(raw, StandardCharsets.UTF_8)
      if (s.startsWith("\u001B[27;") || s.startsWith("\u001B[13;") || s.startsWith("\u001B[9;")) {
        emu.clearGhostSuggestion()
        termViewRef?.invalidate()
        return raw
      }
    }
    if (suggestOn && (raw[0].toInt() and 0xFF) >= 0x20 && (raw[0].toInt() and 0xFF) != 0x7F &&
      emu.canAcceptGhostAtCursor()
    ) {
      val text = String(raw, StandardCharsets.UTF_8)
      var i = 0
      while (i < text.length) {
        val cp = text.codePointAt(i)
        emu.onLocalTypedChar(cp)
        i += Character.charCount(cp)
      }
      termViewRef?.invalidate()
    }
    return raw
  }

  fun sendBytesToActive(bytes: ByteArray) {
    val active = tabs.firstOrNull { it.localId == activeTabId } ?: return
    if (active.termHandle <= 0L || bytes.isEmpty()) return
    val isFocusReport = bytes.size == 3 &&
      bytes[0] == 0x1b.toByte() &&
      bytes[1] == '['.toByte() &&
      (bytes[2] == 'I'.toByte() || bytes[2] == 'O'.toByte())
    val outBytes = if (isFocusReport) bytes else interceptGhostInputBytes(active.localId, bytes)
    if (!isFocusReport) {
      preOpenDirtyRef.set(true)
    }
    enqueueTerminalWrite(active.localId, active.termHandle, outBytes)
  }

  fun sendUtf8ToActive(text: String) {
    if (text.isEmpty()) return
    sendBytesToActive(text.toByteArray(StandardCharsets.UTF_8))
  }

  fun syncInlineEditorToCompose() {
    editingTabTitleText = inlineTitleEditor.text
    inlineTitleCursor = inlineTitleEditor.cursor
    inlineTitleAnchor = inlineTitleEditor.anchor
  }

  fun readClipboardText(): String {
    val cm = context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager ?: return ""
    val cd = cm.primaryClip ?: return ""
    if (cd.itemCount <= 0) return ""
    val item = cd.getItemAt(0)
    val direct = item.text
    if (!direct.isNullOrEmpty()) return direct.toString()
    val uri = item.uri
    if (uri != null) {
      val mime = runCatching { context.contentResolver.getType(uri) }.getOrNull()
      if ((mime != null && mime.startsWith("image/")) || cd.description?.hasMimeType("image/*") == true) {
        return ""
      }
    }
    return item.coerceToText(context)?.toString().orEmpty()
  }

  fun readClipboardImageUri(): Uri? {
    val cm = context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager ?: return null
    val cd = cm.primaryClip ?: return null
    if (cd.itemCount <= 0) return null
    val uri = cd.getItemAt(0).uri ?: return null
    val mime = runCatching { context.contentResolver.getType(uri) }.getOrNull()
    return if ((mime != null && mime.startsWith("image/")) || cd.description?.hasMimeType("image/*") == true) {
      uri
    } else {
      null
    }
  }

  fun writeClipboardText(txt: String) {
    if (txt.isEmpty()) return
    val cm = context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager
    cm?.setPrimaryClip(ClipData.newPlainText("terminal", txt))
  }

  fun commitTextToActiveInput(text: String) {
    if (text.isEmpty()) return
    if (latestIsUnifiedInlineTitleEditing) {
      inlineTitleEditor.insertText(text)
      syncInlineEditorToCompose()
    } else {
      sendUtf8ToActive(text)
    }
  }

  val rimeController = remember {
    TerminalRimeInputController(
      engine = NativeRimeBridge,
      onModeChanged = { _, asciiPunct ->
        if (latestSettings.rimeAsciiPunct != asciiPunct) {
          val next = latestSettings.copy(rimeAsciiPunct = asciiPunct)
          termViewRef?.post { updateSettings(next) }
        }
      },
      onCommitAsync = { text ->
        if (text.isNotEmpty()) {
          commitTextToActiveInput(text)
        }
      },
    )
  }
  val rimeUiState by rimeController.uiState.collectAsStateWithLifecycle()
  var cursorAnchorLeftPx by remember { mutableIntStateOf(0) }
  var cursorAnchorTopPx by remember { mutableIntStateOf(0) }
  var cursorAnchorBottomPx by remember { mutableIntStateOf(0) }

  LaunchedEffect(settings.builtinChineseImeEnabled) {
    rimeController.enabled = settings.builtinChineseImeEnabled
    if (!settings.builtinChineseImeEnabled) {
      rimeController.cancelComposition()
      return@LaunchedEffect
    }
    if (rimeUiState.ready || rimeUiState.loading) return@LaunchedEffect
    rimeController.markLoading(true)
    val dirs = RimeAssetManager.ensureExtracted(context)
    if (dirs == null) {
      rimeController.markLoading(false, "词库资源缺失")
      return@LaunchedEffect
    }
    val ok = withContext(Dispatchers.IO) {
      NativeRimeBridge.initialize(
        sharedDataDir = dirs.sharedDir.absolutePath,
        userDataDir = dirs.userDir.absolutePath,
        prebuiltDataDir = dirs.prebuiltDir.absolutePath,
        stagingDir = dirs.stagingDir.absolutePath,
        fullCheck = false,
      )
    }
    if (ok) {
      rimeController.attachInitializedEngine(
        initialSchemaId = latestSettings.rimeSchemaId,
        initialChineseMode = false,
        initialAsciiPunct = latestSettings.rimeAsciiPunct,
      )
    } else {
      rimeController.markLoading(false, "输入法引擎初始化失败")
    }
  }
  LaunchedEffect(rimeUiState.ready, settings.rimeSchemaId) {
    if (rimeUiState.ready && rimeUiState.schemaId != settings.rimeSchemaId) {
      rimeController.selectSchema(settings.rimeSchemaId)
    }
  }
  LaunchedEffect(rimeUiState.ready, settings.rimeAsciiPunct) {
    if (rimeUiState.ready && rimeUiState.asciiPunct != settings.rimeAsciiPunct) {
      rimeController.setAsciiPunct(settings.rimeAsciiPunct)
    }
  }
  DisposableEffect(rimeController) {
    onDispose {
      rimeController.release()
    }
  }

  val finishEditTabTitleRef = remember { arrayOf<((Boolean) -> Unit)?>(null) }

  fun syncTranslatorModesForTab(localId: String? = latestActiveTabId) {
    val emu = localId?.let { sessionMap[it]?.emulator } ?: termViewRef?.mEmulator
    scancodeTranslator.applicationCursorKeys = emu?.isCursorKeysApplicationMode == true
    scancodeTranslator.win32InputMode = emu?.isWin32InputMode == true
  }

  fun dispatchHardwareScancode(
    sc: com.ldq.rdp.input.RdpScancode,
    isDown: Boolean,
    numLockOverride: Boolean? = null,
  ) {
    syncTranslatorModesForTab()
    val isModOrLock = RimeKeysym.isShiftScancode(sc) ||
      RimeKeysym.isCtrlScancode(sc) ||
      RimeKeysym.isAltScancode(sc) ||
      RimeKeysym.isMetaScancode(sc) ||
      RimeKeysym.isCapsLockScancode(sc) ||
      (!sc.extended && sc.code == 0x45)
    when (val res = rimeController.onScancodeEvent(sc, isDown, numLockOverride = numLockOverride)) {
      is RimeKeyResult.Consumed -> {
        if (isModOrLock) {
          scancodeTranslator.onScancodeEvent(sc, isDown = isDown, numLockOverride = numLockOverride)
        }
        val committed = res.commitText
        if (!committed.isNullOrEmpty()) {
          commitTextToActiveInput(committed)
        }
      }
      RimeKeyResult.PassThrough -> {
        if (latestIsUnifiedInlineTitleEditing) {
          scancodeTranslator.onScancodeEvent(sc, isDown = isDown, numLockOverride = numLockOverride)
          if (isModOrLock) return
          val mods = scancodeTranslator.currentModifiers()
          val action = inlineTitleEditor.handleScancode(
            sc = sc,
            isDown = isDown,
            shift = mods.shift,
            ctrl = mods.ctrl,
            alt = mods.alt,
            meta = mods.win,
            capsLock = scancodeTranslator.isCapsLockOn(),
            numLock = numLockOverride ?: scancodeTranslator.isNumLockOn(),
          )
          when (action) {
            InlineTitleKeyAction.Ignored -> Unit
            InlineTitleKeyAction.Handled -> syncInlineEditorToCompose()
            InlineTitleKeyAction.Commit -> finishEditTabTitleRef[0]?.invoke(true)
            InlineTitleKeyAction.Cancel -> finishEditTabTitleRef[0]?.invoke(false)
            is InlineTitleKeyAction.Copy -> writeClipboardText(action.text)
            is InlineTitleKeyAction.Cut -> {
              writeClipboardText(action.text)
              syncInlineEditorToCompose()
            }
            InlineTitleKeyAction.RequestPaste -> {
              val pasted = readClipboardText()
              if (pasted.isNotEmpty()) {
                inlineTitleEditor.insertText(pasted)
                syncInlineEditorToCompose()
              }
            }
          }
        } else {
          if (isDown && !sc.extended && sc.code == 0x2E) {
            val mods = scancodeTranslator.currentModifiers()
            if (mods.alt && mods.shift && !mods.ctrl && termViewRef?.isSelectingText == true) {
              val single = termViewRef?.selectedTextSingleLine.orEmpty()
              if (single.isNotEmpty()) {
                writeClipboardText(single)
                Toast.makeText(context, "已单行复制选中文本", Toast.LENGTH_SHORT).show()
              }
              termViewRef?.clearSelection()
              selectionText = ""
              showQuickActionPill = false
              return
            }
          }
          val bytes = scancodeTranslator.onScancodeEvent(sc, isDown = isDown, numLockOverride = numLockOverride)
          if (bytes.isNotEmpty()) {
            sendBytesToActive(bytes)
          }
        }
      }
    }
  }

  val accessoryKeyController = remember {
    AccessoryKeyController(
      sendKey = { sc, isDown ->
        syncTranslatorModesForTab()
        val bytes = scancodeTranslator.onScancodeEvent(sc, isDown = isDown)
        if (bytes.isNotEmpty()) sendBytesToActive(bytes)
      },
      sendText = { txt ->
        sendUtf8ToActive(txt)
      },
      onCtrlAltDel = null,
      onHeldModifiersChanged = { next ->
        heldModifiers = next
      },
    )
  }

  val pcKeyboardController = remember {
    VirtualPcKeyboardController(
      sendKey = { sc, isDown, numLockOn ->
        dispatchHardwareScancode(sc, isDown, numLockOverride = numLockOn)
      },
      onCtrlAltDel = null,
      onStateChanged = { next ->
        pcKeyboardVisualState = next
      },
    )
  }

  fun showSystemIme(show: Boolean) {
    val tv = termViewRef ?: return
    tv.setAllowSystemIme(show)
    val imm = context.getSystemService(Context.INPUT_METHOD_SERVICE) as? InputMethodManager
    if (show) {
      if (touchOverlayRef?.hasPointerCapture() == true) {
        touchOverlayRef?.releasePointerCapture()
      }
      tv.requestFocus()
      tv.post {
        if (!tv.isAttachedToWindow || activeKeyboardMode != ActiveScreenKeyboardMode.SYSTEM_IME) {
          return@post
        }
        tv.requestFocus()
        val imeAlreadyShown = androidx.core.view.ViewCompat.getRootWindowInsets(tv)
          ?.isVisible(androidx.core.view.WindowInsetsCompat.Type.ime()) == true
        if (!imeAlreadyShown) {
          imm?.restartInput(tv)
        }
        imm?.showSoftInput(tv, InputMethodManager.SHOW_IMPLICIT)
      }
    } else {
      imm?.hideSoftInputFromWindow(tv.windowToken, 0)
      if (settings.usePointerCapture) {
        touchOverlayRef?.requestFocus()
      }
    }
  }

  fun setKeyboardMode(target: ActiveScreenKeyboardMode) {
    if (activeKeyboardMode == target) {
      if (target == ActiveScreenKeyboardMode.SYSTEM_IME) {
        showSystemIme(true)
      }
      return
    }
    if (activeKeyboardMode == ActiveScreenKeyboardMode.SYSTEM_IME && target != ActiveScreenKeyboardMode.SYSTEM_IME) {
      accessoryKeyController.releaseAll()
      heldModifiers = SoftKeyboardHeldModifiers()
      showSystemIme(false)
    }
    if (activeKeyboardMode == ActiveScreenKeyboardMode.PC_KEYBOARD && target != ActiveScreenKeyboardMode.PC_KEYBOARD) {
      pcKeyboardController.releaseAll()
    }
    scancodeTranslator.resetModifiers()
    activeKeyboardMode = target
    when (target) {
      ActiveScreenKeyboardMode.SYSTEM_IME -> {
        rimeController.cancelComposition()
        showSystemIme(true)
      }
      ActiveScreenKeyboardMode.PC_KEYBOARD -> {
        showSystemIme(false)
        termViewRef?.requestFocus()
      }
      ActiveScreenKeyboardMode.NONE -> showSystemIme(false)
    }
  }

  // Track real soft-keyboard IME height & OS animation phase (ignore <80dp hardware-keyboard floating pills)
  val imeBottomPx = WindowInsets.ime.getBottom(density)
  val imeTargetBottomPx = WindowInsets.imeAnimationTarget.getBottom(density).toFloat()
  val imeSourceBottomPx = WindowInsets.imeAnimationSource.getBottom(density).toFloat()
  val navBarRawBottomPx = WindowInsets.navigationBars.getBottom(density)
  val gestureRawBottomPx = WindowInsets.mandatorySystemGestures.getBottom(density)
  // On gesture-bar devices (e.g. Samsung OneUI) navigationBars.bottom is 0 while mandatorySystemGestures covers the handle.
  // Add a compact clearance spacer so the bottom terminal row stays centered between the rule and screen bottom without hitting the handle.
  val navBottomPx = if (navBarRawBottomPx > 0) {
    navBarRawBottomPx
  } else if (gestureRawBottomPx > 0) {
    minOf(gestureRawBottomPx, with(density) { 5.dp.roundToPx() })
  } else {
    0
  }
  val statusTopPx = WindowInsets.statusBars.getTop(density)
  val tabBarHeightPx = with(density) { 44.dp.roundToPx() }
  val realSoftImeThresholdPx = with(density) { 80.dp.roundToPx() }
  var lastOpenImeHeightPx by remember { mutableFloatStateOf(0f) }
  var prevImeBottomPx by remember { mutableFloatStateOf(0f) }
  val imeBottomFloatPx = imeBottomPx.toFloat()
  val isImeVisible = (imeBottomPx - navBottomPx) > realSoftImeThresholdPx
  val imePhase = ImeViewportPanCalculator.resolveImeInsetsPhase(
    imeBottomPx = imeBottomFloatPx,
    imeTargetBottomPx = imeTargetBottomPx,
    imeSourceBottomPx = imeSourceBottomPx,
    rememberedOpenImeHeightPx = lastOpenImeHeightPx,
    prevImeBottomPx = prevImeBottomPx,
  )
  val imeRealOpening = imePhase.isOpening && (imePhase.fullImeHeightPx - navBottomPx) > realSoftImeThresholdPx
  val imeRealClosing = imePhase.isClosing && (imePhase.fullImeHeightPx - navBottomPx) > realSoftImeThresholdPx
  val effectiveImeEngaged = isImeVisible || imeRealOpening
  LaunchedEffect(imeBottomFloatPx, imeTargetBottomPx, imeSourceBottomPx, imePhase.isOpening, imePhase.isClosing, imePhase.fullImeHeightPx, isImeVisible) {
    prevImeBottomPx = imeBottomFloatPx
    if (imePhase.isOpening && imePhase.fullImeHeightPx > 0f) {
      lastOpenImeHeightPx = imePhase.fullImeHeightPx
    } else if (!imePhase.isOpening && !imePhase.isClosing && imeBottomFloatPx <= 0f) {
      lastOpenImeHeightPx = 0f
    } else if (imeTargetBottomPx <= 0f && imeSourceBottomPx <= 0f && isImeVisible && imeBottomFloatPx < lastOpenImeHeightPx - 1f) {
      // Handle targetless IME height shrink (e.g. closing suggestion/emoji row) so it does not stay stuck in isClosing.
      delay(120L)
      lastOpenImeHeightPx = imeBottomFloatPx
    }
  }

  // Keep activeKeyboardMode aligned if user hides system IME via OS Back gesture.
  val latestImeBottomPx by rememberUpdatedState(imeBottomPx)
  val latestImeRealOpening by rememberUpdatedState(imeRealOpening)
  var wasSystemImeVisiblyOpen by remember { mutableStateOf(false) }
  LaunchedEffect(activeKeyboardMode) {
    if (activeKeyboardMode != ActiveScreenKeyboardMode.SYSTEM_IME || (latestImeBottomPx - navBottomPx) <= realSoftImeThresholdPx) {
      wasSystemImeVisiblyOpen = false
    }
  }
  LaunchedEffect(isImeVisible, imeRealOpening, activeKeyboardMode) {
    if (isImeVisible) {
      wasSystemImeVisiblyOpen = true
    } else if (wasSystemImeVisiblyOpen && !imeRealOpening && activeKeyboardMode == ActiveScreenKeyboardMode.SYSTEM_IME) {
      wasSystemImeVisiblyOpen = false
      delay(280L)
      if (!latestImeRealOpening &&
        (latestImeBottomPx - navBottomPx) <= realSoftImeThresholdPx &&
        activeKeyboardMode == ActiveScreenKeyboardMode.SYSTEM_IME
      ) {
        setKeyboardMode(ActiveScreenKeyboardMode.NONE)
      }
    }
  }

  var rememberedAccessoryHeightPx by remember { mutableIntStateOf(0) }
  val defaultAccessoryHeightPx = with(density) { 40.dp.roundToPx() }
  val curAccessoryBarHeightPx = rememberedAccessoryHeightPx.takeIf { it > 0 } ?: defaultAccessoryHeightPx
  var standaloneAccessoryFallbackVisible by remember { mutableStateOf(false) }
  LaunchedEffect(activeKeyboardMode, isImeVisible, imeRealOpening, imeRealClosing) {
    if (activeKeyboardMode != ActiveScreenKeyboardMode.SYSTEM_IME || isImeVisible || imeRealOpening || imeRealClosing) {
      standaloneAccessoryFallbackVisible = false
    } else {
      delay(320L)
      if (activeKeyboardMode == ActiveScreenKeyboardMode.SYSTEM_IME && !isImeVisible && !imeRealOpening && !imeRealClosing) {
        standaloneAccessoryFallbackVisible = true
      }
    }
  }
  val showAccessoryBar =
    (activeKeyboardMode == ActiveScreenKeyboardMode.SYSTEM_IME || ((effectiveImeEngaged || imeRealClosing) && activeKeyboardMode != ActiveScreenKeyboardMode.PC_KEYBOARD)) &&
      !toolbarExpanded
  val accessoryRevealFraction = resolveFloatingAccessoryBarRevealFraction(
    imeVisible = isImeVisible,
    imeProgress = imePhase.progress,
    isImeOpening = imeRealOpening,
    isImeClosing = imeRealClosing,
    standaloneAccessoryFallbackVisible = standaloneAccessoryFallbackVisible,
  )

  val pcKeyboardEngaged = activeKeyboardMode == ActiveScreenKeyboardMode.PC_KEYBOARD && !toolbarExpanded
  val curConfig = LocalConfiguration.current
  val pcKeyboardHeightKey = remember(
    curConfig.screenWidthDp,
    curConfig.screenHeightDp,
    pcKeyboardPortraitExpanded,
    pcKeyboardTabletSideNumpad,
  ) {
    "${KEY_TERMINAL_PC_KB_HEIGHT_PREFIX}${curConfig.screenWidthDp}x${curConfig.screenHeightDp}_" +
      "${if (pcKeyboardPortraitExpanded) 1 else 0}_${if (pcKeyboardTabletSideNumpad) 1 else 0}"
  }
  var rememberedPcKeyboardHeightPx by remember(pcKeyboardHeightKey) {
    mutableIntStateOf(uiPrefs.getInt(pcKeyboardHeightKey, 0))
  }
  val defaultPcKeyboardHeightPx = with(density) { 276.dp.roundToPx() }
  val currentPcKeyboardHeightPx = (rememberedPcKeyboardHeightPx.takeIf { it > 0 } ?: defaultPcKeyboardHeightPx).toFloat()
  val latestRememberedPcKbHeightPx by rememberUpdatedState(rememberedPcKeyboardHeightPx)
  val latestCurrentPcKeyboardHeightPx by rememberUpdatedState(currentPcKeyboardHeightPx)
  val pcKeyboardRevealAnim = remember { Animatable(0f) }
  val pcKeyboardVisibleByAnim by remember { derivedStateOf { pcKeyboardRevealAnim.value > 0.001f } }
  val showPcKeyboard = (pcKeyboardEngaged || pcKeyboardVisibleByAnim) && !toolbarExpanded
  val isAnyKeyboardOpen =
    activeKeyboardMode != ActiveScreenKeyboardMode.NONE || isImeVisible

  val targetPcOverlapPx = if (pcKeyboardEngaged) {
    (currentPcKeyboardHeightPx - navBottomPx).roundToInt().coerceAtLeast(0)
  } else {
    0
  }
  val targetImeOverlapPx = if (effectiveImeEngaged || standaloneAccessoryFallbackVisible) {
    (imeBottomPx + curAccessoryBarHeightPx - navBottomPx).coerceAtLeast(0)
  } else {
    0
  }
  val targetKeyboardOverlapPx = maxOf(targetPcOverlapPx, targetImeOverlapPx)

  // Keep animation frame reads strictly inside graphicsLayer lambdas (or tiny leaf composables)
  // so 120Hz keyboard glides never recompose RemoteTerminalScreen. Bottom-aligned grid rows in
  // TerminalView keep the pre-resize snapshot and resized terminal aligned to the exact same baseline.
  var settledKeyboardOverlapPx by remember { mutableIntStateOf(0) }
  var resizeHoldBitmap by remember { mutableStateOf<ImageBitmap?>(null) }
  var preOpenFullBitmap by remember { mutableStateOf<ImageBitmap?>(null) }
  var resizeHoldOffsetY by remember { mutableFloatStateOf(0f) }
  var pcKeyboardClosingHold by remember { mutableStateOf(false) }
  var systemImeCurtainClosing by remember { mutableStateOf(false) }
  val lastTerminalTextChangeAtMsRef = remember { java.util.concurrent.atomic.AtomicLong(0L) }
  var resizeHoldJob by remember { mutableStateOf<Job?>(null) }
  val resizeHoldScope = rememberCoroutineScope()
  LaunchedEffect(
    activeTabId,
    activeColorScheme,
    settings.fontSizePt,
    settings.lineHeight,
    settings.cellWidth,
    settings.themeOverride,
    curConfig.screenWidthDp,
    curConfig.screenHeightDp,
  ) {
    preOpenFullBitmap = null
    preOpenDirtyRef.set(true)
    preOpenGuardReadyAtMsRef.set(Long.MAX_VALUE)
  }

  fun captureTermSnapshot(tv: TerminalView?): ImageBitmap? {
    if (tv == null || tv.width <= 0 || tv.height <= 0) return null
    return runCatching {
      val bmp = Bitmap.createBitmap(tv.width, tv.height, Bitmap.Config.ARGB_8888)
      val c = AndroidCanvas(bmp)
      tv.draw(c)
      bmp.asImageBitmap()
    }.getOrNull()
  }

  suspend fun awaitRemoteResizeRepaint(startMs: Long, isAlt: Boolean, quietMs: Long, maxWaitMs: Long) {
    val activeOnline = (tabs.firstOrNull { it.localId == latestActiveTabId }?.termHandle ?: 0L) > 0L
    if (!activeOnline) return
    val minWaitMs = if (isAlt) 45L else 30L
    while (SystemClock.uptimeMillis() - startMs < maxWaitMs) {
      delay(16L)
      val lastChange = lastTerminalTextChangeAtMsRef.get()
      val now = SystemClock.uptimeMillis()
      if (lastChange > startMs && now - lastChange >= quietMs && now - startMs >= minWaitMs) {
        break
      }
    }
  }

  fun commitOpenResizeShield(nextOverlapPx: Int, holdOffsetY: Float) {
    if (settledKeyboardOverlapPx == nextOverlapPx) return
    val tv = termViewRef
    val snap = captureTermSnapshot(tv)
    val capturedPreOpen = settledKeyboardOverlapPx == 0 && nextOverlapPx > 0 && snap != null
    if (capturedPreOpen) {
      // Reuse the full-height pre-open snapshot as the curtain backing when the OS IME later closes
      // ONLY if neither user input nor remote output mutated the screen while the keyboard was open.
      preOpenFullBitmap = snap
      preOpenDirtyRef.set(false)
      preOpenGuardReadyAtMsRef.set(Long.MAX_VALUE)
    }
    val startMs = SystemClock.uptimeMillis()
    val isAlt = tv?.mEmulator?.isAlternateBufferActive == true
    resizeHoldJob?.cancel()
    if (snap != null) {
      resizeHoldOffsetY = holdOffsetY
      resizeHoldBitmap = snap
      resizeHoldJob = resizeHoldScope.launch {
        awaitRemoteResizeRepaint(
          startMs = startMs,
          isAlt = isAlt,
          quietMs = 35L,
          maxWaitMs = if (isAlt) 260L else 95L,
        )
        resizeHoldBitmap = null
        if (capturedPreOpen) {
          // Allow trailing packets from the open resize itself to finish, then treat any newer output as dirty.
          preOpenGuardReadyAtMsRef.set(SystemClock.uptimeMillis() + 80L)
        }
      }
    }
    settledKeyboardOverlapPx = nextOverlapPx
  }

  // Built-in PC keyboard open/close choreography:
  // - Open: smooth zero-recomposition GPU rise -> snapshot shield -> single short-height resize.
  // - Close: curtain reveal — keep keyboard & top snapshot still while resizing/repainting full height
  //   behind them, then drop the snapshot and slide the keyboard down to unveil the finished screen.
  LaunchedEffect(pcKeyboardEngaged, toolbarExpanded) {
    resizeHoldJob?.cancel()
    if (pcKeyboardEngaged) {
      pcKeyboardClosingHold = false
      resizeHoldBitmap = null
      if (pcKeyboardRevealAnim.value < 1f) {
        // Wait for VirtualPcKeyboard's initial composition & measurement before starting the clock
        // so first-open layout cost never eats into the 180ms slide or jumps from 276dp -> real height.
        withFrameNanos { }
        if (latestRememberedPcKbHeightPx <= 0) {
          withFrameNanos { }
        }
        pcKeyboardRevealAnim.animateTo(
          targetValue = 1f,
          animationSpec = tween(durationMillis = 180, easing = FastOutSlowInEasing),
        )
      }
      val desired = (latestCurrentPcKeyboardHeightPx - navBottomPx).roundToInt().coerceAtLeast(0)
      if (settledKeyboardOverlapPx != desired) {
        val holdOffset = (settledKeyboardOverlapPx - desired).toFloat()
        commitOpenResizeShield(nextOverlapPx = desired, holdOffsetY = holdOffset)
      }
    } else if (pcKeyboardRevealAnim.value > 0f) {
      val switchingToIme = effectiveImeEngaged
      val activeOnline = (tabs.firstOrNull { it.localId == latestActiveTabId }?.termHandle ?: 0L) > 0L
      if (!toolbarExpanded && !switchingToIme && settledKeyboardOverlapPx > 0 && activeOnline) {
        val tv = termViewRef
        val snap = captureTermSnapshot(tv)
        val isAlt = tv?.mEmulator?.isAlternateBufferActive == true
        val startMs = SystemClock.uptimeMillis()
        pcKeyboardClosingHold = true
        if (snap != null) {
          resizeHoldOffsetY = 0f
          resizeHoldBitmap = snap
        }
        settledKeyboardOverlapPx = 0
        awaitRemoteResizeRepaint(
          startMs = startMs,
          isAlt = isAlt,
          quietMs = 35L,
          maxWaitMs = if (isAlt) 220L else 90L,
        )
        resizeHoldBitmap = null
        pcKeyboardClosingHold = false
        withFrameNanos { }
      } else {
        pcKeyboardClosingHold = false
        resizeHoldBitmap = null
        if (!switchingToIme && toolbarExpanded) {
          settledKeyboardOverlapPx = 0
        }
      }
      pcKeyboardRevealAnim.animateTo(
        targetValue = 0f,
        animationSpec = tween(durationMillis = 160, easing = FastOutSlowInEasing),
      )
      if (!switchingToIme && settledKeyboardOverlapPx != 0) {
        settledKeyboardOverlapPx = 0
      }
      if (!switchingToIme) {
        preOpenFullBitmap = null
      }
    } else {
      pcKeyboardClosingHold = false
    }
  }

  // Handle system IME transitions & in-place keyboard height changes (e.g. toggling portrait expand / numpad)
  // without colliding with the built-in PC keyboard coroutine.
  val imeCloseCommitDeltaPx = with(density) { 12.dp.roundToPx() }
  LaunchedEffect(
    pcKeyboardEngaged,
    isImeVisible,
    imeRealOpening,
    imeRealClosing,
    imePhase.isAnimating,
    imeSourceBottomPx,
    imeBottomFloatPx,
    lastOpenImeHeightPx,
    standaloneAccessoryFallbackVisible,
    targetKeyboardOverlapPx,
  ) {
    if (pcKeyboardClosingHold || systemImeCurtainClosing || pcKeyboardRevealAnim.isRunning) {
      return@LaunchedEffect
    }
    if (pcKeyboardEngaged && pcKeyboardRevealAnim.value < 1f) {
      // Opening coroutine is waiting on initial frame layout before animateTo(1f); do NOT resize early.
      return@LaunchedEffect
    }
    if (pcKeyboardEngaged && !isImeVisible) {
      if (targetPcOverlapPx > 0 && settledKeyboardOverlapPx != targetPcOverlapPx) {
        val holdOffset = (settledKeyboardOverlapPx - targetPcOverlapPx).toFloat()
        commitOpenResizeShield(nextOverlapPx = targetPcOverlapPx, holdOffsetY = holdOffset)
      }
      return@LaunchedEffect
    }
    if (!pcKeyboardEngaged && pcKeyboardRevealAnim.value > 0f && !isImeVisible) {
      return@LaunchedEffect
    }
    val shouldCurtainCloseIme =
      !pcKeyboardEngaged &&
        settledKeyboardOverlapPx > 0 &&
        ((imeRealClosing && (imeSourceBottomPx > 0f || !isImeVisible || imeBottomFloatPx < lastOpenImeHeightPx - imeCloseCommitDeltaPx)) ||
          (!isImeVisible && !imeRealOpening && !standaloneAccessoryFallbackVisible))
    if (shouldCurtainCloseIme) {
      val tv = termViewRef
      val startMs = SystemClock.uptimeMillis()
      val isAlt = tv?.mEmulator?.isAlternateBufferActive == true
      resizeHoldJob?.cancel()
      val fullSnap = preOpenFullBitmap
      val canUsePreOpen = !preOpenDirtyRef.get() && isAlt && fullSnap != null && tv != null && fullSnap.width == tv.width
      preOpenFullBitmap = null
      preOpenDirtyRef.set(false)
      preOpenGuardReadyAtMsRef.set(Long.MAX_VALUE)
      if (canUsePreOpen && fullSnap != null) {
        // Only reuse the saved full-height frame when nothing changed while the OS IME was open;
        // otherwise repaint live so we never flash stale conversation/TUI content.
        resizeHoldOffsetY = 0f
        resizeHoldBitmap = fullSnap
        resizeHoldJob = resizeHoldScope.launch {
          awaitRemoteResizeRepaint(
            startMs = startMs,
            isAlt = true,
            quietMs = 35L,
            maxWaitMs = 220L,
          )
          resizeHoldBitmap = null
        }
      } else {
        resizeHoldBitmap = null
      }
      settledKeyboardOverlapPx = 0
      return@LaunchedEffect
    }
    if (imeRealOpening && imePhase.isAnimating) {
      // Wait for the OS IME rise animation to settle before resizing TerminalView once.
      return@LaunchedEffect
    }
    if (imeRealClosing) {
      return@LaunchedEffect
    }
    if ((isImeVisible && !imePhase.isAnimating) || standaloneAccessoryFallbackVisible) {
      delay(40L)
      if (settledKeyboardOverlapPx != targetKeyboardOverlapPx) {
        val holdOffset = (settledKeyboardOverlapPx - targetKeyboardOverlapPx).toFloat()
        commitOpenResizeShield(nextOverlapPx = targetKeyboardOverlapPx, holdOffsetY = holdOffset)
      }
    }
  }

  LaunchedEffect(toolbarExpanded, showShortcutEditor, showGestureGuide, showCredDialog, pcKeyboardEngaged) {
    if (!pcKeyboardEngaged || toolbarExpanded || showShortcutEditor || showGestureGuide || showCredDialog) {
      pcKeyboardController.releaseAll()
    }
    if (toolbarExpanded || showShortcutEditor || showGestureGuide || showCredDialog) {
      accessoryKeyController.releaseAll()
    }
  }

  fun copyTextToClipboard(txt: String, notify: Boolean = true, singleLine: Boolean = false) {
    if (txt.isEmpty()) return
    writeClipboardText(txt)
    if (notify) {
      Toast.makeText(context, if (singleLine) "已单行复制选中文本" else "已复制选中文本", Toast.LENGTH_SHORT).show()
    }
  }

  fun stageAndPasteImageUriToActive(uri: Uri, onDone: Runnable? = null) {
    val th = tunnelHandle
    val targetTabId = activeTabId
    val targetTab = tabs.firstOrNull { it.localId == targetTabId }
    if (th <= 0L || targetTab == null || targetTab.status != "connected") {
      onDone?.run()
      Toast.makeText(context, "当前终端尚未连接", Toast.LENGTH_SHORT).show()
      return
    }
    val sid = targetTab.sessionId
    Toast.makeText(context, "正在上传粘贴图片...", Toast.LENGTH_SHORT).show()
    fontImportScope.launch {
      var tmpFile: File? = null
      try {
        val prepared = withContext(Dispatchers.IO) {
          try {
            val mime = runCatching { context.contentResolver.getType(uri) }.getOrNull()?.lowercase().orEmpty()
            val ext = when {
              mime.contains("jpeg") || mime.contains("jpg") -> ".jpg"
              mime.contains("webp") -> ".webp"
              mime.contains("gif") -> ".gif"
              mime.contains("png") -> ".png"
              else -> ".png"
            }
            val needsPngConvert = mime.isNotEmpty() &&
              !mime.contains("png") && !mime.contains("jpeg") && !mime.contains("jpg") &&
              !mime.contains("webp") && !mime.contains("gif")
            val out = File(context.cacheDir, "ldq-term-paste-${System.currentTimeMillis()}$ext")
            val maxBytes = 20L * 1024L * 1024L
            context.contentResolver.openInputStream(uri)?.use { ins ->
              if (needsPngConvert) {
                val bmp = android.graphics.BitmapFactory.decodeStream(ins)
                  ?: error("无法解码剪贴板图片")
                try {
                  out.outputStream().use { fos ->
                    if (!bmp.compress(Bitmap.CompressFormat.PNG, 100, fos)) {
                      error("图片编码 PNG 失败")
                    }
                  }
                } finally {
                  bmp.recycle()
                }
              } else {
                var total = 0L
                val buf = ByteArray(64 * 1024)
                out.outputStream().use { fos ->
                  while (true) {
                    val n = ins.read(buf)
                    if (n <= 0) break
                    total += n
                    if (total > maxBytes) error("图片超过 20 MB 上限")
                    fos.write(buf, 0, n)
                  }
                }
              }
            } ?: error("无法读取剪贴板图片")
            if (out.length() <= 0L) error("剪贴板图片为空")
            if (out.length() > maxBytes) error("图片超过 20 MB 上限")
            out
          } finally {
            onDone?.run()
          }
        }
        tmpFile = prepared
        val res = withContext(Dispatchers.IO) {
          tunnelManager.terminalStagePaste(th, sid, prepared.absolutePath, "image")
        }
        if (res.ok && res.pasteText.isNotEmpty()) {
          val targetSession = sessionMap[targetTabId]
          if (targetSession?.emulator != null) {
            targetSession.emulator.clearGhostSuggestion()
            targetSession.emulator.paste(res.pasteText)
            termViewRef?.invalidate()
          } else {
            sendUtf8ToActive(res.pasteText)
          }
          Toast.makeText(context, "已上传并粘贴图片路径", Toast.LENGTH_SHORT).show()
        } else {
          Toast.makeText(context, res.error.ifBlank { "上传粘贴图片失败" }, Toast.LENGTH_SHORT).show()
        }
      } catch (e: Exception) {
        Toast.makeText(context, e.message ?: "粘贴图片失败", Toast.LENGTH_SHORT).show()
      } finally {
        runCatching { tmpFile?.delete() }
      }
    }
  }

  fun collapseMultilineForPaste(raw: String): String {
    var norm = raw.replace("\r\n", "\n").replace('\r', '\n')
    while (norm.endsWith('\n')) {
      norm = norm.dropLast(1)
    }
    val sb = StringBuilder(norm.length)
    val parts = norm.split('\n')
    for (idx in parts.indices) {
      var seg = parts[idx]
      val hasMore = idx + 1 < parts.size
      if (sb.isNotEmpty()) {
        seg = seg.trimStart(' ', '\t')
      }
      if (hasMore && seg.endsWith('\\')) {
        seg = seg.dropLast(1).trimEnd(' ', '\t')
      }
      if (seg.isNotEmpty()) {
        if (sb.isNotEmpty() && sb[sb.length - 1] != ' ' && sb[sb.length - 1] != '\t') {
          sb.append(' ')
        }
        sb.append(seg)
      }
    }
    return sb.toString()
  }

  fun performPasteTextToActive(txt: String) {
    if (txt.isEmpty()) return
    val active = activeTabId?.let { sessionMap[it] }
    if (active?.emulator != null) {
      active.emulator.clearGhostSuggestion()
      active.emulator.paste(txt)
      termViewRef?.invalidate()
    } else {
      sendUtf8ToActive(txt)
    }
  }

  fun pasteClipboardToActive() {
    val txt = readClipboardText()
    if (txt.isEmpty()) {
      val imgUri = readClipboardImageUri()
      if (imgUri != null && !latestIsUnifiedInlineTitleEditing) {
        stageAndPasteImageUriToActive(imgUri, null)
        return
      }
      Toast.makeText(context, "剪贴板为空", Toast.LENGTH_SHORT).show()
      return
    }
    if (latestIsUnifiedInlineTitleEditing) {
      inlineTitleEditor.insertText(txt)
      syncInlineEditorToCompose()
      return
    }
    val active = activeTabId?.let { sessionMap[it] }
    val bracketed = active?.emulator?.isBracketedPasteMode == true
    if (!bracketed && (txt.contains('\n') || txt.contains('\r'))) {
      pendingUnsafePasteText = txt
      return
    }
    performPasteTextToActive(txt)
  }

  fun copySelectionFromTerminal(singleLine: Boolean = false) {
    val cleaned = if (singleLine) {
      termViewRef?.selectedTextSingleLine.orEmpty()
    } else {
      termViewRef?.selectedText.orEmpty()
    }
    if (cleaned.isNotEmpty()) {
      copyTextToClipboard(cleaned, notify = true, singleLine = singleLine)
    } else {
      Toast.makeText(context, "当前未选中文本", Toast.LENGTH_SHORT).show()
    }
    termViewRef?.clearSelection()
    selectionText = ""
    showQuickActionPill = false
  }

  fun detachAllAndExit() {
    rimeController.cancelComposition()
    touchOverlayRef?.shutdownBeforeDetach()
    setKeyboardMode(ActiveScreenKeyboardMode.NONE)
    pollJobs.values.forEach { it.cancel() }
    pollJobs.clear()
    activeStreamHandle.clear()
    clearAllTerminalWriteQueues()
    sessionMap.values.forEach { it.finishIfRunning() }
    sessionMap.clear()
    val handles = tabs.map { it.termHandle }.filter { it > 0L }
    if (handles.isNotEmpty()) {
      kotlinx.coroutines.CoroutineScope(Dispatchers.IO).launch {
        handles.forEach { h -> tunnelManager.terminalClose(h, kill = false) }
      }
    }
    onClose()
  }

  val latestActiveKeyboardMode by rememberUpdatedState(activeKeyboardMode)
  val latestIsAnyKeyboardOpen by rememberUpdatedState(isAnyKeyboardOpen)

  // App-initiated system IME dismiss (accessory bar 收起, floating button, Back button):
  // mirror the built-in PC keyboard curtain reveal — keep the OS IME visible while resizing
  // and repainting full height behind a snapshot, then hide the IME onto the finished screen.
  fun dismissSystemImeWithCurtain() {
    if (systemImeCurtainClosing) return
    val tv = termViewRef
    val activeOnline = (tabs.firstOrNull { it.localId == latestActiveTabId }?.termHandle ?: 0L) > 0L
    if (!pcKeyboardEngaged && settledKeyboardOverlapPx > 0 && activeOnline && isImeVisible && tv != null) {
      val snap = captureTermSnapshot(tv)
      val isAlt = tv.mEmulator?.isAlternateBufferActive == true
      val startMs = SystemClock.uptimeMillis()
      resizeHoldJob?.cancel()
      systemImeCurtainClosing = true
      preOpenFullBitmap = null
      preOpenDirtyRef.set(false)
      preOpenGuardReadyAtMsRef.set(Long.MAX_VALUE)
      if (snap != null) {
        resizeHoldOffsetY = 0f
        resizeHoldBitmap = snap
      }
      settledKeyboardOverlapPx = 0
      resizeHoldJob = resizeHoldScope.launch {
        try {
          awaitRemoteResizeRepaint(
            startMs = startMs,
            isAlt = isAlt,
            quietMs = if (isAlt) 45L else 35L,
            maxWaitMs = if (isAlt) 280L else 95L,
          )
          // Let TerminalView draw its freshly repainted full-height frame at translationY=-liveOverlap
          // behind the snapshot BEFORE dropping the snapshot and hiding the IME together.
          withFrameNanos { }
        } finally {
          resizeHoldBitmap = null
          systemImeCurtainClosing = false
          if (latestActiveKeyboardMode == ActiveScreenKeyboardMode.SYSTEM_IME) {
            setKeyboardMode(ActiveScreenKeyboardMode.NONE)
          }
        }
      }
    } else {
      setKeyboardMode(ActiveScreenKeyboardMode.NONE)
    }
  }

  val latestHasPhysicalMouse by rememberUpdatedState(hasPhysicalMouse)
  val latestModalSuspendsCapture by rememberUpdatedState(
    menuExpanded || showShortcutEditor || showGestureGuide || showCredDialog || showAccessibilityGuide,
  )

  fun restoreFocusAfterTitleEdit(closingPcKeyboard: Boolean = false) {
    val overlay = touchOverlayRef
    val keepOverlayCapture =
      latestActiveKeyboardMode != ActiveScreenKeyboardMode.SYSTEM_IME &&
        latestSettings.usePointerCapture &&
        latestHasPhysicalMouse &&
        !latestModalSuspendsCapture &&
        (!latestIsAnyKeyboardOpen || closingPcKeyboard)
    if (keepOverlayCapture && overlay != null) {
      if (!overlay.hasFocus()) overlay.requestFocus()
      if (!overlay.hasPointerCapture()) {
        overlay.requestPointerCaptureIfEligible("tab_rename_done")
      }
    } else if (!closingPcKeyboard) {
      termViewRef?.requestFocus()
    }
  }

  BackHandler {
    when {
      editingTabId != null -> {
        if (latestIsUnifiedInlineTitleEditing && rimeUiState.isComposing) {
          rimeController.cancelComposition()
        } else {
          val imm = context.getSystemService(Context.INPUT_METHOD_SERVICE) as? InputMethodManager
          val wasSysIme = latestUseSystemImeForTabRename
          editingTabId = null
          imeWasVisibleWhileEditingTab = false
          val closePcKb = openedPcKeyboardForTabRename
          openedPcKeyboardForTabRename = false
          rimeController.cancelComposition()
          if (closePcKb && activeKeyboardMode == ActiveScreenKeyboardMode.PC_KEYBOARD) {
            setKeyboardMode(ActiveScreenKeyboardMode.NONE)
          } else if (wasSysIme && activeKeyboardMode != ActiveScreenKeyboardMode.SYSTEM_IME) {
            imm?.hideSoftInputFromWindow(hostView.windowToken, 0)
            softwareKeyboardController?.hide()
          }
          restoreFocusAfterTitleEdit(closingPcKeyboard = closePcKb)
        }
      }
      toolbarExpanded -> toolbarExpanded = false
      isAnyKeyboardOpen -> {
        if (activeKeyboardMode == ActiveScreenKeyboardMode.SYSTEM_IME) {
          dismissSystemImeWithCurtain()
        } else {
          setKeyboardMode(ActiveScreenKeyboardMode.NONE)
        }
      }
      selectionText.isNotEmpty() || showQuickActionPill -> {
        selectionText = ""
        showQuickActionPill = false
        termViewRef?.clearSelection()
      }
      else -> detachAllAndExit()
    }
  }

  DisposableEffect(Unit) {
    onDispose {
      touchOverlayRef?.shutdownBeforeDetach()
      touchOverlayRef = null
      pollJobs.values.forEach { it.cancel() }
      pollJobs.clear()
      clearAllTerminalWriteQueues()
      sessionMap.values.forEach { it.finishIfRunning() }
      sessionMap.clear()
      val handles = tabs.map { it.termHandle }.filter { it > 0L }
      if (handles.isNotEmpty()) {
        kotlinx.coroutines.CoroutineScope(Dispatchers.IO).launch {
          handles.forEach { h -> tunnelManager.terminalClose(h, kill = false) }
        }
      }
      termViewRef?.setTerminalCursorBlinkerState(false, false)
      termViewRef = null
    }
  }

  fun updateTab(localId: String, transform: (AndroidTerminalTab) -> AndroidTerminalTab) {
    val idx = tabs.indexOfFirst { it.localId == localId }
    if (idx >= 0) {
      tabs[idx] = transform(tabs[idx])
    }
  }

  fun handleTabAlert(localId: String, isBell: Boolean, title: String, body: String) {
    val tab = tabs.firstOrNull { it.localId == localId }
    val markUnread = notifyDispatcher.dispatch(
      tabLocalId = localId,
      tabTitle = tab?.title.orEmpty(),
      hostName = latestProfile.name,
      isBell = isBell,
      title = title,
      body = body,
      isActiveTab = latestActiveTabId == localId,
      isAppForeground = lifecycleOwner.lifecycle.currentState.isAtLeast(Lifecycle.State.RESUMED),
      settings = latestSettings,
    )
    if (markUnread) {
      updateTab(localId) { cur -> if (cur.hasNotification) cur else cur.copy(hasNotification = true) }
    }
  }

  fun finishEditTabTitle(commit: Boolean) {
    val targetId = editingTabId ?: return
    val rawText = if (latestUseSystemImeForTabRename) editingTabTitleText else inlineTitleEditor.text
    val shouldClosePcKb = openedPcKeyboardForTabRename
    val wasSystemImeRename = latestUseSystemImeForTabRename
    openedPcKeyboardForTabRename = false
    editingTabId = null
    imeWasVisibleWhileEditingTab = false
    rimeController.cancelComposition()
    if (commit) {
      val trimmed = rawText.trim()
      val tab = tabs.firstOrNull { it.localId == targetId }
      if (tab != null) {
        if (trimmed.isEmpty()) {
          updateTab(targetId) { it.copy(customTitle = null, title = it.autoTitle) }
          if (tab.sessionId.isNotBlank()) {
            customTitleCache.remove(tab.sessionId)
            saveTerminalCustomTitle(uiPrefs, latestProfile.id, tab.sessionId, null)
          }
        } else {
          updateTab(targetId) { it.copy(customTitle = trimmed, title = trimmed) }
          if (tab.sessionId.isNotBlank()) {
            customTitleCache[tab.sessionId] = trimmed
            saveTerminalCustomTitle(uiPrefs, latestProfile.id, tab.sessionId, trimmed)
          }
        }
        val h = latestTunnelHandle
        val sid = tab.sessionId
        if (sid.isNotBlank() && h > 0L) {
          scope.launch {
            val resp = withContext(Dispatchers.IO) { tunnelManager.terminalRename(h, sid, trimmed) }
            val updated = resp.session
            if (resp.ok && updated != null && updated.title.isNotBlank()) {
              updateTab(targetId) { cur ->
                if (trimmed.isEmpty() || !updated.customTitle) {
                  customTitleCache.remove(sid)
                  saveTerminalCustomTitle(uiPrefs, latestProfile.id, sid, null)
                  val normalized = normalizeAutoTitle(updated.title)
                  cur.copy(autoTitle = normalized, customTitle = null, title = normalized)
                } else {
                  customTitleCache[sid] = updated.title
                  saveTerminalCustomTitle(uiPrefs, latestProfile.id, sid, updated.title)
                  cur.copy(customTitle = updated.title, title = updated.title)
                }
              }
            }
          }
        }
      }
    }
    if (shouldClosePcKb && activeKeyboardMode == ActiveScreenKeyboardMode.PC_KEYBOARD) {
      setKeyboardMode(ActiveScreenKeyboardMode.NONE)
    } else if (wasSystemImeRename && activeKeyboardMode != ActiveScreenKeyboardMode.SYSTEM_IME) {
      val imm = context.getSystemService(Context.INPUT_METHOD_SERVICE) as? InputMethodManager
      imm?.hideSoftInputFromWindow(hostView.windowToken, 0)
      softwareKeyboardController?.hide()
    }
    restoreFocusAfterTitleEdit(closingPcKeyboard = shouldClosePcKb)
  }
  finishEditTabTitleRef[0] = ::finishEditTabTitle

  fun getOrCreateSession(localId: String): TerminalSession {
    return sessionMap.getOrPut(localId) {
      val client = object : TerminalSessionClient {
        override fun onTextChanged(changedSession: TerminalSession) {
          if (latestActiveTabId == localId) {
            val nowMs = SystemClock.uptimeMillis()
            lastTerminalTextChangeAtMsRef.set(nowMs)
            if (nowMs >= preOpenGuardReadyAtMsRef.get()) {
              preOpenDirtyRef.set(true)
            }
            scancodeTranslator.applicationCursorKeys = changedSession.emulator?.isCursorKeysApplicationMode == true
            scancodeTranslator.win32InputMode = changedSession.emulator?.isWin32InputMode == true
            termViewRef?.onScreenUpdated()
          }
        }

        override fun onTitleChanged(changedSession: TerminalSession) {
          val rawTitle = changedSession.title?.trim().orEmpty()
          if (rawTitle.isNotEmpty()) {
            val nextTitle = normalizeAutoTitle(rawTitle)
            updateTab(localId) { cur ->
              if (cur.customTitle.isNullOrBlank() && cur.termHandle == 0L) {
                cur.copy(autoTitle = nextTitle, title = nextTitle)
              } else {
                cur.copy(autoTitle = nextTitle)
              }
            }
          }
        }

        override fun onSessionFinished(finishedSession: TerminalSession) = Unit

        override fun onCopyTextToClipboard(session: TerminalSession, text: String?) {
          if (!text.isNullOrEmpty()) copyTextToClipboard(text)
        }

        override fun onPasteTextFromClipboard(session: TerminalSession?) {
          pasteClipboardToActive()
        }

        override fun onBell(session: TerminalSession) =
          handleTabAlert(localId, isBell = true, title = "", body = "")

        override fun onTerminalNotification(session: TerminalSession, title: String, body: String) =
          handleTabAlert(localId, isBell = false, title = title, body = body)

        override fun onColorsChanged(session: TerminalSession) {
          if (latestActiveTabId == localId) {
            termViewRef?.invalidate()
          }
        }

        override fun onTerminalCursorStateChange(state: Boolean) {
          if (latestActiveTabId == localId) {
            termViewRef?.setTerminalCursorBlinkerState(state, true)
          }
        }

        override fun setTerminalShellPid(session: TerminalSession, pid: Int) = Unit

        override fun getTerminalCursorStyle(): Int = cursorStyleToTermuxInt(latestSettings.cursorStyle)

        override fun logError(tag: String?, message: String?) = Unit
        override fun logWarn(tag: String?, message: String?) = Unit
        override fun logInfo(tag: String?, message: String?) = Unit
        override fun logDebug(tag: String?, message: String?) = Unit
        override fun logVerbose(tag: String?, message: String?) = Unit
        override fun logStackTraceWithMessage(tag: String?, message: String?, e: Exception?) = Unit
        override fun logStackTrace(tag: String?, e: Exception?) = Unit
        override fun hasLogLevelDebug(): Boolean = false
        override fun hasLogLevelVerbose(): Boolean = false
      }
      val transport = object : TerminalSession.RemoteTransport {
        override fun sendToRemote(data: ByteArray, offset: Int, count: Int) {
          val tab = tabs.firstOrNull { it.localId == localId } ?: return
          if (tab.termHandle <= 0L || count <= 0) return
          val slice = if (offset == 0 && count == data.size) data.copyOf() else data.copyOfRange(offset, offset + count)
          accessoryKeyController.flushPendingModifiers()
          syncTranslatorModesForTab(localId)
          val finalBytes = scancodeTranslator.applyModifiersToBytes(
            raw = slice,
            extraHeld = accessoryKeyController.currentHeldModifiers(),
          )
          val outBytes = interceptGhostInputBytes(localId, finalBytes)
          val th = tab.termHandle
          enqueueTerminalWrite(localId, th, outBytes)
        }

        override fun resizeRemote(columns: Int, rows: Int, cellWidthPixels: Int, cellHeightPixels: Int) {
          val c = columns.coerceIn(20, 500)
          val r = rows.coerceIn(5, 200)
          val next = c to r
          paneDims[localId] = next
          val tab = tabs.firstOrNull { it.localId == localId } ?: return
          if (tab.termHandle > 0L) {
            if (sentDims[localId] == next) return
            sentDims[localId] = next
            val th = tab.termHandle
            scope.launch(Dispatchers.IO) {
              tunnelManager.terminalResize(th, c, r)
            }
          }
        }
      }
      TerminalSession(2500, client, transport)
    }
  }

  fun attachSessionToView(localId: String) {
    val tv = termViewRef ?: return
    val session = getOrCreateSession(localId)
    tv.attachSession(session)
    tv.applyColorSchemeToSession(session)
    session.emulator?.setLockCursorStyle(true)
    tv.setCursorStyleCode(cursorStyleToTermuxInt(latestSettings.cursorStyle))
    tv.setTerminalCursorBlinkerState(true, true)
    scancodeTranslator.applicationCursorKeys = session.emulator?.isCursorKeysApplicationMode == true
    scancodeTranslator.win32InputMode = session.emulator?.isWin32InputMode == true
  }

  fun claimActiveTabSize(force: Boolean = false) {
    val activeId = latestActiveTabId ?: return
    val active = tabs.firstOrNull { it.localId == activeId } ?: return
    if (active.status != "connected" || active.termHandle <= 0L) return
    val now = android.os.SystemClock.elapsedRealtime()
    if (!force && (now - lastClaimSizeMs[0]) < 400L) return
    lastClaimSizeMs[0] = now
    val tv = termViewRef
    val measured = if (tv != null && tv.width > 0 && tv.height > 0) {
      val dims = tv.measureColsRowsForSize(tv.width, tv.height)
      if (dims.size == 2) dims[0].coerceIn(20, 500) to dims[1].coerceIn(5, 200) else null
    } else {
      null
    }
    val size = measured ?: paneDims[activeId] ?: return
    paneDims[activeId] = size
    sentDims[activeId] = size
    val th = active.termHandle
    scope.launch(Dispatchers.IO) {
      tunnelManager.terminalResize(th, size.first, size.second)
    }
  }

  fun activateTab(localId: String) {
    if (editingTabId != null && editingTabId != localId) {
      finishEditTabTitle(commit = true)
    }
    rimeController.cancelComposition()
    activeTabId = localId
    updateTab(localId) { cur -> if (cur.hasNotification) cur.copy(hasNotification = false) else cur }
    notifyDispatcher.cancelForTab(localId)
    selectionText = ""
    showQuickActionPill = false
    termViewRef?.clearSelection()
    attachSessionToView(localId)
    claimActiveTabSize(force = true)
  }

  fun beginEditTabTitle(tab: AndroidTerminalTab) {
    if (editingTabId == tab.localId) return
    if (editingTabId != null) {
      finishEditTabTitle(commit = true)
    }
    if (activeTabId != tab.localId) {
      activateTab(tab.localId)
    }
    rimeController.cancelComposition()
    val initial = tab.customTitle?.ifBlank { tab.title } ?: tab.title
    inlineTitleEditor.reset(initial, selectAll = true)
    syncInlineEditorToCompose()
    imeWasVisibleWhileEditingTab = false
    editingTabClearNonce = 0
    suppressViewportMouseUpAfterTitleDismiss = false
    editingTabId = tab.localId
    openedPcKeyboardForTabRename = false
    if (latestSettings.tapOpensKeyboard &&
      preferredScreenKeyboard == PreferredScreenKeyboard.PC &&
      activeKeyboardMode == ActiveScreenKeyboardMode.NONE
    ) {
      openedPcKeyboardForTabRename = true
      setKeyboardMode(ActiveScreenKeyboardMode.PC_KEYBOARD)
    }
  }

  fun switchRelativeTab(delta: Int) {
    if (tabs.size <= 1) return
    val curIdx = tabs.indexOfFirst { it.localId == activeTabId }.coerceAtLeast(0)
    val nextIdx = (curIdx + delta + tabs.size) % tabs.size
    activateTab(tabs[nextIdx].localId)
    termViewRef?.performHapticFeedback(HapticFeedbackConstants.VIRTUAL_KEY)
  }

  fun removeTabLocal(localId: String, exitIfEmpty: Boolean = true) {
    pollJobs.remove(localId)?.cancel()
    activeStreamHandle.remove(localId)
    closeTerminalWriteQueue(localId)
    sessionMap.remove(localId)?.finishIfRunning()
    paneDims.remove(localId)
    sentDims.remove(localId)
    notifyDispatcher.cancelForTab(localId)
    val idx = tabs.indexOfFirst { it.localId == localId }
    if (idx < 0) return
    tabs.removeAt(idx)
    if (tabs.isEmpty()) {
      activeTabId = null
      if (exitIfEmpty) detachAllAndExit()
      return
    }
    if (activeTabId == localId) {
      val nextIdx = idx.coerceAtMost(tabs.lastIndex)
      activateTab(tabs[nextIdx].localId)
    }
  }

  fun openCredPrompt(
    title: String,
    hint: String,
    defaultUser: String,
    elevated: Boolean,
    pendingCreate: PendingTerminalCreate?,
  ) {
    credDialogTitle = title
    credDialogHint = hint.ifBlank {
      "用于目标主机尚未登录桌面会话或切换账号时在后台登录（保持锁屏状态）。Microsoft 账户请使用账户密码，不支持 PIN。"
    }
    credUserInput = defaultUser.ifBlank {
      latestProfile.terminalUsername.ifBlank { latestProfile.username }
    }
    credPassInput = ""
    credDomainInput = latestProfile.terminalDomain.ifBlank { latestProfile.domain }
    credElevatedChecked = elevated
    credSaveChecked = true
    pendingCreateAfterCred = pendingCreate
    showCredDialog = true
  }

  fun startTabStream(
    localId: String,
    action: String,
    sessionId: String = "",
    shell: String = "",
    elevated: Boolean = true,
    lastSeq: Long = 0L,
    username: String = "",
    password: String = "",
    domain: String = "",
    forceLogon: Boolean = false,
  ) {
    pollJobs.remove(localId)?.cancel()
    activeStreamHandle.remove(localId)
    lateinit var launchedJob: Job
    launchedJob = scope.launch {
      val myJob = coroutineContext[Job]
      var curAction = action
      var curSessionId = sessionId
      var attempt = 0
      try {
        while (isActive) {
          val h = latestTunnelHandle
          if (h <= 0L) {
            updateTab(localId) { it.copy(status = "reconnecting", termHandle = 0L) }
            return@launch
          }
          activeStreamHandle[localId] = h
          val dims = paneDims[localId] ?: (44 to 26)
          val effectiveLastSeq = if (curAction == "attach" && curSessionId.isNotBlank()) {
            tabs.firstOrNull { it.localId == localId }?.lastSeq ?: lastSeq
          } else {
            lastSeq
          }
          val effUser: String
          val effPass: String
          val effDomain: String
          if (username.isNotBlank() && password.isNotEmpty()) {
            effUser = username
            effPass = password
            effDomain = domain
          } else if (latestProfile.terminalUsername.isNotBlank() && latestProfile.terminalPassword.isNotEmpty()) {
            effUser = latestProfile.terminalUsername
            effPass = latestProfile.terminalPassword
            effDomain = latestProfile.terminalDomain
          } else if (latestProfile.username.isNotBlank() && latestProfile.password.isNotEmpty()) {
            effUser = latestProfile.username
            effPass = latestProfile.password
            effDomain = latestProfile.domain
          } else {
            effUser = ""
            effPass = ""
            effDomain = ""
          }

          val openRes = withContext(Dispatchers.IO) {
            tunnelManager.terminalOpen(
              tunnelHandle = h,
              action = curAction,
              sessionId = curSessionId,
              shell = shell,
              cols = dims.first,
              rows = dims.second,
              elevated = elevated,
              lastSeq = effectiveLastSeq,
              username = effUser,
              password = effPass,
              domain = effDomain,
              forceLogon = forceLogon,
              clientName = localDeviceName,
            )
          }

          if (!isActive) {
            if (openRes.termHandle > 0L) {
              kotlinx.coroutines.CoroutineScope(Dispatchers.IO).launch {
                tunnelManager.terminalClose(openRes.termHandle, kill = false)
              }
            }
            return@launch
          }

          if (!openRes.ok || openRes.termHandle <= 0L) {
            val code = openRes.resp.errorCode
            val errMsg = openRes.error.ifBlank { "打开远程终端失败" }
            when (TerminalReconnectPolicy.classifyOpenFailure(curAction, code)) {
              TerminalAttachFailureAction.PROMPT_CREDENTIALS -> {
                val tabNow = tabs.firstOrNull { it.localId == localId }
                if (tabNow != null && tabNow.sessionId.isBlank()) {
                  removeTabLocal(localId, exitIfEmpty = false)
                }
                val hostOsName = hostOsLabel
                openCredPrompt(
                  title = if (code == "auth_failed") "$hostOsName 登录验证失败" else "需要 $hostOsName 登录凭证",
                  hint = errMsg,
                  defaultUser = openRes.resp.defaultUser,
                  elevated = elevated,
                  pendingCreate = PendingTerminalCreate(
                    shell = shell,
                    elevated = elevated,
                    forceLogon = forceLogon,
                  ),
                )
                return@launch
              }
              TerminalAttachFailureAction.FATAL -> {
                if (code == "terminal_denied" || code == "unsupported_os") {
                  fatalError = errMsg
                  removeTabLocal(localId, exitIfEmpty = false)
                  return@launch
                }
                val session = getOrCreateSession(localId)
                attachSessionToView(localId)
                session.appendRemoteOutput("\r\n\u001B[31m[错误] $errMsg\u001B[0m\r\n".toByteArray(StandardCharsets.UTF_8))
                updateTab(localId) { it.copy(status = "error", termHandle = 0L) }
                return@launch
              }
              TerminalAttachFailureAction.MARK_EXITED -> {
                val msg = "\r\n\u001B[33m[该终端会话已在远程主机结束]\u001B[0m\r\n"
                getOrCreateSession(localId).markExited(-1, msg)
                updateTab(localId) { it.copy(status = "exited", termHandle = 0L, exitCode = -1) }
                return@launch
              }
              TerminalAttachFailureAction.RETRY -> {
                updateTab(localId) { it.copy(status = "reconnecting", termHandle = 0L) }
                onTunnelSuspect()
                val waitMs = TerminalReconnectPolicy.attachRetryDelayMs(attempt)
                attempt = (attempt + 1).coerceAtMost(10)
                delay(waitMs)
                val tabNow = tabs.firstOrNull { it.localId == localId }
                if (tabNow == null || tabNow.status == "exited" || tabNow.sessionId.isBlank()) {
                  return@launch
                }
                if (latestTunnelHandle <= 0L) {
                  return@launch
                }
                continue
              }
            }
          }

          if (openRes.resp.availableShells.isNotEmpty()) {
            availableShells = openRes.resp.availableShells
          }
          val info = openRes.resp.session
          val th = openRes.termHandle
          val resolvedSid = info?.sessionId?.ifBlank { curSessionId } ?: curSessionId
          val pendingLocalRename = tabs.firstOrNull { it.localId == localId }?.let { cur ->
            if (cur.sessionId.isBlank() && !cur.customTitle.isNullOrBlank()) cur.customTitle else null
          }
          updateTab(localId) { cur ->
            val rawServerTitle = info?.title?.takeIf { it.isNotBlank() }
            val serverTitle = if (info?.customTitle == true) rawServerTitle else rawServerTitle?.let { normalizeAutoTitle(it) }
            val nextAuto = if (info?.customTitle == true) cur.autoTitle else (serverTitle ?: cur.autoTitle)
            val effectiveCustom = when {
              pendingLocalRename != null -> pendingLocalRename
              info?.customTitle == true && serverTitle != null -> serverTitle
              else -> null
            }
            if (resolvedSid.isNotBlank()) {
              if (effectiveCustom != null) {
                customTitleCache[resolvedSid] = effectiveCustom
                saveTerminalCustomTitle(uiPrefs, latestProfile.id, resolvedSid, effectiveCustom)
              } else {
                customTitleCache.remove(resolvedSid)
                saveTerminalCustomTitle(uiPrefs, latestProfile.id, resolvedSid, null)
              }
            }
            cur.copy(
              sessionId = resolvedSid,
              autoTitle = nextAuto,
              customTitle = effectiveCustom,
              title = effectiveCustom ?: (serverTitle ?: nextAuto),
              shell = info?.shell?.ifBlank { cur.shell } ?: cur.shell,
              elevated = info?.elevated ?: cur.elevated,
              status = "connected",
              termHandle = th,
              lastSeq = maxOf(cur.lastSeq, openRes.resp.replayBaseSeq),
              replayEndSeq = maxOf(
                cur.replayEndSeq,
                openRes.resp.currentSeq,
                info?.seq ?: 0L,
                openRes.resp.replayBaseSeq,
              ),
            )
          }
          if (resolvedSid.isNotBlank() && pendingLocalRename != null && latestTunnelHandle > 0L) {
            scope.launch(Dispatchers.IO) {
              tunnelManager.terminalRename(h, resolvedSid, pendingLocalRename)
            }
          }
          // Reconcile viewport/emulator dimensions if layout, font, or keyboard overlap changed
          // while terminalOpen was in flight (when termHandle was still 0 and resizeRemote skipped).
          val liveEmu = sessionMap[localId]?.emulator
          val latestDims = if (liveEmu != null && liveEmu.mColumns >= 20 && liveEmu.mRows >= 5) {
            liveEmu.mColumns.coerceIn(20, 500) to liveEmu.mRows.coerceIn(5, 200)
          } else {
            paneDims[localId]
          }
          if (latestDims != null && latestDims != dims) {
            paneDims[localId] = latestDims
            sentDims[localId] = latestDims
            scope.launch(Dispatchers.IO) {
              tunnelManager.terminalResize(th, latestDims.first, latestDims.second)
            }
          } else {
            sentDims[localId] = dims
          }

          val connectedAtMs = System.currentTimeMillis()
          var shouldReconnect = false
          while (isActive) {
            val ev = withContext(Dispatchers.IO) { tunnelManager.terminalPollEvent(th, 250) }
            if (!ev.hasEvent) continue
            when (ev.kind) {
              "data" -> {
                if (ev.seq > 0L) {
                  updateTab(localId) { cur ->
                    if (ev.seq > cur.lastSeq) cur.copy(lastSeq = ev.seq) else cur
                  }
                }
                if (ev.dataBase64.isNotEmpty()) {
                  val decoded = runCatching { Base64.getDecoder().decode(ev.dataBase64) }.getOrNull()
                  if (decoded != null && decoded.isNotEmpty()) {
                    val curReplayEnd = tabs.firstOrNull { it.localId == localId }?.replayEndSeq ?: 0L
                    val isReplay = curReplayEnd > 0L && ev.seq <= curReplayEnd
                    getOrCreateSession(localId).appendRemoteOutput(decoded, isReplay)
                  }
                }
              }
              "title" -> {
                if (ev.title.isNotBlank()) {
                  // Host suppresses OSC updates while customTitle is active, so every host title event is authoritative.
                  updateTab(localId) { cur ->
                    if (cur.customTitle != null) {
                      if (cur.sessionId.isNotBlank()) {
                        customTitleCache[cur.sessionId] = ev.title
                        saveTerminalCustomTitle(uiPrefs, latestProfile.id, cur.sessionId, ev.title)
                      }
                      cur.copy(customTitle = ev.title, title = ev.title)
                    } else {
                      val normalized = normalizeAutoTitle(ev.title)
                      cur.copy(autoTitle = normalized, title = normalized)
                    }
                  }
                }
              }
              "exit" -> {
                withContext(Dispatchers.IO) { tunnelManager.terminalClose(th, kill = false) }
                if (ev.exitCode == 0) {
                  removeTabLocal(localId, exitIfEmpty = true)
                } else {
                  val msg = "\r\n\u001B[90m[进程已退出，退出代码 ${ev.exitCode}]\u001B[0m\r\n"
                  getOrCreateSession(localId).markExited(ev.exitCode, msg)
                  updateTab(localId) { it.copy(status = "exited", termHandle = 0L, exitCode = ev.exitCode) }
                }
                return@launch
              }
              "closed" -> {
                withContext(Dispatchers.IO) { tunnelManager.terminalClose(th, kill = false) }
                val cur = tabs.firstOrNull { it.localId == localId }
                if (cur == null || cur.sessionId.isBlank() || cur.status == "exited") {
                  return@launch
                }
                updateTab(localId) { it.copy(status = "reconnecting", termHandle = 0L) }
                onTunnelSuspect()
                attempt = if (System.currentTimeMillis() - connectedAtMs >= 3000L) 0 else (attempt + 1).coerceAtMost(10)
                delay(TerminalReconnectPolicy.attachRetryDelayMs(attempt))
                if (latestTunnelHandle <= 0L) {
                  return@launch
                }
                curAction = "attach"
                curSessionId = cur.sessionId
                shouldReconnect = true
                break
              }
            }
          }
          if (!shouldReconnect) {
            return@launch
          }
        }
      } catch (_: CancellationException) {
        // Detached or killed explicitly.
      } finally {
        if (pollJobs[localId] === myJob) {
          pollJobs.remove(localId)
          activeStreamHandle.remove(localId)
        }
      }
    }
    pollJobs[localId] = launchedJob
  }

  fun createNewTab(
    shell: String = "",
    elevated: Boolean = true,
    username: String = "",
    password: String = "",
    domain: String = "",
    forceLogon: Boolean = false,
  ) {
    fatalError = null
    val localId = "at-" + UUID.randomUUID().toString().take(8)
    val label = availableShells.firstOrNull { it.id.equals(shell, ignoreCase = true) }?.label
      ?: defaultShellLabel()
    val tab = AndroidTerminalTab(
      localId = localId,
      title = formatDefaultTitle(label, elevated),
      shell = shell,
      elevated = elevated,
      status = "connecting",
    )
    tabs.add(tab)
    activeTabId = localId
    getOrCreateSession(localId)
    termViewRef?.let { tv ->
      val dims = tv.measureColsRowsForSize(tv.width, tv.height)
      if (dims.size == 2) {
        paneDims[localId] = dims[0].coerceIn(20, 500) to dims[1].coerceIn(5, 200)
      }
    }
    attachSessionToView(localId)
    if (tabs.any { it.localId == localId }) {
      startTabStream(
        localId = localId,
        action = "create",
        shell = shell,
        elevated = elevated,
        username = username,
        password = password,
        domain = domain,
        forceLogon = forceLogon,
      )
    }
  }

  fun attachExistingSession(info: RemoteTerminalSessionInfo) {
    if (info.sessionId.isBlank()) return
    val existing = tabs.firstOrNull { it.sessionId == info.sessionId }
    if (existing != null) {
      if (info.title.isNotBlank()) {
        updateTab(existing.localId) { cur ->
          if (info.customTitle) {
            customTitleCache[info.sessionId] = info.title
            saveTerminalCustomTitle(uiPrefs, latestProfile.id, info.sessionId, info.title)
            cur.copy(customTitle = info.title, title = info.title)
          } else {
            customTitleCache.remove(info.sessionId)
            saveTerminalCustomTitle(uiPrefs, latestProfile.id, info.sessionId, null)
            val normalized = normalizeAutoTitle(info.title)
            cur.copy(autoTitle = normalized, customTitle = null, title = normalized)
          }
        }
      }
      activateTab(existing.localId)
      if ((existing.status == "reconnecting" || existing.status == "detached") && latestTunnelHandle > 0L) {
        startTabStream(
          localId = existing.localId,
          action = "attach",
          sessionId = existing.sessionId,
          shell = existing.shell,
          elevated = existing.elevated,
          lastSeq = existing.lastSeq,
        )
      }
      return
    }
    fatalError = null
    val localId = "at-" + UUID.randomUUID().toString().take(8)
    val defaultAutoTitle = info.title.ifBlank {
      formatDefaultTitle(info.shellLabel.ifBlank { defaultShellLabel() }, info.elevated)
    }
    val initialCustom = if (info.customTitle && info.title.isNotBlank()) info.title else null
    if (initialCustom != null) {
      customTitleCache[info.sessionId] = initialCustom
      saveTerminalCustomTitle(uiPrefs, latestProfile.id, info.sessionId, initialCustom)
    } else {
      customTitleCache.remove(info.sessionId)
      saveTerminalCustomTitle(uiPrefs, latestProfile.id, info.sessionId, null)
    }
    val tab = AndroidTerminalTab(
      localId = localId,
      sessionId = info.sessionId,
      title = initialCustom ?: defaultAutoTitle,
      autoTitle = defaultAutoTitle,
      customTitle = initialCustom,
      shell = info.shell,
      elevated = info.elevated,
      status = "connecting",
    )
    tabs.add(tab)
    activeTabId = localId
    getOrCreateSession(localId)
    termViewRef?.let { tv ->
      val dims = tv.measureColsRowsForSize(tv.width, tv.height)
      if (dims.size == 2) {
        paneDims[localId] = dims[0].coerceIn(20, 500) to dims[1].coerceIn(5, 200)
      }
    }
    attachSessionToView(localId)
    if (tabs.any { it.localId == localId }) {
      startTabStream(
        localId = localId,
        action = "attach",
        sessionId = info.sessionId,
        shell = info.shell,
        elevated = info.elevated,
        lastSeq = 0L,
      )
    }
  }

  fun closeAndKillTab(localId: String) {
    val tab = tabs.firstOrNull { it.localId == localId } ?: return
    pollJobs.remove(localId)?.cancel()
    activeStreamHandle.remove(localId)
    closeTerminalWriteQueue(localId)
    val th = tab.termHandle
    val sid = tab.sessionId
    if (sid.isNotBlank()) {
      recentlyKilledSessionIds.add(sid)
      customTitleCache.remove(sid)
      saveTerminalCustomTitle(uiPrefs, latestProfile.id, sid, null)
    }
    if (editingTabId == localId) {
      finishEditTabTitle(commit = false)
    }
    val h = latestTunnelHandle
    scope.launch(Dispatchers.IO) {
      if (th > 0L) {
        tunnelManager.terminalClose(th, kill = true)
      } else if (sid.isNotBlank() && h > 0L) {
        tunnelManager.terminalKill(h, sid)
      }
    }
    removeTabLocal(localId, exitIfEmpty = true)
  }

  fun syncRemoteSessionSilent(info: RemoteTerminalSessionInfo) {
    if (info.sessionId.isBlank()) return
    val existing = tabs.firstOrNull { it.sessionId == info.sessionId }
    if (existing != null) {
      if (editingTabId == existing.localId || info.title.isBlank()) return
      val nextCustom = if (info.customTitle) info.title else null
      val displayTitle = nextCustom ?: normalizeAutoTitle(info.title)
      if (existing.title == displayTitle && existing.customTitle == nextCustom) return
      updateTab(existing.localId) { cur ->
        if (nextCustom != null) {
          customTitleCache[info.sessionId] = nextCustom
          saveTerminalCustomTitle(uiPrefs, latestProfile.id, info.sessionId, nextCustom)
          cur.copy(customTitle = nextCustom, title = nextCustom)
        } else {
          customTitleCache.remove(info.sessionId)
          saveTerminalCustomTitle(uiPrefs, latestProfile.id, info.sessionId, null)
          cur.copy(autoTitle = displayTitle, customTitle = null, title = displayTitle)
        }
      }
      return
    }
    val localId = "at-" + UUID.randomUUID().toString().take(8)
    val defaultAutoTitle = info.title.takeIf { it.isNotBlank() }?.let {
      if (info.customTitle) it else normalizeAutoTitle(it)
    } ?: formatDefaultTitle(info.shellLabel.ifBlank { defaultShellLabel() }, info.elevated)
    val initialCustom = if (info.customTitle && info.title.isNotBlank()) info.title else null
    if (initialCustom != null) {
      customTitleCache[info.sessionId] = initialCustom
      saveTerminalCustomTitle(uiPrefs, latestProfile.id, info.sessionId, initialCustom)
    } else {
      customTitleCache.remove(info.sessionId)
      saveTerminalCustomTitle(uiPrefs, latestProfile.id, info.sessionId, null)
    }
    tabs.add(
      AndroidTerminalTab(
        localId = localId,
        sessionId = info.sessionId,
        title = initialCustom ?: defaultAutoTitle,
        autoTitle = defaultAutoTitle,
        customTitle = initialCustom,
        shell = info.shell,
        elevated = info.elevated,
        status = "detached",
      ),
    )
  }

  fun applyRemoteSessionOrder(remoteSessions: List<RemoteTerminalSessionInfo>) {
    if (isDraggingTab || remoteSessions.size < 2 || tabs.size < 2) return
    val rank = HashMap<String, Int>(remoteSessions.size)
    remoteSessions.forEachIndexed { idx, info ->
      if (info.sessionId.isNotBlank()) rank[info.sessionId] = idx
    }
    val defaultRank = remoteSessions.size
    val sorted = tabs.withIndex().sortedWith(
      compareBy(
        { indexed ->
          val sid = indexed.value.sessionId
          if (sid.isBlank()) defaultRank + 1 else (rank[sid] ?: defaultRank)
        },
        { indexed -> indexed.index },
      ),
    ).map { it.value }
    val changed = sorted.indices.any { sorted[it].localId != tabs[it].localId }
    if (changed) {
      tabs.clear()
      tabs.addAll(sorted)
    }
  }

  fun sendTabReorderToHost() {
    val h = latestTunnelHandle
    if (h <= 0L) return
    val ids = tabs.mapNotNull { it.sessionId.takeIf(String::isNotBlank) }
    if (ids.size < 2) return
    scope.launch(Dispatchers.IO) {
      tunnelManager.terminalReorder(h, ids)
    }
  }

  fun syncRemoteSessions(autoCreateIfEmpty: Boolean) {
    val h = latestTunnelHandle
    if (h <= 0L) return
    scope.launch {
      val listRes = withContext(Dispatchers.IO) { tunnelManager.terminalList(h) }
      if (!listRes.ok) {
        if (tabs.isEmpty()) {
          fatalError = listRes.error.ifBlank { "无法连接远程终端" }
        } else {
          Toast.makeText(context, listRes.error.ifBlank { "同步会话失败" }, Toast.LENGTH_SHORT).show()
        }
        return@launch
      }
      if (listRes.hostOs.isNotBlank()) {
        remoteHostOs = listRes.hostOs.trim().lowercase()
      }
      if (listRes.availableShells.isNotEmpty()) {
        availableShells = listRes.availableShells
      }
      val running = listRes.sessions.filter { it.state == "running" }
      if (running.isNotEmpty()) {
        if (tabs.isEmpty()) {
          // Attach only the primary tab immediately; keep background host tabs lazy/detached
          // so opening Android never steals/shrinks PTYs actively running commands on desktop.
          attachExistingSession(running.first())
          running.drop(1).forEach { syncRemoteSessionSilent(it) }
        } else {
          running.forEach { syncRemoteSessionSilent(it) }
        }
        applyRemoteSessionOrder(running)
      } else if (autoCreateIfEmpty && tabs.isEmpty()) {
        createNewTab(elevated = defaultElevated)
      } else if (!autoCreateIfEmpty) {
        Toast.makeText(context, "当前没有其他后台运行中的终端会话", Toast.LENGTH_SHORT).show()
      }
    }
  }

  // Sync native TerminalView settings without resizing the viewport during IME/PC keyboard animations
  LaunchedEffect(termViewReady, activeColorScheme) {
    if (termViewReady) {
      termViewRef?.applyColorScheme(
        activeColorScheme.ansi16Argb,
        activeColorScheme.foregroundArgb,
        activeColorScheme.backgroundArgb,
        activeColorScheme.cursorArgb,
        activeColorScheme.accentArgb,
      )
    }
  }
  LaunchedEffect(termViewReady, settings.fontSizePt) {
    if (termViewReady && pinchStartFontSizePt <= 0f) {
      termViewRef?.setFontSizeDp(fontSizePtToDp(settings.fontSizePt))
    }
  }
  LaunchedEffect(termViewReady, settings.contrastBoost) {
    if (termViewReady) {
      termViewRef?.setContrastBoost(settings.contrastBoost)
    }
  }
  LaunchedEffect(termViewReady, settings.lineHeight) {
    if (termViewReady) {
      termViewRef?.setLineHeight(settings.lineHeight)
    }
  }
  LaunchedEffect(termViewReady, settings.cellWidth) {
    if (termViewReady) {
      termViewRef?.setCellWidth(settings.cellWidth)
    }
  }
  LaunchedEffect(termViewReady, settings.termFontLatin, settings.termFontCjk, fontCatalogVersion) {
    if (termViewReady) {
      val (latinFaces, cjkTf) = withContext(Dispatchers.IO) {
        val l = TerminalFontManager.resolveLatinFaces(context, settings.termFontLatin)
        val c = TerminalFontManager.resolveTypeface(context, settings.termFontCjk)
        l to c
      }
      termViewRef?.setTypefaces(
        latinFaces.regular,
        latinFaces.bold,
        latinFaces.italic,
        latinFaces.boldItalic,
        cjkTf,
      )
    }
  }
  LaunchedEffect(termViewReady, settings.cursorStyle) {
    if (termViewReady) {
      termViewRef?.setCursorStyleCode(cursorStyleToTermuxInt(settings.cursorStyle))
    }
  }
  LaunchedEffect(
    termViewReady,
    settings.touchInputMode,
    settings.naturalScroll,
    settings.tuiWheelLines,
    settings.autoCopySelection,
    settings.inlineSuggestEnabled,
  ) {
    if (termViewReady) {
      val nativeEnabled = settings.touchInputMode == TouchInputMode.DIRECT_TOUCH
      termViewRef?.apply {
        setNativeTouchEnabled(nativeEnabled)
        setNaturalScroll(settings.naturalScroll)
        setTuiWheelLines(settings.tuiWheelLines)
        setAutoCopySelection(settings.autoCopySelection)
        setInlineSuggestEnabled(settings.inlineSuggestEnabled)
      }
    }
  }
  LaunchedEffect(termViewReady) {
    if (termViewReady) {
      termViewRef?.setBottomOverlapPx(0)
    }
  }
  LaunchedEffect(termViewReady, activeKeyboardMode) {
    if (termViewReady) {
      val imeAllowed = activeKeyboardMode == ActiveScreenKeyboardMode.SYSTEM_IME
      termViewRef?.setAllowSystemIme(imeAllowed)
    }
  }
  LaunchedEffect(
    settings.touchInputMode,
    settings.naturalScroll,
    settings.threeFingerDrag,
    settings.pointerAcceleration,
    settings.mouseSensitivity,
    settings.usePointerCapture,
    settings.physicalMouseSensitivity,
    hasPhysicalMouse,
  ) {
    touchOverlayRef?.updateConfig(
      mode = settings.touchInputMode,
      naturalScroll = settings.naturalScroll,
      threeFingerDrag = settings.threeFingerDrag,
      pointerAcceleration = settings.pointerAcceleration,
      touchpadSensitivity = settings.mouseSensitivity,
      usePointerCapture = settings.usePointerCapture,
      physicalMouseSensitivity = settings.physicalMouseSensitivity,
      physicalMouseConnected = hasPhysicalMouse,
    )
    if (settings.touchInputMode == TouchInputMode.FULLSCREEN_TOUCHPAD || hasPhysicalMouse) {
      cursorSuppressedByFinger = false
    }
    cursorOverlayRef?.setSuppressedByDirectTouch(
      settings.touchInputMode == TouchInputMode.DIRECT_TOUCH && cursorSuppressedByFinger,
    )
  }

  // Suspend pointer capture only for true separate Android popup/dialog windows (▾ menu, AlertDialogs, System IME)
  // or when renaming a tab title with System IME (no physical keyboard + System IME preference).
  // Physical-keyboard & VirtualPcKeyboard renaming keep pointer capture and full keyboard interception active.
  val overlaySuspendsPointerCapture =
    menuExpanded || useSystemImeForTabRename || showShortcutEditor || showGestureGuide || showCredDialog || showAccessibilityGuide || pendingUnsafePasteText != null
  val latestOverlaySuspendsPointerCapture by rememberUpdatedState(overlaySuspendsPointerCapture)
  val blockPhysicalKeyboardIntercept by rememberUpdatedState(
    toolbarExpanded || useSystemImeForTabRename || showShortcutEditor || showGestureGuide || showCredDialog || showAccessibilityGuide ||
      pendingUnsafePasteText != null ||
      activeKeyboardMode == ActiveScreenKeyboardMode.SYSTEM_IME,
  )
  val latestInterceptSystemKeys by rememberUpdatedState(settings.interceptSystemKeys)
  val latestUsePointerCapture by rememberUpdatedState(settings.usePointerCapture)

  LaunchedEffect(touchOverlayRef, overlaySuspendsPointerCapture) {
    touchOverlayRef?.setOverlaySuspended(overlaySuspendsPointerCapture)
  }
  LaunchedEffect(touchOverlayRef, isAnyKeyboardOpen) {
    touchOverlayRef?.setAnyOnScreenKeyboardActive(isAnyKeyboardOpen)
  }
  val terminalInputSink = remember {
    object : RdpInputSessionBridge.InputSink {
      override fun sendKey(scancode: com.ldq.rdp.input.RdpScancode, isDown: Boolean) {
        dispatchHardwareScancode(scancode, isDown)
      }

      override fun handlesAltTab(): Boolean = true

      override fun onAltTab(reverse: Boolean): Boolean {
        val delta = if (reverse) -1 else +1
        val posted = termViewRef?.post { switchRelativeTab(delta) } == true
        if (!posted) {
          scope.launch { switchRelativeTab(delta) }
        }
        return true
      }
    }
  }

  LaunchedEffect(settings.interceptSystemKeys) {
    RdpInputSessionBridge.setInterceptSystemKeysForSink(terminalInputSink, settings.interceptSystemKeys)
  }

  var terminalHostResumed by remember { mutableStateOf(true) }
  var wasSystemImeTabRename by remember { mutableStateOf(false) }

  LaunchedEffect(useSystemImeForTabRename, isImeVisible) {
    if (!useSystemImeForTabRename) {
      imeWasVisibleWhileEditingTab = false
    } else if (isImeVisible) {
      imeWasVisibleWhileEditingTab = true
    } else if (imeWasVisibleWhileEditingTab) {
      // Closing the soft keyboard exits System-IME tab rename so focus recovers immediately.
      imeWasVisibleWhileEditingTab = false
      finishEditTabTitle(commit = true)
    }
  }

  LaunchedEffect(editingTabId, useSystemImeForTabRename) {
    if (editingTabId != null) {
      if (useSystemImeForTabRename) wasSystemImeTabRename = true
    } else if (wasSystemImeTabRename) {
      wasSystemImeTabRename = false
      if (terminalHostResumed && latestUsePointerCapture && !overlaySuspendsPointerCapture && !isAnyKeyboardOpen) {
        delay(60L)
        touchOverlayRef?.requestPointerCaptureIfEligible("tab_rename_done")
      }
    }
  }

  LaunchedEffect(isUnifiedInlineTitleEditing) {
    if (isUnifiedInlineTitleEditing) {
      inlineTitleEditor.syncFromExternal(editingTabTitleText)
      syncInlineEditorToCompose()
    }
  }

  fun attachTerminalInputBridge(forceAttach: Boolean = true) {
    RdpInputSessionBridge.setAccessibilityServiceRunning(RdpAccessibilityService.isServiceEnabled(context))
    multiControlEnabled = RdpAccessibilityService.isSamsungMultiControlEnabled(context)
    if (forceAttach || !RdpInputSessionBridge.isSinkAttached(terminalInputSink)) {
      RdpInputSessionBridge.attachSink(
        sink = terminalInputSink,
        interceptKeys = latestInterceptSystemKeys,
        isWindowFocused = {
          terminalHostResumed && !blockPhysicalKeyboardIntercept
        },
        onEmergencyRelease = {
          rimeController.resetModifiersAndCancelComposition()
          touchOverlayRef?.releasePointerCaptureByUser("ctrl_alt_hotkey")
        },
      )
    }
    RdpInputSessionBridge.updateWindowFocusForSink(terminalInputSink, terminalHostResumed)
  }

  DisposableEffect(lifecycleOwner, terminalInputSink) {
    terminalHostResumed = lifecycleOwner.lifecycle.currentState.isAtLeast(Lifecycle.State.RESUMED)
    if (terminalHostResumed) {
      attachTerminalInputBridge(forceAttach = true)
    }
    val lifecycleObserver = LifecycleEventObserver { _, event ->
      when (event) {
        Lifecycle.Event.ON_RESUME -> {
          terminalHostResumed = true
          attachTerminalInputBridge(forceAttach = true)
          latestActiveTabId?.let { activeId ->
            updateTab(activeId) { cur -> if (cur.hasNotification) cur.copy(hasNotification = false) else cur }
            notifyDispatcher.cancelForTab(activeId)
          }
        }
        Lifecycle.Event.ON_PAUSE -> {
          terminalHostResumed = false
          RdpInputSessionBridge.updateWindowFocusForSink(terminalInputSink, false)
        }
        else -> Unit
      }
    }
    lifecycleOwner.lifecycle.addObserver(lifecycleObserver)

    TerminalActivityInputBridge.onGenericMotionEvent = { ev ->
      terminalHostResumed && touchOverlayRef?.dispatchActivityGenericMotionEvent(ev) == true
    }
    TerminalActivityInputBridge.onKeyEvent = { ev ->
      val isKeyboardSource = (ev.source and InputDevice.SOURCE_KEYBOARD) != 0
      if (terminalHostResumed && isKeyboardSource && ev.device?.isVirtual != true) {
        if (!RdpInputSessionBridge.isSinkAttached(terminalInputSink)) {
          attachTerminalInputBridge(forceAttach = true)
        }
        if (!blockPhysicalKeyboardIntercept) {
          RdpInputSessionBridge.updateWindowFocusForSink(terminalInputSink, true)
        }
        RdpInputSessionBridge.handlePhysicalKeyEvent(ev, sourceTag = "Activity")
      } else {
        false
      }
    }
    TerminalActivityInputBridge.onWindowFocusChanged = { hasFocus ->
      if (hasFocus && terminalHostResumed) {
        attachTerminalInputBridge(forceAttach = false)
      } else {
        RdpInputSessionBridge.updateWindowFocusForSink(terminalInputSink, hasFocus)
      }
      if (hasFocus && terminalHostResumed && latestUsePointerCapture && !overlaySuspendsPointerCapture && !isAnyKeyboardOpen) {
        touchOverlayRef?.post {
          touchOverlayRef?.requestPointerCaptureIfEligible("activity_focus")
        }
      }
    }
    TerminalActivityInputBridge.onSelectNotificationTab = { targetLocalId ->
      if (tabs.any { it.localId == targetLocalId }) {
        activateTab(targetLocalId)
      }
    }
    onDispose {
      lifecycleOwner.lifecycle.removeObserver(lifecycleObserver)
      TerminalActivityInputBridge.onGenericMotionEvent = null
      TerminalActivityInputBridge.onKeyEvent = null
      TerminalActivityInputBridge.onWindowFocusChanged = null
      TerminalActivityInputBridge.onSelectNotificationTab = null
      RdpInputSessionBridge.detachSink(terminalInputSink)
    }
  }
  LaunchedEffect(termViewReady) {
    if (termViewReady && terminalHostResumed) {
      delay(150L)
      RdpInputSessionBridge.updateWindowFocusForSink(terminalInputSink, true)
    }
  }

  LaunchedEffect(tunnelHandle, termViewReady) {
    if (tunnelHandle <= 0L || !termViewReady) return@LaunchedEffect
    if (!initSyncDone) {
      initSyncDone = true
      syncRemoteSessions(autoCreateIfEmpty = true)
    } else {
      tabs.filter { tab ->
        TerminalReconnectPolicy.shouldStartStreamOnHandleChange(
          tabStatus = tab.status,
          sessionId = tab.sessionId,
          currentHandle = tunnelHandle,
          activeHandleForTab = activeStreamHandle[tab.localId],
          jobActive = pollJobs[tab.localId]?.isActive == true,
        )
      }.forEach { tab ->
        startTabStream(
          localId = tab.localId,
          action = "attach",
          sessionId = tab.sessionId,
          shell = tab.shell,
          elevated = tab.elevated,
          lastSeq = tab.lastSeq,
        )
      }
    }
  }

  // Lazy-attach a silently synced background session only once the user selects its tab.
  val activeTabStatus = tabs.firstOrNull { it.localId == activeTabId }?.status
  LaunchedEffect(activeTabId, activeTabStatus, tunnelHandle, termViewReady) {
    val curId = activeTabId ?: return@LaunchedEffect
    if (tunnelHandle <= 0L || !termViewReady || activeTabStatus != "detached") return@LaunchedEffect
    val tab = tabs.firstOrNull { it.localId == curId } ?: return@LaunchedEffect
    if (tab.sessionId.isBlank() || tab.termHandle > 0L) return@LaunchedEffect
    termViewRef?.let { tv ->
      val dims = tv.measureColsRowsForSize(tv.width, tv.height)
      if (dims.size == 2) {
        paneDims[curId] = dims[0].coerceIn(20, 500) to dims[1].coerceIn(5, 200)
      }
    }
    updateTab(curId) { it.copy(status = "connecting") }
    startTabStream(
      localId = curId,
      action = "attach",
      sessionId = tab.sessionId,
      shell = tab.shell,
      elevated = tab.elevated,
      lastSeq = tab.lastSeq,
    )
  }

  // Lightweight background discovery: detect new host/WT sessions and title updates without
  // stealing tab focus or taking over the host terminal's active PTY dimensions.
  LaunchedEffect(tunnelHandle, termViewReady, initSyncDone, terminalHostResumed) {
    if (tunnelHandle <= 0L || !termViewReady || !initSyncDone || !terminalHostResumed) return@LaunchedEffect
    while (isActive) {
      delay(4000L)
      val h = latestTunnelHandle
      if (h <= 0L) break
      val listRes = withContext(Dispatchers.IO) { tunnelManager.terminalList(h) }
      if (!listRes.ok) continue
      if (listRes.availableShells.isNotEmpty()) {
        availableShells = listRes.availableShells
      }
      val running = listRes.sessions.filter { it.state == "running" && it.sessionId.isNotBlank() }
      val runningIds = running.mapTo(mutableSetOf()) { it.sessionId }
      recentlyKilledSessionIds.retainAll(runningIds)
      running.forEach { info ->
        if (info.sessionId !in recentlyKilledSessionIds) {
          syncRemoteSessionSilent(info)
        }
      }
      val staleDetached = tabs.filter {
        it.status == "detached" && it.sessionId.isNotBlank() && it.sessionId !in runningIds
      }.map { it.localId }
      staleDetached.forEach { localId ->
        removeTabLocal(localId, exitIfEmpty = false)
      }
      applyRemoteSessionOrder(running)
    }
  }

  val activeTab = tabs.firstOrNull { it.localId == activeTabId }
  val hostDisplayName = profile.name.ifBlank { profile.tunnelRoom.ifBlank { profile.host } }
  val activeColsRows = paneDims[activeTabId] ?: (44 to 26)
  val isAnyTabConnected = tabs.any { it.status == "connected" }
  val latestFinishEditTabTitle by rememberUpdatedState(::finishEditTabTitle)

  Box(
    modifier = Modifier
      .fillMaxSize()
      .background(paneBg)
      .onGloballyPositioned { coords ->
        if (coords.isAttached) {
          rootWindowBounds = coords.boundsInWindow()
        }
      },
  ) {
    // 1. Fixed-height Column: WebView never resizes during IME/PC keyboard animations.
    Column(modifier = Modifier.fillMaxSize()) {
      // Windows Terminal-style Top Tab Bar
      Box(
        modifier = Modifier
          .fillMaxWidth()
          .background(stripBg),
      ) {
        if (editingTabId != null) {
          Box(
            modifier = Modifier
              .matchParentSize()
              .pointerInput(editingTabId) {
                detectTapGestures(onTap = { latestFinishEditTabTitle(true) })
              },
          )
        }
        Row(
          modifier = Modifier
            .fillMaxWidth()
            .statusBarsPadding()
            .height(44.dp)
            .padding(start = 4.dp, end = 6.dp, top = 6.dp),
          verticalAlignment = Alignment.Bottom,
        ) {
        Box(
          modifier = Modifier
            .padding(bottom = 4.dp, end = 2.dp)
            .size(32.dp)
            .clip(RoundedCornerShape(6.dp))
            .clickable { detachAllAndExit() },
          contentAlignment = Alignment.Center,
        ) {
          Icon(
            painter = painterResource(R.drawable.ic_key_left),
            contentDescription = "返回（后台保留终端）",
            tint = textMutedCol,
            modifier = Modifier.size(16.dp),
          )
        }

        val isCompactTabBar = curConfig.screenWidthDp < 600
        TerminalTopTabStrip(
          tabs = tabs,
          activeTabId = activeTabId,
          editingTabId = editingTabId,
          editingTabTitleText = editingTabTitleText,
          editingTabClearNonce = editingTabClearNonce,
          inlineTitleCursor = inlineTitleCursor,
          inlineTitleAnchor = inlineTitleAnchor,
          useSystemImeForTabRename = useSystemImeForTabRename,
          isCompactTabBar = isCompactTabBar,
          isLightTheme = isLightTheme,
          paneBg = paneBg,
          dividerCol = dividerCol,
          textPrimaryCol = textPrimaryCol,
          textMutedCol = textMutedCol,
          accentArgb = activeColorScheme.accentArgb,
          settings = settings,
          rimeUiState = rimeUiState,
          onActivateTab = ::activateTab,
          onBeginEditTab = ::beginEditTabTitle,
          onEditingTitleChange = { editingTabTitleText = it },
          onFinishEditTab = ::finishEditTabTitle,
          onSetInlineCursor = { idx, extend ->
            inlineTitleEditor.setCursor(idx, extendSelection = extend)
            syncInlineEditorToCompose()
          },
          onSelectInlineWordAt = { idx ->
            inlineTitleEditor.selectWordAt(idx)
            syncInlineEditorToCompose()
          },
          onSelectInlineAll = {
            inlineTitleEditor.selectAll()
            syncInlineEditorToCompose()
          },
          onCancelRimeComposition = { rimeController.cancelComposition() },
          onClearInlineTitle = {
            rimeController.cancelComposition()
            inlineTitleEditor.clear()
            syncInlineEditorToCompose()
            editingTabClearNonce++
          },
          onCursorWindowAnchorChanged = { l, t, b ->
            titleEditorCursorLeftWinPx = l
            titleEditorCursorTopWinPx = t
            titleEditorCursorBottomWinPx = b
          },
          onCloseTab = ::closeAndKillTab,
          onTabsReordered = ::sendTabReorderToHost,
          onDraggingTabChange = { isDraggingTab = it },
          newTabButton = {
            TerminalNewTabSplitButton(
              enabled = tunnelHandle > 0L,
              menuExpanded = menuExpanded,
              onMenuExpandedChange = { menuExpanded = it },
              availableShells = availableShells,
              isDarwinHost = isDarwinHost,
              isLinuxHost = isLinuxHost,
              isUnixHost = isUnixHost,
              hostOsLabel = hostOsLabel,
              textPrimaryCol = textPrimaryCol,
              textMutedCol = textMutedCol,
              dividerCol = dividerCol,
              defaultElevated = defaultElevated,
              onCreateTab = { shell, elevated -> createNewTab(shell = shell, elevated = elevated) },
              onOpenForceLogon = { elevated ->
                openCredPrompt(
                  title = "使用指定 $hostOsLabel 账号启动终端",
                  hint = if (isUnixHost) "将在目标 $hostOsLabel 主机上以该本地账号启动终端会话。" else "将在目标主机后台登录该 Windows 账号（保持锁屏状态）。",
                  defaultUser = profile.terminalUsername.ifBlank { profile.username },
                  elevated = elevated,
                  pendingCreate = PendingTerminalCreate(elevated = elevated, forceLogon = true),
                )
              },
            )
          },
          modifier = Modifier.weight(1f),
        )

        if (!isCompactTabBar) {
          TerminalTabBarStatusPills(
            showRimePill = settings.builtinChineseImeEnabled && (rimeUiState.ready || rimeUiState.loading),
            rimeReady = rimeUiState.ready,
            rimeLoading = rimeUiState.loading,
            rimeChineseMode = rimeUiState.chineseMode,
            rimeAsciiPunct = rimeUiState.asciiPunct,
            onToggleRime = { rimeController.toggleChineseMode() },
            hostDisplayName = hostDisplayName,
            tunnelHandle = tunnelHandle,
            tunnelConnecting = tunnelConnecting,
            routeBadge = routeBadge,
            isLightTheme = isLightTheme,
            tabHoverBg = tabHoverBg,
            accentColor = Color(activeColorScheme.accentArgb),
            textMutedCol = textMutedCol,
          )
        }
        }
      }

      // Terminal Viewport: Native Termux Canvas TerminalView
      Box(
        modifier = Modifier
          .weight(1f)
          .fillMaxWidth()
          .clipToBounds()
          .background(paneBg),
      ) {
        AndroidView(
          modifier = Modifier
            .fillMaxSize()
            .padding(bottom = with(density) { settledKeyboardOverlapPx.toDp() })
            .graphicsLayer {
              if (pcKeyboardClosingHold) {
                translationY = 0f
                return@graphicsLayer
              }
              val livePcBottomPx = if (showPcKeyboard) {
                currentPcKeyboardHeightPx * pcKeyboardRevealAnim.value.coerceIn(0f, 1f)
              } else {
                0f
              }
              val liveImeBottomPx = if (showAccessoryBar || effectiveImeEngaged || imeRealClosing) {
                imeBottomPx.toFloat() + curAccessoryBarHeightPx.toFloat() * accessoryRevealFraction
              } else {
                0f
              }
              val liveOverlap = (maxOf(livePcBottomPx, liveImeBottomPx) - navBottomPx).coerceAtLeast(0f)
              // Never shift a shrunk TerminalView downward away from the top tab bar during IME close.
              translationY = (settledKeyboardOverlapPx - liveOverlap).coerceAtMost(0f)
            }
            .onGloballyPositioned { coords ->
              if (coords.isAttached) {
                viewportWindowBounds = coords.boundsInWindow()
              }
            },
          factory = { ctx ->
            TerminalView(ctx, null).apply {
              layoutParams = ViewGroup.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.MATCH_PARENT,
              )
              isFocusable = true
              isFocusableInTouchMode = true
              defaultFocusHighlightEnabled = false
              setTerminalViewClient(
                object : TerminalViewClient {
                  override fun onScale(scale: Float): Float {
                    if (pinchStartFontSizePt <= 0f) {
                      pinchStartFontSizePt = latestSettings.fontSizePt
                      pinchLastShownFontSizePt = latestSettings.fontSizePt
                    }
                    val targetPt = sanitizeTerminalFontSizePt(pinchStartFontSizePt * scale)
                    if (kotlin.math.abs(targetPt - pinchLastShownFontSizePt) >= 0.001f) {
                      setFontSizeDp(fontSizePtToDp(targetPt))
                      pinchLastShownFontSizePt = targetPt
                      post {
                        pinchFontBadgePt = targetPt
                        pinchHideNonce++
                      }
                    }
                    return scale.coerceIn(0.4f, 2.8f)
                  }

                  override fun onSingleTapUp(e: MotionEvent) = Unit

                  override fun shouldBackButtonBeMappedToEscape(): Boolean = false

                  override fun shouldEnforceCharBasedInput(): Boolean = false

                  override fun shouldUseCtrlSpaceWorkaround(): Boolean = false

                  override fun isTerminalViewSelected(): Boolean = true

                  override fun copyModeChanged(copyMode: Boolean) = Unit

                  override fun onKeyDown(keyCode: Int, e: KeyEvent, session: TerminalSession): Boolean = false

                  override fun onKeyUp(keyCode: Int, e: KeyEvent): Boolean = false

                  override fun onLongPress(event: MotionEvent): Boolean = false

                  override fun readControlKey(): Boolean = heldModifiers.ctrl

                  override fun readAltKey(): Boolean = heldModifiers.alt

                  override fun readShiftKey(): Boolean = heldModifiers.shift

                  override fun readFnKey(): Boolean = false

                  override fun onCodePoint(codePoint: Int, ctrlDown: Boolean, session: TerminalSession): Boolean = false

                  override fun onEmulatorSet() {
                    val cur = mEmulator ?: return
                    cur.mColors.reset()
                    cur.setLockCursorStyle(true)
                    cur.setCursorStyle(cursorStyleToTermuxInt(latestSettings.cursorStyle))
                    setTerminalCursorBlinkerState(true, true)
                    scancodeTranslator.applicationCursorKeys = cur.isCursorKeysApplicationMode
                    scancodeTranslator.win32InputMode = cur.isWin32InputMode
                  }

                  override fun logError(tag: String?, message: String?) = Unit
                  override fun logWarn(tag: String?, message: String?) = Unit
                  override fun logInfo(tag: String?, message: String?) = Unit
                  override fun logDebug(tag: String?, message: String?) = Unit
                  override fun logVerbose(tag: String?, message: String?) = Unit
                  override fun logStackTraceWithMessage(tag: String?, message: String?, e: Exception?) = Unit
                  override fun logStackTrace(tag: String?, e: Exception?) = Unit
                },
              )
              setUseSystemActionMode(false)
              setAllowSystemIme(activeKeyboardMode == ActiveScreenKeyboardMode.SYSTEM_IME)
              setNativeTouchEnabled(settings.touchInputMode == TouchInputMode.DIRECT_TOUCH)
              setNaturalScroll(settings.naturalScroll)
              setTuiWheelLines(settings.tuiWheelLines)
              setAutoCopySelection(settings.autoCopySelection)
              setInlineSuggestEnabled(settings.inlineSuggestEnabled)
              setTypeface(Typeface.MONOSPACE)
              setFontSizeDp(fontSizePtToDp(settings.fontSizePt))
              setLineHeight(settings.lineHeight)
              setCellWidth(settings.cellWidth)
              setContrastBoost(settings.contrastBoost)
              setContentPaddingDp(8f, 8f, 8f, 8f)
              applyColorScheme(
                activeColorScheme.ansi16Argb,
                activeColorScheme.foregroundArgb,
                activeColorScheme.backgroundArgb,
                activeColorScheme.cursorArgb,
                activeColorScheme.accentArgb,
              )
              setTerminalCursorBlinkerRate(550)
              setLdqCallbacks(
                object : TerminalView.LdqTerminalCallbacks {
                  override fun onTerminalSizeChanged(cols: Int, rows: Int) {
                    val aid = latestActiveTabId ?: return
                    paneDims[aid] = cols.coerceIn(20, 500) to rows.coerceIn(5, 200)
                  }

                  override fun onSelectionStateChanged(selectedText: String, isFinalSelection: Boolean) {
                    post {
                      selectionText = selectedText
                      if (selectedText.isEmpty()) {
                        showQuickActionPill = false
                      } else if (isFinalSelection) {
                        showQuickActionPill = true
                      }
                    }
                  }

                  override fun onAutoCopySelection(selectedText: String) {
                    post {
                      copyTextToClipboard(selectedText, notify = true, singleLine = false)
                      selectionText = ""
                      showQuickActionPill = false
                    }
                  }

                  override fun onAutoCopySelectionSingleLine(selectedText: String) {
                    post {
                      copyTextToClipboard(selectedText, notify = true, singleLine = true)
                      selectionText = ""
                      showQuickActionPill = false
                    }
                  }

                  override fun onRequestPaste() {
                    post { pasteClipboardToActive() }
                  }

                  override fun onPasteImageUri(uri: Uri, onDone: Runnable?) {
                    post { stageAndPasteImageUriToActive(uri, onDone) }
                  }

                  override fun onPointerClickNonTracked() {
                    post {
                      if (editingTabId != null) {
                        finishEditTabTitle(commit = true)
                        return@post
                      }
                      selectionText = ""
                      showQuickActionPill = false
                      claimActiveTabSize(force = false)
                      if (latestSettings.tapOpensKeyboard && !toolbarExpanded) {
                        val target = resolveTargetScreenKeyboardMode(
                          isAndroidHost = false,
                          preferred = preferredScreenKeyboard,
                        )
                        setKeyboardMode(target)
                      }
                    }
                  }

                  override fun onNativeTap(wasMouseTracked: Boolean) {
                    post {
                      if (editingTabId != null) {
                        finishEditTabTitle(commit = true)
                        return@post
                      }
                      showQuickActionPill = false
                      claimActiveTabSize(force = false)
                      if (!wasMouseTracked && latestSettings.tapOpensKeyboard && !toolbarExpanded) {
                        val target = resolveTargetScreenKeyboardMode(
                          isAndroidHost = false,
                          preferred = preferredScreenKeyboard,
                        )
                        setKeyboardMode(target)
                      }
                    }
                  }

                  override fun onUserScroll() {
                    post { claimActiveTabSize(force = false) }
                  }

                  override fun onTwoFingerTap() {
                    post { showQuickActionPill = true }
                  }

                  override fun onThreeFingerSwipe(isNextTab: Boolean) {
                    post { switchRelativeTab(if (isNextTab) +1 else -1) }
                  }

                  override fun onPinchScale(scaleFactor: Float, isFinal: Boolean) {
                    if (!isFinal) return
                    val base = pinchStartFontSizePt
                    val changedFromStart = base > 0f && kotlin.math.abs(pinchLastShownFontSizePt - base) >= 0.001f
                    val finalPt = if (base > 0f) sanitizeTerminalFontSizePt(base * scaleFactor) else latestSettings.fontSizePt
                    pinchStartFontSizePt = 0f
                    pinchLastShownFontSizePt = 0f
                    if (base > 0f && (changedFromStart || kotlin.math.abs(finalPt - base) >= 0.001f)) {
                      post {
                        pinchFontBadgePt = finalPt
                        pinchHideNonce++
                        updateSettings(latestSettings.copy(fontSizePt = finalPt))
                      }
                    }
                  }

                  override fun onPanStateChanged(canUp: Boolean, canDown: Boolean) {
                    post {
                      canPanUp = canUp
                      canPanDown = canDown
                    }
                  }

                  override fun onCursorAnchorChanged(leftPx: Int, topPx: Int, bottomPx: Int) {
                    cursorAnchorLeftPx = leftPx
                    cursorAnchorTopPx = topPx
                    cursorAnchorBottomPx = bottomPx
                  }

                  override fun onEmptyBackspace() {
                    syncTranslatorModesForTab()
                    accessoryKeyController.flushPendingModifiers()
                    val finalBytes = scancodeTranslator.applyModifiersToBytes(
                      raw = byteArrayOf(0x7F),
                      extraHeld = accessoryKeyController.currentHeldModifiers(),
                    )
                    sendBytesToActive(finalBytes)
                  }

                  override fun shouldHideSystemPointer(event: MotionEvent): Boolean {
                    val overlay = touchOverlayRef
                    val tv = termViewRef
                    return if (overlay == null || tv == null || !event.isFromSource(InputDevice.SOURCE_MOUSE)) {
                      false
                    } else {
                      val loc = IntArray(2)
                      tv.getLocationInWindow(loc)
                      overlay.shouldHideSystemPointerOver(loc[0] + event.x, loc[1] + event.y)
                    }
                  }

                  override fun onHardwareKey(keyCode: Int, isDown: Boolean, event: KeyEvent): Boolean {
                    if (latestUseSystemImeForTabRename) return false
                    if (!shouldForwardHardwareTerminalKey(event)) return false
                    val sc = WindowsScancodeMap.fromAndroidKeyCode(keyCode) ?: return false
                    dispatchHardwareScancode(sc, isDown)
                    return true
                  }
                },
              )
              addOnLayoutChangeListener { v, _, _, _, _, _, _, _, _ ->
                if (!termViewReady && v.width > 0 && v.height > 0) {
                  v.post { termViewReady = true }
                }
              }
              post {
                if (!termViewReady && width > 0 && height > 0) {
                  termViewReady = true
                }
              }
              termViewRef = this
            }
          },
          update = { tv ->
            tv.setAllowSystemIme(activeKeyboardMode == ActiveScreenKeyboardMode.SYSTEM_IME)
            val preeditDisplay = if (!isUnifiedInlineTitleEditing && settings.builtinChineseImeEnabled && rimeUiState.isComposing) {
              formatInlinePreedit(rimeUiState.preedit, rimeUiState.rawInput)
            } else {
              ""
            }
            tv.setImePreedit(preeditDisplay, rimeUiState.cursorPos)
          },
        )
        val holdBmp = resizeHoldBitmap
        if (holdBmp != null) {
          Image(
            bitmap = holdBmp,
            contentDescription = null,
            contentScale = ContentScale.FillBounds,
            modifier = Modifier
              .align(Alignment.TopStart)
              .size(
                width = with(density) { holdBmp.width.toDp() },
                height = with(density) { holdBmp.height.toDp() },
              )
              .graphicsLayer {
                translationY = resizeHoldOffsetY
              },
          )
        }

        if (editingTabId != null) {
          Box(
            modifier = Modifier
              .fillMaxSize()
              .pointerInput(editingTabId) {
                detectTapGestures(onTap = { latestFinishEditTabTitle(true) })
              },
          )
        }

        TerminalViewportOverlays(
          showQuickActionPill = showQuickActionPill,
          selectionText = selectionText,
          toolbarExpanded = toolbarExpanded,
          overlayRegistry = overlayRegistry,
          onCopySelection = { copySelectionFromTerminal(singleLine = false) },
          onCopySelectionSingleLine = { copySelectionFromTerminal(singleLine = true) },
          onPasteClipboard = {
            showQuickActionPill = false
            pasteClipboardToActive()
          },
          onSelectAll = { termViewRef?.selectAll() },
          onSendCtrlC = {
            showQuickActionPill = false
            sendBytesToActive(byteArrayOf(0x03))
          },
          onDismissQuickPill = {
            selectionText = ""
            showQuickActionPill = false
            termViewRef?.clearSelection()
          },
          pinchFontBadgePt = pinchFontBadgePt,
          showStatusCard = tabs.isEmpty() && (tunnelConnecting || tunnelConnectError != null || fatalError != null),
          isConnecting = tunnelConnecting && fatalError == null,
          hostDisplayName = hostDisplayName,
          errorMessage = fatalError ?: tunnelConnectError ?: "连接失败",
          paneBg = paneBg,
          stripBg = stripBg,
          dividerCol = dividerCol,
          textPrimaryCol = textPrimaryCol,
          textMutedCol = textMutedCol,
          accentCol = activeColorScheme.accentCompose,
          onBack = { detachAllAndExit() },
          onRetryStatusCard = {
            fatalError = null
            initSyncDone = false
            if (tunnelHandle <= 0L) onRetryTunnel() else syncRemoteSessions(true)
          },
          showReconnectingPill = activeTab?.status == "reconnecting",
          reconnectingText = TerminalReconnectPolicy.formatReconnectBannerText(tunnelConnectError),
          onRetryReconnect = {
            if (latestTunnelHandle <= 0L) {
              onRetryTunnel()
            } else {
              onTunnelSuspect()
              tabs.filter { it.status == "reconnecting" && it.sessionId.isNotBlank() }.forEach { tab ->
                startTabStream(
                  localId = tab.localId,
                  action = "attach",
                  sessionId = tab.sessionId,
                  shell = tab.shell,
                  elevated = tab.elevated,
                  lastSeq = tab.lastSeq,
                )
              }
            }
          },
        )
      }

      // Reserve navigation-bar / compact gesture-handle inset below TerminalView without shifting viewport height on IME open/close
      Spacer(
        modifier = Modifier
          .fillMaxWidth()
          .height(with(density) { navBottomPx.toDp() })
          .background(paneBg)
          .then(
            if (editingTabId != null) {
              Modifier.pointerInput(editingTabId) {
                detectTapGestures(onTap = { latestFinishEditTabTitle(true) })
              }
            } else {
              Modifier
            },
          ),
      )
    }

    // 2. Touchpad floating mouse buttons overlay (when FULLSCREEN_TOUCHPAD + "显示鼠标按键")
    if (
      isAnyTabConnected &&
      !toolbarExpanded &&
      settings.touchInputMode == TouchInputMode.FULLSCREEN_TOUCHPAD &&
      settings.showTouchpadMouseButtons &&
      !isAnyKeyboardOpen
    ) {
      TouchpadMouseButtonsOverlay(
        overlayRegistry = overlayRegistry,
        onSendMouseButton = { button, isDown ->
          touchOverlayRef?.sendExternalMouseButton(button, isDown)
        },
        onSetExternalPrimaryButtonHeld = { held ->
          touchOverlayRef?.setExternalPrimaryButtonHeld(held)
        },
        onDispatchExternalTouchpadFrame = { action, changedId, eventTime, pts ->
          touchOverlayRef?.dispatchExternalTouchpadFrame(action, changedId, eventTime, pts)
        },
        surfaceViewWindowOffsetProvider = {
          val view = touchOverlayRef
          if (view == null) {
            0f to 0f
          } else {
            val loc = IntArray(2)
            view.getLocationInWindow(loc)
            loc[0].toFloat() to loc[1].toFloat()
          }
        },
        prefsKeyPrefix = "terminal_floating_mouse",
      )
    }

    // 3. Draggable Right-Side Control & Keyboard Floating Buttons (isolated recomposition scope)
    if (!toolbarExpanded) {
      val reservedAccessoryBarHeightPx = if (showAccessoryBar) {
        rememberedAccessoryHeightPx.takeIf { it > 0 } ?: defaultAccessoryHeightPx
      } else {
        0
      }
      TerminalFloatingButtonsSlot(
        isConnected = isAnyTabConnected || tunnelHandle > 0L,
        keyboardActive = isAnyKeyboardOpen,
        accessoryBarHeightPx = reservedAccessoryBarHeightPx,
        accessoryRevealFraction = accessoryRevealFraction,
        showPcKeyboard = showPcKeyboard,
        currentPcKeyboardHeightPx = currentPcKeyboardHeightPx,
        pcKeyboardRevealAnim = pcKeyboardRevealAnim,
        overlayRegistry = overlayRegistry,
        topSafeMarginPx = statusTopPx + tabBarHeightPx,
        onOpenPanel = { xf, yf ->
          panelAnchorXFraction = xf
          panelAnchorYFraction = yf
          toolbarExpanded = true
        },
        onToggleKeyboard = {
          if (isAnyKeyboardOpen) {
            if (activeKeyboardMode == ActiveScreenKeyboardMode.SYSTEM_IME) {
              dismissSystemImeWithCurtain()
            } else {
              setKeyboardMode(ActiveScreenKeyboardMode.NONE)
            }
          } else {
            setKeyboardMode(resolveTargetScreenKeyboardMode(false, preferredScreenKeyboard))
          }
        },
      )
    }

    // 4. Anchored Terminal Control Panel
    if (panelVisible) {
      if (toolbarExpanded) {
        Box(
          modifier = Modifier
            .fillMaxSize()
            .pointerInput(Unit) {
              detectTapGestures(onTap = { toolbarExpanded = false })
            },
        )
      }
      AnchoredControlPanelBox(
        anchorXFraction = panelAnchorXFraction,
        anchorYFraction = panelAnchorYFraction,
        revealProgress = panelRevealAnim.value,
        isClosing = panelClosingAnim,
      ) { panelWidth, panelMaxHeight ->
        TerminalControlPanelSlot(
          hostDisplayName = hostDisplayName,
          routeBadge = routeBadge,
          isConnected = isAnyTabConnected || tunnelHandle > 0L,
          tabCount = tabs.size,
          activeTitle = activeTab?.title.orEmpty(),
          activeColsRows = activeColsRows,
          profile = profile,
          network = network,
          isDarwinHost = isDarwinHost,
          isLinuxHost = isLinuxHost,
          settings = settings,
          activeColorScheme = activeColorScheme,
          fontCatalogVersion = fontCatalogVersion,
          fontImporting = fontImporting,
          a11yEnabled = a11yEnabled,
          a11yBypassed = a11yBypassed,
          multiControlEnabled = multiControlEnabled,
          keyboardActive = isAnyKeyboardOpen,
          preferredScreenKeyboard = preferredScreenKeyboard,
          panelWidth = panelWidth,
          panelMaxHeight = panelMaxHeight,
          isInteractive = toolbarExpanded,
          overlayRegistry = overlayRegistry,
          onDismissPanel = { toolbarExpanded = false },
          onDetachAndExit = { detachAllAndExit() },
          onToggleKeyboard = {
            if (isAnyKeyboardOpen) {
              if (activeKeyboardMode == ActiveScreenKeyboardMode.SYSTEM_IME) {
                dismissSystemImeWithCurtain()
              } else {
                setKeyboardMode(ActiveScreenKeyboardMode.NONE)
              }
            } else {
              setKeyboardMode(resolveTargetScreenKeyboardMode(false, preferredScreenKeyboard))
            }
          },
          onSelectPreferredScreenKeyboard = { nextPref ->
            preferredScreenKeyboard = nextPref
            uiPrefs.edit().putString(KEY_TERMINAL_PREFERRED_KEYBOARD, nextPref.storageValue).apply()
            if (isAnyKeyboardOpen) {
              setKeyboardMode(resolveTargetScreenKeyboardMode(false, nextPref))
            }
          },
          onUpdateSettings = ::updateSettings,
          onImportFont = { forLatin ->
            pendingFontImportIsLatin = forLatin
            runCatching { fontPickerLauncher.launch(arrayOf("*/*")) }
              .onFailure {
                Toast.makeText(context, "无法打开系统文件选择器", Toast.LENGTH_SHORT).show()
              }
          },
          onDeleteImportedFont = { fileName ->
            fontImportScope.launch {
              withContext(Dispatchers.IO) {
                TerminalFontManager.deleteImportedFont(context, fileName)
              }
              val resetLatin = TerminalFontManager.specMatchesImportedFile(settings.termFontLatin, fileName)
              val resetCjk = TerminalFontManager.specMatchesImportedFile(settings.termFontCjk, fileName)
              if (resetLatin || resetCjk) {
                updateSettings(
                  settings.copy(
                    termFontLatin = if (resetLatin) "" else settings.termFontLatin,
                    termFontCjk = if (resetCjk) "" else settings.termFontCjk,
                  ),
                )
              }
              fontCatalogVersion += 1
              Toast.makeText(context, "已删除导入字体", Toast.LENGTH_SHORT).show()
            }
          },
          onSendCtrlC = { sendBytesToActive(byteArrayOf(0x03)) },
          onCopySelection = { copySelectionFromTerminal(singleLine = false) },
          onPasteClipboard = { pasteClipboardToActive() },
          onSelectAll = { termViewRef?.selectAll() },
          onSyncRemoteSessions = { syncRemoteSessions(autoCreateIfEmpty = false) },
          onReconnectTunnel = onRetryTunnel,
          onOpenCredentialManager = {
            openCredPrompt(
              title = "管理加密登录凭证",
              hint = "使用 Android Keystore 加密保存，用于目标机开机未登录或切换账号时登录。",
              defaultUser = profile.terminalUsername.ifBlank { profile.username },
              elevated = true,
              pendingCreate = null,
            )
          },
          onOpenForceLogonDialog = {
            openCredPrompt(
              title = "使用指定 $hostOsLabel 账号启动终端",
              hint = if (isUnixHost) "将在目标 $hostOsLabel 主机上以该本地账号启动终端会话。" else "将在目标主机后台登录该 Windows 账号（保持锁屏状态）。",
              defaultUser = profile.terminalUsername.ifBlank { profile.username },
              elevated = defaultElevated,
              pendingCreate = PendingTerminalCreate(elevated = defaultElevated, forceLogon = true),
            )
          },
          onOpenGestureGuide = { showGestureGuide = true },
          onOpenShortcutEditor = { showShortcutEditor = true },
          onOpenAccessibilityGuide = { showAccessibilityGuide = true },
          onOpenAccessibilitySettings = {
            runCatching { context.startActivity(Intent(Settings.ACTION_ACCESSIBILITY_SETTINGS)) }
          },
        )
      }
    }

    // 5. Reused System IME SoftKeyboardAccessoryBar
    if (showAccessoryBar) {
      val curBarHeightPx = (rememberedAccessoryHeightPx.takeIf { it > 0 } ?: defaultAccessoryHeightPx).toFloat()
      SoftKeyboardAccessoryBar(
        modifier = Modifier
          .align(Alignment.BottomCenter)
          .windowInsetsPadding(WindowInsets.ime)
          .graphicsLayer {
            val hidden = accessoryRevealFraction <= 0.001f
            alpha = if (hidden) 0f else 1f
            translationY = curBarHeightPx * (1f - accessoryRevealFraction)
          }
          .onSizeChanged { sz ->
            if (sz.height > 0) rememberedAccessoryHeightPx = sz.height
          }
          .registerBlockingOverlay(overlayRegistry, "ime_accessory_bar"),
        heldModifiers = heldModifiers,
        isMacOsHost = false,
        isAndroidHost = false,
        controller = accessoryKeyController,
        composingPreview = "",
        customShortcuts = customShortcuts,
        canPanUp = canPanUp,
        canPanDown = canPanDown,
        onManualPanUp = { termViewRef?.panStepPx(with(density) { 80.dp.roundToPx() }) },
        onManualPanDown = { termViewRef?.panStepPx(-with(density) { 80.dp.roundToPx() }) },
        onOpenShortcutEditor = { showShortcutEditor = true },
        onSwitchToPcKeyboard = {
          preferredScreenKeyboard = PreferredScreenKeyboard.PC
          uiPrefs.edit().putString(KEY_TERMINAL_PREFERRED_KEYBOARD, PreferredScreenKeyboard.PC.storageValue).apply()
          setKeyboardMode(ActiveScreenKeyboardMode.PC_KEYBOARD)
        },
        onSyncClipboard = { pasteClipboardToActive() },
        onDismissKeyboard = { dismissSystemImeWithCurtain() },
      )
    } else {
      LaunchedEffect(accessoryKeyController) {
        accessoryKeyController.releaseAll()
      }
    }

    // 6. Reused Built-in VirtualPcKeyboard
    if (showPcKeyboard) {
      VirtualPcKeyboard(
        modifier = Modifier
          .align(Alignment.BottomCenter)
          .graphicsLayer {
            val hidden = pcKeyboardRevealAnim.value <= 0.001f
            alpha = if (hidden) 0f else 1f
            translationY = currentPcKeyboardHeightPx * (1f - pcKeyboardRevealAnim.value)
          }
          .onSizeChanged { sz ->
            if (sz.height > 0 && sz.height != rememberedPcKeyboardHeightPx) {
              rememberedPcKeyboardHeightPx = sz.height
              uiPrefs.edit().putInt(pcKeyboardHeightKey, sz.height).apply()
            }
          }
          .then(
            if (pcKeyboardEngaged) {
              Modifier.registerBlockingOverlay(overlayRegistry, "virtual_pc_keyboard")
            } else {
              Modifier
            },
          ),
        controller = pcKeyboardController,
        visualState = pcKeyboardVisualState,
        remoteImeState = if (settings.builtinChineseImeEnabled && rimeUiState.ready) {
          DirectStreamProtocol.HostImeState(
            mode = if (rimeUiState.chineseMode) {
              DirectStreamProtocol.HostImeInputMode.CHINESE
            } else {
              DirectStreamProtocol.HostImeInputMode.ENGLISH
            },
          )
        } else {
          DirectStreamProtocol.HostImeState()
        },
        onToggleRemoteIme = if (settings.builtinChineseImeEnabled && rimeUiState.ready) {
          { rimeController.toggleChineseMode() }
        } else {
          null
        },
        isMacOsHost = false,
        portraitExpanded = pcKeyboardPortraitExpanded,
        onTogglePortraitExpanded = { next ->
          pcKeyboardPortraitExpanded = next
          uiPrefs.edit().putBoolean(KEY_TERMINAL_PC_KB_EXPANDED, next).apply()
        },
        showTabletSideNumpad = pcKeyboardTabletSideNumpad,
        onToggleTabletSideNumpad = { next ->
          pcKeyboardTabletSideNumpad = next
          uiPrefs.edit().putBoolean(KEY_TERMINAL_PC_KB_SIDE_NUMPAD, next).apply()
        },
        canPanUp = canPanUp,
        canPanDown = canPanDown,
        onManualPanUp = { termViewRef?.panStepPx(with(density) { 80.dp.roundToPx() }) },
        onManualPanDown = { termViewRef?.panStepPx(-with(density) { 80.dp.roundToPx() }) },
        onSwitchToSystemKeyboard = {
          preferredScreenKeyboard = PreferredScreenKeyboard.SYSTEM
          uiPrefs.edit().putString(KEY_TERMINAL_PREFERRED_KEYBOARD, PreferredScreenKeyboard.SYSTEM.storageValue).apply()
          setKeyboardMode(ActiveScreenKeyboardMode.SYSTEM_IME)
        },
        onDismissKeyboard = { setKeyboardMode(ActiveScreenKeyboardMode.NONE) },
      )
    }

    // 7. Released immersive mouse prompt pill
    TerminalReleasedPointerPrompt(
      isConnected = isAnyTabConnected || tunnelHandle > 0L,
      hasPhysicalMouse = hasPhysicalMouse,
      usePointerCapture = settings.usePointerCapture,
      pointerCaptured = pointerCaptured,
      overlayBlocksPrompt = menuExpanded || showShortcutEditor || showGestureGuide || showCredDialog || showAccessibilityGuide || pendingUnsafePasteText != null,
      overlaySuspendsPointerCapture = overlaySuspendsPointerCapture,
      isAnyKeyboardOpen = isAnyKeyboardOpen,
      overlayRegistry = overlayRegistry,
      onRequestEligible = {
        touchOverlayRef?.post {
          touchOverlayRef?.requestPointerCaptureIfEligible("connected")
        }
      },
      onRequestByUser = {
        touchOverlayRef?.requestPointerCaptureByUser("pill_click")
      },
    )

    // 7b. Root-level cursor-anchored Rime Chinese candidate bar (floats beneath either the terminal caret or the inline tab title editor without viewport clipping)
    if (settings.builtinChineseImeEnabled && rimeUiState.isComposing && rootWindowBounds.width > 1f) {
      val candLeftPx: Int
      val candTopPx: Int
      val candBottomPx: Int
      if (isUnifiedInlineTitleEditing) {
        candLeftPx = (titleEditorCursorLeftWinPx - rootWindowBounds.left).roundToInt()
        candTopPx = (titleEditorCursorTopWinPx - rootWindowBounds.top).roundToInt()
        candBottomPx = (titleEditorCursorBottomWinPx - rootWindowBounds.top).roundToInt()
      } else {
        candLeftPx = (viewportWindowBounds.left - rootWindowBounds.left).roundToInt() + cursorAnchorLeftPx
        candTopPx = (viewportWindowBounds.top - rootWindowBounds.top).roundToInt() + cursorAnchorTopPx
        candBottomPx = (viewportWindowBounds.top - rootWindowBounds.top).roundToInt() + cursorAnchorBottomPx
      }
      TerminalRimeCandidateOverlay(
        state = rimeUiState,
        cursorLeftPx = candLeftPx,
        cursorTopPx = candTopPx,
        cursorBottomPx = candBottomPx,
        viewportWidthPx = rootWindowBounds.width.roundToInt(),
        viewportHeightPx = rootWindowBounds.height.roundToInt(),
        bottomOverlapPx = navBottomPx + settledKeyboardOverlapPx,
        backgroundArgb = activeColorScheme.backgroundArgb,
        foregroundArgb = activeColorScheme.foregroundArgb,
        accentArgb = activeColorScheme.accentArgb,
        isDarkTheme = !isLightTheme,
        overlayRegistry = overlayRegistry,
        onSelectCandidate = { idx -> rimeController.selectCandidate(idx) },
        onPrevPage = { rimeController.prevPage() },
        onNextPage = { rimeController.nextPage() },
      )
    }

    // 8 & 9. Fullscreen Unified Mouse / Touchpad / PointerCapture & Cursor Overlay
    TerminalTouchAndCursorOverlays(
      overlayRegistry = overlayRegistry,
      viewportBoundsProvider = { viewportWindowBounds },
      pointerController = pointerController,
      cursorOverlayProvider = { cursorOverlayRef },
      onPointerMoveCss = { xPx, yPx, heldBtnCode ->
        if (!suppressViewportMouseUpAfterTitleDismiss) {
          termViewRef?.pointerMouseMove(xPx, yPx, heldBtnCode)
        }
      },
      onPointerButtonCss = { button, isDown, xPx, yPx ->
        if (latestIsUnifiedInlineTitleEditing) {
          if (isDown) {
            suppressViewportMouseUpAfterTitleDismiss = true
            latestFinishEditTabTitle(true)
          }
        } else {
          var swallowEvent = false
          if (suppressViewportMouseUpAfterTitleDismiss) {
            suppressViewportMouseUpAfterTitleDismiss = false
            if (!isDown) {
              swallowEvent = true
            }
          }
          if (!swallowEvent) {
            val btnCode = when (button) {
              RdpMouseButton.LEFT -> 0
              RdpMouseButton.MIDDLE -> 1
              RdpMouseButton.RIGHT -> 2
              else -> 0
            }
            if (isDown) {
              termViewRef?.pointerMouseDown(xPx, yPx, btnCode)
            } else {
              termViewRef?.pointerMouseUp(xPx, yPx, btnCode, settings.autoCopySelection)
            }
          }
        }
      },
      onPointerWheelCss = { xPx, yPx, deltaLines ->
        termViewRef?.pointerWheel(xPx, yPx, deltaLines.toFloat())
      },
      onShortcutAction = { shortcut ->
        when (shortcut) {
          VirtualTouchpadController.RemoteShortcut.ZOOM_STEP_IN -> {
            updateSettings(settings.copy(fontSizePt = sanitizeTerminalFontSizePt(settings.fontSizePt + 0.5f)))
          }
          VirtualTouchpadController.RemoteShortcut.ZOOM_STEP_OUT -> {
            updateSettings(settings.copy(fontSizePt = sanitizeTerminalFontSizePt(settings.fontSizePt - 0.5f)))
          }
          VirtualTouchpadController.RemoteShortcut.ALT_TAB_NEXT -> switchRelativeTab(+1)
          VirtualTouchpadController.RemoteShortcut.ALT_TAB_PREV -> switchRelativeTab(-1)
          VirtualTouchpadController.RemoteShortcut.TASK_VIEW -> {
            val target = resolveTargetScreenKeyboardMode(false, preferredScreenKeyboard)
            setKeyboardMode(target)
          }
          VirtualTouchpadController.RemoteShortcut.SHOW_DESKTOP -> {
            setKeyboardMode(ActiveScreenKeyboardMode.NONE)
          }
          else -> Unit
        }
      },
      onCursorInputSourceChanged = { suppressed ->
        cursorSuppressedByFinger = suppressed
        val shouldSuppress =
          latestOverlaySuspendsPointerCapture ||
            (settings.touchInputMode == TouchInputMode.DIRECT_TOUCH && suppressed && !hasPhysicalMouse)
        cursorOverlayRef?.setSuppressedByDirectTouch(shouldSuppress)
      },
      onCaptureStateChanged = { captured ->
        pointerCaptured = captured
        if (!captured) {
          suppressViewportMouseUpAfterTitleDismiss = false
        }
      },
      isControlPanelOpenProvider = { toolbarExpanded },
      onDismissControlPanel = { toolbarExpanded = false },
      settings = settings,
      hasPhysicalMouse = hasPhysicalMouse,
      overlaySuspendsPointerCapture = overlaySuspendsPointerCapture,
      isAnyKeyboardOpen = isAnyKeyboardOpen,
      cursorSuppressedByFinger = cursorSuppressedByFinger,
      densityValue = density.density,
      onAttachTouchOverlay = { touchOverlayRef = it },
      onAttachCursorOverlay = { cursorOverlayRef = it },
    )
  }

  // Reused dialogs (extracted to keep RemoteTerminalScreen under JVM 64KB method size limit)
  TerminalScreenDialogs(
    context = context,
    showAccessibilityGuide = showAccessibilityGuide,
    onDismissAccessibilityGuide = { showAccessibilityGuide = false },
    showShortcutEditor = showShortcutEditor,
    customShortcuts = customShortcuts,
    onUpdateCustomShortcuts = { next ->
      customShortcuts = next
      uiPrefs.edit().putString(KEY_TERMINAL_CUSTOM_SHORTCUTS, CustomShortcutCatalog.encode(next)).apply()
    },
    onDismissShortcutEditor = {
      showShortcutEditor = false
      if (activeKeyboardMode == ActiveScreenKeyboardMode.SYSTEM_IME) {
        showSystemIme(true)
      }
    },
    showGestureGuide = showGestureGuide,
    settings = settings,
    onDismissGestureGuide = { showGestureGuide = false },
    showCredDialog = showCredDialog,
    hostOsLabel = hostOsLabel,
    isUnixHost = isUnixHost,
    credDialogTitle = credDialogTitle,
    credDialogHint = credDialogHint,
    credUserInput = credUserInput,
    onCredUserChange = { credUserInput = it },
    credPassInput = credPassInput,
    onCredPassChange = { credPassInput = it },
    credDomainInput = credDomainInput,
    onCredDomainChange = { credDomainInput = it },
    credElevatedChecked = credElevatedChecked,
    onCredElevatedChange = { credElevatedChecked = it },
    credSaveChecked = credSaveChecked,
    onCredSaveChange = { credSaveChecked = it },
    hasSavedCredentials = profile.terminalUsername.isNotBlank() || profile.terminalPassword.isNotEmpty(),
    onSaveCredentials = onSaveCredentials,
    onDismissCredDialog = {
      showCredDialog = false
      pendingCreateAfterCred = null
    },
    onConfirmCredDialog = { u, p, d ->
      if (credSaveChecked) {
        onSaveCredentials(u, p, d)
      }
      val pending = pendingCreateAfterCred
      showCredDialog = false
      pendingCreateAfterCred = null
      if (pending != null) {
        createNewTab(
          shell = pending.shell,
          elevated = credElevatedChecked,
          username = u,
          password = p,
          domain = d,
          forceLogon = pending.forceLogon,
        )
      } else {
        Toast.makeText(context, "已加密保存终端登录凭证", Toast.LENGTH_SHORT).show()
      }
    },
  )

  pendingUnsafePasteText?.let { unsafeText ->
    val breaks = remember(unsafeText) {
      unsafeText.replace("\r\n", "\n").replace('\r', '\n').count { it == '\n' }
    }
    val preview = remember(unsafeText) {
      if (unsafeText.length > 140) unsafeText.take(140) + "..." else unsafeText
    }
    AlertDialog(
      onDismissRequest = { pendingUnsafePasteText = null },
      title = { Text("多行粘贴确认", style = MaterialTheme.typography.titleMedium) },
      text = {
        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
          Text(
            "剪贴板文本包含 $breaks 处换行，当前终端未开启括号粘贴模式，直接粘贴可能导致命令立即自动执行。",
            style = MaterialTheme.typography.bodySmall,
          )
          Surface(
            shape = RoundedCornerShape(8.dp),
            color = MaterialTheme.colorScheme.surfaceVariant.copy(alpha = 0.6f),
          ) {
            Text(
              text = preview,
              style = MaterialTheme.typography.bodySmall,
              fontFamily = FontFamily.Monospace,
              modifier = Modifier.padding(8.dp),
            )
          }
        }
      },
      confirmButton = {
        Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
          TextButton(
            onClick = {
              pendingUnsafePasteText = null
              performPasteTextToActive(unsafeText)
            },
          ) { Text("原样粘贴") }
          Button(
            onClick = {
              pendingUnsafePasteText = null
              val collapsed = collapseMultilineForPaste(unsafeText)
              if (collapsed.isNotEmpty()) {
                performPasteTextToActive(collapsed)
              }
            },
          ) { Text("合并为单行") }
        }
      },
      dismissButton = {
        TextButton(onClick = { pendingUnsafePasteText = null }) { Text("取消") }
      },
    )
  }
}

@Composable
private fun TerminalControlPanelSlot(
  hostDisplayName: String,
  routeBadge: String,
  isConnected: Boolean,
  tabCount: Int,
  activeTitle: String,
  activeColsRows: Pair<Int, Int>,
  profile: ConnectionProfile,
  network: TerminalNetworkUiBridge,
  isDarwinHost: Boolean,
  isLinuxHost: Boolean,
  settings: TerminalUiSettings,
  activeColorScheme: TerminalColorSchemePreset,
  fontCatalogVersion: Int,
  fontImporting: Boolean,
  a11yEnabled: Boolean,
  a11yBypassed: Boolean,
  multiControlEnabled: Boolean,
  keyboardActive: Boolean,
  preferredScreenKeyboard: PreferredScreenKeyboard,
  panelWidth: androidx.compose.ui.unit.Dp,
  panelMaxHeight: androidx.compose.ui.unit.Dp,
  isInteractive: Boolean,
  overlayRegistry: OverlayBoundsRegistry,
  onDismissPanel: () -> Unit,
  onDetachAndExit: () -> Unit,
  onToggleKeyboard: () -> Unit,
  onSelectPreferredScreenKeyboard: (PreferredScreenKeyboard) -> Unit,
  onUpdateSettings: (TerminalUiSettings) -> Unit,
  onImportFont: (Boolean) -> Unit,
  onDeleteImportedFont: (String) -> Unit,
  onSendCtrlC: () -> Unit,
  onCopySelection: () -> Unit,
  onPasteClipboard: () -> Unit,
  onSelectAll: () -> Unit,
  onSyncRemoteSessions: () -> Unit,
  onReconnectTunnel: () -> Unit,
  onOpenCredentialManager: () -> Unit,
  onOpenForceLogonDialog: () -> Unit,
  onOpenGestureGuide: () -> Unit,
  onOpenShortcutEditor: () -> Unit,
  onOpenAccessibilityGuide: () -> Unit,
  onOpenAccessibilitySettings: () -> Unit,
) {
  TerminalControlPanelCard(
    hostDisplayName = hostDisplayName,
    routeBadge = routeBadge,
    isConnected = isConnected,
    tabCount = tabCount,
    activeTitle = activeTitle,
    activeColsRows = activeColsRows,
    profile = profile,
    relayPool = network.relayPool,
    networkSnapshot = network.snapshot,
    networkRxBps = network.rxBps,
    networkTxBps = network.txBps,
    networkStartedAtMs = network.startedAtMs,
    networkNotice = network.notice,
    isDarwinHost = isDarwinHost,
    isLinuxHost = isLinuxHost,
    settings = settings,
    activeColorScheme = activeColorScheme,
    fontCatalogVersion = fontCatalogVersion,
    fontImporting = fontImporting,
    a11yEnabled = a11yEnabled,
    a11yBypassed = a11yBypassed,
    multiControlEnabled = multiControlEnabled,
    keyboardActive = keyboardActive,
    preferredScreenKeyboard = preferredScreenKeyboard,
    panelWidth = panelWidth,
    panelMaxHeight = panelMaxHeight,
    isInteractive = isInteractive,
    modifier = Modifier.then(
      if (isInteractive) {
        Modifier.registerBlockingOverlay(overlayRegistry, "terminal_control_panel")
      } else {
        Modifier
      },
    ),
    onDismissPanel = onDismissPanel,
    onDetachAndExit = onDetachAndExit,
    onToggleKeyboard = onToggleKeyboard,
    onSelectPreferredScreenKeyboard = onSelectPreferredScreenKeyboard,
    onUpdateSettings = onUpdateSettings,
    onImportFont = onImportFont,
    onDeleteImportedFont = onDeleteImportedFont,
    onSendCtrlC = onSendCtrlC,
    onCopySelection = onCopySelection,
    onPasteClipboard = onPasteClipboard,
    onSelectAll = onSelectAll,
    onSyncRemoteSessions = onSyncRemoteSessions,
    onSwitchRoute = network.onSwitchRoute,
    onQuickSwitchTransport = network.onQuickSwitchTransport,
    onReconnectTunnel = onReconnectTunnel,
    onApplyNetworkConfig = network.onApplyNetworkConfig,
    onOpenCredentialManager = onOpenCredentialManager,
    onOpenForceLogonDialog = onOpenForceLogonDialog,
    onOpenGestureGuide = onOpenGestureGuide,
    onOpenShortcutEditor = onOpenShortcutEditor,
    onOpenAccessibilityGuide = onOpenAccessibilityGuide,
    onOpenAccessibilitySettings = onOpenAccessibilitySettings,
  )
}

@Composable
private fun TerminalScreenDialogs(
  context: Context,
  showAccessibilityGuide: Boolean,
  onDismissAccessibilityGuide: () -> Unit,
  showShortcutEditor: Boolean,
  customShortcuts: List<CustomShortcutItem>,
  onUpdateCustomShortcuts: (List<CustomShortcutItem>) -> Unit,
  onDismissShortcutEditor: () -> Unit,
  showGestureGuide: Boolean,
  settings: TerminalUiSettings,
  onDismissGestureGuide: () -> Unit,
  showCredDialog: Boolean,
  hostOsLabel: String,
  isUnixHost: Boolean,
  credDialogTitle: String,
  credDialogHint: String,
  credUserInput: String,
  onCredUserChange: (String) -> Unit,
  credPassInput: String,
  onCredPassChange: (String) -> Unit,
  credDomainInput: String,
  onCredDomainChange: (String) -> Unit,
  credElevatedChecked: Boolean,
  onCredElevatedChange: (Boolean) -> Unit,
  credSaveChecked: Boolean,
  onCredSaveChange: (Boolean) -> Unit,
  hasSavedCredentials: Boolean,
  onSaveCredentials: (username: String, password: String, domain: String) -> Unit,
  onDismissCredDialog: () -> Unit,
  onConfirmCredDialog: (username: String, password: String, domain: String) -> Unit,
) {
  if (showAccessibilityGuide) {
    AccessibilityPermissionGuideDialog(
      onOpenAccessibilitySettings = {
        runCatching { context.startActivity(Intent(Settings.ACTION_ACCESSIBILITY_SETTINGS)) }
      },
      onOpenAppDetailsSettings = {
        runCatching {
          context.startActivity(
            Intent(
              Settings.ACTION_APPLICATION_DETAILS_SETTINGS,
              Uri.parse("package:${context.packageName}"),
            ),
          )
        }.onFailure {
          runCatching { context.startActivity(Intent(Settings.ACTION_ACCESSIBILITY_SETTINGS)) }
        }
      },
      onDismiss = onDismissAccessibilityGuide,
    )
  }

  if (showShortcutEditor) {
    CustomShortcutEditorDialog(
      selectedItems = customShortcuts,
      isMacOsHost = false,
      onUpdateSelected = onUpdateCustomShortcuts,
      onDismiss = onDismissShortcutEditor,
    )
  }

  if (showGestureGuide) {
    val isNative = settings.touchInputMode == TouchInputMode.DIRECT_TOUCH
    TouchpadGestureGuideDialog(
      customTitle = if (isNative) "安卓原生触控手势指南" else "终端全屏触控板手势指南",
      customGroups = terminalTouchGestureGuideGroups(
        isNativeTouchMode = isNative,
        threeFingerDragEnabled = settings.threeFingerDrag,
      ),
      onDismiss = onDismissGestureGuide,
    )
  }

  if (showCredDialog) {
    AlertDialog(
      onDismissRequest = onDismissCredDialog,
      title = { Text(credDialogTitle, style = MaterialTheme.typography.titleMedium) },
      text = {
        Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
          Text(credDialogHint, style = MaterialTheme.typography.bodySmall)
          OutlinedTextField(
            value = credUserInput,
            onValueChange = onCredUserChange,
            label = { Text("$hostOsLabel 用户名") },
            placeholder = { Text(if (isUnixHost) "输入 $hostOsLabel 本地用户名" else "如 Administrator 或 user@outlook.com") },
            singleLine = true,
            modifier = Modifier.fillMaxWidth(),
          )
          OutlinedTextField(
            value = credPassInput,
            onValueChange = onCredPassChange,
            label = { Text("$hostOsLabel 密码") },
            visualTransformation = PasswordVisualTransformation(),
            singleLine = true,
            modifier = Modifier.fillMaxWidth(),
          )
          OutlinedTextField(
            value = credDomainInput,
            onValueChange = onCredDomainChange,
            label = { Text(if (isUnixHost) "域（$hostOsLabel 本地账号留空）" else "域（可选，本地账户留空）") },
            singleLine = true,
            modifier = Modifier.fillMaxWidth(),
          )
          Row(
            verticalAlignment = Alignment.CenterVertically,
            modifier = Modifier.clickable { onCredElevatedChange(!credElevatedChecked) },
          ) {
            Checkbox(checked = credElevatedChecked, onCheckedChange = onCredElevatedChange)
            Text(if (isUnixHost) "以 root 身份运行终端" else "以管理员身份运行终端", style = MaterialTheme.typography.bodySmall)
          }
          Row(
            verticalAlignment = Alignment.CenterVertically,
            modifier = Modifier.clickable { onCredSaveChange(!credSaveChecked) },
          ) {
            Checkbox(checked = credSaveChecked, onCheckedChange = onCredSaveChange)
            Text("在控制端加密保存此登录凭证", style = MaterialTheme.typography.bodySmall)
          }
          if (hasSavedCredentials) {
            TextButton(
              onClick = {
                onSaveCredentials("", "", "")
                Toast.makeText(context, "已清除保存的终端凭证", Toast.LENGTH_SHORT).show()
              },
              contentPadding = PaddingValues(horizontal = 4.dp, vertical = 0.dp),
            ) {
              Text("清除已保存的终端凭证", color = MaterialTheme.colorScheme.error, fontSize = 12.sp)
            }
          }
        }
      },
      confirmButton = {
        Button(
          onClick = {
            val u = credUserInput.trim()
            val p = credPassInput
            val d = credDomainInput.trim()
            if (u.isBlank() || p.isEmpty()) {
              Toast.makeText(context, "请输入 $hostOsLabel 用户名和密码", Toast.LENGTH_SHORT).show()
              return@Button
            }
            onConfirmCredDialog(u, p, d)
          },
        ) { Text("确认") }
      },
      dismissButton = {
        TextButton(onClick = onDismissCredDialog) { Text("取消") }
      },
    )
  }
}

@Composable
private fun TerminalFloatingButtonsSlot(
  isConnected: Boolean,
  keyboardActive: Boolean,
  accessoryBarHeightPx: Int,
  accessoryRevealFraction: Float,
  showPcKeyboard: Boolean,
  currentPcKeyboardHeightPx: Float,
  pcKeyboardRevealAnim: Animatable<Float, *>,
  overlayRegistry: OverlayBoundsRegistry,
  topSafeMarginPx: Int,
  onOpenPanel: (Float, Float) -> Unit,
  onToggleKeyboard: () -> Unit,
) {
  val reservedPcKeyboardBottomPx = if (showPcKeyboard) {
    (currentPcKeyboardHeightPx * pcKeyboardRevealAnim.value.coerceIn(0f, 1f)).roundToInt()
  } else {
    0
  }
  DraggableSessionFloatingButtons(
    isConnected = isConnected,
    keyboardActive = keyboardActive,
    viewOnly = false,
    accessoryBarHeightPx = accessoryBarHeightPx,
    accessoryRevealFraction = accessoryRevealFraction,
    pcKeyboardBottomPx = reservedPcKeyboardBottomPx,
    overlayRegistry = overlayRegistry,
    onOpenPanel = onOpenPanel,
    onToggleKeyboard = onToggleKeyboard,
    prefsKeyPrefix = "terminal_floating",
    topSafeMarginPx = topSafeMarginPx,
  )
}

@Composable
private fun TerminalNewTabSplitButton(
  enabled: Boolean,
  menuExpanded: Boolean,
  onMenuExpandedChange: (Boolean) -> Unit,
  availableShells: List<RemoteTerminalShellOption>,
  isDarwinHost: Boolean,
  isLinuxHost: Boolean,
  isUnixHost: Boolean,
  hostOsLabel: String,
  textPrimaryCol: Color,
  textMutedCol: Color,
  dividerCol: Color,
  defaultElevated: Boolean,
  onCreateTab: (shell: String, elevated: Boolean) -> Unit,
  onOpenForceLogon: (elevated: Boolean) -> Unit,
) {
  Row(
    modifier = Modifier
      .padding(start = 4.dp, bottom = 4.dp)
      .height(30.dp)
      .clip(RoundedCornerShape(6.dp)),
    verticalAlignment = Alignment.CenterVertically,
  ) {
    Box(
      modifier = Modifier
        .size(30.dp)
        .clickable(enabled = enabled) { onCreateTab("", defaultElevated) },
      contentAlignment = Alignment.Center,
    ) {
      Text(
        text = "+",
        color = if (enabled) textPrimaryCol else textMutedCol.copy(alpha = 0.4f),
        fontSize = 18.sp,
        fontWeight = FontWeight.Light,
      )
    }
    Box(
      modifier = Modifier
        .width(1.dp)
        .height(14.dp)
        .background(dividerCol),
    )
    Box {
      Box(
        modifier = Modifier
          .width(26.dp)
          .fillMaxHeight()
          .clickable { onMenuExpandedChange(true) },
        contentAlignment = Alignment.Center,
      ) {
        MinimalVectorIcon(
          glyph = MinimalGlyph.CHEVRON_DOWN,
          tint = textMutedCol,
          modifier = Modifier.size(14.dp),
        )
      }
      DropdownMenu(
        expanded = menuExpanded,
        onDismissRequest = { onMenuExpandedChange(false) },
      ) {
        val shells = availableShells.ifEmpty {
          when {
            isDarwinHost -> listOf(
              RemoteTerminalShellOption("zsh", "Zsh"),
              RemoteTerminalShellOption("bash", "Bash"),
              RemoteTerminalShellOption("sh", "sh"),
            )
            isLinuxHost -> listOf(
              RemoteTerminalShellOption("bash", "Bash"),
              RemoteTerminalShellOption("sh", "sh"),
              RemoteTerminalShellOption("zsh", "Zsh"),
            )
            else -> listOf(
              RemoteTerminalShellOption("pwsh", "PowerShell 7"),
              RemoteTerminalShellOption("powershell", "PowerShell"),
              RemoteTerminalShellOption("cmd", "命令提示符"),
            )
          }
        }
        if (isUnixHost) {
          shells.forEachIndexed { i, sh ->
            DropdownMenuItem(
              text = { Text("普通用户: ${sh.label}" + if (i == 0) " (默认)" else "") },
              onClick = {
                onMenuExpandedChange(false)
                onCreateTab(sh.id, false)
              },
            )
          }
          HorizontalDivider()
          shells.forEach { sh ->
            DropdownMenuItem(
              text = { Text("root: ${sh.label}") },
              onClick = {
                onMenuExpandedChange(false)
                onCreateTab(sh.id, true)
              },
            )
          }
          HorizontalDivider()
          DropdownMenuItem(
            text = { Text("使用指定 $hostOsLabel 账号新建...") },
            onClick = {
              onMenuExpandedChange(false)
              onOpenForceLogon(false)
            },
          )
        } else {
          shells.forEachIndexed { i, sh ->
            DropdownMenuItem(
              text = { Text("管理员: ${sh.label}" + if (i == 0) " (默认)" else "") },
              onClick = {
                onMenuExpandedChange(false)
                onCreateTab(sh.id, true)
              },
            )
          }
          HorizontalDivider()
          shells.forEach { sh ->
            DropdownMenuItem(
              text = { Text("普通用户: ${sh.label}") },
              onClick = {
                onMenuExpandedChange(false)
                onCreateTab(sh.id, false)
              },
            )
          }
          HorizontalDivider()
          DropdownMenuItem(
            text = { Text("使用指定 Windows 账号新建...") },
            onClick = {
              onMenuExpandedChange(false)
              onOpenForceLogon(true)
            },
          )
        }
      }
    }
  }
}

@Composable
private fun TerminalTabBarStatusPills(
  showRimePill: Boolean,
  rimeReady: Boolean,
  rimeLoading: Boolean,
  rimeChineseMode: Boolean,
  rimeAsciiPunct: Boolean,
  onToggleRime: () -> Unit,
  hostDisplayName: String,
  tunnelHandle: Long,
  tunnelConnecting: Boolean,
  routeBadge: String,
  isLightTheme: Boolean,
  tabHoverBg: Color,
  accentColor: Color,
  textMutedCol: Color,
) {
  if (showRimePill) {
    Surface(
      modifier = Modifier
        .padding(start = 4.dp, bottom = 6.dp)
        .clip(RoundedCornerShape(999.dp))
        .clickable(enabled = rimeReady, onClick = onToggleRime),
      shape = RoundedCornerShape(999.dp),
      color = if (rimeChineseMode) accentColor.copy(alpha = 0.22f) else tabHoverBg,
      border = if (rimeChineseMode) BorderStroke(1.dp, accentColor.copy(alpha = 0.65f)) else null,
    ) {
      Text(
        text = when {
          rimeLoading -> "词库…"
          rimeChineseMode && rimeAsciiPunct -> "中·"
          rimeChineseMode -> "中"
          else -> "英"
        },
        color = if (rimeChineseMode) accentColor else textMutedCol,
        fontSize = 10.sp,
        fontWeight = if (rimeChineseMode) FontWeight.SemiBold else FontWeight.Normal,
        maxLines = 1,
        modifier = Modifier.padding(horizontal = 7.dp, vertical = 2.dp),
      )
    }
  }

  val pillDev = hostDisplayName.ifBlank { "远程设备" }
  val pillConnected = tunnelHandle > 0L && routeBadge != "重连中"
  val pillText = when {
    routeBadge.isNotBlank() && routeBadge != pillDev -> "$pillDev  $routeBadge"
    tunnelConnecting -> "$pillDev  连接中"
    tunnelHandle <= 0L -> "$pillDev  已断开"
    else -> pillDev
  }
  val pillBg = if (isLightTheme) Color.Black.copy(alpha = 0.08f) else Color.White.copy(alpha = 0.08f)
  val pillDotColor = if (pillConnected) Color(0xFF22C55E) else Color(0xFFF59E0B)
  Surface(
    modifier = Modifier
      .padding(start = 4.dp, bottom = 6.dp)
      .widthIn(max = 240.dp),
    shape = RoundedCornerShape(999.dp),
    color = pillBg,
  ) {
    Row(
      modifier = Modifier.padding(horizontal = 8.dp, vertical = 2.dp),
      verticalAlignment = Alignment.CenterVertically,
      horizontalArrangement = Arrangement.spacedBy(5.dp),
    ) {
      Box(
        modifier = Modifier
          .size(7.dp)
          .background(pillDotColor, CircleShape),
      )
      Text(
        text = pillText,
        color = textMutedCol,
        fontSize = 10.sp,
        maxLines = 1,
        overflow = TextOverflow.Ellipsis,
      )
    }
  }
}

@Composable
private fun androidx.compose.foundation.layout.BoxScope.TerminalViewportOverlays(
  showQuickActionPill: Boolean,
  selectionText: String,
  toolbarExpanded: Boolean,
  overlayRegistry: OverlayBoundsRegistry,
  onCopySelection: () -> Unit,
  onCopySelectionSingleLine: () -> Unit,
  onPasteClipboard: () -> Unit,
  onSelectAll: () -> Unit,
  onSendCtrlC: () -> Unit,
  onDismissQuickPill: () -> Unit,
  pinchFontBadgePt: Float,
  showStatusCard: Boolean,
  isConnecting: Boolean,
  hostDisplayName: String,
  errorMessage: String,
  paneBg: Color,
  stripBg: Color,
  dividerCol: Color,
  textPrimaryCol: Color,
  textMutedCol: Color,
  accentCol: Color,
  onBack: () -> Unit,
  onRetryStatusCard: () -> Unit,
  showReconnectingPill: Boolean,
  reconnectingText: String,
  onRetryReconnect: () -> Unit,
) {
  if ((showQuickActionPill || selectionText.isNotEmpty()) && !toolbarExpanded) {
    Surface(
      modifier = Modifier
        .align(Alignment.TopCenter)
        .padding(top = 10.dp)
        .registerBlockingOverlay(overlayRegistry, "terminal_context_pill"),
      shape = RoundedCornerShape(999.dp),
      color = SurfaceBase.copy(alpha = 0.94f),
      border = BorderStroke(1.dp, BorderStrong),
      shadowElevation = 6.dp,
    ) {
      Row(
        modifier = Modifier.padding(horizontal = 8.dp, vertical = 5.dp),
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        verticalAlignment = Alignment.CenterVertically,
      ) {
        if (selectionText.isNotEmpty()) {
          MinimalChip(label = "复制", selected = true, onClick = onCopySelection)
          if (selectionText.contains('\n')) {
            MinimalChip(label = "单行复制", selected = false, onClick = onCopySelectionSingleLine)
          }
        }
        MinimalChip(label = "粘贴", selected = false, onClick = onPasteClipboard)
        MinimalChip(label = "全选", selected = false, onClick = onSelectAll)
        MinimalChip(label = "Ctrl+C", selected = false, onClick = onSendCtrlC)
        MinimalChip(label = "关闭", selected = false, onClick = onDismissQuickPill)
      }
    }
  }

  if (pinchFontBadgePt > 0f) {
    Surface(
      modifier = Modifier
        .align(Alignment.Center)
        .padding(bottom = 48.dp),
      shape = RoundedCornerShape(999.dp),
      color = Color(0xCC18181B),
      border = BorderStroke(1.dp, Color(0x44FFFFFF)),
    ) {
      Text(
        text = "字号 ${formatTerminalFontSizePt(pinchFontBadgePt)}",
        color = Color.White,
        fontSize = 13.sp,
        fontWeight = FontWeight.Medium,
        modifier = Modifier.padding(horizontal = 14.dp, vertical = 7.dp),
      )
    }
  }

  if (showStatusCard) {
    Box(
      modifier = Modifier
        .fillMaxSize()
        .background(paneBg.copy(alpha = 0.94f)),
      contentAlignment = Alignment.Center,
    ) {
      Surface(
        modifier = Modifier.padding(horizontal = 24.dp),
        shape = RoundedCornerShape(12.dp),
        color = stripBg,
        border = BorderStroke(1.dp, dividerCol),
      ) {
        Column(
          modifier = Modifier.padding(20.dp),
          horizontalAlignment = Alignment.CenterHorizontally,
          verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
          if (isConnecting) {
            CircularProgressIndicator(modifier = Modifier.size(26.dp), strokeWidth = 2.4.dp)
            Text("正在连接 $hostDisplayName 终端...", color = textPrimaryCol, fontWeight = FontWeight.Medium)
            Text("复用加密长连接隧道，无需开启远控画面", color = textMutedCol, fontSize = 12.sp)
          } else {
            Text(text = errorMessage, color = textPrimaryCol, fontSize = 13.sp)
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
              OutlinedButton(onClick = onBack) { Text("返回") }
              Button(onClick = onRetryStatusCard) { Text("重试") }
            }
          }
        }
      }
    }
  }

  if (showReconnectingPill) {
    Surface(
      modifier = Modifier
        .align(Alignment.TopCenter)
        .padding(top = 10.dp),
      shape = RoundedCornerShape(999.dp),
      color = stripBg,
      border = BorderStroke(1.dp, dividerCol),
      shadowElevation = 4.dp,
    ) {
      Row(
        modifier = Modifier.padding(horizontal = 12.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
      ) {
        CircularProgressIndicator(modifier = Modifier.size(12.dp), strokeWidth = 1.8.dp)
        Text(
          text = reconnectingText,
          color = textPrimaryCol,
          fontSize = 11.5.sp,
          maxLines = 1,
          overflow = TextOverflow.Ellipsis,
        )
        Text(
          text = "重试",
          color = accentCol,
          fontSize = 11.5.sp,
          fontWeight = FontWeight.Medium,
          modifier = Modifier
            .clip(RoundedCornerShape(6.dp))
            .clickable(onClick = onRetryReconnect)
            .padding(horizontal = 4.dp, vertical = 1.dp),
        )
      }
    }
  }
}

@Composable
private fun androidx.compose.foundation.layout.BoxScope.TerminalReleasedPointerPrompt(
  isConnected: Boolean,
  hasPhysicalMouse: Boolean,
  usePointerCapture: Boolean,
  pointerCaptured: Boolean,
  overlayBlocksPrompt: Boolean,
  overlaySuspendsPointerCapture: Boolean,
  isAnyKeyboardOpen: Boolean,
  overlayRegistry: OverlayBoundsRegistry,
  onRequestEligible: () -> Unit,
  onRequestByUser: () -> Unit,
) {
  val rawShow = shouldShowReleasedPointerPrompt(
    isConnected = isConnected,
    isExtendMode = false,
    hasPhysicalMouse = hasPhysicalMouse,
    usePointerCapture = usePointerCapture,
    pointerCaptured = pointerCaptured,
    toolbarExpanded = overlayBlocksPrompt,
    softKeyboardActive = isAnyKeyboardOpen,
    viewOnly = false,
  )
  var showPill by remember { mutableStateOf(false) }
  LaunchedEffect(rawShow) {
    if (!rawShow) {
      showPill = false
    } else {
      delay(RELEASED_POINTER_PROMPT_DELAY_MS)
      showPill = true
    }
  }
  LaunchedEffect(isConnected, hasPhysicalMouse, usePointerCapture, overlaySuspendsPointerCapture, isAnyKeyboardOpen) {
    if (isConnected && hasPhysicalMouse && usePointerCapture && !overlaySuspendsPointerCapture && !isAnyKeyboardOpen) {
      onRequestEligible()
    }
  }
  if (showPill) {
    Surface(
      modifier = Modifier
        .align(Alignment.TopCenter)
        .statusBarsPadding()
        .padding(top = 54.dp)
        .registerBlockingOverlay(overlayRegistry, "terminal_released_pointer_pill")
        .clickable(onClick = onRequestByUser),
      shape = RoundedCornerShape(999.dp),
      color = SurfaceBase.copy(alpha = 0.88f),
      border = BorderStroke(1.dp, HairlineBorder),
      shadowElevation = 6.dp,
    ) {
      Row(
        modifier = Modifier.padding(horizontal = 12.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp),
      ) {
        StatusDot(color = StatusWarning)
        Text(
          text = "已释放沉浸式鼠标 · 点击画面即可恢复",
          style = MaterialTheme.typography.labelSmall,
          color = TextPrimary,
          maxLines = 1,
          softWrap = false,
        )
      }
    }
  }
}

@Composable
private fun TerminalTouchAndCursorOverlays(
  overlayRegistry: OverlayBoundsRegistry,
  viewportBoundsProvider: () -> ComposeRect,
  pointerController: PointerCaptureController,
  cursorOverlayProvider: () -> CursorOverlayView?,
  onPointerMoveCss: (Float, Float, Int) -> Unit,
  onPointerButtonCss: (RdpMouseButton, Boolean, Float, Float) -> Unit,
  onPointerWheelCss: (Float, Float, Int) -> Unit,
  onShortcutAction: (VirtualTouchpadController.RemoteShortcut) -> Unit,
  onCursorInputSourceChanged: (Boolean) -> Unit,
  onCaptureStateChanged: (Boolean) -> Unit,
  isControlPanelOpenProvider: () -> Boolean,
  onDismissControlPanel: () -> Unit,
  settings: TerminalUiSettings,
  hasPhysicalMouse: Boolean,
  overlaySuspendsPointerCapture: Boolean,
  isAnyKeyboardOpen: Boolean,
  cursorSuppressedByFinger: Boolean,
  densityValue: Float,
  onAttachTouchOverlay: (TerminalTouchOverlayView) -> Unit,
  onAttachCursorOverlay: (CursorOverlayView) -> Unit,
) {
  AndroidView(
    modifier = Modifier.fillMaxSize(),
    factory = { ctx ->
      TerminalTouchOverlayView(
        context = ctx,
        overlayRegistry = overlayRegistry,
        viewportBoundsProvider = viewportBoundsProvider,
        pointerController = pointerController,
        cursorOverlayProvider = cursorOverlayProvider,
        cssScaleProvider = { 1f },
        onPointerMoveCss = onPointerMoveCss,
        onPointerButtonCss = onPointerButtonCss,
        onPointerWheelCss = onPointerWheelCss,
        onShortcutAction = onShortcutAction,
        onCursorInputSourceChanged = onCursorInputSourceChanged,
        onCaptureStateChanged = onCaptureStateChanged,
        isControlPanelOpenProvider = isControlPanelOpenProvider,
        onDismissControlPanel = onDismissControlPanel,
      ).apply {
        layoutParams = ViewGroup.LayoutParams(
          ViewGroup.LayoutParams.MATCH_PARENT,
          ViewGroup.LayoutParams.MATCH_PARENT,
        )
        updateConfig(
          mode = settings.touchInputMode,
          naturalScroll = settings.naturalScroll,
          threeFingerDrag = settings.threeFingerDrag,
          pointerAcceleration = settings.pointerAcceleration,
          touchpadSensitivity = settings.mouseSensitivity,
          usePointerCapture = settings.usePointerCapture,
          physicalMouseSensitivity = settings.physicalMouseSensitivity,
          physicalMouseConnected = hasPhysicalMouse,
        )
        onAttachTouchOverlay(this)
      }
    },
    update = { view ->
      view.updateConfig(
        mode = settings.touchInputMode,
        naturalScroll = settings.naturalScroll,
        threeFingerDrag = settings.threeFingerDrag,
        pointerAcceleration = settings.pointerAcceleration,
        touchpadSensitivity = settings.mouseSensitivity,
        usePointerCapture = settings.usePointerCapture,
        physicalMouseSensitivity = settings.physicalMouseSensitivity,
        physicalMouseConnected = hasPhysicalMouse,
      )
      view.setOverlaySuspended(overlaySuspendsPointerCapture)
      view.setAnyOnScreenKeyboardActive(isAnyKeyboardOpen)
    },
  )

  val effectiveCursorScalePercent = (settings.cursorScalePercent * (densityValue / 1.35f).coerceAtLeast(1f))
    .roundToInt()
    .coerceIn(100, 500)
  val suppressOverlayCursor =
    overlaySuspendsPointerCapture ||
      (settings.touchInputMode == TouchInputMode.DIRECT_TOUCH && cursorSuppressedByFinger && !hasPhysicalMouse)
  AndroidView(
    modifier = Modifier.fillMaxSize(),
    factory = { ctx ->
      CursorOverlayView(ctx).apply {
        layoutParams = ViewGroup.LayoutParams(
          ViewGroup.LayoutParams.MATCH_PARENT,
          ViewGroup.LayoutParams.MATCH_PARENT,
        )
        setRemoteScalePercent(effectiveCursorScalePercent)
        setSuppressedByDirectTouch(suppressOverlayCursor)
        onAttachCursorOverlay(this)
      }
    },
    update = { overlay ->
      overlay.setRemoteScalePercent(effectiveCursorScalePercent)
      overlay.setSuppressedByDirectTouch(suppressOverlayCursor)
    },
  )
}
