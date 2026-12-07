package com.ldq.rdp.ui

import java.io.File
import javax.xml.parsers.DocumentBuilderFactory
import org.junit.Assert.assertTrue
import org.junit.Test
import org.w3c.dom.Element

class MainActivityManifestConfigTest {
  @Test
  fun mainActivityDeclaresOrientationAndLayoutConfigChanges() {
    val manifestFile = listOf(
      File("src/main/AndroidManifest.xml"),
      File("app/src/main/AndroidManifest.xml"),
    ).firstOrNull { it.isFile }
      ?: error("Unable to locate AndroidManifest.xml from ${File("").absolutePath}")

    val doc = DocumentBuilderFactory.newInstance().newDocumentBuilder().parse(manifestFile)
    val activities = doc.getElementsByTagName("activity")
    var mainConfigChanges: String? = null
    for (i in 0 until activities.length) {
      val el = activities.item(i) as? Element ?: continue
      val name = el.getAttribute("android:name")
      if (name == ".ui.MainActivity" || name == "com.ldq.rdp.ui.MainActivity") {
        mainConfigChanges = el.getAttribute("android:configChanges")
        break
      }
    }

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
}
