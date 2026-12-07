package com.ldq.rdp.ui.session

import com.ldq.rdp.model.FileRootItem
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class FileTransferScreenHelpersTest {
  @Test
  fun resolveActiveRootItemMatchesLongestBoundaryAncestorOnAndroid() {
    val roots = listOf(
      FileRootItem(name = "内部存储", path = "/storage/emulated/0"),
      FileRootItem(name = "下载目录", path = "/storage/emulated/0/Download"),
      FileRootItem(name = "相册 DCIM", path = "/storage/emulated/0/DCIM"),
    )

    assertEquals("内部存储", resolveActiveRootItem(roots, "/storage/emulated/0", "/")?.name)
    assertEquals("内部存储", resolveActiveRootItem(roots, "/storage/emulated/0/Movies/clips", "/")?.name)
    assertEquals("下载目录", resolveActiveRootItem(roots, "/storage/emulated/0/Download", "/")?.name)
    assertEquals("下载目录", resolveActiveRootItem(roots, "/storage/emulated/0/Download/2026/", "/")?.name)
    assertNull(resolveActiveRootItem(roots, "/storage/emulated/01/test", "/"))
  }

  @Test
  fun resolveActiveRootItemHandlesWindowsCaseAndDriveBoundaries() {
    val roots = listOf(
      FileRootItem(name = "桌面", path = "E:\\Desktop"),
      FileRootItem(name = "WIN11 (C:)", path = "C:\\"),
      FileRootItem(name = "机械 (D:)", path = "D:\\"),
      FileRootItem(name = "本地 (E:)", path = "E:\\"),
    )

    assertEquals("桌面", resolveActiveRootItem(roots, "e:/desktop/Projects/demo", "\\")?.name)
    assertEquals("本地 (E:)", resolveActiveRootItem(roots, "E:\\Games\\LDQ", "\\")?.name)
    assertEquals("WIN11 (C:)", resolveActiveRootItem(roots, "C:", "\\")?.name)
    assertNull(resolveActiveRootItem(roots, "F:\\Temp", "\\"))

    // Must not match sibling prefix directory like E:\DesktopBackup as E:\Desktop.
    assertEquals("本地 (E:)", resolveActiveRootItem(roots, "E:\\DesktopBackup\\foo", "\\")?.name)
  }

  @Test
  fun buildBreadcrumbsParsesWindowsAndPosixPaths() {
    val winSegs = buildBreadcrumbs("E:\\Desktop\\Sub\\Folder", "\\")
    assertEquals(listOf("E:", "Desktop", "Sub", "Folder"), winSegs.map { it.label })
    assertEquals(
      listOf("E:\\", "E:\\Desktop", "E:\\Desktop\\Sub", "E:\\Desktop\\Sub\\Folder"),
      winSegs.map { it.fullPath },
    )

    val posixSegs = buildBreadcrumbs("/storage/emulated/0/Download", "/")
    assertEquals(listOf("/", "storage", "emulated", "0", "Download"), posixSegs.map { it.label })
    assertEquals(
      listOf("/", "/storage", "/storage/emulated", "/storage/emulated/0", "/storage/emulated/0/Download"),
      posixSegs.map { it.fullPath },
    )
  }
}
