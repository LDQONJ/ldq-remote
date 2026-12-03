package com.ldq.rdp.update

import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.provider.Settings
import androidx.core.content.FileProvider
import com.ldq.rdp.BuildConfig
import com.ldq.rdp.tunnel.TunnelClientManager
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import java.io.BufferedInputStream
import java.io.File
import java.io.FileOutputStream
import java.net.HttpURLConnection
import java.net.URI
import java.net.URL
import java.net.URLEncoder
import java.security.MessageDigest

const val DEFAULT_UPDATE_MANIFEST_URL =
  "https://github.com/LDQONJ/ldq-remote/releases/download/latest-manifest/update-manifest.json"
const val DEFAULT_RELEASE_REPO_URL =
  "https://github.com/LDQONJ/ldq-remote/releases"
const val AUTO_UPDATE_CHECK_INTERVAL_MS = 6L * 3600L * 1000L

private const val UPDATE_PREFS_NAME = "ldq_app_update"
private const val KEY_MIRROR_PREFIX = "mirror_prefix"
private const val KEY_LAST_CHECKED_MS = "last_checked_ms"
private const val MAX_APK_BYTES = 512L * 1024L * 1024L

internal val BUILT_IN_GITHUB_MIRRORS = listOf(
  "https://gh-proxy.com/",
  "https://ghfast.top/",
  "https://githubproxy.cc/",
  "https://v6.gh-proxy.com/",
)

internal data class GitHubFetchCandidate(
  val url: String,
  val mirrorPrefix: String,
)

internal fun buildGitHubFetchCandidates(
  rawUrl: String,
  customMirror: String = "",
  preferredMirror: String = "",
): List<GitHubFetchCandidate> {
  val cleanTarget = rawUrl.trim()
  if (cleanTarget.isEmpty()) return emptyList()
  val normCustom = normalizeMirrorPrefix(customMirror).getOrDefault("")
  if (!isGitHubHostedUrl(cleanTarget)) {
    return listOf(
      GitHubFetchCandidate(
        url = resolveMirroredUrl(cleanTarget, normCustom),
        mirrorPrefix = normCustom,
      ),
    )
  }

  val seen = LinkedHashSet<String>(BUILT_IN_GITHUB_MIRRORS.size + 3)
  val out = ArrayList<GitHubFetchCandidate>(BUILT_IN_GITHUB_MIRRORS.size + 3)
  fun addPrefix(rawPrefix: String) {
    val clean = rawPrefix.trim()
    val norm = if (clean.isEmpty()) "" else normalizeMirrorPrefix(clean).getOrNull() ?: return
    if (seen.add(norm)) {
      out.add(
        GitHubFetchCandidate(
          url = resolveMirroredUrl(cleanTarget, norm),
          mirrorPrefix = norm,
        ),
      )
    }
  }

  if (normCustom.isNotEmpty()) addPrefix(normCustom)
  if (preferredMirror.isNotBlank()) addPrefix(preferredMirror)
  BUILT_IN_GITHUB_MIRRORS.forEach { addPrefix(it) }
  addPrefix("")
  return out
}

internal fun <T> fetchWithGitHubMirrorFallback(
  candidates: List<GitHubFetchCandidate>,
  userAgent: String,
  defaultTimeoutMs: Int = 15_000,
  openConnection: (String) -> HttpURLConnection = { targetUrl ->
    URL(targetUrl).openConnection() as HttpURLConnection
  },
  parse: (String) -> T,
): Pair<T, GitHubFetchCandidate> {
  if (candidates.isEmpty()) {
    error("未提供可用的请求地址")
  }
  val timeoutMs = if (candidates.size > 1) 6_000 else defaultTimeoutMs
  var lastErr: Throwable? = null
  for (cand in candidates) {
    var conn: HttpURLConnection? = null
    try {
      conn = openConnection(cand.url).apply {
        connectTimeout = timeoutMs
        readTimeout = timeoutMs
        requestMethod = "GET"
        setRequestProperty("Accept", "application/json")
        if (userAgent.isNotBlank()) {
          setRequestProperty("User-Agent", userAgent)
        }
      }
      val code = conn.responseCode
      if (code !in 200..299) {
        error("HTTP $code")
      }
      val body = conn.inputStream.bufferedReader().use { it.readText() }
      return parse(body) to cand
    } catch (t: Throwable) {
      lastErr = t
    } finally {
      runCatching { conn?.disconnect() }
    }
  }
  throw lastErr ?: IllegalStateException("所有加速通道均不可用")
}

