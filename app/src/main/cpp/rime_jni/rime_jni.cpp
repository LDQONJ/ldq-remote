#include <jni.h>
#include <rime_api.h>

#include <cstdint>
#include <cstring>
#include <mutex>
#include <string>
#include <vector>

namespace {

std::mutex g_rime_mutex;
bool g_rime_setup_done = false;
bool g_rime_initialized = false;
std::string g_shared_dir;
std::string g_user_dir;
std::string g_prebuilt_dir;
std::string g_staging_dir;

std::string jstringToStd(JNIEnv* env, jstring js) {
  if (!js) return {};
  const char* chars = env->GetStringUTFChars(js, nullptr);
  if (!chars) return {};
  std::string out(chars);
  env->ReleaseStringUTFChars(js, chars);
  return out;
}

std::vector<jchar> utf8ToUtf16(const char* s) {
  std::vector<jchar> out;
  if (!s || !*s) return out;
  const unsigned char* p = reinterpret_cast<const unsigned char*>(s);
  while (*p) {
    uint32_t cp = 0;
    const unsigned char c = *p;
    if (c < 0x80) {
      cp = c;
      p += 1;
    } else if ((c & 0xE0) == 0xC0 && (p[1] & 0xC0) == 0x80) {
      cp = ((c & 0x1F) << 6) | (p[1] & 0x3F);
      p += 2;
    } else if ((c & 0xF0) == 0xE0 && (p[1] & 0xC0) == 0x80 && (p[2] & 0xC0) == 0x80) {
      cp = ((c & 0x0F) << 12) | ((p[1] & 0x3F) << 6) | (p[2] & 0x3F);
      p += 3;
    } else if ((c & 0xF8) == 0xF0 && (p[1] & 0xC0) == 0x80 && (p[2] & 0xC0) == 0x80 && (p[3] & 0xC0) == 0x80) {
      cp = ((c & 0x07) << 18) | ((p[1] & 0x3F) << 12) | ((p[2] & 0x3F) << 6) | (p[3] & 0x3F);
      p += 4;
    } else {
      cp = 0xFFFD;
      p += 1;
    }
    if (cp <= 0xFFFF) {
      out.push_back(static_cast<jchar>(cp));
    } else if (cp <= 0x10FFFF) {
      cp -= 0x10000;
      out.push_back(static_cast<jchar>(0xD800 | (cp >> 10)));
      out.push_back(static_cast<jchar>(0xDC00 | (cp & 0x3FF)));
    } else {
      out.push_back(static_cast<jchar>(0xFFFD));
    }
  }
  return out;
}

jstring stdToJstring(JNIEnv* env, const char* s) {
  if (!s || !*s) return env->NewStringUTF("");
  // Use NewString (UTF-16) instead of NewStringUTF so standard 4-byte UTF-8 (CJK Ext-B+, Emoji)
  // never violates JNI Modified UTF-8 rules.
  const std::vector<jchar> utf16 = utf8ToUtf16(s);
  return env->NewString(utf16.data(), static_cast<jsize>(utf16.size()));
}

void fillTraitsLocked(RimeTraits* traits) {
  RIME_STRUCT_INIT(RimeTraits, *traits);
  traits->shared_data_dir = g_shared_dir.c_str();
  traits->user_data_dir = g_user_dir.c_str();
  traits->prebuilt_data_dir = g_prebuilt_dir.c_str();
  traits->staging_dir = g_staging_dir.c_str();
  traits->distribution_name = "LDQ Rime";
  traits->distribution_code_name = "ldq-rime";
  traits->distribution_version = "1.0";
  traits->app_name = "rime.ldq-rdp";
  traits->min_log_level = 3; // FATAL only (logging compiled out)
}

jobject buildContextObject(JNIEnv* env, RimeApi* api, RimeSessionId sid) {
  jclass cls = env->FindClass("com/ldq/rdp/input/rime/NativeRimeContext");
  if (!cls) return nullptr;
  jmethodID ctor = env->GetMethodID(
      cls,
      "<init>",
      "(Ljava/lang/String;Ljava/lang/String;IIIIIIZ[Ljava/lang/String;[Ljava/lang/String;[Ljava/lang/String;)V");
  if (!ctor) return nullptr;

  RIME_STRUCT(RimeContext, ctx);
  if (!api->get_context(sid, &ctx)) {
    return nullptr;
  }

  const char* preedit = ctx.composition.preedit ? ctx.composition.preedit : "";
  const char* raw_input = api->get_input(sid);
  if (!raw_input) raw_input = "";

  const int num = ctx.menu.num_candidates > 0 ? ctx.menu.num_candidates : 0;
  jclass strCls = env->FindClass("java/lang/String");
  jobjectArray texts = env->NewObjectArray(num, strCls, nullptr);
  jobjectArray comments = env->NewObjectArray(num, strCls, nullptr);
  jobjectArray labels = env->NewObjectArray(num, strCls, nullptr);

  const bool hasLabels = RIME_PROVIDED(&ctx, select_labels) && ctx.select_labels != nullptr;
  const char* selectKeys = ctx.menu.select_keys;

  for (int i = 0; i < num; ++i) {
    const RimeCandidate& cand = ctx.menu.candidates[i];
    jstring jt = stdToJstring(env, cand.text ? cand.text : "");
    jstring jc = stdToJstring(env, cand.comment ? cand.comment : "");
    env->SetObjectArrayElement(texts, i, jt);
    env->SetObjectArrayElement(comments, i, jc);
    env->DeleteLocalRef(jt);
    env->DeleteLocalRef(jc);

    char labelBuf[16] = {0};
    if (hasLabels && ctx.select_labels[i] && ctx.select_labels[i][0] != '\0') {
      std::strncpy(labelBuf, ctx.select_labels[i], sizeof(labelBuf) - 1);
    } else if (selectKeys && i < static_cast<int>(std::strlen(selectKeys))) {
      labelBuf[0] = selectKeys[i];
      labelBuf[1] = '\0';
    } else {
      const int digit = (i + 1) % 10;
      labelBuf[0] = static_cast<char>('0' + digit);
      labelBuf[1] = '\0';
    }
    jstring jl = stdToJstring(env, labelBuf);
    env->SetObjectArrayElement(labels, i, jl);
    env->DeleteLocalRef(jl);
  }

  jstring jPreedit = stdToJstring(env, preedit);
  jstring jRaw = stdToJstring(env, raw_input);

  jobject obj = env->NewObject(
      cls,
      ctor,
      jPreedit,
      jRaw,
      ctx.composition.cursor_pos,
      ctx.composition.sel_start,
      ctx.composition.sel_end,
      ctx.menu.page_size,
      ctx.menu.page_no,
      ctx.menu.highlighted_candidate_index,
      ctx.menu.is_last_page ? JNI_TRUE : JNI_FALSE,
      texts,
      comments,
      labels);

  env->DeleteLocalRef(jPreedit);
  env->DeleteLocalRef(jRaw);
  env->DeleteLocalRef(texts);
  env->DeleteLocalRef(comments);
  env->DeleteLocalRef(labels);
  env->DeleteLocalRef(strCls);
  env->DeleteLocalRef(cls);

  api->free_context(&ctx);
  return obj;
}

} // namespace

