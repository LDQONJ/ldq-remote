package com.ldq.rdp.model

enum class FileConflictPolicy(
  val wireValue: String,
  val label: String,
) {
  RENAME(wireValue = "rename", label = "自动重命名"),
  OVERWRITE(wireValue = "overwrite", label = "覆盖同名"),
  SKIP(wireValue = "skip", label = "跳过已存在"),
}

data class FileRootItem(
  val name: String,
  val path: String,
  val kind: String = "",
  val totalBytes: Long = 0L,
  val freeBytes: Long = 0L,
)

data class FileEntryItem(
  val name: String,
  val path: String,
  val isDir: Boolean = false,
  val isDrive: Boolean = false,
  val size: Long = 0L,
  val modTimeMs: Long = 0L,
  val hidden: Boolean = false,
  val readOnly: Boolean = false,
  val totalBytes: Long = 0L,
  val freeBytes: Long = 0L,
)

data class FileRootsResult(
  val os: String = "",
  val pathSep: String = "/",
  val homeDir: String = "",
  val defaultDropDir: String = "",
  val permissionDenied: Boolean = false,
  val permissionHint: String = "",
  val roots: List<FileRootItem> = emptyList(),
)

data class FileListResult(
  val currentPath: String = "",
  val parentPath: String = "",
  val pathSep: String = "/",
  val permissionDenied: Boolean = false,
  val permissionHint: String = "",
  val entries: List<FileEntryItem> = emptyList(),
)

data class FileTransferTaskItem(
  val id: String,
  val peerId: String = "",
  val peerName: String = "",
  val direction: String = "",
  val displayName: String = "",
  val sourcePaths: List<String> = emptyList(),
  val destDir: String = "",
  val conflictPolicy: String = FileConflictPolicy.RENAME.wireValue,
  val status: String = "",
  val totalFiles: Int = 0,
  val doneFiles: Int = 0,
  val skippedFiles: Int = 0,
  val totalBytes: Long = 0L,
  val transferredBytes: Long = 0L,
  val speedBytesPerSec: Long = 0L,
  val currentFile: String = "",
  val finishedPaths: List<String> = emptyList(),
  val error: String = "",
  val permissionDenied: Boolean = false,
  val createdAtMs: Long = 0L,
  val updatedAtMs: Long = 0L,
) {
  val isActive: Boolean
    get() = status == "queued" || status == "scanning" || status == "running"

  val isCompleted: Boolean
    get() = status == "done" || status == "completed"

  val isCanceled: Boolean
    get() = status == "canceled" || status == "cancelled"

  val isFailed: Boolean
    get() = status == "failed"

  val isTerminal: Boolean
    get() = isCompleted || isCanceled || isFailed
}

class FileTransferUnsupportedException(message: String) : IllegalStateException(message)

class FilePermissionDeniedException(
  val hint: String,
  message: String,
) : IllegalStateException(message)
