#pragma once

#include "../ldq-vdd-keeper/protocol.hpp"

#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#ifndef NOMINMAX
#define NOMINMAX
#endif
#include <windows.h>

#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <mutex>
#include <string>

namespace ldq {

struct KeeperStatus {
  int ver = 0;
  uint32_t pid = 0;
  uint32_t sid = 0;
  bool active = false;
  int index = -1;
  bool owner = false;
  bool privacy = false;
  bool curtain = false;
  bool extend = false;
  bool lock_on_disconnect = false;
  int64_t hold_ms = 0;
  uint32_t req_w = 0;
  uint32_t req_h = 0;
  uint32_t req_fps = 0;
};

class VddKeeperClient {
 public:
  VddKeeperClient() = default;
  ~VddKeeperClient() { disconnect(); }

  VddKeeperClient(const VddKeeperClient&) = delete;
  VddKeeperClient& operator=(const VddKeeperClient&) = delete;

  bool is_connected() const {
    std::lock_guard<std::mutex> lk(mu_);
    return pipe_ != INVALID_HANDLE_VALUE;
  }

  bool ensure_connected(bool allow_spawn = true) {
    std::lock_guard<std::mutex> lk(mu_);
    if (pipe_ != INVALID_HANDLE_VALUE) {
      return true;
    }
    const uint32_t sid = current_session_id();
    const std::wstring pipe_name = vdd_keeper::make_pipe_name(sid);
    HANDLE h = try_open_pipe(pipe_name, 150);
    if (h == INVALID_HANDLE_VALUE && allow_spawn) {
      if (spawn_keeper_next_to_self()) {
        const DWORD start = ::GetTickCount();
        while (::GetTickCount() - start < 2000) {
          h = try_open_pipe(pipe_name, 100);
          if (h != INVALID_HANDLE_VALUE) break;
          ::Sleep(25);
        }
      }
    }
    if (h == INVALID_HANDLE_VALUE) {
      return false;
    }
    pipe_ = h;
    return true;
  }

  void disconnect() {
    std::lock_guard<std::mutex> lk(mu_);
    if (pipe_ != INVALID_HANDLE_VALUE) {
      ::CloseHandle(pipe_);
      pipe_ = INVALID_HANDLE_VALUE;
    }
  }

  bool claim(KeeperStatus& out_status) {
    std::string reply;
    if (!transact("CLAIM", reply)) return false;
    return parse_status(reply, out_status);
  }

  bool status(KeeperStatus& out_status) {
    std::string reply;
    if (!transact("STATUS", reply)) return false;
    return parse_status(reply, out_status);
  }

  bool ensure_vdd(int& out_index, bool& out_reused) {
    std::string reply;
    if (!transact("ENSURE_VDD", reply)) return false;
    if (reply.rfind("OK ", 0) != 0) return false;
    uint32_t idx = 0, reused = 0;
    if (!parse_kv_uint(reply, "index", idx)) return false;
    (void)parse_kv_uint(reply, "reused", reused);
    out_index = static_cast<int>(idx);
    out_reused = (reused != 0);
    return true;
  }

  bool set_policy(bool privacy,
                  bool extend,
                  bool lock_on_disconnect,
                  uint32_t grace_ms,
                  uint32_t req_w,
                  uint32_t req_h,
                  uint32_t req_fps,
                  bool curtain = false) {
    char cmd[224]{};
    std::snprintf(cmd, sizeof(cmd),
                  "SET_POLICY privacy=%d curtain=%d extend=%d lock=%d grace_ms=%u w=%u h=%u fps=%u",
                  privacy ? 1 : 0, curtain ? 1 : 0, extend ? 1 : 0, lock_on_disconnect ? 1 : 0,
                  grace_ms, req_w, req_h, req_fps);
    std::string reply;
    return transact(cmd, reply) && reply.rfind("OK", 0) == 0;
  }

  bool hold(uint32_t ms) {
    char cmd[64]{};
    std::snprintf(cmd, sizeof(cmd), "HOLD ms=%u", ms);
    std::string reply;
    return transact(cmd, reply) && reply.rfind("OK", 0) == 0;
  }

  bool release() {
    std::string reply;
    return transact("RELEASE", reply) && reply.rfind("OK", 0) == 0;
  }

  bool lock_and_release(bool restore) {
    char cmd[64]{};
    std::snprintf(cmd, sizeof(cmd), "LOCK_AND_RELEASE restore=%d", restore ? 1 : 0);
    std::string reply;
    return transact(cmd, reply) && reply.rfind("OK", 0) == 0;
  }

 private:
  static uint32_t current_session_id() {
    DWORD sid = 0;
    ::ProcessIdToSessionId(::GetCurrentProcessId(), &sid);
    return static_cast<uint32_t>(sid);
  }

  static HANDLE try_open_pipe(const std::wstring& pipe_name, DWORD wait_ms) {
    if (!::WaitNamedPipeW(pipe_name.c_str(), wait_ms)) {
      DWORD err = ::GetLastError();
      if (err != ERROR_SEM_TIMEOUT && err != ERROR_PIPE_BUSY) {
        return INVALID_HANDLE_VALUE;
      }
    }
    return ::CreateFileW(pipe_name.c_str(), GENERIC_READ | GENERIC_WRITE, 0, nullptr, OPEN_EXISTING, 0, nullptr);
  }

