package com.ldq.rdp.ui.session

import android.content.Context
import android.graphics.Paint
import android.graphics.Typeface
import android.graphics.fonts.FontStyle
import android.graphics.fonts.SystemFonts
import android.net.Uri
import android.os.Build
import android.provider.OpenableColumns
import java.io.File
import java.io.FileOutputStream
import java.io.RandomAccessFile
import java.nio.charset.Charset
import java.util.Locale
import java.util.concurrent.ConcurrentHashMap
import kotlin.math.abs

internal data class TerminalFontEntry(
  val spec: String,
  val displayName: String,
  val altName: String = "",
  val sublabel: String = "",
  val isMono: Boolean = false,
  val supportsLatin: Boolean = false,
  val supportsCjk: Boolean = false,
  val isImported: Boolean = false,
  val isSecondaryRegion: Boolean = false,
  val fileName: String = "",
  val ttcIndex: Int = 0,
) {
  val searchText: String
    get() = "$displayName $altName $sublabel $fileName".lowercase(Locale.ROOT)
}

internal data class TerminalFontCatalog(
  val latinFonts: List<TerminalFontEntry> = emptyList(),
  val cjkFonts: List<TerminalFontEntry> = emptyList(),
  val importedLatinFonts: List<TerminalFontEntry> = emptyList(),
  val importedCjkFonts: List<TerminalFontEntry> = emptyList(),
)

internal data class TerminalFontFaces(
  val regular: Typeface,
  val bold: Typeface? = null,
  val italic: Typeface? = null,
  val boldItalic: Typeface? = null,
)

internal data class TerminalFontImportResult(
  val success: Boolean,
  val selectedSpec: String = "",
  val displayName: String = "",
  val errorMessage: String = "",
)

internal object TerminalFontManager {
  private const val PREFIX_SYS = "sys:"
  private const val PREFIX_FILE = "file:"
  private const val PREFIX_ALIAS = "alias:"
  private const val IMPORTED_DIR_NAME = "terminal_fonts"
  private const val MAX_IMPORT_BYTES = 128L * 1024L * 1024L
  private const val MAX_TTC_FACES = 32
  private const val MAX_SFNT_TABLES = 128
  private const val MAX_NAME_RECORDS = 512
  private const val MAX_NAME_BYTES = 256

  private val SUPPORTED_EXTENSIONS = setOf("ttf", "otf", "ttc")

  private val EXCLUDED_FILENAME_TOKENS = listOf(
    "emoji", "arabic", "naskh", "nastaliq", "hebrew", "thai", "lao", "khmer",
    "myanmar", "tibetan", "devanagari", "bengali", "tamil", "telugu", "kannada",
    "malayalam", "gujarati", "gurmukhi", "oriya", "sinhala", "georgian", "armenian",
    "ethiopic", "cherokee", "braille", "music", "symbol", "math", "clock",
    "egyptian", "znamenny", "syriac", "thaana", "mongolian", "javanese", "balinese",
    "sundanese", "buginese", "cham", "yi-", "bassa", "olchiki", "adlam", "osage",
    "warang", "saurashtra", "shavian", "deseret", "linear", "gothic", "runic",
    "ogham", "coptic", "glagolitic", "tiffinagh", "vai", "bamum", "nko", "tagalog",
    "hanunoo", "buhid", "tagbanwa", "limbu", "taile", "newtailue", "khudawadi",
    "meetei", "lepcha", "phagspa", "samaritan", "mandaic", "lisu", "rejang",
    "kayahli", "carian", "lycian", "lydian", "phoenician", "imperial", "palmyrene",
    "nabataean", "inscriptional", "olditalic", "oldpersian", "oldturkic", "avestan",
    "ugaritic", "cuneiform", "anatolian", "meroitic", "cypriot", "osmanya",
  )

  private val NON_REGULAR_WEIGHT_TOKENS = listOf(
    "bold", "italic", "oblique", "thin", "hairline", "extralight", "ultralight",
    "light", "medium", "semibold", "demibold", "extrabold", "ultrabold",
    "black", "heavy", "extrablack", "ultrablack", "compressed", "poster",
  )

  private val BUILTIN_ALIASES = listOf(
    Triple("monospace", "Monospace (系统等宽)", true),
    Triple("sans-serif", "Sans Serif (系统无衬线)", false),
    Triple("serif", "Serif (系统衬线)", false),
    Triple("sans-serif-condensed", "Sans Condensed (系统窄体)", false),
  )

  private val REGIONAL_SUFFIX_REGEX = Regex(
    """^(.*?)(?:[\s\-_]+)(SC|TC|HK|JP|KR|TW|CN|SG|MO|HANS|HANT)$""",
    RegexOption.IGNORE_CASE,
  )
  private val SIMPLIFIED_REGION_TAGS = setOf("SC", "CN", "SG", "HANS")

  private fun splitRegionVariant(displayName: String): Pair<String, String> {
    val trimmed = displayName.trim()
    val m = REGIONAL_SUFFIX_REGEX.matchEntire(trimmed) ?: return trimmed to ""
    val base = m.groupValues[1].trim()
    val region = m.groupValues[2].uppercase(Locale.ROOT)
    return if (base.isEmpty()) trimmed to "" else base to region
  }

  private fun regionPriority(region: String): Int = when {
    region.isEmpty() -> 0
    region in SIMPLIFIED_REGION_TAGS -> 0
    else -> 1
  }

