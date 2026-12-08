package com.ldq.rdp.model

import android.content.Context
import android.os.Build
import android.provider.Settings
import java.io.BufferedReader
import java.io.InputStream
import java.io.InputStreamReader
import java.nio.charset.StandardCharsets
import java.util.Locale

/**
 * Resolves a human-readable marketing name for the current Android device
 * (for example, `"SM-S9080"` -> `"Samsung Galaxy S22 Ultra"`).
 *
 * Resolution order:
 * 1. User-customized `Settings.Global.DEVICE_NAME` (ignored when blank or echoing raw model/device codes).
 * 2. Read-only OEM marketing name system properties (Xiaomi, OPPO/OnePlus/realme, vivo/iQOO, Huawei/HONOR, etc.).
 * 3. Offline dictionary lookup in `assets/device_marketing_names.tsv` compiled from Google Play's
 *    supported devices catalog plus curated mainland-China entries.
 * 4. Formatted `Brand + Build.MODEL` fallback (or `"Android 设备"` if unavailable).
 */
object AndroidDeviceNameResolver {
  const val ASSET_FILE_NAME = "device_marketing_names.tsv"
  const val FALLBACK_DEVICE_NAME = "Android 设备"
  const val MAX_DEVICE_NAME_LEN = 48

  private const val PREFS_NAME = "ldq_device_name_cache"
  private const val KEY_CACHE_SIG = "cache_sig"
  private const val KEY_CACHE_VALUE = "cache_value"

  private val CONTROL_AND_SPACE_RE = Regex("[\\p{Cntrl}\\s]+")

  private val OEM_MARKET_NAME_PROPS = listOf(
    "ro.product.marketname",
    "ro.product.vendor.marketname",
    "ro.product.odm.marketname",
    "ro.product.system.marketname",
    "ro.vendor.oplus.market.name",
    "ro.oppo.market.name",
    "ro.vivo.market.name",
    "ro.iqoo.market.name",
    "ro.config.marketing_name",
    "ro.product.model.display",
    "ro.product.hon.marketname",
  )

  private val BRAND_DISPLAY_MAP = mapOf(
    "samsung" to "Samsung",
    "xiaomi" to "Xiaomi",
    "redmi" to "Redmi",
    "poco" to "POCO",
    "oppo" to "OPPO",
    "oneplus" to "OnePlus",
    "vivo" to "vivo",
    "iqoo" to "iQOO",
    "realme" to "realme",
    "huawei" to "HUAWEI",
    "honor" to "HONOR",
    "google" to "Google",
    "motorola" to "Motorola",
    "sony" to "Sony",
    "lenovo" to "Lenovo",
    "asus" to "ASUS",
    "meizu" to "Meizu",
    "zte" to "ZTE",
    "nubia" to "nubia",
    "nothing" to "Nothing",
    "black shark" to "Black Shark",
  )

  private val STANDALONE_SUBBRAND_PREFIXES = listOf(
    "redmi",
    "poco",
    "iqoo",
    "oneplus",
    "一加",
    "realme",
    "honor",
    "black shark",
    "meizu",
    "nubia",
    "huawei",
  )

  private val GENERIC_PLACEHOLDER_NAMES = setOf(
    "android",
    "android tv",
    "google tv",
    "smart tv",
    "4k smart tv",
    "unknown",
    "未知",
    "localhost",
  )

  private val RELATED_BRAND_FAMILIES = listOf(
    setOf("XIAOMI", "REDMI", "POCO", "BLACK SHARK"),
    setOf("OPPO", "ONEPLUS", "REALME"),
    setOf("VIVO", "IQOO"),
    setOf("HUAWEI", "HONOR"),
  )

  data class AssetMatch(
    val matchedBrand: String,
    val marketingName: String,
  )

  @Volatile private var memoryCacheSig: String? = null
  @Volatile private var memoryCacheValue: String? = null

  fun warmUp(context: Context) {
    runCatching { resolve(context) }
  }

  fun cachedOrFallback(): String {
    memoryCacheValue?.takeIf { it.isNotBlank() }?.let { return it }
    val brand = safeBuildField { Build.BRAND }
    val manufacturer = safeBuildField { Build.MANUFACTURER }
    val rawModel = safeBuildField { Build.MODEL }
    val rawDevice = safeBuildField { Build.DEVICE }
    val oemName = readOemMarketName(rawModel = rawModel, rawDevice = rawDevice)
    return formatDeviceDisplayName(
      brand = brand,
      manufacturer = manufacturer,
      marketName = oemName,
      rawModel = rawModel,
    )
  }