data class AndroidUpdateAsset(
  val name: String,
  val url: String,
  val sha256: String,
  val size: Long,
)

data class AndroidUpdateInfo(
  val currentVersion: String,
  val currentVersionCode: Int,
  val latestVersion: String,
  val latestVersionCode: Int,
  val tag: String,
  val publishedAt: String,
  val notes: String,
  val hasUpdate: Boolean,
  val apk: AndroidUpdateAsset?,
  val releasePageUrl: String,
)

internal data class ParsedSemver(
  val major: Int,
  val minor: Int,
  val patch: Int,
  val pre: List<String>,
)

fun stripVersionPrefix(raw: String): String {
  var s = raw.trim()
  val prefixes = listOf("windows-v", "android-v", "relay-v", "windows-", "android-", "relay-", "v", "V")
  for (prefix in prefixes) {
    if (s.startsWith(prefix, ignoreCase = true)) {
      s = s.substring(prefix.length)
      break
    }
  }
  return s.trim().removePrefix("v").removePrefix("V")
}

internal fun parseSemver(raw: String): ParsedSemver? {
  var clean = stripVersionPrefix(raw)
  val plusIdx = clean.indexOf('+')
  if (plusIdx >= 0) {
    clean = clean.substring(0, plusIdx)
  }
  if (clean.isEmpty()) return null
  var preParts: List<String> = emptyList()
  var core = clean
  val dashIdx = clean.indexOf('-')
  if (dashIdx >= 0) {
    val preStr = clean.substring(dashIdx + 1).trim()
    core = clean.substring(0, dashIdx)
    if (preStr.isNotEmpty()) {
      preParts = preStr.split('.')
    }
  }
  val segs = core.split('.')
  if (segs.size < 3) return null
  val maj = segs[0].toIntOrNull() ?: return null
  val min = segs[1].toIntOrNull() ?: return null
  val pat = segs[2].toIntOrNull() ?: return null
  if (maj < 0 || min < 0 || pat < 0) return null
  return ParsedSemver(maj, min, pat, preParts)
}

/**
 * Compares two semantic version strings. Returns -1 when current < candidate, 0 when equal, 1 when >.
 */
fun compareSemver(current: String, candidate: String): Int {
  val a = parseSemver(current)
  val b = parseSemver(candidate)
  if (a == null || b == null) {
    return stripVersionPrefix(current).compareTo(stripVersionPrefix(candidate))
  }
  if (a.major != b.major) return a.major.compareTo(b.major)
  if (a.minor != b.minor) return a.minor.compareTo(b.minor)
  if (a.patch != b.patch) return a.patch.compareTo(b.patch)
  if (a.pre.isEmpty() && b.pre.isEmpty()) return 0
  if (a.pre.isEmpty()) return 1
  if (b.pre.isEmpty()) return -1
  val limit = minOf(a.pre.size, b.pre.size)
  for (i in 0 until limit) {
    val ai = a.pre[i]
    val bi = b.pre[i]
    if (ai == bi) continue
    val an = ai.toIntOrNull()
    val bn = bi.toIntOrNull()
    return when {
      an != null && bn != null -> an.compareTo(bn)
      an != null && bn == null -> -1
      an == null && bn != null -> 1
      else -> ai.compareTo(bi)
    }
  }
  return a.pre.size.compareTo(b.pre.size)
}

fun normalizeMirrorPrefix(raw: String): Result<String> {
  var trimmed = raw.trim()
  if (trimmed.isEmpty()) return Result.success("")
  if (!trimmed.contains("://")) {
    trimmed = "https://$trimmed"
  }
  return runCatching {
    val uri = URI(trimmed)
    val scheme = uri.scheme?.lowercase().orEmpty()
    if ((scheme != "http" && scheme != "https") || uri.host.isNullOrBlank()) {
      error("镜像地址必须为有效的 http/https 地址")
    }
    if (!trimmed.endsWith("/")) "$trimmed/" else trimmed
  }
}

fun resolveMirroredUrl(rawUrl: String, mirrorPrefix: String): String {
  val target = rawUrl.trim()
  var prefix = mirrorPrefix.trim()
  if (target.isEmpty() || prefix.isEmpty()) return target
  if (!prefix.endsWith("/")) prefix += "/"
  if (target.startsWith(prefix)) return target
  return prefix + target
}

private fun Map<*, *>.strField(key: String, default: String = ""): String =
  (this[key] as? String)?.trim() ?: this[key]?.toString()?.trim()?.takeIf { it != "null" } ?: default