  private val typefaceCache = ConcurrentHashMap<String, Typeface>()
  private val labelCache = ConcurrentHashMap<String, String>()
  @Volatile
  private var cachedSystemFonts: List<TerminalFontEntry>? = null
  @Volatile
  private var cachedBundledLatin: TerminalFontFaces? = null
  @Volatile
  private var bundledLatinAttempted = false

  fun getBundledLatinFaces(context: Context): TerminalFontFaces? {
    if (bundledLatinAttempted) return cachedBundledLatin
    synchronized(this) {
      if (bundledLatinAttempted) return cachedBundledLatin
      val assets = context.applicationContext.assets
      val reg = runCatching { Typeface.createFromAsset(assets, "fonts/JetBrainsMono-Regular.ttf") }.getOrNull()
      if (reg != null) {
        val bold = runCatching { Typeface.createFromAsset(assets, "fonts/JetBrainsMono-Bold.ttf") }.getOrNull()
        val italic = runCatching { Typeface.createFromAsset(assets, "fonts/JetBrainsMono-Italic.ttf") }.getOrNull()
        val boldItalic = runCatching { Typeface.createFromAsset(assets, "fonts/JetBrainsMono-BoldItalic.ttf") }.getOrNull()
        cachedBundledLatin = TerminalFontFaces(reg, bold, italic, boldItalic)
      }
      bundledLatinAttempted = true
      return cachedBundledLatin
    }
  }

  fun resolveLatinFaces(context: Context, spec: String): TerminalFontFaces {
    val custom = resolveTypeface(context, spec)
    if (custom != null) {
      return TerminalFontFaces(regular = custom)
    }
    return getBundledLatinFaces(context) ?: TerminalFontFaces(regular = Typeface.MONOSPACE)
  }

  fun autoLatinLabel(context: Context): String =
    if (getBundledLatinFaces(context) != null) "自动 (JetBrains Mono)" else "自动 (MONOSPACE)"

  private data class ParsedFaceInfo(
    val ttcIndex: Int,
    val familyEn: String,
    val familyZh: String,
    val subfamily: String,
    val fullName: String,
    val isFixedPitch: Boolean,
    val hasLatin: Boolean,
    val hasCjk: Boolean,
  ) {
    val isRegularLike: Boolean
      get() {
        val sub = subfamily.lowercase(Locale.ROOT).trim()
        if (sub.isEmpty() || sub == "regular" || sub == "normal" || sub == "book" || sub == "roman" || sub == "text") {
          return true
        }
        return NON_REGULAR_WEIGHT_TOKENS.none { sub.contains(it) }
      }
  }

  private fun importedFontsDir(context: Context): File =
    File(context.applicationContext.filesDir, IMPORTED_DIR_NAME).apply {
      if (!exists()) mkdirs()
    }

  private fun parseSpec(spec: String): Triple<String, String, Int>? {
    val trimmed = spec.trim()
    if (trimmed.isEmpty()) return null
    val kind: String
    val rest: String
    when {
      trimmed.startsWith(PREFIX_SYS) -> {
        kind = PREFIX_SYS
        rest = trimmed.removePrefix(PREFIX_SYS)
      }
      trimmed.startsWith(PREFIX_FILE) -> {
        kind = PREFIX_FILE
        rest = trimmed.removePrefix(PREFIX_FILE)
      }
      trimmed.startsWith(PREFIX_ALIAS) -> {
        kind = PREFIX_ALIAS
        rest = trimmed.removePrefix(PREFIX_ALIAS)
      }
      else -> return null
    }
    if (kind == PREFIX_ALIAS) {
      return if (rest.isNotBlank()) Triple(kind, rest, 0) else null
    }
    val hash = rest.lastIndexOf('#')
    return if (hash > 0) {
      val target = rest.substring(0, hash)
      val idx = rest.substring(hash + 1).toIntOrNull()?.coerceIn(0, MAX_TTC_FACES - 1) ?: 0
      if (target.isBlank()) null else Triple(kind, target, idx)
    } else {
      if (rest.isBlank()) null else Triple(kind, rest, 0)
    }
  }

  private fun formatSpec(prefix: String, target: String, ttcIndex: Int): String =
    if (ttcIndex > 0) "$prefix$target#$ttcIndex" else "$prefix$target"

  private fun isSafeFileName(fileName: String): Boolean {
    if (fileName.isBlank()) return false
    if (fileName.contains('/') || fileName.contains('\\') || fileName.contains("..")) return false
    return true
  }

  fun specMatchesImportedFile(spec: String, fileName: String): Boolean {
    val parsed = parseSpec(spec) ?: return false
    return parsed.first == PREFIX_FILE && parsed.second == fileName
  }

  fun resolveTypeface(context: Context, spec: String): Typeface? {
    val parsed = parseSpec(spec) ?: return null
    typefaceCache[spec]?.let { return it }
    val loaded = runCatching {
      when (parsed.first) {
        PREFIX_ALIAS -> Typeface.create(parsed.second, Typeface.NORMAL)
        PREFIX_SYS -> {
          val file = File(parsed.second)
          if (!file.isFile || !file.canRead()) null else buildTypefaceFromFile(file, parsed.third)
        }
        PREFIX_FILE -> {
          if (!isSafeFileName(parsed.second)) {
            null
          } else {
            val file = File(importedFontsDir(context), parsed.second)
            if (!file.isFile || !file.canRead()) null else buildTypefaceFromFile(file, parsed.third)
          }
        }
        else -> null
      }
    }.getOrNull()
    if (loaded != null) {
      typefaceCache[spec] = loaded
    }
    return loaded
  }

