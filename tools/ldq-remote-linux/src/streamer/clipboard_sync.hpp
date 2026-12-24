#pragma once

#include <atomic>
#include <cstdint>
#include <functional>
#include <mutex>
#include <string>
#include <thread>

namespace ldq::linux_streamer {

class ClipboardSync {
 public:
  using LocalChangeCallback = std::function<void(const std::string& utf8)>;

  ClipboardSync() = default;
  ~ClipboardSync();

  ClipboardSync(const ClipboardSync&) = delete;
  ClipboardSync& operator=(const ClipboardSync&) = delete;

  bool start(LocalChangeCallback on_local_change, const std::string& display_name = "");
  void stop();

  // Applies text received from remote client onto X11 CLIPBOARD, suppressing echo back.
  void apply_remote_text(const std::string& utf8);

  // Temporarily places UTF-8 text on CLIPBOARD (with echo suppressed), invokes trigger_paste(),
  // then restores the previous clipboard text after a short delay if nothing else modified it.
  void paste_unicode_text(const std::string& utf8, const std::function<void()>& trigger_paste);

 private:
  void run_loop();
  void queue_set_clipboard(const std::string& utf8, bool suppress_echo);
  void notify_wakeup();
  static std::string normalize_utf8(const std::string& raw);

  std::string display_name_;
  LocalChangeCallback on_local_change_;

  std::atomic<bool> stop_{false};
  std::thread thread_;
  int wake_fds_[2] = {-1, -1};

  std::mutex state_mu_;
  bool has_pending_set_ = false;
  std::string pending_set_text_;
  bool pending_suppress_echo_ = true;

  std::string owned_text_;
  std::string last_sent_text_;
  std::string last_known_local_;
  uint64_t suppress_until_ms_ = 0;
  uint64_t change_gen_ = 0;

  std::mutex restore_mu_;
  bool restore_pending_ = false;
  uint64_t restore_at_ms_ = 0;
  uint64_t restore_expected_gen_ = 0;
  std::string restore_prev_text_;
  bool restore_had_prev_ = false;
};

}  // namespace ldq::linux_streamer
