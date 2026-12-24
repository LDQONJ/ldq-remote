package com.ldq.rdp.ui.session

import android.content.Context
import android.content.Intent
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.BitmapShader
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.Matrix
import android.graphics.Paint
import android.graphics.Shader
import android.graphics.Typeface
import android.util.Log
import androidx.core.content.pm.ShortcutInfoCompat
import androidx.core.content.pm.ShortcutManagerCompat
import androidx.core.graphics.drawable.IconCompat
import com.ldq.rdp.data.ProfileRepository
import com.ldq.rdp.model.ConnectionProfile
import com.ldq.rdp.model.TransportMode
import com.ldq.rdp.model.normalizeHostOs
import com.ldq.rdp.rdp.RemoteSessionCoordinator
import com.ldq.rdp.tunnel.HostProbeStatus
import com.ldq.rdp.tunnel.TunnelClientManager
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicReference

/**
 * Publishes paired remote devices as Android Sharing Shortcuts (Direct Share) so they appear in
 * the top row of the system sharesheet for one-tap background transfer.
 */
object ShareDirectShortcutManager {
  private const val TAG = "ShareDirectShortcut"
  const val SHARE_TARGET_CATEGORY = "com.ldq.rdp.SHARE_DEVICE_TARGET"
  const val SHORTCUT_ID_PREFIX = "share_device_"
  const val EXTRA_DIRECT_PROFILE_ID = "com.ldq.rdp.extra.DIRECT_SHARE_PROFILE_ID"
  private const val MAX_DIRECT_SHARE_TARGETS = 8
  private const val AVATAR_SIZE_PX = 192

  private val syncExecutor = Executors.newSingleThreadExecutor { r ->
    Thread(r, "ldq-share-shortcuts").apply { isDaemon = true }
  }

  private data class PendingSyncArgs(
    val appCtx: Context,
    val profiles: List<ConnectionProfile>,
    val hostStatuses: Map<String, HostProbeStatus>,
    val liveSessionIds: Set<String>,
    val readyRooms: Set<String>?,
  )

  private val pendingSync = AtomicReference<PendingSyncArgs?>(null)

  fun shortcutIdForProfile(profileId: String): String = "$SHORTCUT_ID_PREFIX${profileId.trim()}"

  fun parseProfileIdFromShortcutId(shortcutId: String?): String? {
    val clean = shortcutId?.trim().orEmpty()
    if (!clean.startsWith(SHORTCUT_ID_PREFIX)) return null
    return clean.removePrefix(SHORTCUT_ID_PREFIX).trim().takeIf { it.isNotEmpty() }
  }

  fun extractTargetProfileId(intent: Intent?): String? {
    if (intent == null) return null
    val byShortcut = parseProfileIdFromShortcutId(intent.getStringExtra(ShortcutManagerCompat.EXTRA_SHORTCUT_ID))
    if (byShortcut != null) return byShortcut
    return intent.getStringExtra(EXTRA_DIRECT_PROFILE_ID)?.trim()?.takeIf { it.isNotEmpty() }
  }

  fun resolveDeviceDisplayName(profile: ConnectionProfile, hostOsOverride: String? = null): String {
    val os = normalizeHostOs(hostOsOverride ?: profile.hostOs)
    return profile.name.ifBlank {
      when (os) {
        "darwin" -> "Mac 主机"
        "linux" -> "Linux 主机"
        "android" -> "Android 设备"
        else -> profile.fallbackDisplayName()
      }
    }
  }

  /**
   * Selects and ranks paired tunnel-capable devices for Direct Share slots:
   * active session -> ready standby tunnel & accessible -> online & accessible ->
   * online (access restricted) -> unprobed -> offline.
   */
  internal fun selectProfilesForDirectShare(
    profiles: List<ConnectionProfile>,
    liveSessionIds: Set<String>,
    hostStatuses: Map<String, HostProbeStatus>,
    readyRooms: Set<String> = emptySet(),
    maxCount: Int = MAX_DIRECT_SHARE_TARGETS,
  ): List<ConnectionProfile> {
    if (maxCount <= 0 || profiles.isEmpty()) return emptyList()
    return profiles.withIndex()
      .asSequence()
      .filter { (_, p) ->
        p.transportMode != TransportMode.DIRECT_TCP &&
          p.tunnelRoom.isNotBlank() &&
          p.tunnelToken.isNotBlank()
      }
      .sortedWith(
        compareBy<IndexedValue<ConnectionProfile>>(
          { (_, p) ->
            val isLive = p.id in liveSessionIds
            val status = hostStatuses[p.id]
            val roomReady = p.tunnelRoom.trim() in readyRooms
            val isOnline = isLive || roomReady || (status?.online == true)
            val isProbed = isLive || roomReady || (status?.probed == true)
            val controlDenied = !isLive && isOnline && (status?.controlDenied == true)
            val idleAccessDenied = !isLive && isOnline && (status?.controlDenied == true || status?.idleAccessDenied == true)
            val accessible = !controlDenied && !idleAccessDenied
            when {
              isLive -> 0
              roomReady && accessible -> 1
              isOnline && accessible -> 2
              isOnline -> 3
              !isProbed -> 4
              else -> 5
            }
          },
          { it.index },
        ),
      )
      .take(maxCount)
      .map { it.value }
      .toList()
  }