  private fun buildTypefaceFromFile(file: File, ttcIndex: Int): Typeface? {
    val builder = Typeface.Builder(file)
    if (ttcIndex > 0) {
      builder.setTtcIndex(ttcIndex)
    }
    return builder.build()
  }

  fun displayLabelForSpec(context: Context, spec: String, isLatin: Boolean): String {
    val trimmed = spec.trim()
    val fallbackLabel = if (isLatin) autoLatinLabel(context) else "自动（默认）"
    if (trimmed.isEmpty()) {
      return fallbackLabel
    }
    labelCache[trimmed]?.let { return it }
    val parsed = parseSpec(trimmed) ?: return fallbackLabel
    val label = when (parsed.first) {
      PREFIX_ALIAS -> BUILTIN_ALIASES.firstOrNull { it.first == parsed.second }?.second ?: parsed.second
      PREFIX_SYS -> {
        val file = File(parsed.second)
        if (!file.isFile) {
          fallbackLabel
        } else {
          val face = readSfntFaces(file).firstOrNull { it.ttcIndex == parsed.third }
          pickDisplayName(face, file.nameWithoutExtension, preferZh = !isLatin)
        }
      }
      PREFIX_FILE -> {
        if (!isSafeFileName(parsed.second)) {
          fallbackLabel
        } else {
          val file = File(importedFontsDir(context), parsed.second)
          if (!file.isFile) {
            fallbackLabel
          } else {
            val face = readSfntFaces(file).firstOrNull { it.ttcIndex == parsed.third }
            pickDisplayName(face, file.nameWithoutExtension, preferZh = !isLatin)
          }
        }
      }
      else -> fallbackLabel
    }
    labelCache[trimmed] = label
    return label
  }

  fun loadCatalog(context: Context): TerminalFontCatalog {
    val appCtx = context.applicationContext
    val importedEntries = scanImportedFonts(appCtx)
    val systemEntries = cachedSystemFonts ?: scanSystemFonts().also { cachedSystemFonts = it }

    // Deduplicate regional CJK variants (e.g. SEC Mono CJK HK/JP/KR/SC/TC) down to 1 representative
    // for the Latin list, since they share identical Latin glyphs and advances.
    val latinByBase = LinkedHashMap<String, Pair<Int, TerminalFontEntry>>()
    val allCjk = LinkedHashMap<String, TerminalFontEntry>()
    val cjkPrimaryBases = HashSet<String>()

    for (entry in systemEntries) {
      val (baseName, region) = splitRegionVariant(entry.displayName)
      val baseKey = baseName.lowercase(Locale.ROOT)
      val regPrio = regionPriority(region)

      if (entry.supportsLatin) {
        val key = "$baseKey|${entry.isMono}"
        val candidate = if (entry.supportsCjk && entry.sublabel.isBlank()) {
          entry.copy(sublabel = "含中文字库")
        } else {
          entry
        }
        val prev = latinByBase[key]
        if (prev == null ||
          regPrio < prev.first ||
          (regPrio == prev.first && candidate.displayName.lowercase(Locale.ROOT) < prev.second.displayName.lowercase(Locale.ROOT))
        ) {
          latinByBase[key] = regPrio to candidate
        }
      }
      if (entry.supportsCjk) {
        val key = entry.displayName.lowercase(Locale.ROOT)
        if (!allCjk.containsKey(key)) allCjk[key] = entry
        if (regPrio == 0) cjkPrimaryBases.add(baseKey)
      }
    }

    val allLatin = LinkedHashMap<String, TerminalFontEntry>()
    for ((k, pair) in latinByBase) {
      allLatin[k] = pair.second
    }

    // Only inject family aliases as a fallback on Android 8-9 or when no system font files were found,
    // avoiding visual duplicates with concrete system fonts like Droid Sans Mono / Roboto.
    if (Build.VERSION.SDK_INT < Build.VERSION_CODES.Q || systemEntries.isEmpty()) {
      for ((alias, label, isMono) in BUILTIN_ALIASES) {
        val spec = "$PREFIX_ALIAS$alias"
        val entry = TerminalFontEntry(
          spec = spec,
          displayName = label,
          sublabel = "系统别名",
          isMono = isMono,
          supportsLatin = true,
          supportsCjk = false,
        )
        labelCache[spec] = label
        allLatin["alias|$alias"] = entry
      }
    }

    val sortedLatin = allLatin.values.sortedWith(
      compareByDescending<TerminalFontEntry> { it.isMono }
        .thenBy { it.supportsCjk }
        .thenBy { it.sublabel == "系统别名" }
        .thenBy { it.displayName.lowercase(Locale.ROOT) },
    )
    val sortedCjk = allCjk.values.map { entry ->
      val (baseName, region) = splitRegionVariant(entry.displayName)
      val secondary = regionPriority(region) > 0 && baseName.lowercase(Locale.ROOT) in cjkPrimaryBases
      if (secondary) entry.copy(isSecondaryRegion = true) else entry
    }.sortedWith(
      compareBy<TerminalFontEntry> { it.isSecondaryRegion }
        .thenBy { it.displayName.lowercase(Locale.ROOT) },
    )

    val importedLatin = importedEntries.filter { it.supportsLatin || !it.supportsCjk }
    val importedCjk = importedEntries.filter { it.supportsCjk || !it.supportsLatin }

    return TerminalFontCatalog(
      latinFonts = sortedLatin,
      cjkFonts = sortedCjk,
      importedLatinFonts = importedLatin,
      importedCjkFonts = importedCjk,
    )
  }

