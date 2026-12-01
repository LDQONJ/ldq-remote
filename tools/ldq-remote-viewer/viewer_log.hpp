#pragma once

#include <windows.h>

#include <cstdarg>
#include <cstdio>
#include <mutex>
#include <string>

namespace ldq_viewer {

inline void logViewer(const char* fmt, ...) {
  static std::mutex logMu;
  static std::wstring logPath;
  static bool initialized = false;

  std::lock_guard<std::mutex> lk(logMu);
  if (!initialized) {
    initialized = true;
    wchar_t baseDir[MAX_PATH]{};
    DWORD n = GetEnvironmentVariableW(L"LOCALAPPDATA", baseDir, MAX_PATH);
    if (n > 0 && n < MAX_PATH - 32) {
      std::wstring dir = std::wstring(baseDir) + L"\\ldq-remote";
      CreateDirectoryW(dir.c_str(), nullptr);
      logPath = dir + L"\\ldq-remote-viewer.log";
    } else if (GetTempPathW(MAX_PATH, baseDir) > 0) {
      logPath = std::wstring(baseDir) + L"ldq-remote-viewer.log";
    }
    // Truncate on fresh launch so the diagnostic log never grows unboundedly.
    if (!logPath.empty()) {
      FILE* f = nullptr;
      if (_wfopen_s(&f, logPath.c_str(), L"wb") == 0 && f) {
        std::fclose(f);
      }
    }
  }
  if (logPath.empty() || !fmt) return;

  SYSTEMTIME st{};
  GetLocalTime(&st);

  char msg[768];
  va_list ap;
  va_start(ap, fmt);
  std::vsnprintf(msg, sizeof(msg), fmt, ap);
  va_end(ap);

  FILE* f = nullptr;
  if (_wfopen_s(&f, logPath.c_str(), L"ab") == 0 && f) {
    std::fprintf(f, "[%02u:%02u:%02u.%03u] %s\n",
                 st.wHour, st.wMinute, st.wSecond, st.wMilliseconds, msg);
    std::fclose(f);
  }
}

}  // namespace ldq_viewer
