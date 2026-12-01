#pragma once

#include <atomic>
#include <chrono>
#include <condition_variable>
#include <cstddef>
#include <cstdint>
#include <functional>
#include <mutex>
#include <optional>
#include <string>
#include <string_view>
#include <thread>

namespace ldq {

inline constexpr size_t kMaxClipboardUtf8Bytes = 512 * 1024;

// UTF-8 <-> UTF-16LE / ANSI lossless conversion & UTF-8-boundary-safe truncation helpers.
std::string utf16_to_utf8(const wchar_t* wstr, size_t wchar_len);
std::wstring utf8_to_utf16(const char* utf8, size_t byte_len);
std::string ansi_to_utf8(const char* str, size_t byte_len);
std::string normalize_newlines_lf(std::string_view utf8);
std::wstring normalize_newlines_crlf(std::wstring_view wstr);
std::string clamp_utf8_bytes(std::string_view utf8, size_t max_bytes = kMaxClipboardUtf8Bytes);

/**
 * Bidirectional Windows <-> Android clipboard text synchronizer for one active DirectStream session.
 * Operates exclusively when `winsta0\Default` is the active interactive desktop (never on Winlogon),
 * reads/writes CF_UNICODETEXT in UTF-16LE converted strictly to/from UTF-8, and maintains echo-loop
 * suppression across both sequence numbers and LF-normalized content fingerprints.
 */
class ClipboardSyncSession {
 public:
  using SendFn = std::function<bool(const uint8_t* data, size_t len)>;

  ClipboardSyncSession() = default;
  ~ClipboardSyncSession();

  ClipboardSyncSession(const ClipboardSyncSession&) = delete;
  ClipboardSyncSession& operator=(const ClipboardSyncSession&) = delete;

  void start(SendFn send_fn);
  void stop();
  bool is_running() const { return running_.load(); }

  // Enqueues UTF-8 text received from Android client to be written onto the Windows clipboard.
  void enqueue_remote_text(std::string_view utf8_text);

  // Runs deterministic non-destructive codec & truncation unit tests (does not touch live clipboard).
  static int run_codec_self_test();

 private:
  void worker_loop();

  std::mutex mu_;
  std::condition_variable cv_;
  bool stop_requested_ = false;
  std::optional<std::string> pending_remote_utf8_;
  SendFn send_fn_;
  std::thread worker_;
  std::atomic<bool> running_{false};
};

}  // namespace ldq