  fun importFontFromUri(context: Context, uri: Uri, forLatin: Boolean): TerminalFontImportResult {
    val appCtx = context.applicationContext
    val originalName = queryDisplayName(appCtx, uri)?.trim().orEmpty()
    val ext = originalName.substringAfterLast('.', "").lowercase(Locale.ROOT)
    if (ext.isNotEmpty() && ext !in SUPPORTED_EXTENSIONS) {
      return TerminalFontImportResult(
        success = false,
        errorMessage = "仅支持 .ttf、.otf、.ttc 字体文件",
      )
    }

    val dir = importedFontsDir(appCtx)
    val rawStem = originalName.substringBeforeLast('.', "font")
      .replace(Regex("""[^\p{L}\p{N}._\-()]+"""), "_")
      .trim('_', '.', ' ')
      .take(48)
      .ifEmpty { "font" }
    val finalExt = if (ext in SUPPORTED_EXTENSIONS) ext else "ttf"
    var targetFile = File(dir, "$rawStem.$finalExt")
    var suffix = 1
    while (targetFile.exists() && suffix < 100) {
      targetFile = File(dir, "${rawStem}_$suffix.$finalExt")
      suffix++
    }
    val tmpFile = File(dir, "${targetFile.name}.tmp")

    val copyError = runCatching {
      val input = appCtx.contentResolver.openInputStream(uri)
        ?: return TerminalFontImportResult(success = false, errorMessage = "无法读取所选字体文件")
      input.use { src ->
        FileOutputStream(tmpFile).use { dst ->
          val buf = ByteArray(16 * 1024)
          var total = 0L
          while (true) {
            val n = src.read(buf)
            if (n <= 0) break
            total += n
            if (total > MAX_IMPORT_BYTES) {
              error("字体文件过大（超过 128 MB）")
            }
            dst.write(buf, 0, n)
          }
          if (total < 16L) {
            error("字体文件内容无效")
          }
        }
      }
    }.exceptionOrNull()

    if (copyError != null) {
      tmpFile.delete()
      return TerminalFontImportResult(
        success = false,
        errorMessage = copyError.message ?: "复制字体文件失败",
      )
    }

    val faces = readSfntFaces(tmpFile)
    if (faces.isEmpty()) {
      tmpFile.delete()
      return TerminalFontImportResult(
        success = false,
        errorMessage = "文件不是有效的 TTF / OTF / TTC 字体",
      )
    }

    val testFace = runCatching { buildTypefaceFromFile(tmpFile, faces.first().ttcIndex) }.getOrNull()
    if (testFace == null) {
      tmpFile.delete()
      return TerminalFontImportResult(
        success = false,
        errorMessage = "系统无法解析该字体文件",
      )
    }

    if (!tmpFile.renameTo(targetFile)) {
      tmpFile.copyTo(targetFile, overwrite = true)
      tmpFile.delete()
    }

    val entries = inspectFontFile(
      file = targetFile,
      isImported = true,
      preferZhNames = !forLatin,
      includeAllNonRegularFallback = true,
    )
    if (entries.isEmpty()) {
      targetFile.delete()
      return TerminalFontImportResult(
        success = false,
        errorMessage = "未能从字体文件中读取可用字面",
      )
    }

    val picked = pickBestImportedEntry(entries, forLatin)
    return TerminalFontImportResult(
      success = true,
      selectedSpec = picked.spec,
      displayName = picked.displayName,
    )
  }

  private fun pickBestImportedEntry(entries: List<TerminalFontEntry>, forLatin: Boolean): TerminalFontEntry {
    if (entries.size == 1) return entries.first()
    if (forLatin) {
      entries.firstOrNull { it.isMono && isSimplifiedChineseLabel(it) }?.let { return it }
      entries.firstOrNull { it.isMono }?.let { return it }
    } else {
      entries.firstOrNull { it.supportsCjk && isSimplifiedChineseLabel(it) }?.let { return it }
      entries.firstOrNull { it.supportsCjk }?.let { return it }
    }
    return entries.first()
  }

  private fun isSimplifiedChineseLabel(entry: TerminalFontEntry): Boolean {
    val combined = "${entry.displayName} ${entry.altName} ${entry.sublabel}".uppercase(Locale.ROOT)
    return combined.contains(" SC") ||
      combined.contains("-SC") ||
      combined.contains("_SC") ||
      combined.contains("HANS") ||
      combined.contains("简体") ||
      combined.contains(" GB") ||
      combined.contains(" CN")
  }

  fun deleteImportedFont(context: Context, fileName: String): Boolean {
    if (!isSafeFileName(fileName)) return false
    val file = File(importedFontsDir(context), fileName)
    val deleted = if (file.exists()) file.delete() else false
    val prefix = "$PREFIX_FILE$fileName"
    typefaceCache.keys.filter { it == prefix || it.startsWith("$prefix#") }.forEach { typefaceCache.remove(it) }
    labelCache.keys.filter { it == prefix || it.startsWith("$prefix#") }.forEach { labelCache.remove(it) }
    return deleted
  }

