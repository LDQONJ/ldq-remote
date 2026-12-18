package com.ldq.rdp.ui

import java.io.File
import javax.xml.parsers.DocumentBuilderFactory
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.w3c.dom.Document
import org.w3c.dom.Element

class MainActivityManifestConfigTest {
  private fun parseManifest(): Document {
    val manifestFile = listOf(
      File("src/main/AndroidManifest.xml"),
      File("app/src/main/AndroidManifest.xml"),
    ).firstOrNull { it.isFile }
      ?: error("Unable to locate AndroidManifest.xml from ${File("").absolutePath}")
    return DocumentBuilderFactory.newInstance().newDocumentBuilder().parse(manifestFile)
  }

  private fun findActivity(doc: Document, simpleOrFullName: String, fullName: String): Element? {
    val activities = doc.getElementsByTagName("activity")
    for (i in 0 until activities.length) {
      val el = activities.item(i) as? Element ?: continue
      val name = el.getAttribute("android:name")
      if (name == simpleOrFullName || name == fullName) {
        return el
      }
    }
    return null
  }

  private fun directChildPropertyValue(parent: Element, propertyName: String): String? {
    val children = parent.childNodes
    for (i in 0 until children.length) {
      val el = children.item(i) as? Element ?: continue
      if (el.tagName == "property" && el.getAttribute("android:name") == propertyName) {
        return el.getAttribute("android:value")
      }
    }
    return null
  }

  @Test
  fun mainActivityDeclaresOrientationAndLayoutConfigChanges() {
    val doc = parseManifest()
    val mainActivity = findActivity(doc, ".ui.MainActivity", "com.ldq.rdp.ui.MainActivity")
    val mainConfigChanges = mainActivity?.getAttribute("android:configChanges")

    val flags = (mainConfigChanges ?: "")
      .split('|')
      .map { it.trim() }
      .filter { it.isNotEmpty() }
      .toSet()

    val requiredFlags = listOf(
      "orientation",
      "screenSize",
      "screenLayout",
      "smallestScreenSize",
      "keyboard",
      "keyboardHidden",
      "navigation",
      "uiMode",
    )
    for (flag in requiredFlags) {
      assertTrue(
        "MainActivity android:configChanges must contain '$flag' to avoid destroying open dialogs/pages on rotation (was '$mainConfigChanges')",
        flag in flags,
      )
    }
  }

  @Test
  fun remoteSessionActivityPreservesAndroid16OrientationCompatProperties() {
    val doc = parseManifest()
    val application = doc.getElementsByTagName("application").item(0) as? Element
    assertNotNull("Manifest must define <application>", application)
    assertEquals(
      "false",
      directChildPropertyValue(application!!, "android.window.PROPERTY_COMPAT_ALLOW_ORIENTATION_OVERRIDE"),
    )
    assertEquals(
      "false",
      directChildPropertyValue(application, "android.window.PROPERTY_COMPAT_ALLOW_DISPLAY_ORIENTATION_OVERRIDE"),
    )

    val sessionActivity = findActivity(
      doc,
      ".ui.session.RemoteSessionActivity",
      "com.ldq.rdp.ui.session.RemoteSessionActivity",
    )
    assertNotNull("Manifest must define RemoteSessionActivity", sessionActivity)
    assertEquals("false", sessionActivity!!.getAttribute("android:resizeableActivity"))
    assertEquals(
      "true",
      directChildPropertyValue(sessionActivity, "android.window.PROPERTY_COMPAT_ALLOW_RESTRICTED_RESIZABILITY"),
    )
  }

  @Test
  fun floatingFileTransferActivityUsesIsolatedTaskWithoutLandscapeLock() {
    val doc = parseManifest()
    val ftActivity = findActivity(
      doc,
      ".ui.session.FloatingFileTransferActivity",
      "com.ldq.rdp.ui.session.FloatingFileTransferActivity",
    )
    assertNotNull("Manifest must define FloatingFileTransferActivity", ftActivity)
    assertEquals("false", ftActivity!!.getAttribute("android:exported"))
    assertEquals("true", ftActivity.getAttribute("android:excludeFromRecents"))
    assertEquals("singleTask", ftActivity.getAttribute("android:launchMode"))
    assertEquals("\${applicationId}.file_transfer", ftActivity.getAttribute("android:taskAffinity"))
    assertEquals("", ftActivity.getAttribute("android:screenOrientation"))
  }

