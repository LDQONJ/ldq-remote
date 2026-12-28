#pragma once

#include "display_backend.hpp"

#include <atomic>
#include <condition_variable>
#include <cstdint>
#include <mutex>
#include <string>
#include <thread>
#include <vector>

namespace ldq::linux_streamer {

// Client proxy implementing IDisplayBackend over ldq-vdd-keeper's Unix socket + memfd SHM.
// Keeps Mutter ScreenCast/RemoteDesktop sessions, Meta-0, and privacy curtains alive in the
// detached keeper daemon across streamer restarts, .deb upgrades, and brief network drops.
class WaylandKeeperBackend final : public IDisplayBackend {
 public:
  WaylandKeeperBackend() = default;
  ~WaylandKeeperBackend() override;

  WaylandKeeperBackend(const WaylandKeeperBackend&) = delete;
  WaylandKeeperBackend& operator=(const WaylandKeeperBackend&) = delete;

  const char* backend_name() const override { return "wayland-mutter-keeper"; }
  bool open(const std::string& display_name = "") override;
  void close() override;

  std::vector<DisplayDescriptor> enumerate_displays() const override;
  bool select_display(const std::string& display_id) override;
  bool try_set_display_mode(const std::string& display_id, uint32_t width, uint32_t height) override;
  void restore_original_mode() override;
  bool has_saved_mode() const override { return false; }
  bool try_set_display_scale(int scale_percent) override;
  void restore_original_scale() override;
  bool has_saved_scale() const override { return false; }
  bool can_resize_display() const override { return true; }
  const DisplayDescriptor& active_display() const override { return active_disp_; }
  CursorMetrics query_cursor_metrics() const override;

  bool configure_stream(
      const std::string& display_id,
      bool use_vdd,
      bool has_display_override,
      uint32_t override_w,
      uint32_t override_h,
      uint32_t req_w,
      uint32_t req_h,
      int target_scale_percent,
      uint32_t fps,
      uint32_t& out_target_w,
      uint32_t& out_target_h,
      bool& out_virtual_active) override;

  bool capture_frame(CapturedFrame& out) override;
  bool poll_cursor(uint32_t stream_w, uint32_t stream_h, CursorUpdate& out) override;
  void reset_cursor_tracking() override;
  bool has_damage() const override { return true; }
  bool is_alive() const override;
  bool is_session_locked() const override { return session_locked_.load(); }
  bool was_open_failed_locked() const override { return open_failed_locked_.load(); }
  void set_privacy_screen(bool enabled) override;
  void tick_privacy() override;

  void detach_on_disconnect() override;
  void release_on_disconnect() override;
  bool lock_and_release_on_disconnect() override;
  bool handles_lock_on_disconnect() const override { return true; }
  void sync_keeper_policy(
      bool privacy,
      bool extend,
      bool lock_on_disconnect,
      uint32_t grace_ms,
      uint32_t req_w,
      uint32_t req_h,
      uint32_t req_fps) override;

  void inject_key_scancode(
      uint16_t scancode,
      bool is_down,
      bool extended,
      bool has_numlock = false,
      bool desired_numlock_on = false) override;
  void inject_mouse_move(uint16_t stream_x, uint16_t stream_y, uint32_t stream_w, uint32_t stream_h) override;
  void inject_mouse_button(
      uint8_t button, bool is_down, uint16_t stream_x, uint16_t stream_y, uint32_t stream_w, uint32_t stream_h) override;
  void inject_mouse_scroll(int16_t dx, int16_t dy) override;
  void inject_ascii_text(const std::string& utf8) override;
  bool inject_unicode_text(const std::string& utf8) override;
  void inject_paste_shortcut() override;
  void inject_special_action(uint8_t action) override;
  void release_all_held_inputs() override;

  bool has_native_clipboard() const override { return true; }
  bool start_native_clipboard(ClipboardChangeCallback on_local_change) override;
  void stop_native_clipboard() override;
  void apply_remote_clipboard(const std::string& utf8) override;
  void paste_unicode_via_native_clipboard(const std::string& utf8) override;

 private:
  bool connect_or_spawn();
  bool spawn_keeper_detached() const;
  bool transact(const std::string& cmd, std::string& out_reply) const;
  bool transact_fd(const std::string& cmd, std::string& out_reply, int& out_fd) const;
  bool map_frame_shm();
  void unmap_frame_shm();
  bool refresh_active_display();
  void teardown_connection(const char* final_cmd);
  void clip_poll_loop();

  mutable std::mutex rpc_mu_;
  mutable int sock_fd_ = -1;
  mutable std::atomic<bool> lost_{false};
  mutable std::atomic<bool> session_locked_{false};
  std::atomic<bool> open_failed_locked_{false};

  std::mutex shm_mu_;
  void* shm_ptr_ = nullptr;
  size_t shm_size_ = 0;
  uint32_t shm_gen_ = 0;
  std::vector<uint8_t> out_frame_;
  uint32_t last_frame_seq_ = 0;

  std::mutex cur_mu_;
  uint32_t last_cur_seq_ = 0;
  int last_sent_cur_x_ = -1;
  int last_sent_cur_y_ = -1;
  uint32_t last_sent_cur_hash_ = 0;
  bool last_sent_cur_visible_ = false;
  std::vector<uint8_t> cur_rgba_cache_;
  uint16_t cur_w_cache_ = 0;
  uint16_t cur_h_cache_ = 0;
  uint16_t cur_hot_x_cache_ = 0;
  uint16_t cur_hot_y_cache_ = 0;
  uint32_t cur_hash_cache_ = 0;

  mutable std::mutex disp_mu_;
  DisplayDescriptor active_disp_{};
  bool privacy_screen_ = false;

  std::mutex clip_mu_;
  std::condition_variable clip_cv_;
  bool clip_stop_ = true;
  uint64_t clip_last_gen_ = 0;
  ClipboardChangeCallback clip_cb_;
  std::thread clip_thread_;
};

}  // namespace ldq::linux_streamer
