package com.ldq.rdp.model

import com.ldq.rdp.host.AndroidHostPreferences
import java.io.ByteArrayInputStream
import java.io.File
import java.nio.charset.StandardCharsets
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class AndroidDeviceNameResolverTest {

  private fun locateRealAssetTsv(): File {
    val candidates = listOf(
      File("src/main/assets/${AndroidDeviceNameResolver.ASSET_FILE_NAME}"),
      File("app/src/main/assets/${AndroidDeviceNameResolver.ASSET_FILE_NAME}"),
    )
    return candidates.firstOrNull { it.isFile }
      ?: error("Missing offline asset TSV in test working directory: ${File(".").absolutePath}")
  }

  private fun lookupRealAsset(
    brand: String,
    manufacturer: String,
    model: String,
  ): AndroidDeviceNameResolver.AssetMatch? {
    return locateRealAssetTsv().inputStream().use { stream ->
      AndroidDeviceNameResolver.lookupFromStream(
        inputStream = stream,
        brand = brand,
        manufacturer = manufacturer,
        rawModel = model,
      )
    }
  }

  @Test
  fun resolvesPriorityTiersAndRespectsUserCustomGlobalDeviceName() {
    // Tier 1: Custom global device name wins over OEM props and offline dictionary.
    val custom = AndroidDeviceNameResolver.resolveFromInputs(
      brand = "samsung",
      manufacturer = "samsung",
      rawModel = "SM-S9080",
      rawDevice = "b0q",
      globalDeviceName = "小明的测试机",
      oemMarketName = "Galaxy S22 Ultra",
      assetLookup = { AndroidDeviceNameResolver.AssetMatch("SAMSUNG", "Galaxy S22 Ultra") },
    )
    assertEquals("小明的测试机", custom)

    // Tier 1 Samsung default global name ("Galaxy S22 Ultra") gets brand prefix cleanly.
    val samsungGlobal = AndroidDeviceNameResolver.resolveFromInputs(
      brand = "samsung",
      manufacturer = "samsung",
      rawModel = "SM-S9080",
      rawDevice = "b0q",
      globalDeviceName = "Galaxy S22 Ultra",
      oemMarketName = "",
      assetLookup = { AndroidDeviceNameResolver.AssetMatch("SAMSUNG", "Galaxy S22 Ultra") },
    )
    assertEquals("Samsung Galaxy S22 Ultra", samsungGlobal)

    // Tier 1 raw model code / brand+model code / codename is ignored so Tier 2 OEM prop takes over.
    val oemFallback = AndroidDeviceNameResolver.resolveFromInputs(
      brand = "Xiaomi",
      manufacturer = "Xiaomi",
      rawModel = "23116PN5BC",
      rawDevice = "shennong",
      globalDeviceName = "23116PN5BC",
      oemMarketName = "Xiaomi 14 Pro",
      assetLookup = { null },
    )
    assertEquals("Xiaomi 14 Pro", oemFallback)

    val skipBrandPlusModelGlobal = AndroidDeviceNameResolver.resolveFromInputs(
      brand = "samsung",
      manufacturer = "samsung",
      rawModel = "SM-S9080",
      rawDevice = "b0q",
      globalDeviceName = "Samsung SM-S9080",
      oemMarketName = "",
      assetLookup = { AndroidDeviceNameResolver.AssetMatch("SAMSUNG", "Galaxy S22 Ultra") },
    )
    assertEquals("Samsung Galaxy S22 Ultra", skipBrandPlusModelGlobal)

    // Tier 4 formatted fallback when all higher tiers miss.
    val tier4 = AndroidDeviceNameResolver.resolveFromInputs(
      brand = "google",
      manufacturer = "Google",
      rawModel = "Pixel 99",
      globalDeviceName = "localhost",
      oemMarketName = "",
      assetLookup = { null },
    )
    assertEquals("Google Pixel 99", tier4)

    // Empty everything returns safe fallback label.
    val blankFallback = AndroidDeviceNameResolver.resolveFromInputs(
      brand = "",
      manufacturer = "",
      rawModel = "",
    )
    assertEquals(AndroidDeviceNameResolver.FALLBACK_DEVICE_NAME, blankFallback)
  }

  @Test
  fun avoidsDuplicatingBrandOrSubbrandPrefixes() {
    assertEquals(
      "Samsung Galaxy S22 Ultra",
      AndroidDeviceNameResolver.formatDeviceDisplayName("samsung", "samsung", "Galaxy S22 Ultra", "SM-S9080"),
    )
    assertEquals(
      "Xiaomi 14 Pro",
      AndroidDeviceNameResolver.formatDeviceDisplayName("Xiaomi", "Xiaomi", "Xiaomi 14 Pro", "23116PN5BC"),
    )
    assertEquals(
      "Redmi K70 Pro",
      AndroidDeviceNameResolver.formatDeviceDisplayName("Xiaomi", "Xiaomi", "Redmi K70 Pro", "23117RK66C"),
    )
    assertEquals(
      "OnePlus 12",
      AndroidDeviceNameResolver.formatDeviceDisplayName("OPPO", "OPPO", "OnePlus 12", "PJD110"),
    )
    assertEquals(
      "一加平板Pro",
      AndroidDeviceNameResolver.formatDeviceDisplayName("OnePlus", "OPPO", "一加平板Pro", "OPD2404"),
    )
    assertEquals(
      "vivo X100",
      AndroidDeviceNameResolver.formatDeviceDisplayName("vivo", "vivo", "X100", "V2309A"),
    )
    assertEquals(
      "HUAWEI Mate 60 Pro",
      AndroidDeviceNameResolver.formatDeviceDisplayName("HUAWEI", "HUAWEI", "HUAWEI Mate 60 Pro", "ALN-AL00"),
    )
    assertEquals(
      "HONOR Magic6 Pro",
      AndroidDeviceNameResolver.formatDeviceDisplayName("HONOR", "HONOR", "HONOR Magic6 Pro", "BVL-AN16"),
    )
  }

  @Test
  fun looksUpRealOfflineDictionaryAcrossMajorChineseAndGlobalModels() {
    val cases = listOf(
      Triple("samsung", "samsung", "SM-S9080") to "Samsung Galaxy S22 Ultra",
      Triple("samsung", "samsung", "SM-X800") to "Samsung Galaxy Tab S8+",
      Triple("Xiaomi", "Xiaomi", "23116PN5BC") to "Xiaomi 14 Pro",
      Triple("Redmi", "Xiaomi", "23117RK66C") to "Redmi K70 Pro",
      Triple("OPPO", "OnePlus", "PJD110") to "OnePlus 12",
      Triple("OPPO", "OPPO", "OPD2404") to "一加平板Pro",
      Triple("vivo", "vivo", "V2309A") to "vivo X100",
      Triple("HUAWEI", "HUAWEI", "ALN-AL00") to "HUAWEI Mate 60 Pro",
      Triple("HONOR", "HONOR", "BVL-AN16") to "HONOR Magic6 Pro",
    )

    for ((ids, expected) in cases) {
      val (brand, manufacturer, model) = ids
      val actual = AndroidDeviceNameResolver.resolveFromInputs(
        brand = brand,
        manufacturer = manufacturer,
        rawModel = model,
        assetLookup = { lookupRealAsset(brand, manufacturer, model) },
      )
      assertEquals("Failed lookup for $brand/$model", expected, actual)
    }
  }

  @Test
  fun rejectsAmbiguousStreamLookupAcrossUnrelatedBrandsWhenBrandDiffers() {
    val tsv = """
      ACME	X1	Acme Alpha
      ZETA	X1	Zeta Omega
    """.trimIndent().toByteArray(StandardCharsets.UTF_8)

    // Matching brand disambiguates cleanly.
    val exact = AndroidDeviceNameResolver.lookupFromStream(
      inputStream = ByteArrayInputStream(tsv),
      brand = "zeta",
      manufacturer = "zeta",
      rawModel = "X1",
    )
    assertEquals("Zeta Omega", exact?.marketingName)

    // Unrelated brand returns null rather than guessing wrong manufacturer.
    val ambiguous = AndroidDeviceNameResolver.lookupFromStream(
      inputStream = ByteArrayInputStream(tsv),
      brand = "other",
      manufacturer = "other",
      rawModel = "X1",
    )
    assertNull(ambiguous)
  }

  @Test
  fun hostPreferencesUpgradeLegacyModelCodeAndPreserveUserCustomNames() {
    // Legacy auto-saved Build.MODEL upgrades seamlessly when resolved default improves.
    val upgraded = AndroidHostPreferences.resolveLoadedDeviceName(
      savedRaw = "SM-S9080",
      explicitCustomFlag = null,
      resolvedDefault = "Samsung Galaxy S22 Ultra",
      rawModel = "SM-S9080",
      rawDevice = "b0q",
      rawBrand = "samsung",
      rawManufacturer = "samsung",
    )
    assertEquals("Samsung Galaxy S22 Ultra", upgraded)

    // Legacy custom name manually typed before custom flag existed stays untouched.
    val preservedLegacyCustom = AndroidHostPreferences.resolveLoadedDeviceName(
      savedRaw = "书房测试机",
      explicitCustomFlag = null,
      resolvedDefault = "Samsung Galaxy S22 Ultra",
      rawModel = "SM-S9080",
      rawDevice = "b0q",
      rawBrand = "samsung",
      rawManufacturer = "samsung",
    )
    assertEquals("书房测试机", preservedLegacyCustom)

    // Saving blank resets custom flag back to auto default; non-default text sets custom flag true.
    val (clearedName, clearedFlag) = AndroidHostPreferences.resolveSavedDeviceName(
      rawInput = "   ",
      resolvedDefault = "Samsung Galaxy S22 Ultra",
    )
    assertEquals("Samsung Galaxy S22 Ultra", clearedName)
    assertFalse(clearedFlag)

    val (customName, customFlag) = AndroidHostPreferences.resolveSavedDeviceName(
      rawInput = "我的主力手机",
      resolvedDefault = "Samsung Galaxy S22 Ultra",
    )
    assertEquals("我的主力手机", customName)
    assertTrue(customFlag)
  }
}