  @Test
  fun shareSendActivityRegistersSystemShareIntentFilters() {
    val doc = parseManifest()
    val shareActivity = findActivity(
      doc,
      ".ui.session.ShareSendActivity",
      "com.ldq.rdp.ui.session.ShareSendActivity",
    )
    assertNotNull("Manifest must define ShareSendActivity", shareActivity)
    assertEquals("true", shareActivity!!.getAttribute("android:exported"))
    assertEquals("@string/app_name", shareActivity.getAttribute("android:label"))
    assertEquals("singleTask", shareActivity.getAttribute("android:launchMode"))
    assertEquals("\${applicationId}.share_send", shareActivity.getAttribute("android:taskAffinity"))

    val actions = mutableSetOf<String>()
    val mimeTypes = mutableSetOf<String>()
    val filters = shareActivity.getElementsByTagName("intent-filter")
    for (i in 0 until filters.length) {
      val filter = filters.item(i) as? Element ?: continue
      val actionNodes = filter.getElementsByTagName("action")
      for (j in 0 until actionNodes.length) {
        val el = actionNodes.item(j) as? Element ?: continue
        actions.add(el.getAttribute("android:name"))
      }
      val dataNodes = filter.getElementsByTagName("data")
      for (j in 0 until dataNodes.length) {
        val el = dataNodes.item(j) as? Element ?: continue
        mimeTypes.add(el.getAttribute("android:mimeType"))
      }
    }
    assertTrue("ShareSendActivity must handle ACTION_SEND", "android.intent.action.SEND" in actions)
    assertTrue("ShareSendActivity must handle ACTION_SEND_MULTIPLE", "android.intent.action.SEND_MULTIPLE" in actions)
    assertTrue("ShareSendActivity must accept */* mimeType", "*/*" in mimeTypes)
    assertEquals("@style/Theme.LdqRemote.ShareTranslucent", shareActivity.getAttribute("android:theme"))
  }

  @Test
  fun directShareShortcutsMetadataAndShareSendServiceConfigured() {
    val doc = parseManifest()
    val mainActivity = findActivity(doc, ".ui.MainActivity", "com.ldq.rdp.ui.MainActivity")
    assertNotNull("Manifest must define MainActivity", mainActivity)
    var shortcutsResource: String? = null
    val metaNodes = mainActivity!!.getElementsByTagName("meta-data")
    for (i in 0 until metaNodes.length) {
      val el = metaNodes.item(i) as? Element ?: continue
      if (el.getAttribute("android:name") == "android.app.shortcuts") {
        shortcutsResource = el.getAttribute("android:resource")
        break
      }
    }
    assertEquals("@xml/shortcuts", shortcutsResource)

    val permissions = doc.getElementsByTagName("uses-permission")
    val permNames = mutableSetOf<String>()
    for (i in 0 until permissions.length) {
      val el = permissions.item(i) as? Element ?: continue
      permNames.add(el.getAttribute("android:name"))
    }
    assertTrue(
      "Manifest must declare FOREGROUND_SERVICE_DATA_SYNC",
      "android.permission.FOREGROUND_SERVICE_DATA_SYNC" in permNames,
    )

    val services = doc.getElementsByTagName("service")
    var shareService: Element? = null
    for (i in 0 until services.length) {
      val el = services.item(i) as? Element ?: continue
      val name = el.getAttribute("android:name")
      if (name == ".ui.session.ShareSendService" || name == "com.ldq.rdp.ui.session.ShareSendService") {
        shareService = el
        break
      }
    }
    assertNotNull("Manifest must define ShareSendService", shareService)
    assertEquals("false", shareService!!.getAttribute("android:exported"))
    assertEquals("dataSync", shareService.getAttribute("android:foregroundServiceType"))
  }
}