extern "C" {

JNIEXPORT jstring JNICALL
Java_com_ldq_rdp_input_rime_NativeRimeBridge_nativeGetVersion(JNIEnv* env, jobject /*thiz*/) {
  RimeApi* api = rime_get_api();
  if (!api) return env->NewStringUTF("");
  const char* ver = api->get_version();
  return stdToJstring(env, ver ? ver : "");
}

JNIEXPORT jboolean JNICALL
Java_com_ldq_rdp_input_rime_NativeRimeBridge_nativeInitialize(
    JNIEnv* env,
    jobject /*thiz*/,
    jstring sharedDataDir,
    jstring userDataDir,
    jstring prebuiltDataDir,
    jstring stagingDir,
    jboolean fullCheck) {
  std::lock_guard<std::mutex> lock(g_rime_mutex);
  RimeApi* api = rime_get_api();
  if (!api) return JNI_FALSE;

  if (g_rime_initialized) {
    return JNI_TRUE;
  }

  g_shared_dir = jstringToStd(env, sharedDataDir);
  g_user_dir = jstringToStd(env, userDataDir);
  g_prebuilt_dir = jstringToStd(env, prebuiltDataDir);
  g_staging_dir = jstringToStd(env, stagingDir);
  if (g_shared_dir.empty() || g_user_dir.empty()) {
    return JNI_FALSE;
  }
  if (g_prebuilt_dir.empty()) g_prebuilt_dir = g_shared_dir + "/build";
  if (g_staging_dir.empty()) g_staging_dir = g_user_dir + "/build";

  RIME_STRUCT(RimeTraits, traits);
  fillTraitsLocked(&traits);

  if (!g_rime_setup_done) {
    api->setup(&traits);
    g_rime_setup_done = true;
  }

  api->initialize(&traits);
  // Precompiled .bin files live in prebuiltDataDir; only run maintenance when requested
  // (or when staging needs schema refresh).
  if (fullCheck == JNI_TRUE) {
    if (api->start_maintenance(True)) {
      api->join_maintenance_thread();
    }
  }
  g_rime_initialized = true;
  return JNI_TRUE;
}

JNIEXPORT void JNICALL
Java_com_ldq_rdp_input_rime_NativeRimeBridge_nativeFinalize(JNIEnv* /*env*/, jobject /*thiz*/) {
  std::lock_guard<std::mutex> lock(g_rime_mutex);
  if (!g_rime_initialized) return;
  RimeApi* api = rime_get_api();
  if (api) {
    api->cleanup_all_sessions();
    api->finalize();
  }
  g_rime_initialized = false;
}

JNIEXPORT jlong JNICALL
Java_com_ldq_rdp_input_rime_NativeRimeBridge_nativeCreateSession(JNIEnv* /*env*/, jobject /*thiz*/) {
  std::lock_guard<std::mutex> lock(g_rime_mutex);
  if (!g_rime_initialized) return 0L;
  RimeApi* api = rime_get_api();
  if (!api) return 0L;
  return static_cast<jlong>(api->create_session());
}

JNIEXPORT void JNICALL
Java_com_ldq_rdp_input_rime_NativeRimeBridge_nativeDestroySession(
    JNIEnv* /*env*/,
    jobject /*thiz*/,
    jlong sessionId) {
  std::lock_guard<std::mutex> lock(g_rime_mutex);
  if (!g_rime_initialized || sessionId == 0L) return;
  RimeApi* api = rime_get_api();
  if (!api) return;
  api->destroy_session(static_cast<RimeSessionId>(sessionId));
}

JNIEXPORT jboolean JNICALL
Java_com_ldq_rdp_input_rime_NativeRimeBridge_nativeProcessKey(
    JNIEnv* /*env*/,
    jobject /*thiz*/,
    jlong sessionId,
    jint keycode,
    jint mask) {
  std::lock_guard<std::mutex> lock(g_rime_mutex);
  if (!g_rime_initialized || sessionId == 0L) return JNI_FALSE;
  RimeApi* api = rime_get_api();
  if (!api) return JNI_FALSE;
  return api->process_key(static_cast<RimeSessionId>(sessionId), keycode, mask) ? JNI_TRUE : JNI_FALSE;
}

JNIEXPORT jboolean JNICALL
Java_com_ldq_rdp_input_rime_NativeRimeBridge_nativeSelectCandidateOnCurrentPage(
    JNIEnv* /*env*/,
    jobject /*thiz*/,
    jlong sessionId,
    jint index) {
  std::lock_guard<std::mutex> lock(g_rime_mutex);
  if (!g_rime_initialized || sessionId == 0L || index < 0) return JNI_FALSE;
  RimeApi* api = rime_get_api();
  if (!api) return JNI_FALSE;
  return api->select_candidate_on_current_page(
             static_cast<RimeSessionId>(sessionId),
             static_cast<size_t>(index))
      ? JNI_TRUE
      : JNI_FALSE;
}

JNIEXPORT jboolean JNICALL
Java_com_ldq_rdp_input_rime_NativeRimeBridge_nativeCommitComposition(
    JNIEnv* /*env*/,
    jobject /*thiz*/,
    jlong sessionId) {
  std::lock_guard<std::mutex> lock(g_rime_mutex);
  if (!g_rime_initialized || sessionId == 0L) return JNI_FALSE;
  RimeApi* api = rime_get_api();
  if (!api) return JNI_FALSE;
  return api->commit_composition(static_cast<RimeSessionId>(sessionId)) ? JNI_TRUE : JNI_FALSE;
}

JNIEXPORT void JNICALL
Java_com_ldq_rdp_input_rime_NativeRimeBridge_nativeClearComposition(
    JNIEnv* /*env*/,
    jobject /*thiz*/,
    jlong sessionId) {
  std::lock_guard<std::mutex> lock(g_rime_mutex);
  if (!g_rime_initialized || sessionId == 0L) return;
  RimeApi* api = rime_get_api();
  if (!api) return;
  api->clear_composition(static_cast<RimeSessionId>(sessionId));
}

JNIEXPORT jstring JNICALL
Java_com_ldq_rdp_input_rime_NativeRimeBridge_nativeConsumeCommit(
    JNIEnv* env,
    jobject /*thiz*/,
    jlong sessionId) {
  std::lock_guard<std::mutex> lock(g_rime_mutex);
  if (!g_rime_initialized || sessionId == 0L) return nullptr;
  RimeApi* api = rime_get_api();
  if (!api) return nullptr;
  RIME_STRUCT(RimeCommit, commit);
  if (!api->get_commit(static_cast<RimeSessionId>(sessionId), &commit)) {
    return nullptr;
  }
  jstring out = commit.text ? stdToJstring(env, commit.text) : nullptr;
  api->free_commit(&commit);
  return out;
}

JNIEXPORT jobject JNICALL
Java_com_ldq_rdp_input_rime_NativeRimeBridge_nativeGetContext(
    JNIEnv* env,
    jobject /*thiz*/,
    jlong sessionId) {
  std::lock_guard<std::mutex> lock(g_rime_mutex);
  if (!g_rime_initialized || sessionId == 0L) return nullptr;
  RimeApi* api = rime_get_api();
  if (!api) return nullptr;
  return buildContextObject(env, api, static_cast<RimeSessionId>(sessionId));
}

JNIEXPORT jboolean JNICALL
Java_com_ldq_rdp_input_rime_NativeRimeBridge_nativeSelectSchema(
    JNIEnv* env,
    jobject /*thiz*/,
    jlong sessionId,
    jstring schemaId) {
  std::lock_guard<std::mutex> lock(g_rime_mutex);
  if (!g_rime_initialized || sessionId == 0L) return JNI_FALSE;
  RimeApi* api = rime_get_api();
  if (!api) return JNI_FALSE;
  std::string sid = jstringToStd(env, schemaId);
  if (sid.empty()) return JNI_FALSE;
  return api->select_schema(static_cast<RimeSessionId>(sessionId), sid.c_str()) ? JNI_TRUE : JNI_FALSE;
}

JNIEXPORT jstring JNICALL
Java_com_ldq_rdp_input_rime_NativeRimeBridge_nativeGetCurrentSchemaId(
    JNIEnv* env,
    jobject /*thiz*/,
    jlong sessionId) {
  std::lock_guard<std::mutex> lock(g_rime_mutex);
  if (!g_rime_initialized || sessionId == 0L) return env->NewStringUTF("");
  RimeApi* api = rime_get_api();
  if (!api) return env->NewStringUTF("");
  char buf[128] = {0};
  if (!api->get_current_schema(static_cast<RimeSessionId>(sessionId), buf, sizeof(buf))) {
    return env->NewStringUTF("");
  }
  return env->NewStringUTF(buf);
}

JNIEXPORT void JNICALL
Java_com_ldq_rdp_input_rime_NativeRimeBridge_nativeSetOption(
    JNIEnv* env,
    jobject /*thiz*/,
    jlong sessionId,
    jstring option,
    jboolean value) {
  std::lock_guard<std::mutex> lock(g_rime_mutex);
  if (!g_rime_initialized || sessionId == 0L) return;
  RimeApi* api = rime_get_api();
  if (!api) return;
  std::string opt = jstringToStd(env, option);
  if (opt.empty()) return;
  api->set_option(static_cast<RimeSessionId>(sessionId), opt.c_str(), value == JNI_TRUE ? True : False);
}

JNIEXPORT jboolean JNICALL
Java_com_ldq_rdp_input_rime_NativeRimeBridge_nativeGetOption(
    JNIEnv* env,
    jobject /*thiz*/,
    jlong sessionId,
    jstring option) {
  std::lock_guard<std::mutex> lock(g_rime_mutex);
  if (!g_rime_initialized || sessionId == 0L) return JNI_FALSE;
  RimeApi* api = rime_get_api();
  if (!api) return JNI_FALSE;
  std::string opt = jstringToStd(env, option);
  if (opt.empty()) return JNI_FALSE;
  return api->get_option(static_cast<RimeSessionId>(sessionId), opt.c_str()) ? JNI_TRUE : JNI_FALSE;
}

} // extern "C"