  fun syncShortcutsAsync(
    context: Context,
    profiles: List<ConnectionProfile>,
    hostStatuses: Map<String, HostProbeStatus>,
    liveSessionIds: Set<String> = RemoteSessionCoordinator.activeSessions.value.map { it.sessionId }.toSet(),
    readyRooms: Set<String>? = null,
  ) {
    val appCtx = context.applicationContext
    val shouldSchedule = pendingSync.getAndSet(
      PendingSyncArgs(
        appCtx = appCtx,
        profiles = profiles.toList(),
        hostStatuses = hostStatuses.toMap(),
        liveSessionIds = liveSessionIds.toSet(),
        readyRooms = readyRooms?.toSet(),
      ),
    ) == null
    if (!shouldSchedule) return
    syncExecutor.execute {
      while (true) {
        val next = pendingSync.getAndSet(null) ?: break
        runCatching {
          syncShortcutsBlocking(
            context = next.appCtx,
            profiles = next.profiles,
            hostStatuses = next.hostStatuses,
            liveSessionIds = next.liveSessionIds,
            readyRooms = next.readyRooms ?: TunnelClientManager().listReadySharedRooms(),
          )
        }.onFailure { err ->
          Log.w(TAG, "syncShortcuts failed: ${err.message}", err)
        }
      }
    }
  }

  fun syncShortcutsBlocking(
    context: Context,
    profiles: List<ConnectionProfile>,
    hostStatuses: Map<String, HostProbeStatus>,
    liveSessionIds: Set<String> = emptySet(),
    readyRooms: Set<String> = emptySet(),
  ) {
    val appCtx = context.applicationContext
    val systemMax = runCatching { ShortcutManagerCompat.getMaxShortcutCountPerActivity(appCtx) }
      .getOrDefault(MAX_DIRECT_SHARE_TARGETS)
      .coerceIn(1, MAX_DIRECT_SHARE_TARGETS)
    val selected = selectProfilesForDirectShare(
      profiles = profiles,
      liveSessionIds = liveSessionIds,
      hostStatuses = hostStatuses,
      readyRooms = readyRooms,
      maxCount = systemMax,
    )
    if (selected.isEmpty()) {
      runCatching { ShortcutManagerCompat.removeAllDynamicShortcuts(appCtx) }
      return
    }

    val repository = ProfileRepository(appCtx)
    val shortcuts = selected.mapIndexed { rank, profile ->
      val status = hostStatuses[profile.id]
      val effectiveOs = normalizeHostOs(status?.hostOs).ifBlank { normalizeHostOs(profile.hostOs) }
      val displayName = resolveDeviceDisplayName(profile, effectiveOs)
      val shortcutId = shortcutIdForProfile(profile.id)
      val avatarBitmap = buildDeviceAvatarBitmap(
        wallpaperBytes = repository.loadWallpaperBytes(profile.id),
        displayName = displayName,
        hostOs = effectiveOs,
      )
      val intent = Intent(appCtx, ShareSendActivity::class.java).apply {
        action = Intent.ACTION_SEND
        putExtra(EXTRA_DIRECT_PROFILE_ID, profile.id)
      }
      ShortcutInfoCompat.Builder(appCtx, shortcutId)
        .setShortLabel(displayName)
        .setLongLabel(displayName)
        .setIcon(IconCompat.createWithBitmap(avatarBitmap))
        .setIntent(intent)
        .setCategories(setOf(SHARE_TARGET_CATEGORY))
        .setLongLived(true)
        .setRank(rank)
        .build()
    }
    ShortcutManagerCompat.setDynamicShortcuts(appCtx, shortcuts)
  }

  private fun buildDeviceAvatarBitmap(
    wallpaperBytes: ByteArray?,
    displayName: String,
    hostOs: String,
  ): Bitmap {
    val size = AVATAR_SIZE_PX
    val out = Bitmap.createBitmap(size, size, Bitmap.Config.ARGB_8888)
    val canvas = Canvas(out)
    val cx = size / 2f
    val cy = size / 2f
    val radius = size / 2f

    val decoded = wallpaperBytes?.takeIf { it.isNotEmpty() }?.let { bytes ->
      runCatching { BitmapFactory.decodeByteArray(bytes, 0, bytes.size) }.getOrNull()
    }

    if (decoded != null && decoded.width > 0 && decoded.height > 0) {
      val scale = maxOf(size.toFloat() / decoded.width, size.toFloat() / decoded.height)
      val dx = (size - decoded.width * scale) / 2f
      val dy = (size - decoded.height * scale) / 2f
      val matrix = Matrix().apply {
        setScale(scale, scale)
        postTranslate(dx, dy)
      }
      val shader = BitmapShader(decoded, Shader.TileMode.CLAMP, Shader.TileMode.CLAMP).apply {
        setLocalMatrix(matrix)
      }
      val paint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        this.shader = shader
      }
      canvas.drawCircle(cx, cy, radius, paint)
      decoded.recycle()
    } else {
      val bgColor = when (hostOs) {
        "darwin" -> Color.parseColor("#1E2430")
        "linux" -> Color.parseColor("#2A241A")
        "android" -> Color.parseColor("#172C26")
        else -> Color.parseColor("#182538")
      }
      val bgPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = bgColor
      }
      canvas.drawCircle(cx, cy, radius, bgPaint)

      val monogram = displayName.trim().take(2).uppercase().ifBlank { "PC" }
      val textPaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = Color.WHITE
        textAlign = Paint.Align.CENTER
        typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
        textSize = if (monogram.length >= 2) 52f else 62f
      }
      val textY = cy - (textPaint.descent() + textPaint.ascent()) / 2f
      canvas.drawText(monogram, cx, textY, textPaint)
    }

    return out
  }
}
