package com.ldq.rdp.update

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test

class AppUpdateManagerTest {

  @Test
  fun compareSemverAndMirrorNormalization() {
    assertTrue(compareSemver("0.1.0", "0.1.1") < 0)
    assertTrue(compareSemver("0.2.0-beta.1", "0.2.0-beta.2") < 0)
    assertTrue(compareSemver("0.2.0-rc.1", "0.2.0") < 0)
    assertEquals(0, compareSemver("android-v0.2.0", "0.2.0"))
    assertTrue(compareSemver("0.3.0", "0.2.9") > 0)

    val norm = normalizeMirrorPrefix("ghfast.top").getOrThrow()
    assertEquals("https://ghfast.top/", norm)
    assertEquals(
      "https://ghfast.top/https://github.com/LDQONJ/ldq-remote/releases/latest",
      resolveMirroredUrl("https://github.com/LDQONJ/ldq-remote/releases/latest", norm),
    )
    assertTrue(normalizeMirrorPrefix("ftp://bad-host").isFailure)
  }

  @Test
  fun parseAndroidManifestDetectsOnlyAndroidUpdates() {
    val json = """
      {
        "schemaVersion": 1,
        "repository": "LDQONJ/ldq-remote",
        "windows": {
          "amd64": { "version": "0.9.0", "tag": "windows-v0.9.0" }
        },
        "android": {
          "arm64": {
            "version": "0.2.1",
            "versionCode": 201,
            "tag": "android-v0.2.1",
            "publishedAt": "2026-12-01T08:00:00Z",
            "notes": "修复触控与独立更新说明",
            "apk": {
              "name": "ldq-remote-v0.2.1-android-arm64.apk",
              "url": "https://github.com/LDQONJ/ldq-remote/releases/download/android-v0.2.1/ldq-remote-v0.2.1-android-arm64.apk",
              "sha256": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
              "size": 12345678
            }
          }
        }
      }
    """.trimIndent()

    val info = parseAndroidUpdateManifest(json, currentVersion = "0.1.0", currentVersionCode = 100)
    assertTrue(info.hasUpdate)
    assertEquals("0.2.1", info.latestVersion)
    assertEquals(201, info.latestVersionCode)
    assertEquals("修复触控与独立更新说明", info.notes)
    assertNotNull(info.apk)
    assertEquals("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", info.apk?.sha256)

    // Same version & same versionCode -> Windows 0.9.0 bump does NOT trigger Android update.
    val upToDate = parseAndroidUpdateManifest(json, currentVersion = "0.2.1", currentVersionCode = 201)
    assertFalse(upToDate.hasUpdate)
  }

  @Test
  fun builtInGitHubMirrorCandidatesAndAutoFallback() {
    val target = "https://github.com/LDQONJ/ldq-remote/releases/download/latest-manifest/update-manifest.json"
    val candidates = buildGitHubFetchCandidates(target)
    assertEquals(BUILT_IN_GITHUB_MIRRORS.size + 1, candidates.size)
    assertEquals(target, candidates.last().url)
    assertEquals("", candidates.last().mirrorPrefix)

    val customFirst = buildGitHubFetchCandidates(target, customMirror = "myproxy.example.com")
    assertEquals("https://myproxy.example.com/$target", customFirst.first().url)
    assertEquals("https://myproxy.example.com/", customFirst.first().mirrorPrefix)

    val nonGitHub = buildGitHubFetchCandidates("https://cdn.example.net/manifest.json")
    assertEquals(1, nonGitHub.size)
    assertEquals("https://cdn.example.net/manifest.json", nonGitHub.first().url)

    val attempted = mutableListOf<String>()
    val fakeManifest = """
      {
        "schemaVersion": 1,
        "repository": "LDQONJ/ldq-remote",
        "android": {
          "arm64": { "version": "0.3.0", "versionCode": 300, "tag": "android-v0.3.0" }
        }
      }
    """.trimIndent()
    val (parsed, used) = fetchWithGitHubMirrorFallback(
      candidates = candidates,
      userAgent = "test-agent",
      openConnection = { url ->
        attempted.add(url)
        val okThird = url.startsWith("https://githubproxy.cc/")
        val body = when {
          url.startsWith("https://gh-proxy.com/") -> ""
          url.startsWith("https://ghfast.top/") -> "<html>gateway timeout</html>"
          okThird -> fakeManifest
          else -> ""
        }
        val code = if (url.startsWith("https://gh-proxy.com/")) 502 else if (okThird || url.startsWith("https://ghfast.top/")) 200 else 503
        object : java.net.HttpURLConnection(java.net.URL(url)) {
          override fun disconnect() {}
          override fun usingProxy(): Boolean = false
          override fun connect() {}
          override fun getResponseCode(): Int = code
          override fun getInputStream(): java.io.InputStream = body.byteInputStream()
        }
      },
    ) { body ->
      parseAndroidUpdateManifest(body, currentVersion = "0.1.0", currentVersionCode = 100)
    }

    assertTrue(parsed.hasUpdate)
    assertEquals("0.3.0", parsed.latestVersion)
    assertEquals("https://githubproxy.cc/", used.mirrorPrefix)
    assertEquals(3, attempted.size)
  }
}
