package com.ldq.rdp.input.rime

data class RimeSchemaOption(
  val id: String,
  val label: String,
  val shortLabel: String,
)

object RimeSchemaCatalog {
  const val DEFAULT_SCHEMA_ID = "rime_ice"

  val ALL: List<RimeSchemaOption> = listOf(
    RimeSchemaOption("rime_ice", "雾凇全拼", "全拼"),
    RimeSchemaOption("double_pinyin", "自然码双拼", "自然码"),
    RimeSchemaOption("double_pinyin_flypy", "小鹤双拼", "小鹤"),
    RimeSchemaOption("double_pinyin_mspy", "微软双拼", "微软"),
    RimeSchemaOption("double_pinyin_sogou", "搜狗双拼", "搜狗"),
    RimeSchemaOption("double_pinyin_abc", "智能 ABC 双拼", "ABC"),
    RimeSchemaOption("double_pinyin_ziguang", "紫光双拼", "紫光"),
    RimeSchemaOption("double_pinyin_jiajia", "拼音加加双拼", "加加"),
  )

  fun findOrDefault(id: String?): RimeSchemaOption =
    ALL.firstOrNull { it.id == id } ?: ALL.first()
}

/**
 * Snapshot returned directly from JNI (`rime_jni.cpp`) to avoid JSON allocations on every keystroke.
 */
class NativeRimeContext(
  val preedit: String,
  val rawInput: String,
  val cursorPos: Int,
  val selStart: Int,
  val selEnd: Int,
  val pageSize: Int,
  val pageNo: Int,
  val highlightedIndex: Int,
  val isLastPage: Boolean,
  val candidateTexts: Array<String>,
  val candidateComments: Array<String>,
  val selectLabels: Array<String>,
)

interface RimeEngineApi {
  fun initialize(
    sharedDataDir: String,
    userDataDir: String,
    prebuiltDataDir: String,
    stagingDir: String,
    fullCheck: Boolean,
  ): Boolean

  fun createSession(): Long
  fun destroySession(sessionId: Long)
  fun processKey(sessionId: Long, keycode: Int, mask: Int): Boolean
  fun selectCandidateOnCurrentPage(sessionId: Long, index: Int): Boolean
  fun commitComposition(sessionId: Long): Boolean
  fun clearComposition(sessionId: Long)
  fun consumeCommit(sessionId: Long): String?
  fun getContext(sessionId: Long): NativeRimeContext?
  fun selectSchema(sessionId: Long, schemaId: String): Boolean
  fun getCurrentSchemaId(sessionId: Long): String
  fun setOption(sessionId: Long, option: String, value: Boolean)
  fun getOption(sessionId: Long, option: String): Boolean
}

object NativeRimeBridge : RimeEngineApi {
  @Volatile
  private var loaded: Boolean = false

  @Volatile
  private var loadFailed: Boolean = false

  fun ensureLoaded(): Boolean {
    if (loaded) return true
    if (loadFailed) return false
    synchronized(this) {
      if (loaded) return true
      if (loadFailed) return false
      return try {
        System.loadLibrary("rime_jni")
        loaded = true
        true
      } catch (_: Throwable) {
        loadFailed = true
        false
      }
    }
  }

  fun getVersion(): String = if (ensureLoaded()) nativeGetVersion() else ""

  override fun initialize(
    sharedDataDir: String,
    userDataDir: String,
    prebuiltDataDir: String,
    stagingDir: String,
    fullCheck: Boolean,
  ): Boolean {
    if (!ensureLoaded()) return false
    return nativeInitialize(sharedDataDir, userDataDir, prebuiltDataDir, stagingDir, fullCheck)
  }

  override fun createSession(): Long = if (loaded) nativeCreateSession() else 0L

  override fun destroySession(sessionId: Long) {
    if (loaded && sessionId != 0L) nativeDestroySession(sessionId)
  }

  override fun processKey(sessionId: Long, keycode: Int, mask: Int): Boolean =
    loaded && sessionId != 0L && nativeProcessKey(sessionId, keycode, mask)

  override fun selectCandidateOnCurrentPage(sessionId: Long, index: Int): Boolean =
    loaded && sessionId != 0L && nativeSelectCandidateOnCurrentPage(sessionId, index)

  override fun commitComposition(sessionId: Long): Boolean =
    loaded && sessionId != 0L && nativeCommitComposition(sessionId)

  override fun clearComposition(sessionId: Long) {
    if (loaded && sessionId != 0L) nativeClearComposition(sessionId)
  }

  override fun consumeCommit(sessionId: Long): String? =
    if (loaded && sessionId != 0L) nativeConsumeCommit(sessionId) else null

  override fun getContext(sessionId: Long): NativeRimeContext? =
    if (loaded && sessionId != 0L) nativeGetContext(sessionId) else null

  override fun selectSchema(sessionId: Long, schemaId: String): Boolean =
    loaded && sessionId != 0L && nativeSelectSchema(sessionId, schemaId)

  override fun getCurrentSchemaId(sessionId: Long): String =
    if (loaded && sessionId != 0L) nativeGetCurrentSchemaId(sessionId) else ""

  override fun setOption(sessionId: Long, option: String, value: Boolean) {
    if (loaded && sessionId != 0L) nativeSetOption(sessionId, option, value)
  }

  override fun getOption(sessionId: Long, option: String): Boolean =
    loaded && sessionId != 0L && nativeGetOption(sessionId, option)

  private external fun nativeGetVersion(): String
  private external fun nativeInitialize(
    sharedDataDir: String,
    userDataDir: String,
    prebuiltDataDir: String,
    stagingDir: String,
    fullCheck: Boolean,
  ): Boolean
  private external fun nativeFinalize()
  private external fun nativeCreateSession(): Long
  private external fun nativeDestroySession(sessionId: Long)
  private external fun nativeProcessKey(sessionId: Long, keycode: Int, mask: Int): Boolean
  private external fun nativeSelectCandidateOnCurrentPage(sessionId: Long, index: Int): Boolean
  private external fun nativeCommitComposition(sessionId: Long): Boolean
  private external fun nativeClearComposition(sessionId: Long)
  private external fun nativeConsumeCommit(sessionId: Long): String?
  private external fun nativeGetContext(sessionId: Long): NativeRimeContext?
  private external fun nativeSelectSchema(sessionId: Long, schemaId: String): Boolean
  private external fun nativeGetCurrentSchemaId(sessionId: Long): String
  private external fun nativeSetOption(sessionId: Long, option: String, value: Boolean)
  private external fun nativeGetOption(sessionId: Long, option: String): Boolean
}