  private fun scanImportedFonts(context: Context): List<TerminalFontEntry> {
    val dir = importedFontsDir(context)
    val files = dir.listFiles { f ->
      f.isFile && f.extension.lowercase(Locale.ROOT) in SUPPORTED_EXTENSIONS
    } ?: return emptyList()
    val out = ArrayList<TerminalFontEntry>()
    for (file in files.sortedBy { it.name.lowercase(Locale.ROOT) }) {
      val entries = inspectFontFile(
        file = file,
        isImported = true,
        preferZhNames = false,
        includeAllNonRegularFallback = true,
      )
      out.addAll(entries)
    }
    return out
  }

  private fun scanSystemFonts(): List<TerminalFontEntry> {
    val candidateFiles = LinkedHashSet<File>()
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
      runCatching {
        for (font in SystemFonts.getAvailableFonts()) {
          val f = font.file ?: continue
          if (!f.isFile || !f.canRead()) continue
          val ext = f.extension.lowercase(Locale.ROOT)
          if (ext !in SUPPORTED_EXTENSIONS) continue
          val style = font.style
          // Skip obvious bold/italic subfiles; upright regular/book/variable fonts pass.
          if (style.slant != FontStyle.FONT_SLANT_UPRIGHT) continue
          if (style.weight < 300 || style.weight > 550) continue
          if (shouldSkipSystemFontName(f.name)) continue
          candidateFiles.add(f)
        }
      }
    }

    // Some OEM ROMs omit NotoSansCJK-Regular.ttc (variable TTC) from SystemFonts.getAvailableFonts()
    // or expose it under non-regular weights; supplement with CJK files from standard font dirs.
    val systemFontDirs = listOf("/system/fonts", "/product/fonts", "/system_ext/fonts")
    if (candidateFiles.isNotEmpty()) {
      for (dirPath in systemFontDirs) {
        val dir = File(dirPath)
        val files = dir.listFiles() ?: continue
        for (f in files) {
          if (!f.isFile || !f.canRead()) continue
          val ext = f.extension.lowercase(Locale.ROOT)
          if (ext !in SUPPORTED_EXTENSIONS) continue
          val lower = f.name.lowercase(Locale.ROOT)
          if (!lower.contains("cjk")) continue
          if (shouldSkipSystemFontName(f.name)) continue
          candidateFiles.add(f)
        }
      }
    } else {
      for (dirPath in systemFontDirs) {
        val dir = File(dirPath)
        val files = dir.listFiles() ?: continue
        for (f in files) {
          if (!f.isFile || !f.canRead()) continue
          val ext = f.extension.lowercase(Locale.ROOT)
          if (ext !in SUPPORTED_EXTENSIONS) continue
          if (shouldSkipSystemFontName(f.name)) continue
          candidateFiles.add(f)
        }
      }
    }

