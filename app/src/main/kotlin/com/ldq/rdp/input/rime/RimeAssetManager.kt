package com.ldq.rdp.input.rime

import android.content.Context
import java.io.File
import java.io.FileOutputStream
import java.util.zip.ZipInputStream
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext

data class RimeDataDirs(
  val sharedDir: File,
  val userDir: File,
  val prebuiltDir: File,
  val stagingDir: File,
)

/**
 * Extracts the precompiled `assets/rime/rime_data.zip` bundle into app-private storage once
 * per version stamp, while preserving `user/` so learned word frequencies survive updates.
 */
object RimeAssetManager {
  private const val ASSET_ZIP = "rime/rime_data.zip"
  private const val ASSET_VERSION = "rime/rime_version.txt"
  private const val STAMP_FILE = ".rime_version"
  private const val NO_41448_MIGRATION_MARKER = ".no_41448_v1"
  private val extractMutex = Mutex()

  fun dataDirs(context: Context): RimeDataDirs {
    val base = File(context.filesDir, "rime")
    return RimeDataDirs(
      sharedDir = File(base, "shared"),
      userDir = File(base, "user"),
      prebuiltDir = File(base, "shared/build"),
      stagingDir = File(base, "user/build"),
    )
  }

  suspend fun ensureExtracted(context: Context): RimeDataDirs? = withContext(Dispatchers.IO) {
    extractMutex.withLock {
      val dirs = dataDirs(context)
      dirs.userDir.mkdirs()
      dirs.stagingDir.mkdirs()

      val expectedStamp = try {
        context.assets.open(ASSET_VERSION).bufferedReader().use { it.readText().trim() }
      } catch (_: Throwable) {
        return@withLock null
      }
      if (expectedStamp.isEmpty()) return@withLock null

      val stampFile = File(dirs.sharedDir, STAMP_FILE)
      val prevStamp = if (stampFile.isFile) stampFile.readText().trim() else ""
      if (prevStamp == expectedStamp && dirs.prebuiltDir.isDirectory) {
        return@withLock dirs
      }

      // One-time cleanup when migrating off legacy 41448-enabled asset bundles so previously
      // promoted rare Ext-B+ entries (e.g. ha -> 𡄟) do not keep showing up from userdb.
      val migrationMarker = File(dirs.userDir, NO_41448_MIGRATION_MARKER)
      if (!migrationMarker.isFile) {
        if (prevStamp.isNotEmpty()) {
          dirs.userDir.listFiles()
            ?.filter { it.name.endsWith(".userdb") }
            ?.forEach { it.deleteRecursively() }
        }
        migrationMarker.writeText(expectedStamp)
      }

      // Clean only shared/ (never touch user/ so user dictionary persists across normal updates).
      if (dirs.sharedDir.exists()) {
        dirs.sharedDir.deleteRecursively()
      }
      dirs.sharedDir.mkdirs()
      val canonicalRoot = dirs.sharedDir.canonicalFile

      val buf = ByteArray(64 * 1024)
      context.assets.open(ASSET_ZIP).use { raw ->
        ZipInputStream(raw.buffered(64 * 1024)).use { zis ->
          while (true) {
            val entry = zis.nextEntry ?: break
            val target = File(dirs.sharedDir, entry.name).canonicalFile
            if (!target.path.startsWith(canonicalRoot.path + File.separator) && target.path != canonicalRoot.path) {
              zis.closeEntry()
              continue
            }
            if (entry.isDirectory) {
              target.mkdirs()
            } else {
              target.parentFile?.mkdirs()
              FileOutputStream(target).use { fos ->
                while (true) {
                  val n = zis.read(buf)
                  if (n <= 0) break
                  fos.write(buf, 0, n)
                }
              }
            }
            zis.closeEntry()
          }
        }
      }
      stampFile.writeText(expectedStamp)
      dirs
    }
  }
}