private fun Map<*, *>.longField(key: String, default: Long = 0L): Long =
  when (val v = this[key]) {
    is Number -> v.toLong()
    is String -> v.trim().toLongOrNull() ?: default
    else -> v?.toString()?.toDoubleOrNull()?.toLong() ?: default
  }

fun parseAndroidUpdateManifest(
  jsonText: String,
  currentVersion: String = BuildConfig.VERSION_NAME,
  currentVersionCode: Int = BuildConfig.VERSION_CODE,
): AndroidUpdateInfo {
  val root = TunnelClientManager.parseJsonObject(jsonText)
  val repo = root.strField("repository", "LDQONJ/ldq-remote").ifBlank { "LDQONJ/ldq-remote" }
  val androidObj = root["android"] as? Map<*, *>
    ?: error("更新清单缺少 Android 平台信息")
  val targetObj = androidObj["arm64"] as? Map<*, *>
    ?: error("更新清单未包含 arm64 架构版本信息")

  val latestVersion = stripVersionPrefix(targetObj.strField("version"))
  if (latestVersion.isBlank()) {
    error("更新清单版本号为空")
  }
  val latestVersionCode = targetObj.longField("versionCode", 0L).toInt()
  val tag = targetObj.strField("tag")
  val publishedAt = targetObj.strField("publishedAt")
  val notes = targetObj.strField("notes")

  val apkObj = targetObj["apk"] as? Map<*, *>
  val apkAsset = if (apkObj != null && apkObj.strField("url").isNotBlank()) {
    AndroidUpdateAsset(
      name = apkObj.strField("name", "ldq-remote-update.apk").ifBlank { "ldq-remote-update.apk" },
      url = apkObj.strField("url"),
      sha256 = apkObj.strField("sha256").lowercase(),
      size = apkObj.longField("size", 0L),
    )
  } else {
    null
  }

  val cleanCurrent = stripVersionPrefix(currentVersion)
  val cmp = compareSemver(cleanCurrent, latestVersion)
  val hasUpdate = cmp < 0 || (cmp == 0 && latestVersionCode > currentVersionCode)
  val releasePage = if (tag.isNotBlank()) {
    "https://github.com/$repo/releases/tag/${URLEncoder.encode(tag, "UTF-8").replace("+", "%20")}"
  } else {
    "https://github.com/$repo/releases"
  }

  return AndroidUpdateInfo(
    currentVersion = cleanCurrent,
    currentVersionCode = currentVersionCode,
    latestVersion = latestVersion,
    latestVersionCode = latestVersionCode,
    tag = tag,
    publishedAt = publishedAt,
    notes = notes,
    hasUpdate = hasUpdate,
    apk = apkAsset,
    releasePageUrl = releasePage,
  )
}

class AppUpdateRepository(private val context: Context) {
  private val appContext = context.applicationContext
  private val prefs = appContext.getSharedPreferences(UPDATE_PREFS_NAME, Context.MODE_PRIVATE)

  fun loadMirrorPrefix(): String = prefs.getString(KEY_MIRROR_PREFIX, "").orEmpty()

  fun saveMirrorPrefix(raw: String): Result<String> {
    return normalizeMirrorPrefix(raw).onSuccess { normalized ->
      lastGoodMirror = ""
      prefs.edit().putString(KEY_MIRROR_PREFIX, normalized).apply()
    }
  }

  fun loadLastCheckedAtMs(): Long = prefs.getLong(KEY_LAST_CHECKED_MS, 0L)

  fun shouldAutoCheck(nowMs: Long = System.currentTimeMillis()): Boolean {
    val last = loadLastCheckedAtMs()
    return last <= 0L || (nowMs - last) >= AUTO_UPDATE_CHECK_INTERVAL_MS
  }

  suspend fun checkForUpdate(
    manifestUrl: String = DEFAULT_UPDATE_MANIFEST_URL,
  ): Result<AndroidUpdateInfo> = withContext(Dispatchers.IO) {
    runCatching {
      val candidates = buildGitHubFetchCandidates(manifestUrl, loadMirrorPrefix(), lastGoodMirror)
      val (parsed, usedCand) = fetchWithGitHubMirrorFallback(
        candidates = candidates,
        userAgent = "ldq-remote-android/${BuildConfig.VERSION_NAME}",
      ) { body ->
        parseAndroidUpdateManifest(body)
      }
      if (usedCand.mirrorPrefix.isNotBlank()) {
        lastGoodMirror = usedCand.mirrorPrefix
      }
      prefs.edit().putLong(KEY_LAST_CHECKED_MS, System.currentTimeMillis()).apply()
      parsed
    }
  }

