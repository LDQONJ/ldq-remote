package com.ldq.rdp

import com.ldq.rdp.model.FileConflictPolicy
import com.ldq.rdp.model.FilePermissionDeniedException
import com.ldq.rdp.model.FileTransferUnsupportedException
import com.ldq.rdp.tunnel.TunnelBridge
import com.ldq.rdp.tunnel.TunnelClientManager
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class FileTransferProtocolTest {
  private class FakeFileBridge(
    private val responder: (handle: Long, requestJson: String) -> String,
  ) : TunnelBridge {
    val requests = mutableListOf<Pair<Long, String>>()

    override fun isAvailable(): Boolean = true
    override fun getLoadError(): String? = null
    override fun getLocalFingerprintJson(identityDir: String): String = """{"ok":true,"fingerprint":"FP"}"""
    override fun startJson(configJson: String): String = """{"ok":true,"handle":1}"""
    override fun getStatusJson(handle: Long): String = """{"connected":true}"""
    override fun stop(handle: Long) = Unit

    override fun fileOpJson(handle: Long, requestJson: String): String {
      requests.add(handle to requestJson)
      return responder(handle, requestJson)
    }
  }

  @Test
  fun fileRootsListMutationsAndTransfersRoundtripJsonCleanly() {
    val bridge = FakeFileBridge { _, req ->
      val parsed = TunnelClientManager.parseJsonObject(req)
      when (parsed["op"]) {
        "roots" -> """{
          "ok": true,
          "roots": {
            "os": "windows",
            "pathSep": "\\",
            "homeDir": "C:\\Users\\Alice",
            "defaultDropDir": "C:\\Users\\Alice\\Desktop",
            "permissionDenied": false,
            "roots": [
              {"name": "桌面", "path": "C:\\Users\\Alice\\Desktop", "kind": "desktop", "totalBytes": 0, "freeBytes": 0},
              {"name": "本地磁盘 (C:)", "path": "C:\\", "kind": "drive", "totalBytes": 100000, "freeBytes": 42000}
            ]
          }
        }"""
        "list" -> """{
          "ok": true,
          "list": {
            "currentPath": "C:\\Users\\Alice\\Desktop",
            "parentPath": "C:\\Users\\Alice",
            "pathSep": "\\",
            "entries": [
              {"name": "Docs", "path": "C:\\Users\\Alice\\Desktop\\Docs", "isDir": true, "isDrive": false, "size": 0, "modTimeMs": 1700000000000, "hidden": false, "readOnly": false},
              {"name": "hello.txt", "path": "C:\\Users\\Alice\\Desktop\\hello.txt", "isDir": false, "isDrive": false, "size": 128, "modTimeMs": 1700000001000, "hidden": false, "readOnly": true}
            ]
          }
        }"""
        "mkdir" -> """{
          "ok": true,
          "entry": {"name": "Work", "path": "C:\\Users\\Alice\\Desktop\\Work", "isDir": true}
        }"""
        "rename" -> """{
          "ok": true,
          "entry": {"name": "Work2", "path": "C:\\Users\\Alice\\Desktop\\Work2", "isDir": true}
        }"""
        "delete" -> """{"ok": true, "deleted": 2}"""
        "start_upload" -> """{
          "ok": true,
          "task": {
            "id": "tx-1",
            "peerName": "MyPC",
            "direction": "upload",
            "displayName": "photo.png",
            "sourcePaths": ["/storage/emulated/0/Download/photo.png"],
            "destDir": "C:\\Users\\Alice\\Desktop",
            "conflictPolicy": "overwrite",
            "status": "running",
            "totalFiles": 1,
            "doneFiles": 0,
            "totalBytes": 2048,
            "transferredBytes": 512,
            "speedBytesPerSec": 1024
          }
        }"""
        "start_download" -> """{
          "ok": true,
          "task": {
            "id": "tx-2",
            "peerName": "MyPC",
            "direction": "download",
            "displayName": "hello.txt",
            "sourcePaths": ["C:\\Users\\Alice\\Desktop\\hello.txt"],
            "destDir": "/storage/emulated/0/Download",
            "conflictPolicy": "rename",
            "status": "done",
            "totalFiles": 1,
            "doneFiles": 1,
            "totalBytes": 128,
            "transferredBytes": 128,
            "finishedPaths": ["/storage/emulated/0/Download/hello.txt"]
          }
        }"""
        "list_transfers" -> """{
          "ok": true,
          "tasks": [
            {"id": "tx-2", "direction": "download", "status": "done", "doneFiles": 1, "totalFiles": 1},
            {"id": "tx-3", "direction": "upload", "status": "canceled", "doneFiles": 0, "totalFiles": 1}
          ]
        }"""
        "clear_transfers" -> """{"ok": true, "tasks": []}"""
        "cancel_transfer" -> """{"ok": true}"""
        "retry_transfer" -> """{"ok": true, "task": {"id": "tx-1", "direction": "upload", "status": "queued"}}"""
        else -> """{"ok": false, "error": "unexpected op"}"""
      }
    }

    val manager = TunnelClientManager(bridge = bridge)

    val roots = manager.fileRoots(7L).getOrThrow()
    assertEquals("windows", roots.os)
    assertEquals("\\", roots.pathSep)
    assertEquals("C:\\Users\\Alice\\Desktop", roots.defaultDropDir)
    assertEquals(2, roots.roots.size)
    assertEquals(100000L, roots.roots[1].totalBytes)

    val list = manager.fileList(7L, "C:\\Users\\Alice\\Desktop", showHidden = true).getOrThrow()
    assertEquals("C:\\Users\\Alice\\Desktop", list.currentPath)
    assertEquals(2, list.entries.size)
    assertTrue(list.entries[0].isDir)
    assertFalse(list.entries[1].isDir)
    assertEquals(128L, list.entries[1].size)
    assertTrue(list.entries[1].readOnly)

    val created = manager.fileMkdir(7L, "C:\\Users\\Alice\\Desktop", "Work").getOrThrow()
    assertEquals("Work", created.name)

    val renamed = manager.fileRename(7L, created.path, "Work2").getOrThrow()
    assertEquals("Work2", renamed.name)

    val deleted = manager.fileDelete(7L, listOf("a", "b")).getOrThrow()
    assertEquals(2, deleted)

    val upTask = manager.fileStartUpload(
      handle = 7L,
      paths = listOf("/storage/emulated/0/Download/photo.png"),
      destDir = "C:\\Users\\Alice\\Desktop",
      conflictPolicy = FileConflictPolicy.OVERWRITE,
      peerName = "MyPC",
    ).getOrThrow()
    assertEquals("tx-1", upTask.id)
    assertEquals("upload", upTask.direction)
    assertEquals("overwrite", upTask.conflictPolicy)
    assertTrue(upTask.isActive)

    val downTask = manager.fileStartDownload(
      handle = 7L,
      paths = listOf("C:\\Users\\Alice\\Desktop\\hello.txt"),
      destDir = "/storage/emulated/0/Download",
      conflictPolicy = FileConflictPolicy.RENAME,
      peerName = "MyPC",
    ).getOrThrow()
    assertEquals("tx-2", downTask.id)
    assertTrue(downTask.isCompleted)
    assertTrue(downTask.isTerminal)
    assertEquals(listOf("/storage/emulated/0/Download/hello.txt"), downTask.finishedPaths)

    val listedTasks = manager.fileListTransfers(7L).getOrThrow()
    assertEquals(2, listedTasks.size)
    assertTrue(listedTasks[0].isCompleted)
    assertTrue(listedTasks[1].isCanceled)
    assertTrue(listedTasks[1].isTerminal)
    assertTrue(manager.fileClearFinishedTransfers(7L).getOrThrow().isEmpty())
    assertTrue(manager.fileCancelTransfer(7L, "tx-1").isSuccess)
    assertEquals("queued", manager.fileRetryTransfer(7L, "tx-1").getOrThrow().status)
  }

  @Test
  fun mapsUnsupportedAndPermissionDeniedErrorsToSpecificExceptions() {
    val unsupportedBridge = FakeFileBridge { _, _ ->
      """{"ok":false,"unsupported":true,"error":"被控端不支持文件协议"}"""
    }
    val unsupportedRes = TunnelClientManager(unsupportedBridge).fileRoots(1L)
    assertTrue(unsupportedRes.exceptionOrNull() is FileTransferUnsupportedException)

    val deniedBridge = FakeFileBridge { _, _ ->
      """{"ok":false,"permissionDenied":true,"permissionHint":"请在设置中开启所有文件访问权限","error":"Access is denied"}"""
    }
    val deniedRes = TunnelClientManager(deniedBridge).fileMkdir(1L, "C:\\Windows\\System32", "test")
    val deniedEx = deniedRes.exceptionOrNull() as? FilePermissionDeniedException
    assertTrue(deniedEx != null)
    assertEquals("请在设置中开启所有文件访问权限", deniedEx!!.hint)

    val beforeZeroCount = deniedBridge.requests.size
    val zeroHandleRes = TunnelClientManager(deniedBridge).fileRoots(0L)
    assertTrue(zeroHandleRes.isFailure)
    assertEquals(beforeZeroCount, deniedBridge.requests.size)
  }
}