  fun resolve(context: Context): String {
    val appCtx = context.applicationContext
    val brand = safeBuildField { Build.BRAND }
    val manufacturer = safeBuildField { Build.MANUFACTURER }
    val rawModel = safeBuildField { Build.MODEL }
    val rawDevice = safeBuildField { Build.DEVICE }
    val globalName = readGlobalDeviceName(appCtx)

    val signature = buildCacheSignature(
      brand = brand,
      manufacturer = manufacturer,
      rawModel = rawModel,
      rawDevice = rawDevice,
      globalName = globalName,
    )

    if (memoryCacheSig == signature) {
      memoryCacheValue?.takeIf { it.isNotBlank() }?.let { return it }
    }

    val prefs = runCatching { appCtx.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE) }.getOrNull()
    if (prefs != null && prefs.getString(KEY_CACHE_SIG, null) == signature) {
      val cached = prefs.getString(KEY_CACHE_VALUE, null)?.trim().orEmpty()
      if (cached.isNotEmpty()) {
        memoryCacheSig = signature
        memoryCacheValue = cached
        return cached
      }
    }

    val oemName = readOemMarketName(rawModel = rawModel, rawDevice = rawDevice)
    val assetMatch by lazy { lookupFromAssets(appCtx, brand, manufacturer, rawModel) }

    val resolved = resolveFromInputs(
      brand = brand,
      manufacturer = manufacturer,
      rawModel = rawModel,
      rawDevice = rawDevice,
      globalDeviceName = globalName,
      oemMarketName = oemName,
      assetLookup = { assetMatch },
    )