    val out = ArrayList<TerminalFontEntry>()
    for (file in candidateFiles) {
      out.addAll(
        inspectFontFile(
          file = file,
          isImported = false,
          preferZhNames = false,
          includeAllNonRegularFallback = false,
        ),
      )
    }
    return out
  }

  private fun shouldSkipSystemFontName(fileName: String): Boolean {
    val lower = fileName.lowercase(Locale.ROOT)
    if (EXCLUDED_FILENAME_TOKENS.any { lower.contains(it) }) return true
    if (lower.contains("-bold") || lower.contains("-italic") || lower.contains("-thin") ||
      lower.contains("-light") || lower.contains("-medium") || lower.contains("-black") ||
      lower.contains("_bold") || lower.contains("_italic")
    ) {
      return true
    }
    return false
  }

  private fun inspectFontFile(
    file: File,
    isImported: Boolean,
    preferZhNames: Boolean,
    includeAllNonRegularFallback: Boolean,
  ): List<TerminalFontEntry> {
    val faces = readSfntFaces(file)
    if (faces.isEmpty()) return emptyList()

    val regularFaces = faces.filter { it.isRegularLike }
    val selectedFaces = when {
      regularFaces.isNotEmpty() -> regularFaces
      includeAllNonRegularFallback -> listOf(faces.first())
      else -> return emptyList()
    }

    val isTtc = faces.size > 1
    val results = ArrayList<TerminalFontEntry>(selectedFaces.size)
    val seenNames = HashSet<String>()
    val paint = Paint().apply { textSize = 32f }

    for (face in selectedFaces) {
      val displayName = pickDisplayName(face, file.nameWithoutExtension, preferZh = preferZhNames)
      val altName = if (face.familyZh.isNotBlank() && face.familyEn.isNotBlank() && face.familyZh != face.familyEn) {
        if (displayName == face.familyZh) face.familyEn else face.familyZh
      } else {
        ""
      }
      val dedupKey = "${displayName.lowercase(Locale.ROOT)}|${face.subfamily.lowercase(Locale.ROOT)}"
      if (!isImported && !seenNames.add(dedupKey)) continue

      val supportsLatin = face.hasLatin
      val supportsCjk = face.hasCjk
      if (!isImported && !supportsLatin && !supportsCjk) continue

      val tf = runCatching { buildTypefaceFromFile(file, face.ttcIndex) }.getOrNull() ?: continue
      paint.typeface = tf

      val isMono = face.isFixedPitch || (supportsLatin && checkMonospaceWidths(paint))
      val spec = if (isImported) {
        formatSpec(PREFIX_FILE, file.name, face.ttcIndex)
      } else {
        formatSpec(PREFIX_SYS, file.absolutePath, face.ttcIndex)
      }

      val subParts = ArrayList<String>(2)
      if (isImported && isTtc) subParts.add("TTC #${face.ttcIndex}")
      if (face.subfamily.isNotBlank() && !face.subfamily.equals("Regular", ignoreCase = true)) {
        subParts.add(face.subfamily)
      } else if (isImported) {
        subParts.add(file.name)
      }
      val sublabel = subParts.joinToString(" · ")

      labelCache[spec] = displayName
      typefaceCache.putIfAbsent(spec, tf)

      results.add(
        TerminalFontEntry(
          spec = spec,
          displayName = displayName,
          altName = altName,
          sublabel = sublabel,
          isMono = isMono,
          supportsLatin = supportsLatin,
          supportsCjk = supportsCjk,
          isImported = isImported,
          fileName = if (isImported) file.name else "",
          ttcIndex = face.ttcIndex,
        ),
      )
    }
    return results
  }

  private fun checkMonospaceWidths(paint: Paint): Boolean {
    val wM = paint.measureText("M")
    if (wM <= 0f) return false
    val wi = paint.measureText("i")
    val wW = paint.measureText("W")
    val w1 = paint.measureText("1")
    return abs(wi - wM) / wM < 0.03f &&
      abs(wW - wM) / wM < 0.03f &&
      abs(w1 - wM) / wM < 0.03f
  }

  private fun pickDisplayName(face: ParsedFaceInfo?, fallback: String, preferZh: Boolean): String {
    if (face == null) return fallback
    val primary = if (preferZh) {
      face.familyZh.ifBlank { face.familyEn }.ifBlank { face.fullName }
    } else {
      face.familyEn.ifBlank { face.familyZh }.ifBlank { face.fullName }
    }
    return primary.trim().ifBlank { fallback }
  }

  private fun queryDisplayName(context: Context, uri: Uri): String? = runCatching {
    context.contentResolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)?.use { cursor ->
      if (cursor.moveToFirst()) {
        val idx = cursor.getColumnIndex(OpenableColumns.DISPLAY_NAME)
        if (idx >= 0) cursor.getString(idx) else null
      } else {
        null
      }
    }
  }.getOrNull()

  private fun readSfntFaces(file: File): List<ParsedFaceInfo> {
    if (!file.isFile || !file.canRead()) return emptyList()
    return runCatching {
      RandomAccessFile(file, "r").use { raf ->
        val fileLen = raf.length()
        if (fileLen < 12L) return emptyList()
        val tag = raf.readInt()
        when (tag) {
          0x74746366 -> { // 'ttcf'
            raf.skipBytes(4) // major/minor version
            val count = raf.readInt()
            if (count <= 0) return emptyList()
            val capped = count.coerceAtMost(MAX_TTC_FACES)
            if (12L + capped * 4L > fileLen) return emptyList()
            val offsets = IntArray(capped) { raf.readInt() }
            val out = ArrayList<ParsedFaceInfo>(capped)
            for (i in 0 until capped) {
              val off = offsets[i].toLong() and 0xFFFFFFFFL
              readSingleFace(raf, fileLen, off, i)?.let { out.add(it) }
            }
            out
          }
          0x00010000, 0x4F54544F, 0x74727565 -> { // TTF, OTF, 'true'
            listOfNotNull(readSingleFace(raf, fileLen, 0L, 0))
          }
          else -> emptyList()
        }
      }
    }.getOrDefault(emptyList())
  }

  private fun readSingleFace(
    raf: RandomAccessFile,
    fileLen: Long,
    faceOffset: Long,
    ttcIndex: Int,
  ): ParsedFaceInfo? {
    if (faceOffset < 0L || faceOffset + 12L > fileLen) return null
    raf.seek(faceOffset)
    val sfntTag = raf.readInt()
    if (sfntTag != 0x00010000 && sfntTag != 0x4F54544F && sfntTag != 0x74727565) return null
    val numTables = (raf.readUnsignedShort()).coerceAtMost(MAX_SFNT_TABLES)
    raf.skipBytes(6) // searchRange, entrySelector, rangeShift

    var nameOffset = -1L
    var nameLen = 0L
    var postOffset = -1L
    var postLen = 0L
    var cmapOffset = -1L
    var cmapLen = 0L

    for (i in 0 until numTables) {
      if (raf.filePointer + 16L > fileLen) break
      val tblTag = raf.readInt()
      raf.skipBytes(4) // checksum
      val tblOffset = raf.readInt().toLong() and 0xFFFFFFFFL
      val tblLen = raf.readInt().toLong() and 0xFFFFFFFFL
      when (tblTag) {
        0x6E616D65 -> { // 'name'
          nameOffset = tblOffset
          nameLen = tblLen
        }
        0x706F7374 -> { // 'post'
          postOffset = tblOffset
          postLen = tblLen
        }
        0x636D6170 -> { // 'cmap'
          cmapOffset = tblOffset
          cmapLen = tblLen
        }
      }
    }

    var isFixedPitch = false
    if (postOffset >= 0L && postLen >= 16L && postOffset + 16L <= fileLen) {
      raf.seek(postOffset + 12L)
      isFixedPitch = raf.readInt() != 0
    }

    val (hasLatin, hasCjk) = readCmapCoverage(raf, fileLen, cmapOffset, cmapLen)

    var typoFamilyEn = ""
    var familyEn = ""
    var typoFamilyZh = ""
    var familyZh = ""
    var typoSubEn = ""
    var subEn = ""
    var fullEn = ""
    var fullZh = ""

    if (nameOffset >= 0L && nameLen >= 6L && nameOffset + nameLen <= fileLen) {
      raf.seek(nameOffset)
      raf.skipBytes(2) // format
      val count = raf.readUnsignedShort().coerceAtMost(MAX_NAME_RECORDS)
      val stringBase = nameOffset + raf.readUnsignedShort().toLong()

      for (i in 0 until count) {
        val recPos = nameOffset + 6L + i * 12L
        if (recPos + 12L > fileLen) break
        raf.seek(recPos)
        val platformId = raf.readUnsignedShort()
        val encodingId = raf.readUnsignedShort()
        val langId = raf.readUnsignedShort()
        val nameId = raf.readUnsignedShort()
        val length = raf.readUnsignedShort()
        val strOff = raf.readUnsignedShort()

        if (nameId != 1 && nameId != 2 && nameId != 4 && nameId != 16 && nameId != 17) continue
        if (length <= 0 || length > MAX_NAME_BYTES) continue
        val absPos = stringBase + strOff.toLong()
        if (absPos < 0L || absPos + length > fileLen) continue

        val isUtf16 = platformId == 3 || platformId == 0
        val isMacRoman = platformId == 1 && encodingId == 0
        if (!isUtf16 && !isMacRoman) continue

        val isZhCn = (platformId == 3 && langId == 0x0804) || (platformId == 1 && langId == 33)
        val isEnUs = (platformId == 3 && langId == 0x0409) || (platformId == 1 && langId == 0) || (platformId == 0)

        raf.seek(absPos)
        val bytes = ByteArray(length)
        raf.readFully(bytes)
        val text = decodeNameBytes(bytes, isUtf16).trim()
        if (text.isEmpty()) continue

        when (nameId) {
          16 -> {
            if (isZhCn && typoFamilyZh.isEmpty()) typoFamilyZh = text
            else if (isEnUs && typoFamilyEn.isEmpty()) typoFamilyEn = text
            else if (typoFamilyEn.isEmpty()) typoFamilyEn = text
          }
          1 -> {
            if (isZhCn && familyZh.isEmpty()) familyZh = text
            else if (isEnUs && familyEn.isEmpty()) familyEn = text
            else if (familyEn.isEmpty()) familyEn = text
          }
          17 -> {
            if (isEnUs && typoSubEn.isEmpty()) typoSubEn = text
            else if (typoSubEn.isEmpty()) typoSubEn = text
          }
          2 -> {
            if (isEnUs && subEn.isEmpty()) subEn = text
            else if (subEn.isEmpty()) subEn = text
          }
          4 -> {
            if (isZhCn && fullZh.isEmpty()) fullZh = text
            else if (isEnUs && fullEn.isEmpty()) fullEn = text
            else if (fullEn.isEmpty()) fullEn = text
          }
        }
      }
    }

    val bestEn = typoFamilyEn.ifBlank { familyEn }.ifBlank { fullEn }
    val bestZh = typoFamilyZh.ifBlank { familyZh }.ifBlank { fullZh }
    val bestSub = typoSubEn.ifBlank { subEn }
    return ParsedFaceInfo(
      ttcIndex = ttcIndex,
      familyEn = bestEn,
      familyZh = bestZh,
      subfamily = bestSub,
      fullName = fullEn.ifBlank { fullZh },
      isFixedPitch = isFixedPitch,
      hasLatin = hasLatin,
      hasCjk = hasCjk,
    )
  }

  private fun readCmapCoverage(
    raf: RandomAccessFile,
    fileLen: Long,
    cmapOffset: Long,
    cmapLen: Long,
  ): Pair<Boolean, Boolean> {
    if (cmapOffset < 0L || cmapLen < 4L || cmapOffset + cmapLen > fileLen) return false to false
    val latinProbes = intArrayOf(
      'A'.code, 'Z'.code, 'a'.code, 'z'.code, '0'.code, '9'.code, 'M'.code, 'i'.code, 'W'.code,
    )
    val cjkProbes = intArrayOf(0x4E2D /* 中 */, 0x5B57 /* 字 */, 0x6587 /* 文 */)
    val latinFound = BooleanArray(latinProbes.size)
    val cjkFound = BooleanArray(cjkProbes.size)

    fun markProbe(cp: Int) {
      for (i in latinProbes.indices) {
        if (!latinFound[i] && latinProbes[i] == cp) latinFound[i] = true
      }
      for (i in cjkProbes.indices) {
        if (!cjkFound[i] && cjkProbes[i] == cp) cjkFound[i] = true
      }
    }

    fun allFound(): Boolean = latinFound.all { it } && cjkFound.all { it }

    raf.seek(cmapOffset)
    raf.skipBytes(2) // version
    val numSubtables = raf.readUnsignedShort().coerceAtMost(64)
    val subtableOffsets = LinkedHashSet<Long>()
    for (i in 0 until numSubtables) {
      if (cmapOffset + 4L + (i + 1L) * 8L > fileLen) break
      raf.seek(cmapOffset + 4L + i * 8L)
      val platformId = raf.readUnsignedShort()
      val encodingId = raf.readUnsignedShort()
      val relOff = raf.readInt().toLong() and 0xFFFFFFFFL
      val isUnicode = (platformId == 3 && (encodingId == 1 || encodingId == 10)) || platformId == 0
      if (!isUnicode) continue
      val absOff = cmapOffset + relOff
      if (absOff >= cmapOffset && absOff + 4L <= cmapOffset + cmapLen && absOff + 4L <= fileLen) {
        subtableOffsets.add(absOff)
      }
    }

    val allProbes = latinProbes + cjkProbes
    for (subOff in subtableOffsets) {
      if (allFound()) break
      raf.seek(subOff)
      val fmt = raf.readUnsignedShort()
      when (fmt) {
        4 -> {
          if (subOff + 14L > fileLen) continue
          val subLen = raf.readUnsignedShort().toLong()
          if (subOff + subLen > fileLen || subLen < 16L) continue
          raf.skipBytes(2) // language
          val segCountX2 = raf.readUnsignedShort()
          val segCount = segCountX2 / 2
          if (segCount <= 0 || segCount > 8192) continue
          raf.skipBytes(6) // searchRange, entrySelector, rangeShift
          val arraysBytes = segCount * 8L + 2L
          if (subOff + 14L + arraysBytes > fileLen) continue

          val endCodes = IntArray(segCount) { raf.readUnsignedShort() }
          raf.skipBytes(2) // reservedPad
          val startCodes = IntArray(segCount) { raf.readUnsignedShort() }
          val idDeltas = IntArray(segCount) { raf.readShort().toInt() }
          val idRangeOffsetPos = raf.filePointer
          val idRangeOffsets = IntArray(segCount) { raf.readUnsignedShort() }

          for (cp in allProbes) {
            for (s in 0 until segCount) {
              val sc = startCodes[s]
              val ec = endCodes[s]
              if (cp < sc) break
              if (cp <= ec) {
                val ro = idRangeOffsets[s]
                val glyphId = if (ro == 0) {
                  (cp + idDeltas[s]) and 0xFFFF
                } else {
                  val addr = idRangeOffsetPos + s * 2L + ro.toLong() + (cp - sc) * 2L
                  if (addr >= subOff && addr + 2L <= subOff + subLen && addr + 2L <= fileLen) {
                    raf.seek(addr)
                    val raw = raf.readUnsignedShort()
                    if (raw == 0) 0 else (raw + idDeltas[s]) and 0xFFFF
                  } else {
                    0
                  }
                }
                if (glyphId != 0) markProbe(cp)
                break
              }
            }
          }
        }
        12 -> {
          if (subOff + 16L > fileLen) continue
          raf.skipBytes(2) // reserved
          val subLen = raf.readInt().toLong() and 0xFFFFFFFFL
          raf.skipBytes(4) // language
          val numGroups = (raf.readInt().toLong() and 0xFFFFFFFFL).coerceAtMost(65536L).toInt()
          if (subLen < 16L || subOff + 16L + numGroups * 12L > fileLen) continue
          val buf = ByteArray(12 * 256)
          var remaining = numGroups
          var pos = subOff + 16L
          var probeRemaining = allProbes.size
          raf.seek(pos)
          while (remaining > 0 && probeRemaining > 0) {
            val batch = remaining.coerceAtMost(256)
            val bytesToRead = batch * 12
            raf.readFully(buf, 0, bytesToRead)
            for (b in 0 until batch) {
              val off = b * 12
              val startCp = ((buf[off].toLong() and 0xFF) shl 24) or
                ((buf[off + 1].toLong() and 0xFF) shl 16) or
                ((buf[off + 2].toLong() and 0xFF) shl 8) or
                (buf[off + 3].toLong() and 0xFF)
              val endCp = ((buf[off + 4].toLong() and 0xFF) shl 24) or
                ((buf[off + 5].toLong() and 0xFF) shl 16) or
                ((buf[off + 6].toLong() and 0xFF) shl 8) or
                (buf[off + 7].toLong() and 0xFF)
              val startGlyph = ((buf[off + 8].toLong() and 0xFF) shl 24) or
                ((buf[off + 9].toLong() and 0xFF) shl 16) or
                ((buf[off + 10].toLong() and 0xFF) shl 8) or
                (buf[off + 11].toLong() and 0xFF)
              if (endCp < 0x30L) continue
              if (startCp > 0x6587L) {
                remaining = 0
                break
              }
              for (cp in allProbes) {
                val cpl = cp.toLong()
                if (cpl in startCp..endCp) {
                  val gid = startGlyph + (cpl - startCp)
                  if (gid != 0L) {
                    markProbe(cp)
                  }
                }
              }
            }
            if (remaining > 0) {
              remaining -= batch
              pos += bytesToRead
            }
            if (allFound()) {
              probeRemaining = 0
              break
            }
          }
        }
      }
    }

    return latinFound.all { it } to cjkFound.all { it }
  }

  private fun decodeNameBytes(bytes: ByteArray, utf16Be: Boolean): String {
    val charset: Charset = if (utf16Be) Charsets.UTF_16BE else Charsets.ISO_8859_1
    return String(bytes, charset).replace("\u0000", "")
  }
}