  static bool spawn_keeper_next_to_self() {
    wchar_t self[MAX_PATH]{};
    DWORD n = ::GetModuleFileNameW(nullptr, self, MAX_PATH);
    if (n == 0 || n >= MAX_PATH) return false;
    std::wstring dir(self, n);
    size_t slash = dir.find_last_of(L"\\/");
    if (slash == std::wstring::npos) return false;
    dir.resize(slash);
    std::wstring exe = dir + L"\\ldq-vdd-keeper.exe";
    DWORD attr = ::GetFileAttributesW(exe.c_str());
    if (attr == INVALID_FILE_ATTRIBUTES || (attr & FILE_ATTRIBUTE_DIRECTORY)) {
      return false;
    }
    std::wstring cmd = L"\"" + exe + L"\"";
    STARTUPINFOW si{};
    si.cb = sizeof(si);
    PROCESS_INFORMATION pi{};
    DWORD flags = CREATE_NO_WINDOW | DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP | CREATE_BREAKAWAY_FROM_JOB;
    BOOL ok = ::CreateProcessW(exe.c_str(), cmd.data(), nullptr, nullptr, FALSE, flags, nullptr, dir.c_str(), &si, &pi);
    if (!ok) {
      // Fallback without CREATE_BREAKAWAY_FROM_JOB if job object forbids breakaway (service launches keeper directly anyway).
      flags = CREATE_NO_WINDOW | DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP;
      ok = ::CreateProcessW(exe.c_str(), cmd.data(), nullptr, nullptr, FALSE, flags, nullptr, dir.c_str(), &si, &pi);
    }
    if (!ok) return false;
    ::CloseHandle(pi.hThread);
    ::CloseHandle(pi.hProcess);
    return true;
  }

  static bool parse_kv_uint(const std::string& line, const char* key, uint32_t& out_val) {
    std::string needle = std::string(" ") + key + "=";
    size_t pos = line.find(needle);
    if (pos == std::string::npos) {
      if (line.rfind(std::string(key) + "=", 0) == 0) {
        pos = 0;
      } else {
        return false;
      }
    } else {
      pos += 1;
    }
    pos += std::strlen(key) + 1;
    char* end = nullptr;
    unsigned long v = std::strtoul(line.c_str() + pos, &end, 10);
    if (end == line.c_str() + pos) return false;
    out_val = static_cast<uint32_t>(v);
    return true;
  }

  static bool parse_kv_int(const std::string& line, const char* key, int64_t& out_val) {
    std::string needle = std::string(" ") + key + "=";
    size_t pos = line.find(needle);
    if (pos == std::string::npos) {
      if (line.rfind(std::string(key) + "=", 0) == 0) {
        pos = 0;
      } else {
        return false;
      }
    } else {
      pos += 1;
    }
    pos += std::strlen(key) + 1;
    char* end = nullptr;
    long long v = std::strtoll(line.c_str() + pos, &end, 10);
    if (end == line.c_str() + pos) return false;
    out_val = static_cast<int64_t>(v);
    return true;
  }

  static bool parse_status(const std::string& line, KeeperStatus& out) {
    if (line.rfind("OK ", 0) != 0) return false;
    out = KeeperStatus{};
    uint32_t u = 0;
    int64_t i = 0;
    if (parse_kv_uint(line, "ver", u)) out.ver = static_cast<int>(u);
    if (parse_kv_uint(line, "pid", u)) out.pid = u;
    if (parse_kv_uint(line, "sid", u)) out.sid = u;
    if (parse_kv_uint(line, "active", u)) out.active = (u != 0);
    if (parse_kv_int(line, "index", i)) out.index = static_cast<int>(i);
    if (parse_kv_uint(line, "owner", u)) out.owner = (u != 0);
    if (parse_kv_uint(line, "privacy", u)) out.privacy = (u != 0);
    if (parse_kv_uint(line, "curtain", u)) out.curtain = (u != 0);
    if (parse_kv_uint(line, "extend", u)) out.extend = (u != 0);
    if (parse_kv_uint(line, "lock", u)) out.lock_on_disconnect = (u != 0);
    if (parse_kv_int(line, "hold_ms", i)) out.hold_ms = i;
    if (parse_kv_uint(line, "req_w", u)) out.req_w = u;
    if (parse_kv_uint(line, "req_h", u)) out.req_h = u;
    if (parse_kv_uint(line, "req_fps", u)) out.req_fps = u;
    return out.ver == vdd_keeper::kProtocolVersion;
  }

  bool transact(const std::string& cmd, std::string& out_reply) {
    std::lock_guard<std::mutex> lk(mu_);
    if (pipe_ == INVALID_HANDLE_VALUE) return false;
    std::string req = cmd + "\n";
    size_t off = 0;
    while (off < req.size()) {
      DWORD w = 0;
      if (!::WriteFile(pipe_, req.data() + off, static_cast<DWORD>(req.size() - off), &w, nullptr) || w == 0) {
        ::CloseHandle(pipe_);
        pipe_ = INVALID_HANDLE_VALUE;
        return false;
      }
      off += w;
    }
    out_reply.clear();
    char ch = 0;
    while (out_reply.size() < 512) {
      DWORD r = 0;
      if (!::ReadFile(pipe_, &ch, 1, &r, nullptr) || r == 0) {
        ::CloseHandle(pipe_);
        pipe_ = INVALID_HANDLE_VALUE;
        return false;
      }
      if (ch == '\n') {
        if (!out_reply.empty() && out_reply.back() == '\r') out_reply.pop_back();
        return true;
      }
      out_reply.push_back(ch);
    }
    ::CloseHandle(pipe_);
    pipe_ = INVALID_HANDLE_VALUE;
    return false;
  }

  mutable std::mutex mu_;
  HANDLE pipe_ = INVALID_HANDLE_VALUE;
};

}  // namespace ldq