    memoryCacheSig = signature
    memoryCacheValue = resolved
    prefs?.edit()
      ?.putString(KEY_CACHE_SIG, signature)
      ?.putString(KEY_CACHE_VALUE, resolved)
      ?.apply()
    return resolved
  }

  internal fun resolveFromInputs(
    brand: String,
    manufacturer: String,
    rawModel: String,
    rawDevice: String = "",
    globalDeviceName: String = "",
    oemMarketName: String = "",
    assetLookup: () -> AssetMatch? = { null },
  ): String {
    val cleanGlobal = cleanDeviceDisplayName(globalDeviceName)
    if (cleanGlobal.isNotEmpty() &&
      !looksLikeInternalModelCode(cleanGlobal, rawModel, rawDevice, brand, manufacturer)
    ) {
      val oemClean = cleanDeviceDisplayName(oemMarketName)
      val asset = if (oemClean.isEmpty()) assetLookup() else null
      val matchesKnownMarketingName =
        (oemClean.isNotEmpty() && cleanGlobal.equals(oemClean, ignoreCase = true)) ||
          (asset != null && cleanGlobal.equals(asset.marketingName, ignoreCase = true)) ||
          startsWithBoundaryToken(cleanGlobal, "Galaxy")
      if (!matchesKnownMarketingName) {
        return cleanGlobal
      }
      val effectiveBrand = asset?.matchedBrand?.ifBlank { brand } ?: brand
      return formatDeviceDisplayName(
        brand = effectiveBrand,
        manufacturer = manufacturer,
        marketName = cleanGlobal,
        rawModel = rawModel,
      )
    }

    val cleanOem = cleanDeviceDisplayName(oemMarketName)
    if (cleanOem.isNotEmpty() && !looksLikeInternalModelCode(cleanOem, rawModel, rawDevice)) {
      return formatDeviceDisplayName(
        brand = brand,
        manufacturer = manufacturer,
        marketName = cleanOem,
        rawModel = rawModel,
      )
    }

    val asset = assetLookup()
    if (asset != null && asset.marketingName.isNotBlank()) {
      return formatDeviceDisplayName(
        brand = asset.matchedBrand.ifBlank { brand },
        manufacturer = manufacturer,
        marketName = asset.marketingName,
        rawModel = rawModel,
      )
    }

    return formatDeviceDisplayName(
      brand = brand,
      manufacturer = manufacturer,
      marketName = "",
      rawModel = rawModel,
    )
  }

  internal fun cleanDeviceDisplayName(raw: String?, maxLen: Int = MAX_DEVICE_NAME_LEN): String {
    if (raw.isNullOrBlank()) return ""
    return raw.replace(CONTROL_AND_SPACE_RE, " ").trim().take(maxLen).trim()
  }

  internal fun looksLikeInternalModelCode(
    candidate: String,
    rawModel: String,
    rawDevice: String = "",
    brand: String = "",
    manufacturer: String = "",
  ): Boolean {
    val normCandidate = cleanDeviceDisplayName(candidate)
    if (normCandidate.isEmpty()) return true
    if (normCandidate.lowercase(Locale.ROOT) in GENERIC_PLACEHOLDER_NAMES) return true
    val canonicalCand = canonicalCodeKey(normCandidate)
    val canonicalModel = canonicalCodeKey(cleanDeviceDisplayName(rawModel))
    val canonicalDevice = canonicalCodeKey(cleanDeviceDisplayName(rawDevice))
    if (canonicalModel.isNotEmpty()) {
      if (canonicalCand == canonicalModel) return true
      val brandTokens = listOf(brand, formatBrandLabel(brand), manufacturer, formatBrandLabel(manufacturer))
        .map { canonicalCodeKey(cleanDeviceDisplayName(it)) }
        .filter { it.isNotEmpty() }
      if (brandTokens.any { bt -> canonicalCand == "$bt$canonicalModel" || canonicalCand == "$bt-$canonicalModel" }) {
        return true
      }
    }
    if (canonicalDevice.isNotEmpty() && canonicalCand == canonicalDevice) return true
    return false
  }

  internal fun formatBrandLabel(rawBrand: String): String {
    val clean = cleanDeviceDisplayName(rawBrand)
    if (clean.isEmpty()) return ""
    BRAND_DISPLAY_MAP[clean.lowercase(Locale.ROOT)]?.let { return it }
    if (clean.all { !it.isLetter() || it.isLowerCase() }) {
      return clean.replaceFirstChar { ch ->
        if (ch.isLowerCase()) ch.titlecase(Locale.ROOT) else ch.toString()
      }
    }
    if (clean.length > 4 && clean.all { !it.isLetter() || it.isUpperCase() }) {
      return clean.lowercase(Locale.ROOT).replaceFirstChar { it.titlecase(Locale.ROOT) }
    }
    return clean
  }

  internal fun formatDeviceDisplayName(
    brand: String,
    manufacturer: String,
    marketName: String,
    rawModel: String,
    maxLen: Int = MAX_DEVICE_NAME_LEN,
  ): String {
    val cleanMarket = cleanDeviceDisplayName(marketName, maxLen)
    val cleanModel = cleanDeviceDisplayName(rawModel, maxLen)
    val brandCandidate = cleanDeviceDisplayName(brand).ifBlank { cleanDeviceDisplayName(manufacturer) }
    val displayBrand = formatBrandLabel(brandCandidate)
    val displayManufacturer = formatBrandLabel(cleanDeviceDisplayName(manufacturer))

    val baseName = cleanMarket.ifBlank { cleanModel }
    if (baseName.isEmpty()) {
      return displayBrand.ifBlank { FALLBACK_DEVICE_NAME }.take(maxLen).trim()
    }

    val alreadyBranded =
      (displayBrand.isNotEmpty() && startsWithBoundaryToken(baseName, displayBrand)) ||
        (displayManufacturer.isNotEmpty() && startsWithBoundaryToken(baseName, displayManufacturer)) ||
        STANDALONE_SUBBRAND_PREFIXES.any { prefix -> startsWithBoundaryToken(baseName, prefix) }

    val combined = if (!alreadyBranded && displayBrand.isNotEmpty()) {
      "$displayBrand $baseName"
    } else {
      baseName
    }
    return combined.take(maxLen).trim().ifBlank { FALLBACK_DEVICE_NAME }
  }

  internal fun lookupFromStream(
    inputStream: InputStream,
    brand: String,
    manufacturer: String,
    rawModel: String,
  ): AssetMatch? {
    val modelKey = cleanDeviceDisplayName(rawModel).uppercase(Locale.ROOT)
    if (modelKey.isEmpty()) return null
    val brandKey = cleanDeviceDisplayName(brand).uppercase(Locale.ROOT)
    val manufacturerKey = cleanDeviceDisplayName(manufacturer).uppercase(Locale.ROOT)

    val matches = ArrayList<AssetMatch>(2)
    BufferedReader(InputStreamReader(inputStream, StandardCharsets.UTF_8)).use { reader ->
      while (true) {
        val line = reader.readLine() ?: break
        if (line.isEmpty()) continue
        val tab1 = line.indexOf('\t')
        if (tab1 <= 0) continue
        val tab2 = line.indexOf('\t', tab1 + 1)
        if (tab2 <= tab1 + 1) continue

        val rowModel = line.substring(tab1 + 1, tab2)
        val cmp = rowModel.compareTo(modelKey)
        if (cmp < 0) continue
        if (cmp > 0) break

        val rowBrand = line.substring(0, tab1)
        val rowName = line.substring(tab2 + 1).trim()
        if (rowName.isNotEmpty()) {
          matches += AssetMatch(matchedBrand = rowBrand, marketingName = rowName)
        }
      }
    }

    if (matches.isEmpty()) return null
    if (brandKey.isNotEmpty()) {
      matches.firstOrNull { it.matchedBrand == brandKey }?.let { return it }
    }
    if (manufacturerKey.isNotEmpty()) {
      matches.firstOrNull { it.matchedBrand == manufacturerKey }?.let { return it }
    }

    val family = relatedBrands(brandKey, manufacturerKey)
    if (family.isNotEmpty()) {
      matches.firstOrNull { it.matchedBrand in family }?.let { return it }
    }

    val distinctNames = matches.distinctBy { it.marketingName.lowercase(Locale.ROOT) }
    if (distinctNames.size == 1) {
      return distinctNames.first()
    }
    return null
  }

  private fun lookupFromAssets(
    context: Context,
    brand: String,
    manufacturer: String,
    rawModel: String,
  ): AssetMatch? = runCatching {
    context.assets.open(ASSET_FILE_NAME).use { stream ->
      lookupFromStream(
        inputStream = stream,
        brand = brand,
        manufacturer = manufacturer,
        rawModel = rawModel,
      )
    }
  }.getOrNull()

  private fun readGlobalDeviceName(context: Context): String = runCatching {
    cleanDeviceDisplayName(
      Settings.Global.getString(context.contentResolver, Settings.Global.DEVICE_NAME),
    )
  }.getOrDefault("")

  private fun readOemMarketName(rawModel: String, rawDevice: String): String {
    for (prop in OEM_MARKET_NAME_PROPS) {
      val value = readSystemProperty(prop)
      if (value.isNotEmpty() && !looksLikeInternalModelCode(value, rawModel, rawDevice)) {
        return value
      }
    }
    return ""
  }

  private fun readSystemProperty(key: String): String = runCatching {
    val clazz = Class.forName("android.os.SystemProperties")
    val getMethod = clazz.getMethod("get", String::class.java, String::class.java)
    cleanDeviceDisplayName(getMethod.invoke(null, key, "") as? String)
  }.getOrDefault("")

  private fun relatedBrands(brandKey: String, manufacturerKey: String): Set<String> {
    if (brandKey.isEmpty() && manufacturerKey.isEmpty()) return emptySet()
    val merged = LinkedHashSet<String>()
    for (family in RELATED_BRAND_FAMILIES) {
      if ((brandKey.isNotEmpty() && brandKey in family) ||
        (manufacturerKey.isNotEmpty() && manufacturerKey in family)
      ) {
        merged.addAll(family)
      }
    }
    return merged
  }

  private fun startsWithBoundaryToken(text: String, token: String): Boolean {
    if (token.isEmpty() || text.length < token.length) return false
    if (!text.regionMatches(0, token, 0, token.length, ignoreCase = true)) return false
    if (text.length == token.length) return true
    val next = text[token.length]
    return !next.isLetterOrDigit() || isCjk(token.last())
  }

  private fun isCjk(ch: Char): Boolean {
    val block = Character.UnicodeBlock.of(ch)
    return block == Character.UnicodeBlock.CJK_UNIFIED_IDEOGRAPHS ||
      block == Character.UnicodeBlock.CJK_UNIFIED_IDEOGRAPHS_EXTENSION_A ||
      block == Character.UnicodeBlock.CJK_COMPATIBILITY_IDEOGRAPHS
  }

  private fun canonicalCodeKey(value: String): String =
    value.lowercase(Locale.ROOT).replace('_', '-').replace(" ", "")

  private fun buildCacheSignature(
    brand: String,
    manufacturer: String,
    rawModel: String,
    rawDevice: String,
    globalName: String,
  ): String = listOf(brand, manufacturer, rawModel, rawDevice, globalName).joinToString("|")

  private inline fun safeBuildField(reader: () -> String?): String =
    runCatching { cleanDeviceDisplayName(reader()) }.getOrDefault("")
}
