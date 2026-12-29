import com.android.build.api.variant.impl.VariantOutputImpl
import org.gradle.api.plugins.BasePluginExtension
import java.util.Properties

plugins {
  alias(libs.plugins.android.application)
  alias(libs.plugins.compose.compiler)
  alias(libs.plugins.kotlin.serialization)
}

val repoVersionFile = rootProject.file("VERSION")
val repoVersionsJsonFile = rootProject.file("versions.json")
val unifiedAppVersion = run {
  val envVer = providers.environmentVariable("LDQ_BUILD_VERSION").orNull?.trim()?.removePrefix("v")
  if (!envVer.isNullOrEmpty()) {
    envVer
  } else {
    val fromJson = if (repoVersionsJsonFile.exists()) {
      Regex(""""android"\s*:\s*"([^"]+)"""")
        .find(repoVersionsJsonFile.readText())
        ?.groupValues
        ?.getOrNull(1)
        ?.trim()
        ?.removePrefix("v")
    } else {
      null
    }
    when {
      !fromJson.isNullOrEmpty() -> fromJson
      repoVersionFile.exists() -> repoVersionFile.readText().trim().removePrefix("v").ifEmpty { "0.1.0" }
      else -> "0.1.0"
    }
  }
}
val computedVersionCode = run {
  val envCode = providers.environmentVariable("LDQ_ANDROID_VERSION_CODE").orNull?.trim()?.toIntOrNull()
  if (envCode != null && envCode > 0) {
    envCode
  } else {
    val parts = unifiedAppVersion.substringBefore('+').substringBefore('-').split('.')
    val major = parts.getOrNull(0)?.toIntOrNull() ?: 0
    val minor = parts.getOrNull(1)?.toIntOrNull() ?: 1
    val patch = parts.getOrNull(2)?.toIntOrNull() ?: 0
    (major * 10000 + minor * 100 + patch).coerceAtLeast(1)
  }
}

val localProps = Properties().apply {
  val localFile = rootProject.file("local.properties")
  if (localFile.exists()) {
    localFile.inputStream().use { load(it) }
  }
}

fun signingProp(envKey: String, localKey: String): String? =
  providers.environmentVariable(envKey).orNull?.trim()?.takeIf { it.isNotEmpty() }
    ?: localProps.getProperty(localKey)?.trim()?.takeIf { it.isNotEmpty() }

// Priority: environment variables (LDQ_REMOTE_KEYSTORE_*) > local.properties (release.*).
val releaseStorePath = signingProp("LDQ_REMOTE_KEYSTORE_PATH", "release.storeFile")
val releaseStorePass = signingProp("LDQ_REMOTE_KEYSTORE_PASSWORD", "release.storePassword")
val releaseKeyAlias = signingProp("LDQ_REMOTE_KEY_ALIAS", "release.keyAlias")
val releaseKeyPass = signingProp("LDQ_REMOTE_KEY_PASSWORD", "release.keyPassword") ?: releaseStorePass
val releaseStoreFile = releaseStorePath?.let { path ->
  file(path).takeIf { it.isFile } ?: rootProject.file(path).takeIf { it.isFile }
}
if (releaseStorePath != null && releaseStoreFile == null) {
  logger.warn("[signing] 指定的签名密钥库文件不存在: $releaseStorePath，release 构建将跳过签名")
}
val hasReleaseSigning = releaseStoreFile != null &&
  !releaseStorePass.isNullOrEmpty() &&
  !releaseKeyAlias.isNullOrEmpty() &&
  !releaseKeyPass.isNullOrEmpty()

extensions.configure<BasePluginExtension> {
  archivesName.set("ldq-remote-v$unifiedAppVersion-android-arm64")
}

android {
  namespace = "com.ldq.rdp"
  compileSdk = 36

  defaultConfig {
    applicationId = "com.ldq.rdp"
    minSdk = 26
    targetSdk = 36
    testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"
    versionCode = computedVersionCode
    versionName = unifiedAppVersion
    ndk {
      abiFilters += "arm64-v8a"
    }
  }

  signingConfigs {
    if (hasReleaseSigning) {
      create("release") {
        storeFile = releaseStoreFile
        storePassword = releaseStorePass
        keyAlias = releaseKeyAlias
        keyPassword = releaseKeyPass
        enableV2Signing = true
        enableV3Signing = true
      }
    }
  }

  buildTypes {
    release {
      if (hasReleaseSigning) {
        signingConfig = signingConfigs.getByName("release")
      }
      isMinifyEnabled = false
      proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"), "proguard-rules.pro")
    }
  }

  compileOptions {
    sourceCompatibility = JavaVersion.VERSION_17
    targetCompatibility = JavaVersion.VERSION_17
  }

  buildFeatures {
    compose = true
    aidl = false
    buildConfig = true
    shaders = false
  }

  packaging {
    resources {
      excludes += "/META-INF/{AL2.0,LGPL2.1}"
    }
  }
}

androidComponents {
  onVariants { variant ->
    val suffix = if (variant.buildType == "release") "" else "-${variant.buildType}"
    variant.outputs.forEach { output ->
      if (output is VariantOutputImpl) {
        output.outputFileName.set("ldq-remote-v$unifiedAppVersion-android-arm64$suffix.apk")
      }
    }
  }
}

kotlin {
  jvmToolchain(17)
}

dependencies {
  val composeBom = platform(libs.androidx.compose.bom)
  implementation(composeBom)
  androidTestImplementation(composeBom)

  implementation(libs.androidx.core.ktx)
  implementation(libs.androidx.biometric)
  implementation(project(":terminal-view"))
  implementation(libs.androidx.lifecycle.runtime.ktx)
  implementation(libs.androidx.activity.compose)
  implementation(libs.androidx.lifecycle.runtime.compose)
  implementation(libs.androidx.lifecycle.viewmodel.compose)

  implementation(libs.androidx.compose.ui)
  implementation(libs.androidx.compose.ui.tooling.preview)
  implementation(libs.androidx.compose.material3)
  implementation(libs.androidx.camera.core)
  implementation(libs.androidx.camera.camera2)
  implementation(libs.androidx.camera.lifecycle)
  implementation(libs.androidx.camera.view)
  implementation(libs.zxing.core)
  debugImplementation(libs.androidx.compose.ui.tooling)

  testImplementation(libs.junit)
  testImplementation(libs.kotlinx.coroutines.test)

  androidTestImplementation(libs.androidx.test.core)
  androidTestImplementation(libs.androidx.test.ext.junit)
  androidTestImplementation(libs.androidx.test.runner)
  androidTestImplementation(libs.androidx.test.espresso.core)
  androidTestImplementation(libs.androidx.compose.ui.test.junit4)
  debugImplementation(libs.androidx.compose.ui.test.manifest)
}