  suspend fun downloadAndVerifyApk(
    info: AndroidUpdateInfo,
    onProgress: (pct: Int, downloaded: Long, total: Long) -> Unit,
  ): Result<File> = withContext(Dispatchers.IO) {
    runCatching {
      val apk = info.apk ?: error("更新清单未包含 Android APK 下载链接")
      if (apk.sha256.length != 64) {
        error("更新清单缺少有效的 SHA-256 校验值，已取消下载")
      }
      val updatesDir = File(appContext.cacheDir, "updates").apply {
        if (!exists()) mkdirs()
        listFiles()?.forEach { old -> old.delete() }
      }
      val safeName = File(apk.name).name.ifBlank { "ldq-remote-update.apk" }
      val destFile = File(updatesDir, safeName)
      val candidates = buildGitHubFetchCandidates(apk.url, loadMirrorPrefix(), lastGoodMirror)
      if (candidates.isEmpty()) {
        error("未提供有效的 APK 下载链接")
      }

      var lastErr: Throwable? = null
      for ((idx, cand) in candidates.withIndex()) {
        if (idx > 0) {
          destFile.delete()
          withContext(Dispatchers.Main) { onProgress(0, 0L, apk.size) }
        }
        val conn = (URL(cand.url).openConnection() as HttpURLConnection).apply {
          connectTimeout = 20_000
          readTimeout = 60_000
          requestMethod = "GET"
          instanceFollowRedirects = true
          setRequestProperty("User-Agent", "ldq-remote-android/${BuildConfig.VERSION_NAME}")
        }
        try {
          val code = conn.responseCode
          if (code !in 200..299) {
            error("下载 APK 失败 (HTTP $code)")
          }
          val total = conn.contentLengthLong.takeIf { it > 0 } ?: apk.size
          val digest = MessageDigest.getInstance("SHA-256")
          var downloaded = 0L
          var lastReportAt = 0L
          val buf = ByteArray(64 * 1024)

          BufferedInputStream(conn.inputStream).use { input ->
            FileOutputStream(destFile).use { output ->
              while (true) {
                val read = input.read(buf)
                if (read < 0) break
                downloaded += read
                if (downloaded > MAX_APK_BYTES) {
                  error("安装包体积超出安全限制")
                }
                output.write(buf, 0, read)
                digest.update(buf, 0, read)
                val now = System.currentTimeMillis()
                if (now - lastReportAt >= 150L) {
                  lastReportAt = now
                  val pct = if (total > 0L) ((downloaded * 100L) / total).toInt().coerceIn(0, 100) else 0
                  withContext(Dispatchers.Main) { onProgress(pct, downloaded, total) }
                }
              }
              output.fd.sync()
            }
          }
          withContext(Dispatchers.Main) { onProgress(100, downloaded, total.takeIf { it > 0 } ?: downloaded) }

          val actualSha = digest.digest().joinToString("") { b -> "%02x".format(b) }
          if (!actualSha.equals(apk.sha256, ignoreCase = true)) {
            destFile.delete()
            error("APK SHA-256 校验失败，已删除损坏文件")
          }
          if (cand.mirrorPrefix.isNotBlank()) {
            lastGoodMirror = cand.mirrorPrefix
          }
          return@runCatching destFile
        } catch (t: Throwable) {
          destFile.delete()
          lastErr = t
        } finally {
          conn.disconnect()
        }
      }
      throw lastErr ?: IllegalStateException("APK 下载失败")
    }
  }

  companion object {
    @Volatile
    internal var lastGoodMirror: String = ""
    fun canRequestPackageInstalls(context: Context): Boolean {
      return if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
        context.packageManager.canRequestPackageInstalls()
      } else {
        true
      }
    }

    fun launchInstallPermissionSettings(context: Context) {
      if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
        val intent = Intent(
          Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES,
          Uri.parse("package:${context.packageName}"),
        ).apply {
          addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        }
        context.startActivity(intent)
      }
    }

    fun launchApkInstaller(context: Context, apkFile: File): Result<Unit> {
      return runCatching {
        val uri = FileProvider.getUriForFile(
          context,
          "${context.packageName}.fileprovider",
          apkFile,
        )
        val intent = Intent(Intent.ACTION_VIEW).apply {
          setDataAndType(uri, "application/vnd.android.package-archive")
          addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_GRANT_READ_URI_PERMISSION)
        }
        context.startActivity(intent)
      }
    }
  }
}
