package com.ldq.rdp.ui.session

import android.Manifest
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.media.MediaScannerConnection
import android.net.Uri
import android.os.Build
import android.os.Environment
import android.os.ParcelFileDescriptor
import android.os.StatFs
import android.os.storage.StorageManager
import android.provider.OpenableColumns
import android.provider.Settings
import androidx.core.content.ContextCompat
import com.ldq.rdp.model.FileEntryItem
import com.ldq.rdp.model.FileListResult
import com.ldq.rdp.model.FileRootItem
import com.ldq.rdp.model.FileRootsResult
import java.io.Closeable
import java.io.File
import java.io.FileOutputStream

data class SharedUriPreview(
  val uri: Uri,
  val displayName: String,
  val sizeBytes: Long,
)

data class PreparedSharedSource(
  val displayName: String,
  val sizeBytes: Long,
  val pfd: ParcelFileDescriptor? = null,
  val preStagedFile: File? = null,
) : Closeable {
  override fun close() {
    runCatching { pfd?.close() }
  }
}

object FileTransferLocalRepository {
  private const val STAGING_DIR_NAME = "file_transfer_staging"
  private const val STAGING_MAX_AGE_MS = 6L * 60L * 60L * 1000L

  fun hasAllFilesPermission(context: Context): Boolean {
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
      return Environment.isExternalStorageManager()
    }
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) {
      val readGranted =
        ContextCompat.checkSelfPermission(context, Manifest.permission.READ_EXTERNAL_STORAGE) ==
          PackageManager.PERMISSION_GRANTED
      val writeGranted =
        ContextCompat.checkSelfPermission(context, Manifest.permission.WRITE_EXTERNAL_STORAGE) ==
          PackageManager.PERMISSION_GRANTED
      return readGranted && writeGranted
    }
    return true
  }

  fun needsLegacyRuntimePermissions(): Boolean =
    Build.VERSION.SDK_INT in Build.VERSION_CODES.M until Build.VERSION_CODES.R

  fun buildAllFilesSettingsIntent(context: Context): Intent {
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
      val appIntent = Intent(
        Settings.ACTION_MANAGE_APP_ALL_FILES_ACCESS_PERMISSION,
        Uri.parse("package:${context.packageName}"),
      )
      if (appIntent.resolveActivity(context.packageManager) != null) {
        return appIntent
      }
      val globalIntent = Intent(Settings.ACTION_MANAGE_ALL_FILES_ACCESS_PERMISSION)
      if (globalIntent.resolveActivity(context.packageManager) != null) {
        return globalIntent
      }
    }
    return Intent(
      Settings.ACTION_APPLICATION_DETAILS_SETTINGS,
      Uri.parse("package:${context.packageName}"),
    )
  }

  fun loadRoots(context: Context): FileRootsResult {
    val hasPerm = hasAllFilesPermission(context)
    val roots = ArrayList<FileRootItem>()
    val seenPaths = HashSet<String>()

    fun addRoot(name: String, dir: File?, kind: String) {
      if (dir == null) return
      val abs = runCatching { dir.canonicalPath }.getOrElse { dir.absolutePath }
      if (!seenPaths.add(abs)) return
      val (totalBytes, freeBytes) = readStatBytes(dir)
      roots.add(
        FileRootItem(
          name = name,
          path = abs,
          kind = kind,
          totalBytes = totalBytes,
          freeBytes = freeBytes,
        ),
      )
    }

    val primary = runCatching { Environment.getExternalStorageDirectory() }.getOrNull()
    if (primary != null && (primary.exists() || hasPerm)) {
      addRoot("内部存储", primary, "internal")
      val downloadDir = File(primary, Environment.DIRECTORY_DOWNLOADS)
      if (downloadDir.exists()) addRoot("下载目录", downloadDir, "downloads")
      val docsDir = File(primary, Environment.DIRECTORY_DOCUMENTS)
      if (docsDir.exists()) addRoot("文档", docsDir, "documents")
      val dcimDir = File(primary, Environment.DIRECTORY_DCIM)
      if (dcimDir.exists()) addRoot("相册 DCIM", dcimDir, "pictures")
      val picturesDir = File(primary, Environment.DIRECTORY_PICTURES)
      if (picturesDir.exists()) addRoot("图片", picturesDir, "pictures")
    }

    discoverExternalVolumes(context).forEach { (label, dir) ->
      addRoot(label, dir, "external")
    }

    val appExternalDir = context.getExternalFilesDir(null) ?: context.filesDir
    addRoot("应用专属目录", appExternalDir, "app")
    addRoot("系统根目录 /", File("/"), "root")

    val primaryDownloads = primary?.let { File(it, Environment.DIRECTORY_DOWNLOADS) }
    val defaultDropDir = when {
      primaryDownloads != null && primaryDownloads.exists() && primaryDownloads.canWrite() ->
        primaryDownloads.absolutePath
      primaryDownloads != null && hasPerm -> {
        runCatching { primaryDownloads.mkdirs() }
        primaryDownloads.absolutePath
      }
      primary != null && primary.canWrite() -> primary.absolutePath
      else -> {
        val fallback = File(appExternalDir, "Downloads").apply { runCatching { mkdirs() } }
        fallback.absolutePath
      }
    }
    val homeDir = when {
      primary != null && primary.exists() && (hasPerm || primary.canRead()) -> primary.absolutePath
      else -> appExternalDir.absolutePath
    }

    return FileRootsResult(
      os = "android",
      pathSep = "/",
      homeDir = homeDir,
      defaultDropDir = defaultDropDir,
      permissionDenied = !hasPerm,
      permissionHint = if (!hasPerm) {
        "未授予“所有文件访问权限”，部分系统存储目录可能不可见；可点击上方“授权全盘访问”或直接用“系统文件选择器上传”"
      } else {
        ""
      },
      roots = roots,
    )
  }

  fun listDir(
    context: Context,
    path: String,
    showHidden: Boolean = false,
  ): FileListResult {
    val hasPerm = hasAllFilesPermission(context)
    val rawPath = path.trim().ifBlank {
      runCatching { Environment.getExternalStorageDirectory().absolutePath }
        .getOrDefault("/storage/emulated/0")
    }
    val dir = File(rawPath)
    if (!dir.exists() || !dir.isDirectory) {
      throw IllegalStateException("本地目录不存在或无法访问: $rawPath")
    }
    val parentPath = if (dir.absolutePath == "/") "" else (dir.parentFile?.absolutePath ?: "/")
    val rawFiles = runCatching { dir.listFiles() }.getOrNull()
    if (rawFiles == null) {
      val fallbackEntries = if (dir.absolutePath == "/") {
        val candidates = ArrayList<FileEntryItem>()
        val primary = runCatching { Environment.getExternalStorageDirectory() }.getOrNull()
        if (primary != null && primary.exists()) {
          candidates.add(toFileEntryItem(primary, nameOverride = "storage/emulated/0"))
        }
        discoverExternalVolumes(context).forEach { (label, volDir) ->
          if (volDir.exists()) {
            candidates.add(toFileEntryItem(volDir, nameOverride = "${volDir.name} ($label)"))
          }
        }
        candidates
      } else {
        emptyList()
      }
      val hint = if (!hasPerm) {
        "未授予“所有文件访问权限”，无法直接列出该目录；可点击右上角授予全盘访问权限，或使用“系统文件上传”"
      } else {
        "系统限制直接遍历该目录，请切换到 /storage/emulated/0 或外置存储挂载目录"
      }
      return FileListResult(
        currentPath = dir.absolutePath,
        parentPath = parentPath,
        pathSep = "/",
        permissionDenied = !hasPerm || fallbackEntries.isEmpty(),
        permissionHint = hint,
        entries = fallbackEntries,
      )
    }

    val entries = rawFiles
      .asSequence()
      .filter { file -> showHidden || (!file.isHidden && !file.name.startsWith(".")) }
      .map { file -> toFileEntryItem(file) }
      .sortedWith(compareBy<FileEntryItem>({ !it.isDir }, { it.name.lowercase() }))
      .toList()

    return FileListResult(
      currentPath = dir.absolutePath,
      parentPath = parentPath,
      pathSep = "/",
      permissionDenied = !hasPerm && !dir.canWrite() && entries.isEmpty(),
      permissionHint = if (!hasPerm && !dir.canWrite()) {
        "当前目录只读或受系统作用域存储限制，授予“所有文件访问权限”后即可全盘读写"
      } else {
        ""
      },
      entries = entries,
    )
  }

  fun mkdir(parentPath: String, name: String): FileEntryItem {
    val cleanName = validateSingleSegmentName(name, "目录名")
    val parent = File(parentPath)
    if (!parent.exists() || !parent.isDirectory) {
      throw IllegalStateException("父目录不存在: $parentPath")
    }
    val target = File(parent, cleanName)
    if (target.exists()) {
      throw IllegalStateException("已存在同名文件或目录: $cleanName")
    }
    if (!target.mkdirs()) {
      throw IllegalStateException("新建目录失败，请检查是否已授予“所有文件访问权限”")
    }
    return toFileEntryItem(target)
  }

  fun rename(path: String, newName: String): FileEntryItem {
    val cleanName = validateSingleSegmentName(newName, "新名称")
    val src = File(path)
    if (!src.exists()) {
      throw IllegalStateException("源文件或目录不存在: $path")
    }
    val parent = src.parentFile ?: throw IllegalStateException("根目录无法重命名")
    val dst = File(parent, cleanName)
    if (dst.exists()) {
      throw IllegalStateException("目标名称已存在: $cleanName")
    }
    if (!src.renameTo(dst)) {
      throw IllegalStateException("重命名失败，请检查存储权限或目标名称是否合法")
    }
    return toFileEntryItem(dst)
  }

  fun delete(paths: List<String>): Int {
    if (paths.isEmpty()) return 0
    var deleted = 0
    for (raw in paths) {
      val target = File(raw)
      if (!target.exists()) continue
      if (target.canonicalPath == "/" || target.canonicalPath == "/storage/emulated/0") {
        throw IllegalStateException("出于安全限制，不允许删除存储根目录: ${target.path}")
      }
      if (!target.deleteRecursively()) {
        throw IllegalStateException("删除失败: ${target.name}（请检查存储权限）")
      }
      deleted++
    }
    return deleted
  }

  fun inspectContentUris(context: Context, uris: List<Uri>): List<SharedUriPreview> {
    if (uris.isEmpty()) return emptyList()
    return uris.mapIndexed { idx, uri ->
      val (name, size) = queryUriNameAndSize(context, uri)
      SharedUriPreview(
        uri = uri,
        displayName = sanitizeSharedDisplayName(name, idx),
        sizeBytes = size.coerceAtLeast(0L),
      )
    }
  }

  /**
   * Opens kernel file descriptors for incoming share URIs while the receiving Activity still
   * holds AMS URI read grants, falling back to immediate temp staging if a provider refuses FDs.
   */
  fun prepareSharedSourcesForHandoff(context: Context, uris: List<Uri>): List<PreparedSharedSource> {
    if (uris.isEmpty()) return emptyList()
    val resolver = context.contentResolver
    val sources = ArrayList<PreparedSharedSource>(uris.size)
    val usedNames = HashSet<String>()
    var fallbackDir: File? = null
    val buf = ByteArray(64 * 1024)

    try {
      uris.forEachIndexed { idx, uri ->
        val (name, size) = queryUriNameAndSize(context, uri)
        val uniqueName = deduplicateFileName(sanitizeSharedDisplayName(name, idx), usedNames)
        usedNames.add(uniqueName)

        val pfd = runCatching { resolver.openFileDescriptor(uri, "r") }.getOrNull()
        if (pfd != null) {
          val resolvedSize = if (size > 0L) size else pfd.statSize.coerceAtLeast(0L)
          sources.add(
            PreparedSharedSource(
              displayName = uniqueName,
              sizeBytes = resolvedSize,
              pfd = pfd,
            ),
          )
        } else {
          val dir = fallbackDir ?: createStagingBatchDir(context, "handoff").also { fallbackDir = it }
          val outFile = File(dir, uniqueName)
          resolver.openInputStream(uri)?.use { input ->
            copyStreamToFile(input, outFile, buf)
          } ?: throw IllegalStateException("无法读取所选文件: $uniqueName")
          sources.add(
            PreparedSharedSource(
              displayName = uniqueName,
              sizeBytes = outFile.length().coerceAtLeast(0L),
              preStagedFile = outFile,
            ),
          )
        }
      }
      return sources
    } catch (t: Throwable) {
      sources.forEach { it.close() }
      fallbackDir?.let { runCatching { it.deleteRecursively() } }
      throw t
    }
  }

  fun stagePreparedSharedSources(
    context: Context,
    sources: List<PreparedSharedSource>,
  ): Pair<File, List<String>> {
    val batchDir = createStagingBatchDir(context, "direct")
    if (sources.isEmpty()) return batchDir to emptyList()
    val stagedPaths = ArrayList<String>(sources.size)
    val usedNames = HashSet<String>()
    val buf = ByteArray(64 * 1024)

    try {
      for (src in sources) {
        val uniqueName = deduplicateFileName(src.displayName, usedNames)
        usedNames.add(uniqueName)
        val outFile = File(batchDir, uniqueName)
        val preStaged = src.preStagedFile
        val pfd = src.pfd
        if (preStaged != null && preStaged.isFile) {
          if (!preStaged.renameTo(outFile)) {
            preStaged.inputStream().use { input -> copyStreamToFile(input, outFile, buf) }
            runCatching { preStaged.delete() }
          }
          runCatching {
            val parent = preStaged.parentFile
            if (parent != null && parent.listFiles()?.isEmpty() == true) {
              parent.delete()
            }
          }
          stagedPaths.add(outFile.absolutePath)
        } else if (pfd != null) {
          ParcelFileDescriptor.AutoCloseInputStream(pfd).use { input ->
            copyStreamToFile(input, outFile, buf)
          }
          stagedPaths.add(outFile.absolutePath)
        } else {
          throw IllegalStateException("文件句柄已失效: $uniqueName")
        }
      }
      return batchDir to stagedPaths
    } catch (t: Throwable) {
      sources.forEach { it.close() }
      runCatching { batchDir.deleteRecursively() }
      throw t
    }
  }

  fun stageContentUris(context: Context, uris: List<Uri>): List<String> {
    if (uris.isEmpty()) return emptyList()
    val batchDir = createStagingBatchDir(context, "batch")
    val stagedPaths = ArrayList<String>(uris.size)
    val usedNames = HashSet<String>()
    val resolver = context.contentResolver
    val buf = ByteArray(64 * 1024)

    uris.forEachIndexed { idx, uri ->
      val rawName = sanitizeSharedDisplayName(queryUriDisplayName(context, uri), idx)
      val uniqueName = deduplicateFileName(rawName, usedNames)
      usedNames.add(uniqueName)
      val outFile = File(batchDir, uniqueName)
      resolver.openInputStream(uri)?.use { input ->
        copyStreamToFile(input, outFile, buf)
      } ?: throw IllegalStateException("无法读取所选文件: $rawName")
      stagedPaths.add(outFile.absolutePath)
    }
    return stagedPaths
  }

  private fun createStagingBatchDir(context: Context, prefix: String): File {
    val stagingRoot = File(context.cacheDir, STAGING_DIR_NAME).apply { mkdirs() }
    cleanOldStagingDirs(stagingRoot)
    return File(stagingRoot, "${prefix}_${System.currentTimeMillis()}_${System.nanoTime() and 0xFFFF}").apply {
      mkdirs()
    }
  }

  private fun copyStreamToFile(
    input: java.io.InputStream,
    outFile: File,
    buf: ByteArray,
  ) {
    FileOutputStream(outFile).use { output ->
      while (true) {
        val n = input.read(buf)
        if (n <= 0) break
        output.write(buf, 0, n)
      }
      output.flush()
    }
  }

  private fun sanitizeSharedDisplayName(name: String?, index: Int): String =
    name
      ?.replace(Regex("""[\\/:*?"<>|]"""), "_")
      ?.trim()
      ?.takeIf { it.isNotEmpty() && it != "." && it != ".." }
      ?: "selected_file_${index + 1}"

  fun scanDownloadedFiles(context: Context, paths: List<String>) {
    if (paths.isEmpty()) return
    val filePaths = paths
      .asSequence()
      .map { it.trim() }
      .filter { it.isNotEmpty() }
      .filter { path -> File(path).isFile }
      .distinct()
      .toList()
    if (filePaths.isEmpty()) return
    runCatching {
      MediaScannerConnection.scanFile(
        context.applicationContext,
        filePaths.toTypedArray(),
        null,
        null,
      )
    }
  }

  private fun discoverExternalVolumes(context: Context): List<Pair<String, File>> {
    val result = ArrayList<Pair<String, File>>()
    val seen = HashSet<String>()
    val primaryAbs = runCatching { Environment.getExternalStorageDirectory().canonicalPath }.getOrNull()
    if (primaryAbs != null) {
      seen.add(primaryAbs)
    }
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
      val sm = context.getSystemService(StorageManager::class.java)
      sm?.storageVolumes?.forEach { vol ->
        val dir = vol.directory ?: return@forEach
        val abs = runCatching { dir.canonicalPath }.getOrElse { dir.absolutePath }
        if (!seen.add(abs)) return@forEach
        val label = vol.getDescription(context)?.takeIf { it.isNotBlank() } ?: "外置存储 (${dir.name})"
        result.add(label to dir)
      }
    }
    val storageDir = File("/storage")
    runCatching { storageDir.listFiles() }.getOrNull()?.forEach { child ->
      if (!child.isDirectory) return@forEach
      val name = child.name
      if (name == "emulated" || name == "self" || name == "enc_emulated") return@forEach
      val abs = runCatching { child.canonicalPath }.getOrElse { child.absolutePath }
      if (!seen.add(abs)) return@forEach
      result.add("外置存储 ($name)" to child)
    }
    return result
  }

  private fun readStatBytes(dir: File): Pair<Long, Long> {
    if (!dir.exists()) return 0L to 0L
    return runCatching {
      val stat = StatFs(dir.absolutePath)
      stat.totalBytes to stat.availableBytes
    }.getOrDefault(0L to 0L)
  }

  private fun toFileEntryItem(file: File, nameOverride: String? = null): FileEntryItem {
    val isDir = file.isDirectory
    return FileEntryItem(
      name = nameOverride ?: file.name.ifBlank { file.absolutePath },
      path = file.absolutePath,
      isDir = isDir,
      isDrive = false,
      size = if (isDir) 0L else runCatching { file.length() }.getOrDefault(0L),
      modTimeMs = runCatching { file.lastModified() }.getOrDefault(0L),
      hidden = file.isHidden || file.name.startsWith("."),
      readOnly = !file.canWrite(),
    )
  }

  private fun validateSingleSegmentName(raw: String, fieldLabel: String): String {
    val clean = raw.trim()
    if (clean.isEmpty()) {
      throw IllegalStateException("${fieldLabel}不能为空")
    }
    if (clean == "." || clean == ".." || clean.contains('/') || clean.contains('\\')) {
      throw IllegalStateException("${fieldLabel}不能包含路径分隔符或 . / ..")
    }
    return clean
  }

  private fun queryUriDisplayName(context: Context, uri: Uri): String? =
    queryUriNameAndSize(context, uri).first

  private fun queryUriNameAndSize(context: Context, uri: Uri): Pair<String?, Long> {
    var displayName: String? = null
    var sizeBytes = -1L
    runCatching {
      context.contentResolver.query(
        uri,
        arrayOf(OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE),
        null,
        null,
        null,
      )?.use { cursor ->
        if (cursor.moveToFirst()) {
          val nameCol = cursor.getColumnIndex(OpenableColumns.DISPLAY_NAME)
          if (nameCol >= 0) {
            val v = cursor.getString(nameCol)
            if (!v.isNullOrBlank()) displayName = v
          }
          val sizeCol = cursor.getColumnIndex(OpenableColumns.SIZE)
          if (sizeCol >= 0 && !cursor.isNull(sizeCol)) {
            sizeBytes = cursor.getLong(sizeCol)
          }
        }
      }
    }
    if (uri.scheme.equals("file", ignoreCase = true) && !uri.path.isNullOrBlank()) {
      val f = File(uri.path!!)
      if (displayName.isNullOrBlank() && f.name.isNotBlank()) {
        displayName = f.name
      }
      if (sizeBytes < 0L && f.isFile) {
        sizeBytes = runCatching { f.length() }.getOrDefault(-1L)
      }
    }
    if (displayName.isNullOrBlank()) {
      displayName = uri.lastPathSegment?.substringAfterLast('/')?.takeIf { it.isNotBlank() }
    }
    return displayName to sizeBytes
  }

  private fun deduplicateFileName(rawName: String, used: Set<String>): String {
    if (rawName !in used) return rawName
    val dot = rawName.lastIndexOf('.')
    val stem = if (dot > 0) rawName.substring(0, dot) else rawName
    val ext = if (dot > 0) rawName.substring(dot) else ""
    var n = 2
    while (true) {
      val candidate = "$stem ($n)$ext"
      if (candidate !in used) return candidate
      n++
    }
  }

  private fun cleanOldStagingDirs(stagingRoot: File) {
    val now = System.currentTimeMillis()
    runCatching {
      stagingRoot.listFiles()?.forEach { child ->
        if (now - child.lastModified() > STAGING_MAX_AGE_MS) {
          child.deleteRecursively()
        }
      }
    }
  }
}
