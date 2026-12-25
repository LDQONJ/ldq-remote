#pragma once

#include <atomic>
#include <condition_variable>
#include <cstdint>
#include <functional>
#include <mutex>
#include <string>
#include <thread>

namespace ldq::linux_streamer {

// Native Wayland clipboard sync backed by ext-data-control-v1.
// Works across KDE Plasma 6.4+, Sway 1.11+, Hyprland, COSMIC, Labwc, niri, etc.
// without needing XWayland focus, portal clipboard support, or external wl-copy/wl-paste binaries.
class WaylandClipboardSync {
 public:
  using LocalChangeCallback = std::function<void(const std::string& utf8)>;

  WaylandClipboardSync() = default;
  ~WaylandClipboardSync();

  WaylandClipboardSync(const WaylandClipboardSync&) = delete;
  WaylandClipboardSync& operator=(const WaylandClipboardSync&) = delete;

  // Probes whether WAYLAND_DISPLAY exposes wl_seat + ext_data_control_manager_v1.
  bool probe_available(const std::string& wayland_display = "") const;

  bool start(LocalChangeCallback on_local_change, const std::string& wayland_display = "");
  void stop();
  bool is_running() const { return running_.load(); }

  void apply_remote_text(const std::string& utf8);
  void paste_unicode_text(const std::string& utf8, const std::function<void()>& trigger_paste);

  static std::string normalize_utf8(const std::string& raw);

 private:
  void run_loop();
  void notify_wakeup();
  void wait_workers();

  std::string wayland_display_;
  LocalChangeCallback on_local_change_;

  std::atomic<bool> running_{false};
  std::atomic<bool> stop_{false};
  std::thread thread_;
  int wake_fds_[2] = {-1, -1};

  std::mutex mu_;
  std::condition_variable set_cv_;
  bool has_pending_set_ = false;
  std::string pending_set_text_;
  uint64_t queued_set_seq_ = 0;
  uint64_t applied_set_seq_ = 0;
  std::string owned_text_;
  std::string last_sent_text_;
  uint64_t suppress_until_ms_ = 0;

  std::mutex worker_mu_;
  std::condition_variable worker_cv_;
  int active_workers_ = 0;
};

}  // namespace ldq::linux_streamer
