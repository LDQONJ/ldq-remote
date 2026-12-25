#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#ifndef NOMINMAX
#define NOMINMAX
#endif

#include "protocol.hpp"
#include "privacy_curtain.hpp"
#include "../ldq-remote-streamer/third_party/parsec-vdd.h"

#include <windows.h>
#include <sddl.h>
#include <wtsapi32.h>

#include <algorithm>
#include <atomic>
#include <chrono>
#include <condition_variable>
#include <cstdarg>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <functional>
#include <mutex>
#include <sstream>
#include <string>
#include <thread>
#include <vector>

#pragma comment(lib, "advapi32.lib")
#pragma comment(lib, "user32.lib")
#pragma comment(lib, "gdi32.lib")
#pragma comment(lib, "ole32.lib")
#pragma comment(lib, "windowscodecs.lib")
#pragma comment(lib, "gdiplus.lib")
#pragma comment(lib, "setupapi.lib")
#pragma comment(lib, "cfgmgr32.lib")
#pragma comment(lib, "wtsapi32.lib")

namespace {

using Clock = std::chrono::steady_clock;

constexpr DWORD kVddOpenTimeoutMs = 3000;
constexpr size_t kMaxCommandLineLen = 512;
constexpr DWORD kMaxLogBytes = 1024 * 1024;

std::mutex g_log_mu;

std::wstring program_data_dir() {
  wchar_t prog_data[MAX_PATH]{};
  DWORD len = ::GetEnvironmentVariableW(L"ProgramData", prog_data, MAX_PATH);
  if (len > 0 && len < MAX_PATH - 32) {
    std::wstring dir = std::wstring(prog_data) + L"\\ldq-remote";
    ::CreateDirectoryW(dir.c_str(), nullptr);
    return dir;
  }
  wchar_t tmp[MAX_PATH]{};
  ::GetTempPathW(MAX_PATH, tmp);
  return std::wstring(tmp);
}

std::wstring backup_file_path() {
  wchar_t prog_data[MAX_PATH]{};
  DWORD len = ::GetEnvironmentVariableW(L"ProgramData", prog_data, MAX_PATH);
  if (len > 0 && len < MAX_PATH - 32) {
    std::wstring dir = std::wstring(prog_data) + L"\\ldq-remote";
    ::CreateDirectoryW(dir.c_str(), nullptr);
    return dir + L"\\display_backup.bin";
  }
  wchar_t tmp[MAX_PATH]{};
  ::GetTempPathW(MAX_PATH, tmp);
  return std::wstring(tmp) + L"ldq-display-backup.bin";
}

std::wstring log_file_path() {
  return program_data_dir() + L"\\vdd-keeper.log";
}

void logf(const char* fmt, ...) {
  char msg[1024]{};
  va_list ap;
  va_start(ap, fmt);
  std::vsnprintf(msg, sizeof(msg), fmt, ap);
  va_end(ap);

  SYSTEMTIME st{};
  ::GetLocalTime(&st);
  char line[1152]{};
  int n = std::snprintf(line, sizeof(line), "[%04u-%02u-%02u %02u:%02u:%02u.%03u] [vdd-keeper] %s\r\n",
                        st.wYear, st.wMonth, st.wDay, st.wHour, st.wMinute, st.wSecond, st.wMilliseconds, msg);
  if (n <= 0) return;

  std::lock_guard<std::mutex> lk(g_log_mu);
  std::wstring p = log_file_path();
  WIN32_FILE_ATTRIBUTE_DATA fad{};
  if (::GetFileAttributesExW(p.c_str(), GetFileExInfoStandard, &fad) && fad.nFileSizeLow > kMaxLogBytes) {
    std::wstring prev = p + L".prev";
    ::MoveFileExW(p.c_str(), prev.c_str(), MOVEFILE_REPLACE_EXISTING);
  }
  HANDLE hf = ::CreateFileW(p.c_str(), FILE_APPEND_DATA, FILE_SHARE_READ | FILE_SHARE_WRITE, nullptr,
                            OPEN_ALWAYS, FILE_ATTRIBUTE_NORMAL, nullptr);
  if (hf != INVALID_HANDLE_VALUE) {
    DWORD written = 0;
    ::WriteFile(hf, line, static_cast<DWORD>(n), &written, nullptr);
    ::CloseHandle(hf);
  }
}

bool is_default_desktop_active() {
  HDESK desk = ::OpenInputDesktop(DF_ALLOWOTHERACCOUNTHOOK, FALSE, MAXIMUM_ALLOWED);
  if (!desk) {
    desk = ::OpenInputDesktop(0, FALSE, GENERIC_READ);
  }
  if (!desk) {
    return false;
  }
  wchar_t name[128]{};
  DWORD needed = 0;
  BOOL ok = ::GetUserObjectInformationW(desk, UOI_NAME, name, sizeof(name), &needed);
  ::CloseDesktop(desk);
  return ok && _wcsicmp(name, L"Default") == 0;
}

void sync_to_active_desktop() {
  HDESK desk = ::OpenInputDesktop(DF_ALLOWOTHERACCOUNTHOOK, FALSE, MAXIMUM_ALLOWED);
  if (!desk) {
    desk = ::OpenInputDesktop(0, FALSE, GENERIC_ALL);
  }
  if (!desk) return;
  ::SetThreadDesktop(desk);
  ::CloseDesktop(desk);
}

void wake_physical_displays() {
  ::SetThreadExecutionState(ES_CONTINUOUS | ES_DISPLAY_REQUIRED | ES_SYSTEM_REQUIRED);
  DWORD_PTR res = 0;
  ::SendMessageTimeoutW(HWND_BROADCAST, WM_SYSCOMMAND, SC_MONITORPOWER, -1, SMTO_ABORTIFHUNG, 500, &res);
  INPUT inp{};
  inp.type = INPUT_MOUSE;
  inp.mi.dwFlags = MOUSEEVENTF_MOVE;
  ::SendInput(1, &inp, sizeof(inp));
}

bool read_backup_file(std::vector<DISPLAYCONFIG_PATH_INFO>& paths,
                      std::vector<DISPLAYCONFIG_MODE_INFO>& modes) {
  std::wstring path = backup_file_path();
  HANDLE hf = ::CreateFileW(path.c_str(), GENERIC_READ, FILE_SHARE_READ, nullptr, OPEN_EXISTING,
                            FILE_ATTRIBUTE_NORMAL, nullptr);
  if (hf == INVALID_HANDLE_VALUE) return false;

  struct Header {
    uint32_t magic;
    uint32_t version;
    uint32_t num_paths;
    uint32_t num_modes;
  } hdr{};
  DWORD read_bytes = 0;
  if (!::ReadFile(hf, &hdr, sizeof(hdr), &read_bytes, nullptr) ||
      read_bytes != sizeof(hdr) ||
      hdr.magic != ldq::vdd_keeper::kBackupMagic ||
      hdr.version != ldq::vdd_keeper::kBackupVersion ||
      hdr.num_paths == 0 || hdr.num_paths > 64 ||
      hdr.num_modes == 0 || hdr.num_modes > 256) {
    ::CloseHandle(hf);
    ::DeleteFileW(path.c_str());
    return false;
  }
  paths.resize(hdr.num_paths);
  modes.resize(hdr.num_modes);
  DWORD pbytes = hdr.num_paths * static_cast<DWORD>(sizeof(DISPLAYCONFIG_PATH_INFO));
  DWORD mbytes = hdr.num_modes * static_cast<DWORD>(sizeof(DISPLAYCONFIG_MODE_INFO));
  BOOL ok = ::ReadFile(hf, paths.data(), pbytes, &read_bytes, nullptr) && read_bytes == pbytes &&
            ::ReadFile(hf, modes.data(), mbytes, &read_bytes, nullptr) && read_bytes == mbytes;
  ::CloseHandle(hf);
  if (!ok) {
    ::DeleteFileW(path.c_str());
    return false;
  }
  return true;
}

bool query_active_non_parsec_count(size_t& out_phys) {
  out_phys = 0;
  UINT32 num_paths = 0, num_modes = 0;
  if (::GetDisplayConfigBufferSizes(QDC_ONLY_ACTIVE_PATHS, &num_paths, &num_modes) != ERROR_SUCCESS) {
    return false;
  }
  std::vector<DISPLAYCONFIG_PATH_INFO> paths(num_paths);
  std::vector<DISPLAYCONFIG_MODE_INFO> modes(num_modes);
  if (::QueryDisplayConfig(QDC_ONLY_ACTIVE_PATHS, &num_paths, paths.data(), &num_modes, modes.data(), nullptr) !=
      ERROR_SUCCESS) {
    return false;
  }
  for (UINT32 i = 0; i < num_paths; ++i) {
    DISPLAYCONFIG_TARGET_DEVICE_NAME tname{};
    tname.header.type = DISPLAYCONFIG_DEVICE_INFO_GET_TARGET_NAME;
    tname.header.size = sizeof(tname);
    tname.header.adapterId = paths[i].targetInfo.adapterId;
    tname.header.id = paths[i].targetInfo.id;
    bool is_parsec = false;
    if (::DisplayConfigGetDeviceInfo(&tname.header) == ERROR_SUCCESS) {
      std::wstring friendly = tname.monitorFriendlyDeviceName;
      if (friendly.find(L"Parsec") != std::wstring::npos || friendly.find(L"PSCCDD") != std::wstring::npos) {
        is_parsec = true;
      }
    }
    if (!is_parsec) ++out_phys;
  }
  return true;
}

bool restore_backup_if_present() {
  std::vector<DISPLAYCONFIG_PATH_INFO> paths;
  std::vector<DISPLAYCONFIG_MODE_INFO> modes;
  if (!read_backup_file(paths, modes)) {
    return false;
  }
  logf("restoring physical display topology from display_backup.bin (paths=%zu modes=%zu)",
       paths.size(), modes.size());
  wake_physical_displays();
  sync_to_active_desktop();

  bool ok = false;
  for (int pass = 0; pass < 3; ++pass) {
    LONG rc = ERROR_GEN_FAILURE;
    if (pass == 0 || pass == 1) {
      std::vector<DISPLAYCONFIG_PATH_INFO> pcopy = paths;
      std::vector<DISPLAYCONFIG_MODE_INFO> mcopy = modes;
      UINT32 flags = SDC_APPLY | SDC_USE_SUPPLIED_DISPLAY_CONFIG | SDC_ALLOW_CHANGES;
      if (pass >= 1) flags |= SDC_FORCE_MODE_ENUMERATION;
      rc = ::SetDisplayConfig(static_cast<UINT32>(pcopy.size()), pcopy.data(),
                              static_cast<UINT32>(mcopy.size()), mcopy.data(), flags);
    } else {
      rc = ::SetDisplayConfig(0, nullptr, 0, nullptr,
                              SDC_APPLY | SDC_TOPOLOGY_EXTEND | SDC_ALLOW_PATH_ORDER_CHANGES |
                                  SDC_FORCE_MODE_ENUMERATION);
    }
    if (rc == ERROR_SUCCESS) {
      ok = true;
      std::this_thread::sleep_for(std::chrono::milliseconds(150));
      size_t phys = 0;
      if (query_active_non_parsec_count(phys) && phys > 0) {
        logf("restore topology ok on pass=%d (active_phys=%zu)", pass, phys);
        break;
      }
    } else {
      logf("restore topology pass=%d rc=%ld", pass, rc);
    }
    std::this_thread::sleep_for(std::chrono::milliseconds(200));
  }
  ::DeleteFileW(backup_file_path().c_str());
  return ok;
}

void lock_workstation_and_wait() {
  if (!is_default_desktop_active()) {
    logf("desktop already locked/non-Default, skipping LockWorkStation");
    return;
  }
  const BOOL locked = ::LockWorkStation();
  logf("LockWorkStation() -> %d (err=%lu)", locked ? 1 : 0, static_cast<unsigned long>(::GetLastError()));
  if (!locked) return;
  const auto min_wait = Clock::now() + std::chrono::milliseconds(150);
  const auto max_wait = Clock::now() + std::chrono::milliseconds(900);
  while (Clock::now() < max_wait) {
    if (!is_default_desktop_active() && Clock::now() >= min_wait) {
      logf("desktop switched away from Default (locked)");
      return;
    }
    std::this_thread::sleep_for(std::chrono::milliseconds(30));
  }
}

std::string query_current_user_sid_string() {
  HANDLE tok = nullptr;
  if (!::OpenProcessToken(::GetCurrentProcess(), TOKEN_QUERY, &tok)) {
    return {};
  }
  DWORD req = 0;
  ::GetTokenInformation(tok, TokenUser, nullptr, 0, &req);
  if (req == 0) {
    ::CloseHandle(tok);
    return {};
  }
  std::vector<uint8_t> buf(req);
  std::string out;
  if (::GetTokenInformation(tok, TokenUser, buf.data(), req, &req)) {
    TOKEN_USER* tu = reinterpret_cast<TOKEN_USER*>(buf.data());
    LPSTR s = nullptr;
    if (::ConvertSidToStringSidA(tu->User.Sid, &s) && s) {
      out = s;
      ::LocalFree(s);
    }
  }
  ::CloseHandle(tok);
  return out;
}

bool create_pipe_security_attributes(SECURITY_ATTRIBUTES& sa, PSECURITY_DESCRIPTOR& out_sd) {
  out_sd = nullptr;
  std::string sddl = "D:(A;;GA;;;SY)(A;;GA;;;BA)";
  std::string user_sid = query_current_user_sid_string();
  if (!user_sid.empty() && user_sid != "S-1-5-18" && user_sid != "S-1-5-32-544") {
    sddl += "(A;;GA;;;" + user_sid + ")";
  }
  if (!::ConvertStringSecurityDescriptorToSecurityDescriptorA(sddl.c_str(), SDDL_REVISION_1, &out_sd, nullptr)) {
    return false;
  }
  sa.nLength = sizeof(sa);
  sa.lpSecurityDescriptor = out_sd;
  sa.bInheritHandle = FALSE;
  return true;
}

uint32_t current_session_id() {
  DWORD sid = 0;
  ::ProcessIdToSessionId(::GetCurrentProcessId(), &sid);
  return static_cast<uint32_t>(sid);
}

bool parse_kv_uint(const std::string& line, const char* key, uint32_t& out_val) {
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

struct SessionPolicy {
  bool privacy = false;
  bool curtain = false;
  bool extend = false;
  bool lock_on_disconnect = false;
  uint32_t grace_ms = ldq::vdd_keeper::kDefaultGraceMs;
  uint32_t req_w = 0;
  uint32_t req_h = 0;
  uint32_t req_fps = 0;
};

class KeeperCore {
 public:
  KeeperCore() = default;
  ~KeeperCore() { shutdown_and_release(false); }

  bool stop_requested() const { return stop_.load(); }
  uint32_t session_id() const { return session_id_; }
  void set_session_id(uint32_t sid) { session_id_ = sid; }
  void set_wake_accept(std::function<void()> fn) { wake_accept_ = std::move(fn); }

  void request_stop() {
    {
      std::lock_guard<std::mutex> lk(mu_);
      stop_.store(true);
    }
    cv_.notify_all();
  }

  void start_watchdog() {
    curtain_.start();
    watchdog_thread_ = std::thread([this]() { watchdog_loop(); });
  }

  void stop_watchdog() {
    request_stop();
    if (watchdog_thread_.joinable()) {
      watchdog_thread_.join();
    }
    curtain_.stop();
  }

  void reload_privacy_curtain() {
    curtain_.reload_config();
  }

  uint64_t claim_owner() {
    std::lock_guard<std::mutex> lk(mu_);
    const uint64_t id = next_conn_id_++;
    owner_conn_id_ = id;
    owner_connected_ = true;
    has_grace_deadline_ = false;
    has_hold_until_ = false;
    last_activity_ = Clock::now();
    logf("owner claimed conn=%llu (active=%d index=%d)", static_cast<unsigned long long>(id),
         vdd_index_ >= 0 ? 1 : 0, vdd_index_);
    cv_.notify_all();
    return id;
  }

  void on_owner_disconnected(uint64_t conn_id) {
    std::lock_guard<std::mutex> lk(mu_);
    if (!owner_connected_ || owner_conn_id_ != conn_id) {
      return;
    }
    owner_connected_ = false;
    owner_conn_id_ = 0;
    last_activity_ = Clock::now();
    const bool need_hold = (vdd_index_ >= 0) || (policy_.lock_on_disconnect && !policy_.extend);
    if (need_hold) {
      const auto now = Clock::now();
      auto deadline = now + std::chrono::milliseconds(policy_.grace_ms);
      if (has_hold_until_ && hold_until_ > deadline) {
        deadline = hold_until_;
      }
      grace_deadline_ = deadline;
      has_grace_deadline_ = true;
      const auto wait_ms = std::chrono::duration_cast<std::chrono::milliseconds>(deadline - now).count();
      logf("owner conn=%llu disconnected; entering grace hold %lldms (index=%d privacy=%d extend=%d lock=%d)",
           static_cast<unsigned long long>(conn_id), static_cast<long long>(wait_ms),
           vdd_index_, policy_.privacy ? 1 : 0, policy_.extend ? 1 : 0, policy_.lock_on_disconnect ? 1 : 0);
    } else {
      has_grace_deadline_ = false;
      logf("owner conn=%llu disconnected (idle, no virtual display)", static_cast<unsigned long long>(conn_id));
    }
    cv_.notify_all();
  }

  std::string format_status() {
    std::lock_guard<std::mutex> lk(mu_);
    int64_t hold_left = 0;
    const auto now = Clock::now();
    if (has_hold_until_ && hold_until_ > now) {
      hold_left = std::chrono::duration_cast<std::chrono::milliseconds>(hold_until_ - now).count();
    } else if (has_grace_deadline_ && grace_deadline_ > now) {
      hold_left = std::chrono::duration_cast<std::chrono::milliseconds>(grace_deadline_ - now).count();
    }
    char buf[288]{};
    std::snprintf(buf, sizeof(buf),
                  "OK ver=%d pid=%lu sid=%u active=%d index=%d owner=%d privacy=%d curtain=%d extend=%d lock=%d hold_ms=%lld req_w=%u req_h=%u req_fps=%u\n",
                  ldq::vdd_keeper::kProtocolVersion,
                  static_cast<unsigned long>(::GetCurrentProcessId()),
                  static_cast<unsigned>(session_id_),
                  vdd_index_ >= 0 ? 1 : 0,
                  vdd_index_,
                  owner_connected_ ? 1 : 0,
                  policy_.privacy ? 1 : 0,
                  curtain_.is_showing() ? 1 : 0,
                  policy_.extend ? 1 : 0,
                  policy_.lock_on_disconnect ? 1 : 0,
                  static_cast<long long>(hold_left),
                  policy_.req_w,
                  policy_.req_h,
                  policy_.req_fps);
    return buf;
  }

  std::string cmd_ensure_vdd() {
    std::lock_guard<std::mutex> lk(op_mu_);
    {
      std::lock_guard<std::mutex> slk(mu_);
      last_activity_ = Clock::now();
      if (vdd_index_ >= 0 && vdd_handle_ && vdd_handle_ != INVALID_HANDLE_VALUE) {
        char buf[96]{};
        std::snprintf(buf, sizeof(buf), "OK index=%d reused=1\n", vdd_index_);
        logf("ENSURE_VDD reused existing virtual display index=%d", vdd_index_);
        return buf;
      }
    }
    if (!open_vdd_locked()) {
      return "ERR code=open_failed\n";
    }
    int idx = -1;
    DWORD last_err = 0;
    for (int attempt = 0; attempt < 3; ++attempt) {
      if (attempt > 0) {
        std::this_thread::sleep_for(std::chrono::milliseconds(450));
        std::lock_guard<std::mutex> ilk(ioctl_mu_);
        if (vdd_handle_ && vdd_handle_ != INVALID_HANDLE_VALUE) {
          parsec_vdd::VddUpdate(vdd_handle_);
        }
      }
      {
        std::lock_guard<std::mutex> ilk(ioctl_mu_);
        ::SetLastError(0);
        idx = parsec_vdd::VddAddDisplay(vdd_handle_);
        last_err = ::GetLastError();
      }
      if (idx >= 0) break;
      logf("VddAddDisplay attempt=%d/3 failed err=%lu", attempt + 1, static_cast<unsigned long>(last_err));
    }
    if (idx < 0) {
      close_vdd_locked();
      char buf[96]{};
      std::snprintf(buf, sizeof(buf), "ERR code=add_failed err=%lu\n", static_cast<unsigned long>(last_err));
      return buf;
    }
    {
      std::lock_guard<std::mutex> slk(mu_);
      vdd_index_ = idx;
      last_activity_ = Clock::now();
    }
    logf("ENSURE_VDD added new virtual display index=%d", idx);
    char buf[96]{};
    std::snprintf(buf, sizeof(buf), "OK index=%d reused=0\n", idx);
    return buf;
  }

  std::string cmd_set_policy(const std::string& line) {
    bool want_curtain = false;
    {
      std::lock_guard<std::mutex> lk(mu_);
      uint32_t v = 0;
      if (parse_kv_uint(line, "privacy", v)) policy_.privacy = (v != 0);
      if (parse_kv_uint(line, "curtain", v)) policy_.curtain = (v != 0);
      if (parse_kv_uint(line, "extend", v)) policy_.extend = (v != 0);
      if (parse_kv_uint(line, "lock", v)) policy_.lock_on_disconnect = (v != 0);
      if (parse_kv_uint(line, "grace_ms", v)) policy_.grace_ms = std::min<uint32_t>(v, ldq::vdd_keeper::kMaxHoldMs);
      if (parse_kv_uint(line, "w", v)) policy_.req_w = v;
      if (parse_kv_uint(line, "h", v)) policy_.req_h = v;
      if (parse_kv_uint(line, "fps", v)) policy_.req_fps = v;
      want_curtain = policy_.privacy && policy_.curtain && !policy_.extend && (vdd_index_ >= 0);
      last_activity_ = Clock::now();
    }
    curtain_.set_enabled(want_curtain);
    logf("SET_POLICY curtain_enabled=%d", want_curtain ? 1 : 0);
    return "OK\n";
  }

  std::string cmd_hold(uint32_t ms) {
    ms = std::clamp<uint32_t>(ms, 1000, ldq::vdd_keeper::kMaxHoldMs);
    std::lock_guard<std::mutex> lk(mu_);
    const auto now = Clock::now();
    const auto target = now + std::chrono::milliseconds(ms);
    if (!has_hold_until_ || target > hold_until_) {
      hold_until_ = target;
      has_hold_until_ = true;
    }
    if (!owner_connected_ && has_grace_deadline_ && hold_until_ > grace_deadline_) {
      grace_deadline_ = hold_until_;
    }
    last_activity_ = now;
    const auto left = std::chrono::duration_cast<std::chrono::milliseconds>(hold_until_ - now).count();
    logf("HOLD requested=%ums -> hold_ms=%lld (active=%d owner=%d)",
         static_cast<unsigned>(ms), static_cast<long long>(left),
         vdd_index_ >= 0 ? 1 : 0, owner_connected_ ? 1 : 0);
    cv_.notify_all();
    char buf[96]{};
    std::snprintf(buf, sizeof(buf), "OK hold_ms=%lld\n", static_cast<long long>(left));
    return buf;
  }

  std::string cmd_release(bool restore_if_backup) {
    std::lock_guard<std::mutex> lk(op_mu_);
    release_vdd_locked(restore_if_backup, false);
    return "OK\n";
  }

  std::string cmd_lock_and_release(bool restore_if_backup) {
    std::lock_guard<std::mutex> lk(op_mu_);
    lock_workstation_and_wait();
    release_vdd_locked(restore_if_backup, false);
    return "OK\n";
  }

  void shutdown_and_release(bool restore_if_backup) {
    std::lock_guard<std::mutex> lk(op_mu_);
    release_vdd_locked(restore_if_backup, false);
  }

  bool can_control_session(uint64_t conn_id) {
    std::lock_guard<std::mutex> lk(mu_);
    return !owner_connected_ || owner_conn_id_ == conn_id;
  }

 private:
  bool open_vdd_locked() {
    if (vdd_handle_ && vdd_handle_ != INVALID_HANDLE_VALUE) {
      return true;
    }
    HANDLE h = parsec_vdd::OpenDeviceHandleWithTimeout(&parsec_vdd::VDD_ADAPTER_GUID, kVddOpenTimeoutMs);
    if (!h || h == INVALID_HANDLE_VALUE) {
      logf("OpenDeviceHandleWithTimeout failed err=%lu", static_cast<unsigned long>(::GetLastError()));
      return false;
    }
    vdd_handle_ = h;
    {
      std::lock_guard<std::mutex> ilk(ioctl_mu_);
      parsec_vdd::VddUpdate(vdd_handle_);
    }
    keepalive_stop_.store(false);
    keepalive_thread_ = std::thread([this]() {
      std::unique_lock<std::mutex> klk(keepalive_mu_);
      while (!keepalive_cv_.wait_for(klk, std::chrono::milliseconds(40),
                                       [this]() { return keepalive_stop_.load(); })) {
        klk.unlock();
        {
          std::lock_guard<std::mutex> ilk(ioctl_mu_);
          if (vdd_handle_ && vdd_handle_ != INVALID_HANDLE_VALUE) {
            parsec_vdd::VddUpdate(vdd_handle_);
          }
        }
        klk.lock();
      }
    });
    logf("opened ParsecVDA device handle and started 40ms VddUpdate loop");
    return true;
  }

  void close_vdd_locked() {
    {
      std::lock_guard<std::mutex> klk(keepalive_mu_);
      keepalive_stop_.store(true);
    }
    keepalive_cv_.notify_all();
    if (keepalive_thread_.joinable()) {
      keepalive_thread_.join();
    }
    std::lock_guard<std::mutex> ilk(ioctl_mu_);
    if (vdd_handle_ && vdd_handle_ != INVALID_HANDLE_VALUE) {
      parsec_vdd::CloseDeviceHandle(vdd_handle_);
      vdd_handle_ = nullptr;
      logf("closed ParsecVDA device handle");
    }
  }

  void release_vdd_locked(bool restore_if_backup, bool from_watchdog_lock) {
    int idx = -1;
    bool do_lock = false;
    {
      std::lock_guard<std::mutex> slk(mu_);
      idx = vdd_index_;
      do_lock = from_watchdog_lock && policy_.lock_on_disconnect && !policy_.extend;
      policy_ = SessionPolicy{};
      has_grace_deadline_ = false;
      has_hold_until_ = false;
      last_activity_ = Clock::now();
    }
    if (do_lock) {
      lock_workstation_and_wait();
    }
    // Hide privacy curtain only after workstation lock (when requested) so the desktop never flashes uncovered.
    curtain_.set_enabled(false);
    if (restore_if_backup) {
      (void)restore_backup_if_present();
    }
    if (idx >= 0) {
      if (restore_if_backup) {
        std::this_thread::sleep_for(std::chrono::milliseconds(200));
      }
      {
        std::lock_guard<std::mutex> ilk(ioctl_mu_);
        if (vdd_handle_ && vdd_handle_ != INVALID_HANDLE_VALUE) {
          parsec_vdd::VddRemoveDisplay(vdd_handle_, idx);
        }
      }
      logf("removed virtual display index=%d", idx);
      {
        std::lock_guard<std::mutex> slk(mu_);
        vdd_index_ = -1;
      }
    }
    close_vdd_locked();
  }

  void watchdog_loop() {
    while (true) {
      bool should_expire = false;
      bool should_idle_exit = false;
      {
        std::unique_lock<std::mutex> lk(mu_);
        if (stop_.load()) {
          break;
        }
        const auto now = Clock::now();
        if (!owner_connected_ && has_grace_deadline_) {
          if (now >= grace_deadline_) {
            should_expire = true;
          } else {
            cv_.wait_until(lk, grace_deadline_);
            continue;
          }
        } else if (!owner_connected_ && vdd_index_ < 0) {
          const auto idle_deadline = last_activity_ + std::chrono::milliseconds(ldq::vdd_keeper::kIdleExitMs);
          if (now >= idle_deadline) {
            should_idle_exit = true;
          } else {
            cv_.wait_until(lk, idle_deadline);
            continue;
          }
        } else {
          cv_.wait_for(lk, std::chrono::milliseconds(500));
          continue;
        }
      }
      if (should_expire) {
        std::lock_guard<std::mutex> olk(op_mu_);
        // Re-check under mu_ in case a new streamer claimed just before op_mu_ was acquired.
        bool still_expired = false;
        {
          std::lock_guard<std::mutex> slk(mu_);
          still_expired = !owner_connected_ && has_grace_deadline_ && Clock::now() >= grace_deadline_;
        }
        if (still_expired) {
          logf("grace deadline expired; enforcing disconnect policy and releasing virtual display");
          release_vdd_locked(true, true);
        }
      } else if (should_idle_exit) {
        bool do_wake = false;
        {
          std::lock_guard<std::mutex> slk(mu_);
          if (!owner_connected_ && vdd_index_ < 0 && !has_grace_deadline_ &&
              Clock::now() >= last_activity_ + std::chrono::milliseconds(ldq::vdd_keeper::kIdleExitMs)) {
            logf("idle timeout reached (%ums), exiting cleanly", static_cast<unsigned>(ldq::vdd_keeper::kIdleExitMs));
            stop_.store(true);
            do_wake = true;
          }
        }
        if (do_wake) {
          if (wake_accept_) {
            wake_accept_();
          }
          break;
        }
      }
    }
  }

  uint32_t session_id_ = 0;
  std::atomic<bool> stop_{false};
  std::function<void()> wake_accept_;

  std::mutex op_mu_;
  std::mutex ioctl_mu_;
  std::mutex keepalive_mu_;
  std::condition_variable keepalive_cv_;
  std::atomic<bool> keepalive_stop_{false};
  std::thread keepalive_thread_;
  HANDLE vdd_handle_ = nullptr;

  std::mutex mu_;
  std::condition_variable cv_;
  int vdd_index_ = -1;
  uint64_t next_conn_id_ = 1;
  uint64_t owner_conn_id_ = 0;
  bool owner_connected_ = false;
  bool has_grace_deadline_ = false;
  Clock::time_point grace_deadline_{};
  bool has_hold_until_ = false;
  Clock::time_point hold_until_{};
  Clock::time_point last_activity_ = Clock::now();
  SessionPolicy policy_{};
  ldq::vdd_keeper::PrivacyCurtainHost curtain_{};
  std::thread watchdog_thread_;
};

bool write_all(HANDLE pipe, const std::string& data) {
  size_t off = 0;
  while (off < data.size()) {
    DWORD written = 0;
    if (!::WriteFile(pipe, data.data() + off, static_cast<DWORD>(data.size() - off), &written, nullptr) ||
        written == 0) {
      return false;
    }
    off += written;
  }
  return true;
}

bool read_line(HANDLE pipe, std::string& out_line) {
  out_line.clear();
  char ch = 0;
  while (out_line.size() < kMaxCommandLineLen) {
    DWORD read = 0;
    if (!::ReadFile(pipe, &ch, 1, &read, nullptr) || read == 0) {
      return false;
    }
    if (ch == '\n') {
      if (!out_line.empty() && out_line.back() == '\r') out_line.pop_back();
      return true;
    }
    out_line.push_back(ch);
  }
  return false;
}

void handle_pipe_client(HANDLE pipe, KeeperCore* core, std::function<void()> wake_accept) {
  uint64_t claimed_id = 0;
  std::string line;
  while (read_line(pipe, line)) {
    std::string reply = "ERR code=unknown_cmd\n";
    if (line == "PING" || line == "STATUS") {
      reply = core->format_status();
    } else if (line == "CLAIM") {
      if (claimed_id == 0) {
        claimed_id = core->claim_owner();
      }
      reply = core->format_status();
    } else if (line == "ENSURE_VDD") {
      if (claimed_id != 0 || core->can_control_session(0)) {
        if (claimed_id == 0) claimed_id = core->claim_owner();
        reply = core->cmd_ensure_vdd();
      } else {
        reply = "ERR code=busy\n";
      }
    } else if (line.rfind("SET_POLICY", 0) == 0) {
      if (claimed_id != 0 && core->can_control_session(claimed_id)) {
        reply = core->cmd_set_policy(line);
      } else {
        reply = "ERR code=not_owner\n";
      }
    } else if (line.rfind("HOLD", 0) == 0) {
      uint32_t ms = ldq::vdd_keeper::kUpdateHoldMs;
      (void)parse_kv_uint(line, "ms", ms);
      reply = core->cmd_hold(ms);
    } else if (line == "RELOAD_PRIVACY") {
      core->reload_privacy_curtain();
      reply = "OK\n";
    } else if (line == "RELEASE") {
      if (claimed_id != 0 || core->can_control_session(0)) {
        reply = core->cmd_release(false);
      } else {
        reply = "ERR code=not_owner\n";
      }
    } else if (line.rfind("LOCK_AND_RELEASE", 0) == 0) {
      if (claimed_id != 0 || core->can_control_session(0)) {
        uint32_t restore = 1;
        (void)parse_kv_uint(line, "restore", restore);
        reply = core->cmd_lock_and_release(restore != 0);
      } else {
        reply = "ERR code=not_owner\n";
      }
    } else if (line == "SHUTDOWN") {
      reply = "OK\n";
      (void)write_all(pipe, reply);
      core->shutdown_and_release(true);
      core->request_stop();
      wake_accept();
      break;
    }
    if (!write_all(pipe, reply)) {
      break;
    }
  }
  if (claimed_id != 0) {
    core->on_owner_disconnected(claimed_id);
  }
  ::DisconnectNamedPipe(pipe);
  ::CloseHandle(pipe);
}

int send_one_shot_cmd(const std::wstring& pipe_name, const std::string& cmd, std::string& out_reply) {
  if (!::WaitNamedPipeW(pipe_name.c_str(), 1500)) {
    return 2;
  }
  HANDLE h = ::CreateFileW(pipe_name.c_str(), GENERIC_READ | GENERIC_WRITE, 0, nullptr, OPEN_EXISTING, 0, nullptr);
  if (h == INVALID_HANDLE_VALUE) {
    return 3;
  }
  bool ok = write_all(h, cmd + "\n") && read_line(h, out_reply);
  ::CloseHandle(h);
  return ok ? 0 : 4;
}

}  // namespace

int WINAPI wWinMain(HINSTANCE, HINSTANCE, PWSTR cmd_line, int) {
  if (HMODULE u32 = ::GetModuleHandleW(L"user32.dll")) {
    using FnSetDpiCtx = BOOL(WINAPI*)(DPI_AWARENESS_CONTEXT);
    auto fn = reinterpret_cast<FnSetDpiCtx>(::GetProcAddress(u32, "SetProcessDpiAwarenessContext"));
    if (fn) {
      fn(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2);
    }
  }
  const uint32_t sid = current_session_id();
  const std::wstring pipe_name = ldq::vdd_keeper::make_pipe_name(sid);

  std::wstring args = cmd_line ? cmd_line : L"";
  if (args.find(L"--shutdown") != std::wstring::npos) {
    std::string reply;
    return send_one_shot_cmd(pipe_name, "SHUTDOWN", reply);
  }
  if (args.find(L"--status") != std::wstring::npos) {
    std::string reply;
    int rc = send_one_shot_cmd(pipe_name, "STATUS", reply);
    if (rc == 0) {
      DWORD written = 0;
      ::WriteFile(::GetStdHandle(STD_OUTPUT_HANDLE), reply.data(), static_cast<DWORD>(reply.size()), &written, nullptr);
    }
    return rc;
  }
  if (size_t pos = args.find(L"--hold-ms"); pos != std::wstring::npos) {
    uint32_t ms = ldq::vdd_keeper::kUpdateHoldMs;
    const wchar_t* p = args.c_str() + pos + 9;
    while (*p == L' ' || *p == L'=') ++p;
    if (*p) ms = static_cast<uint32_t>(_wtoi(p));
    std::string reply;
    return send_one_shot_cmd(pipe_name, "HOLD ms=" + std::to_string(ms), reply);
  }

  HANDLE mutex = ::CreateMutexW(nullptr, TRUE, ldq::vdd_keeper::make_mutex_name(sid).c_str());
  if (!mutex) {
    return 1;
  }
  if (::GetLastError() == ERROR_ALREADY_EXISTS) {
    ::CloseHandle(mutex);
    return 0;
  }

  SECURITY_ATTRIBUTES sa{};
  PSECURITY_DESCRIPTOR sd = nullptr;
  if (!create_pipe_security_attributes(sa, sd)) {
    logf("failed to create pipe security descriptor (err=%lu)", static_cast<unsigned long>(::GetLastError()));
    ::CloseHandle(mutex);
    return 1;
  }

  auto wake_accept = [&pipe_name]() {
    HANDLE h = ::CreateFileW(pipe_name.c_str(), GENERIC_READ | GENERIC_WRITE, 0, nullptr, OPEN_EXISTING, 0, nullptr);
    if (h != INVALID_HANDLE_VALUE) {
      ::CloseHandle(h);
    }
  };

  KeeperCore core;
  core.set_session_id(sid);
  core.set_wake_accept(wake_accept);
  core.start_watchdog();
  logf("started (pid=%lu sid=%u ver=%d pipe=%ls)",
       static_cast<unsigned long>(::GetCurrentProcessId()),
       static_cast<unsigned>(sid),
       ldq::vdd_keeper::kProtocolVersion,
       pipe_name.c_str());

  std::atomic<int> active_clients{0};
  std::mutex clients_mu;
  std::condition_variable clients_cv;

  while (!core.stop_requested()) {
    HANDLE pipe = ::CreateNamedPipeW(
        pipe_name.c_str(),
        PIPE_ACCESS_DUPLEX,
        PIPE_TYPE_BYTE | PIPE_READMODE_BYTE | PIPE_WAIT,
        16,
        4096,
        4096,
        1000,
        &sa);
    if (pipe == INVALID_HANDLE_VALUE) {
      logf("CreateNamedPipeW failed err=%lu", static_cast<unsigned long>(::GetLastError()));
      std::this_thread::sleep_for(std::chrono::milliseconds(100));
      continue;
    }
    BOOL connected = ::ConnectNamedPipe(pipe, nullptr) ? TRUE : (::GetLastError() == ERROR_PIPE_CONNECTED);
    if (!connected || core.stop_requested()) {
      ::CloseHandle(pipe);
      if (core.stop_requested()) break;
      continue;
    }
    active_clients.fetch_add(1);
    std::thread([pipe, &core, wake_accept, &active_clients, &clients_mu, &clients_cv]() {
      handle_pipe_client(pipe, &core, wake_accept);
      if (active_clients.fetch_sub(1) == 1) {
        std::lock_guard<std::mutex> lk(clients_mu);
        clients_cv.notify_all();
      }
    }).detach();
  }

  {
    std::unique_lock<std::mutex> lk(clients_mu);
    clients_cv.wait_for(lk, std::chrono::milliseconds(2500), [&]() { return active_clients.load() == 0; });
  }
  core.stop_watchdog();
  core.shutdown_and_release(true);
  if (sd) ::LocalFree(sd);
  ::CloseHandle(mutex);
  logf("exited cleanly");
  return 0;
}
