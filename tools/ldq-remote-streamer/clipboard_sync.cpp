#include "clipboard_sync.hpp"
#include "virtual_display.hpp"

#include <windows.h>

#include <algorithm>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <cwchar>
#include <limits>
#include <mutex>
#include <utility>

namespace ldq {

namespace {

size_t utf8_sequence_length(uint8_t lead) {
  if ((lead & 0x80) == 0x00) return 1;
  if ((lead & 0xE0) == 0xC0) return 2;
  if ((lead & 0xF0) == 0xE0) return 3;
  if ((lead & 0xF8) == 0xF0) return 4;
  return 1;
}

bool read_hglobal_unicode(HGLOBAL hmem, std::wstring& out) {
  if (!hmem) return false;
  SIZE_T bytes = ::GlobalSize(hmem);
  if (bytes < sizeof(wchar_t)) return false;
  const auto* wstr = static_cast<const wchar_t*>(::GlobalLock(hmem));
  if (!wstr) return false;
  size_t max_wchars = bytes / sizeof(wchar_t);
  size_t len = ::wcsnlen(wstr, max_wchars);
  out.assign(wstr, len);
  ::GlobalUnlock(hmem);
  return true;
}

bool read_hglobal_ansi(HGLOBAL hmem, std::string& out) {
  if (!hmem) return false;
  SIZE_T bytes = ::GlobalSize(hmem);
  if (bytes == 0) return false;
  const auto* str = static_cast<const char*>(::GlobalLock(hmem));
  if (!str) return false;
  size_t len = ::strnlen(str, bytes);
  out.assign(str, len);
  ::GlobalUnlock(hmem);
  return true;
}

std::wstring query_desktop_name_local(HDESK desk) {
  if (!desk) return {};
  wchar_t buf[128]{};
  DWORD needed = 0;
  if (::GetUserObjectInformationW(desk, UOI_NAME, buf, sizeof(buf), &needed)) {
    return std::wstring(buf);
  }
  return {};
}

HDESK open_default_desktop() {
  HDESK desk = ::OpenDesktopW(
      L"Default",
      0,
      FALSE,
      DESKTOP_READOBJECTS | DESKTOP_WRITEOBJECTS | DESKTOP_CREATEWINDOW | MAXIMUM_ALLOWED);
  if (!desk) {
    desk = ::OpenDesktopW(
        L"Default",
        0,
        FALSE,
        DESKTOP_READOBJECTS | DESKTOP_WRITEOBJECTS | DESKTOP_CREATEWINDOW);
  }
  if (!desk) {
    HDESK in_desk = ::OpenInputDesktop(DF_ALLOWOTHERACCOUNTHOOK, FALSE, DESKTOP_READOBJECTS | DESKTOP_WRITEOBJECTS | DESKTOP_CREATEWINDOW);
    if (in_desk) {
      if (_wcsicmp(query_desktop_name_local(in_desk).c_str(), L"Default") == 0) {
        desk = in_desk;
      } else {
        ::CloseDesktop(in_desk);
      }
    }
  }
  return desk;
}

bool open_clipboard_with_retry(HWND owner) {
  for (int attempt = 0; attempt < 4; ++attempt) {
    if (::OpenClipboard(owner)) {
      return true;
    }
    if (attempt < 3) {
      ::Sleep(15);
    }
  }
  return false;
}

struct ReadClipboardResult {
  bool locked = false;
  bool has_text = false;
  std::string utf8_lf;
};

ReadClipboardResult read_windows_clipboard_text(HWND owner) {
  ReadClipboardResult res;
  const bool has_unicode = (::IsClipboardFormatAvailable(CF_UNICODETEXT) != FALSE);
  const bool has_ansi = (!has_unicode && ::IsClipboardFormatAvailable(CF_TEXT) != FALSE);
  if (!has_unicode && !has_ansi) {
    res.locked = true;
    return res;
  }

  if (!open_clipboard_with_retry(owner)) {
    return res;
  }
  res.locked = true;

  std::string raw_utf8;
  if (::IsClipboardFormatAvailable(CF_UNICODETEXT)) {
    std::wstring wtext;
    if (read_hglobal_unicode(::GetClipboardData(CF_UNICODETEXT), wtext) && !wtext.empty()) {
      raw_utf8 = utf16_to_utf8(wtext.data(), wtext.size());
      res.has_text = !raw_utf8.empty();
    }
  } else if (::IsClipboardFormatAvailable(CF_TEXT)) {
    std::string ansi;
    if (read_hglobal_ansi(::GetClipboardData(CF_TEXT), ansi) && !ansi.empty()) {
      raw_utf8 = ansi_to_utf8(ansi.data(), ansi.size());
      res.has_text = !raw_utf8.empty();
    }
  }
  ::CloseClipboard();

  if (res.has_text) {
    res.utf8_lf = clamp_utf8_bytes(normalize_newlines_lf(raw_utf8), kMaxClipboardUtf8Bytes);
    res.has_text = !res.utf8_lf.empty();
  }
  return res;
}

bool write_windows_clipboard_text(HWND owner, const std::string& utf8_text, std::string& out_canonical_lf) {
  std::string clamped = clamp_utf8_bytes(utf8_text, kMaxClipboardUtf8Bytes);
  std::string canonical_lf = normalize_newlines_lf(clamped);
  if (canonical_lf.empty()) {
    return false;
  }

  // Skip clobbering the host clipboard if it already holds the exact same text.
  ReadClipboardResult existing = read_windows_clipboard_text(owner);
  if (existing.locked && existing.has_text && existing.utf8_lf == canonical_lf) {
    out_canonical_lf = std::move(canonical_lf);
    return true;
  }

  std::wstring wraw = utf8_to_utf16(canonical_lf.data(), canonical_lf.size());
  if (wraw.empty()) {
    return false;
  }
  std::wstring wcrlf = normalize_newlines_crlf(wraw);
  if (wcrlf.empty()) {
    return false;
  }

  const size_t alloc_bytes = (wcrlf.size() + 1) * sizeof(wchar_t);
  HGLOBAL hmem = ::GlobalAlloc(GMEM_MOVEABLE, alloc_bytes);
  if (!hmem) {
    return false;
  }
  void* dst = ::GlobalLock(hmem);
  if (!dst) {
    ::GlobalFree(hmem);
    return false;
  }
  std::memcpy(dst, wcrlf.data(), wcrlf.size() * sizeof(wchar_t));
  static_cast<wchar_t*>(dst)[wcrlf.size()] = L'\0';
  ::GlobalUnlock(hmem);

  if (!open_clipboard_with_retry(owner)) {
    ::GlobalFree(hmem);
    return false;
  }
  if (!::EmptyClipboard()) {
    DWORD err = ::GetLastError();
    ::CloseClipboard();
    ::GlobalFree(hmem);
    std::fprintf(stderr, "[clipboard] EmptyClipboard failed (err=%lu)\n", static_cast<unsigned long>(err));
    return false;
  }
  if (!::SetClipboardData(CF_UNICODETEXT, hmem)) {
    DWORD err = ::GetLastError();
    ::CloseClipboard();
    ::GlobalFree(hmem);
    std::fprintf(stderr, "[clipboard] SetClipboardData(CF_UNICODETEXT) failed (err=%lu)\n", static_cast<unsigned long>(err));
    return false;
  }
  // System owns hmem once SetClipboardData succeeds.
  ::CloseClipboard();
  out_canonical_lf = std::move(canonical_lf);
  return true;
}

constexpr uint32_t kClipboardFpMagic = 0x4C445143;  // 'LDQC'
constexpr uint32_t kClipboardFpVersion = 1;

struct ClipboardFingerprint {
  uint32_t magic = kClipboardFpMagic;
  uint32_t version = kClipboardFpVersion;
  uint32_t byte_len = 0;
  uint32_t reserved = 0;
  uint64_t hash = 0;
};

std::mutex g_clipboard_fp_mu;
ClipboardFingerprint g_cached_synced_fp{};
bool g_cached_synced_fp_loaded = false;

uint64_t compute_clipboard_hash(std::string_view utf8_lf) {
  uint64_t h = 14695981039346656037ULL;
  for (unsigned char ch : utf8_lf) {
    h ^= ch;
    h *= 1099511628211ULL;
  }
  return h;
}

ClipboardFingerprint make_clipboard_fingerprint(std::string_view utf8_lf) {
  ClipboardFingerprint fp{};
  fp.byte_len = static_cast<uint32_t>(utf8_lf.size());
  fp.hash = compute_clipboard_hash(utf8_lf);
  return fp;
}

std::wstring clipboard_state_file_path() {
  wchar_t prog_data[MAX_PATH]{};
  DWORD len = ::GetEnvironmentVariableW(L"ProgramData", prog_data, MAX_PATH);
  if (len > 0 && len < MAX_PATH - 32) {
    std::wstring dir = std::wstring(prog_data) + L"\\ldq-remote";
    ::CreateDirectoryW(dir.c_str(), nullptr);
    return dir + L"\\clipboard_state.bin";
  }
  wchar_t tmp[MAX_PATH]{};
  ::GetTempPathW(MAX_PATH, tmp);
  return std::wstring(tmp) + L"ldq-clipboard-state.bin";
}

bool load_last_synced_fingerprint(ClipboardFingerprint& out_fp) {
  std::lock_guard<std::mutex> lk(g_clipboard_fp_mu);
  if (g_cached_synced_fp_loaded) {
    if (g_cached_synced_fp.byte_len == 0) return false;
    out_fp = g_cached_synced_fp;
    return true;
  }
  g_cached_synced_fp_loaded = true;
  std::wstring path = clipboard_state_file_path();
  HANDLE hf = ::CreateFileW(path.c_str(), GENERIC_READ, FILE_SHARE_READ, nullptr, OPEN_EXISTING, FILE_ATTRIBUTE_NORMAL, nullptr);
  if (hf == INVALID_HANDLE_VALUE) {
    return false;
  }
  ClipboardFingerprint disk{};
  DWORD rd = 0;
  BOOL ok = ::ReadFile(hf, &disk, sizeof(disk), &rd, nullptr);
  ::CloseHandle(hf);
  if (!ok || rd != sizeof(disk) || disk.magic != kClipboardFpMagic || disk.version != kClipboardFpVersion || disk.byte_len == 0) {
    return false;
  }
  g_cached_synced_fp = disk;
  out_fp = disk;
  return true;
}

void save_last_synced_fingerprint(std::string_view utf8_lf) {
  if (utf8_lf.empty()) return;
  ClipboardFingerprint fp = make_clipboard_fingerprint(utf8_lf);
  {
    std::lock_guard<std::mutex> lk(g_clipboard_fp_mu);
    if (g_cached_synced_fp_loaded &&
        g_cached_synced_fp.byte_len == fp.byte_len &&
        g_cached_synced_fp.hash == fp.hash) {
      return;
    }
    g_cached_synced_fp = fp;
    g_cached_synced_fp_loaded = true;
  }
  std::wstring path = clipboard_state_file_path();
  HANDLE hf = ::CreateFileW(path.c_str(), GENERIC_WRITE, 0, nullptr, CREATE_ALWAYS, FILE_ATTRIBUTE_NORMAL, nullptr);
  if (hf != INVALID_HANDLE_VALUE) {
    DWORD wr = 0;
    ::WriteFile(hf, &fp, sizeof(fp), &wr, nullptr);
    ::CloseHandle(hf);
  }
}

bool is_clipboard_fingerprint_match(const ClipboardFingerprint& fp, std::string_view utf8_lf) {
  if (fp.byte_len == 0 || utf8_lf.empty()) return false;
  return fp.byte_len == static_cast<uint32_t>(utf8_lf.size()) &&
         fp.hash == compute_clipboard_hash(utf8_lf);
}

}  // namespace

std::string utf16_to_utf8(const wchar_t* wstr, size_t wchar_len) {
  if (!wstr || wchar_len == 0) return {};
  if (wchar_len > static_cast<size_t>(std::numeric_limits<int>::max() / 4)) {
    wchar_len = static_cast<size_t>(std::numeric_limits<int>::max() / 4);
  }
  const int in_len = static_cast<int>(wchar_len);
  DWORD flags = WC_ERR_INVALID_CHARS;
  int needed = ::WideCharToMultiByte(CP_UTF8, flags, wstr, in_len, nullptr, 0, nullptr, nullptr);
  if (needed <= 0) {
    flags = 0;
    needed = ::WideCharToMultiByte(CP_UTF8, flags, wstr, in_len, nullptr, 0, nullptr, nullptr);
    if (needed <= 0) return {};
  }
  std::string out(static_cast<size_t>(needed), '\0');
  int written = ::WideCharToMultiByte(CP_UTF8, flags, wstr, in_len, out.data(), needed, nullptr, nullptr);
  if (written <= 0) return {};
  out.resize(static_cast<size_t>(written));
  return out;
}

std::wstring utf8_to_utf16(const char* utf8, size_t byte_len) {
  if (!utf8 || byte_len == 0) return {};
  if (byte_len >= 3 &&
      static_cast<uint8_t>(utf8[0]) == 0xEF &&
      static_cast<uint8_t>(utf8[1]) == 0xBB &&
      static_cast<uint8_t>(utf8[2]) == 0xBF) {
    utf8 += 3;
    byte_len -= 3;
  }
  if (byte_len == 0) return {};
  if (byte_len > static_cast<size_t>(std::numeric_limits<int>::max() / 2)) {
    byte_len = static_cast<size_t>(std::numeric_limits<int>::max() / 2);
  }
  const int in_len = static_cast<int>(byte_len);
  int needed = ::MultiByteToWideChar(CP_UTF8, 0, utf8, in_len, nullptr, 0);
  if (needed <= 0) return {};
  std::wstring out(static_cast<size_t>(needed), L'\0');
  int written = ::MultiByteToWideChar(CP_UTF8, 0, utf8, in_len, out.data(), needed);
  if (written <= 0) return {};
  out.resize(static_cast<size_t>(written));
  return out;
}

std::string ansi_to_utf8(const char* str, size_t byte_len) {
  if (!str || byte_len == 0) return {};
  if (byte_len > static_cast<size_t>(std::numeric_limits<int>::max() / 2)) {
    byte_len = static_cast<size_t>(std::numeric_limits<int>::max() / 2);
  }
  const int in_len = static_cast<int>(byte_len);
  int wneeded = ::MultiByteToWideChar(CP_ACP, 0, str, in_len, nullptr, 0);
  if (wneeded <= 0) return {};
  std::wstring wtmp(static_cast<size_t>(wneeded), L'\0');
  int wwritten = ::MultiByteToWideChar(CP_ACP, 0, str, in_len, wtmp.data(), wneeded);
  if (wwritten <= 0) return {};
  return utf16_to_utf8(wtmp.data(), static_cast<size_t>(wwritten));
}

std::string normalize_newlines_lf(std::string_view utf8) {
  std::string out;
  out.reserve(utf8.size());
  for (size_t i = 0; i < utf8.size(); ++i) {
    char c = utf8[i];
    if (c == '\r') {
      out.push_back('\n');
      if (i + 1 < utf8.size() && utf8[i + 1] == '\n') {
        ++i;
      }
    } else if (c != '\0') {
      out.push_back(c);
    }
  }
  return out;
}

std::wstring normalize_newlines_crlf(std::wstring_view wstr) {
  std::wstring out;
  out.reserve(wstr.size() + 16);
  for (size_t i = 0; i < wstr.size(); ++i) {
    wchar_t c = wstr[i];
    if (c == L'\r') {
      out.append(L"\r\n");
      if (i + 1 < wstr.size() && wstr[i + 1] == L'\n') {
        ++i;
      }
    } else if (c == L'\n') {
      out.append(L"\r\n");
    } else if (c != L'\0') {
      out.push_back(c);
    }
  }
  return out;
}

std::string clamp_utf8_bytes(std::string_view utf8, size_t max_bytes) {
  if (max_bytes == 0 || utf8.empty()) return {};
  if (utf8.size() > max_bytes) {
    utf8 = utf8.substr(0, max_bytes);
  }
  // Drop any trailing incomplete multi-byte UTF-8 sequence.
  size_t end = utf8.size();
  size_t cont = 0;
  while (end > 0 && (static_cast<uint8_t>(utf8[end - 1]) & 0xC0) == 0x80) {
    --end;
    ++cont;
    if (cont >= 4) {
      break;
    }
  }
  if (end > 0 && cont < 4) {
    uint8_t lead = static_cast<uint8_t>(utf8[end - 1]);
    size_t seq_len = utf8_sequence_length(lead);
    if (seq_len > 1 + cont) {
      // Truncated lead + partial continuation bytes
      end -= 1;
    } else {
      end += cont;
    }
  } else if (cont >= 4) {
    // Malformed stream of orphaned continuation bytes at tail: leave truncated before them.
  }
  return std::string(utf8.substr(0, end));
}

ClipboardSyncSession::~ClipboardSyncSession() {
  stop();
}

void ClipboardSyncSession::start(SendFn send_fn) {
  stop();
  {
    std::lock_guard<std::mutex> lk(mu_);
    stop_requested_ = false;
    pending_remote_utf8_.reset();
    send_fn_ = std::move(send_fn);
  }
  running_.store(true);
  worker_ = std::thread([this]() { worker_loop(); });
}

void ClipboardSyncSession::stop() {
  {
    std::lock_guard<std::mutex> lk(mu_);
    stop_requested_ = true;
  }
  cv_.notify_all();
  if (worker_.joinable()) {
    worker_.join();
  }
  running_.store(false);
}

void ClipboardSyncSession::enqueue_remote_text(std::string_view utf8_text) {
  std::string clamped = clamp_utf8_bytes(utf8_text, kMaxClipboardUtf8Bytes);
  if (clamped.empty()) return;
  {
    std::lock_guard<std::mutex> lk(mu_);
    pending_remote_utf8_ = std::move(clamped);
  }
  cv_.notify_one();
}

void ClipboardSyncSession::worker_loop() {
  HWND helper_hwnd = nullptr;
  bool initial_synced = false;
  bool initial_deadline_armed = false;
  auto initial_sync_deadline = std::chrono::steady_clock::time_point::max();
  DWORD last_seq = 0;
  std::string last_synced_lf;
  auto suppress_local_until = std::chrono::steady_clock::time_point::min();

  auto destroy_helper = [&]() {
    if (helper_hwnd) {
      ::DestroyWindow(helper_hwnd);
      helper_hwnd = nullptr;
    }
  };

  auto ensure_helper = [&]() -> bool {
    if (!VirtualDisplayManager::is_default_desktop_active()) {
      destroy_helper();
      return false;
    }
    if (helper_hwnd && ::IsWindow(helper_hwnd)) {
      return true;
    }
    destroy_helper();

    HDESK desk = open_default_desktop();
    if (desk) {
      std::wstring cur_name = query_desktop_name_local(::GetThreadDesktop(::GetCurrentThreadId()));
      if (cur_name.empty() || _wcsicmp(cur_name.c_str(), L"Default") != 0) {
        if (!::SetThreadDesktop(desk)) {
          std::fprintf(stderr, "[clipboard] SetThreadDesktop(Default) failed (err=%lu)\n",
                       static_cast<unsigned long>(::GetLastError()));
        }
      }
      ::CloseDesktop(desk);
    }

    HINSTANCE hinst = ::GetModuleHandleW(nullptr);
    helper_hwnd = ::CreateWindowExW(
        0, L"STATIC", L"LDQClipboardHelper", WS_POPUP,
        0, 0, 0, 0, HWND_MESSAGE, nullptr, hinst, nullptr);
    if (!helper_hwnd) {
      helper_hwnd = ::CreateWindowExW(
          0, L"STATIC", L"LDQClipboardHelper", WS_POPUP,
          0, 0, 0, 0, nullptr, nullptr, hinst, nullptr);
    }
    return helper_hwnd != nullptr;
  };

  for (;;) {
    std::optional<std::string> incoming;
    {
      std::unique_lock<std::mutex> lk(mu_);
      cv_.wait_for(lk, std::chrono::milliseconds(180), [&]() {
        return stop_requested_ || pending_remote_utf8_.has_value();
      });
      if (stop_requested_) {
        break;
      }
      if (pending_remote_utf8_.has_value()) {
        incoming = std::move(pending_remote_utf8_);
        pending_remote_utf8_.reset();
      }
    }

    if (!ensure_helper()) {
      if (incoming.has_value()) {
        // Re-queue until Default desktop becomes active (e.g., while Winlogon auto-unlock finishes).
        std::lock_guard<std::mutex> lk(mu_);
        if (!pending_remote_utf8_.has_value() && !stop_requested_) {
          pending_remote_utf8_ = std::move(incoming);
        }
      }
      continue;
    }

    // Pump queued window messages if any on our hidden window.
    MSG msg{};
    while (::PeekMessageW(&msg, helper_hwnd, 0, 0, PM_REMOVE)) {
      ::TranslateMessage(&msg);
      ::DispatchMessageW(&msg);
    }

    if (incoming.has_value()) {
      std::string canonical;
      if (write_windows_clipboard_text(helper_hwnd, *incoming, canonical)) {
        last_seq = ::GetClipboardSequenceNumber();
        last_synced_lf = std::move(canonical);
        save_last_synced_fingerprint(last_synced_lf);
        initial_synced = true;
        suppress_local_until = std::chrono::steady_clock::now() + std::chrono::milliseconds(800);
        std::printf("[clipboard] Android -> Windows applied (%zu UTF-8 bytes, seq=%lu)\n",
                    last_synced_lf.size(), static_cast<unsigned long>(last_seq));
        std::fflush(stdout);
      }
      continue;
    }

    const DWORD cur_seq = ::GetClipboardSequenceNumber();
    const auto now = std::chrono::steady_clock::now();

    if (!initial_synced) {
      if (!initial_deadline_armed) {
        initial_deadline_armed = true;
        last_seq = cur_seq;
        // Brief window so a fresh Android copy sent right on connect wins over old host text.
        initial_sync_deadline = now + std::chrono::milliseconds(400);
        continue;
      }
      if (now < initial_sync_deadline && cur_seq == last_seq) {
        continue;
      }
      initial_synced = true;
      last_seq = cur_seq;
      ReadClipboardResult init_read = read_windows_clipboard_text(helper_hwnd);
      if (init_read.locked && init_read.has_text && init_read.utf8_lf != last_synced_lf) {
        ClipboardFingerprint prev_fp{};
        if (load_last_synced_fingerprint(prev_fp) && is_clipboard_fingerprint_match(prev_fp, init_read.utf8_lf)) {
          // Host clipboard holds stale text already synced with Android in a prior session/unlock;
          // avoid re-pushing unchanged text on every reconnect or auto-unlock.
          last_synced_lf = std::move(init_read.utf8_lf);
          std::printf("[clipboard] Windows -> Android initial sync skipped (already synced, %zu UTF-8 bytes, seq=%lu)\n",
                      last_synced_lf.size(), static_cast<unsigned long>(cur_seq));
          std::fflush(stdout);
        } else {
          SendFn fn;
          {
            std::lock_guard<std::mutex> lk(mu_);
            fn = send_fn_;
          }
          if (fn && fn(reinterpret_cast<const uint8_t*>(init_read.utf8_lf.data()), init_read.utf8_lf.size())) {
            last_synced_lf = init_read.utf8_lf;
            save_last_synced_fingerprint(last_synced_lf);
            std::printf("[clipboard] Windows -> Android initial sync (%zu UTF-8 bytes, seq=%lu)\n",
                        last_synced_lf.size(), static_cast<unsigned long>(cur_seq));
            std::fflush(stdout);
          }
        }
      }
      continue;
    }

    if (cur_seq != last_seq) {
      ReadClipboardResult host_read = read_windows_clipboard_text(helper_hwnd);
      if (!host_read.locked) {
        // Transient lock contention; keep old last_seq to retry next tick.
        continue;
      }
      last_seq = cur_seq;
      if (!host_read.has_text) {
        continue;
      }
      if (host_read.utf8_lf == last_synced_lf) {
        // Echo from our own write or clipboard history re-wrap with identical text.
        continue;
      }
      if (now < suppress_local_until && host_read.utf8_lf == last_synced_lf) {
        continue;
      }
      SendFn fn;
      {
        std::lock_guard<std::mutex> lk(mu_);
        fn = send_fn_;
      }
      if (fn && fn(reinterpret_cast<const uint8_t*>(host_read.utf8_lf.data()), host_read.utf8_lf.size())) {
        last_synced_lf = host_read.utf8_lf;
        save_last_synced_fingerprint(last_synced_lf);
        std::printf("[clipboard] Windows -> Android synced (%zu UTF-8 bytes, seq=%lu)\n",
                    last_synced_lf.size(), static_cast<unsigned long>(cur_seq));
        std::fflush(stdout);
      }
    }
  }

  destroy_helper();
  running_.store(false);
}

int ClipboardSyncSession::run_codec_self_test() {
  // 1. UTF-16LE <-> UTF-8 lossless Chinese + Emoji + CRLF roundtrip
  const std::wstring sample_w = L"\u4F60\u597D\u4E16\u754C\r\n\u4E2D\u6587\u526A\u8D34\u677F\U0001F680ABC";
  std::string utf8 = utf16_to_utf8(sample_w.data(), sample_w.size());
  const std::string expected_utf8 = "\xE4\xBD\xA0\xE5\xA5\xBD\xE4\xB8\x96\xE7\x95\x8C\r\n\xE4\xB8\xAD\xE6\x96\x87\xE5\x89\xAA\xE8\xB4\xB4\xE6\x9D\xBF\xF0\x9F\x9A\x80" "ABC";
  if (utf8 != expected_utf8) {
    std::fprintf(stderr, "[clipboard-test] FAILED: utf16_to_utf8 mismatch (len=%zu)\n", utf8.size());
    return 1;
  }
  std::string lf = normalize_newlines_lf(utf8);
  std::wstring back_w = utf8_to_utf16(lf.data(), lf.size());
  std::wstring back_crlf = normalize_newlines_crlf(back_w);
  if (back_crlf != sample_w) {
    std::fprintf(stderr, "[clipboard-test] FAILED: roundtrip UTF-8 -> UTF-16LE mismatch\n");
    return 1;
  }

  // 2. UTF-8 BOM strip test
  const std::string with_bom = std::string("\xEF\xBB\xBF") + expected_utf8;
  std::wstring bom_w = utf8_to_utf16(with_bom.data(), with_bom.size());
  if (bom_w != sample_w) {
    std::fprintf(stderr, "[clipboard-test] FAILED: BOM strip mismatch\n");
    return 1;
  }

  // 3. UTF-8 boundary-safe truncation (never splits a 3-byte Chinese char or 4-byte emoji)
  const std::string two_zh = "\xE4\xBD\xA0\xE5\xA5\xBD";  // "你好" (6 bytes)
  if (clamp_utf8_bytes(two_zh, 4) != "\xE4\xBD\xA0") {
    std::fprintf(stderr, "[clipboard-test] FAILED: clamp_utf8_bytes split multi-byte char at 4\n");
    return 1;
  }
  if (clamp_utf8_bytes(two_zh, 3) != "\xE4\xBD\xA0") {
    std::fprintf(stderr, "[clipboard-test] FAILED: clamp_utf8_bytes exact boundary at 3\n");
    return 1;
  }
  const std::string emoji_tail = "A\xF0\x9F\x9A\x80";  // "A🚀" (5 bytes)
  if (clamp_utf8_bytes(emoji_tail, 3) != "A") {
    std::fprintf(stderr, "[clipboard-test] FAILED: clamp_utf8_bytes split 4-byte emoji at 3\n");
    return 1;
  }

  // 4. Fingerprint dedup prevents re-syncing stale unchanged clipboard across reconnects/unlocks
  ClipboardFingerprint fp = make_clipboard_fingerprint("app");
  if (!is_clipboard_fingerprint_match(fp, "app") ||
      is_clipboard_fingerprint_match(fp, "apd") ||
      is_clipboard_fingerprint_match(fp, "app2")) {
    std::fprintf(stderr, "[clipboard-test] FAILED: fingerprint match check mismatch\n");
    return 1;
  }

  std::printf("[clipboard-test] PASS utf16<->utf8 roundtrip, BOM strip, and UTF-8 boundary truncation\n");
  return 0;
}

}  // namespace ldq
