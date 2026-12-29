#pragma once

#include <cstdint>
#include <functional>
#include <string>
#include <vector>

namespace ldq::linux_streamer {

struct DisplayModeOption {
  uint32_t width = 0;
  uint32_t height = 0;
  int refresh_hz = 60;
};

struct DisplayDescriptor {
  std::string id;
  std::string name;
  bool is_primary = false;
  int x = 0;
  int y = 0;
  uint32_t width = 0;
  uint32_t height = 0;
  uint32_t native_width = 0;
  uint32_t native_height = 0;
  int refresh_hz = 60;
  int scale_percent = 100;
  int native_scale_percent = 100;
  std::vector<DisplayModeOption> modes;
};

struct CursorMetrics {
  uint16_t ref_height_px = 24;
  uint16_t scale_percent = 100;
};

struct CursorUpdate {
  bool visible = true;
  bool position_changed = false;
  bool shape_changed = false;
  uint16_t x = 0;
  uint16_t y = 0;
  uint16_t shape_w = 0;
  uint16_t shape_h = 0;
  uint16_t hot_x = 0;
  uint16_t hot_y = 0;
  uint32_t shape_hash = 0;
  std::vector<uint8_t> rgba;
};

struct CapturedFrame {
  const uint8_t* data = nullptr;
  int stride = 0;
  uint32_t width = 0;
  uint32_t height = 0;
  bool dirty = false;
};

class IDisplayBackend {
 public:
  using ClipboardChangeCallback = std::function<void(const std::string& utf8)>;
  using CancelCheckCallback = std::function<bool()>;
  using ConsentWaitCallback = std::function<void(int timeout_sec)>;

  virtual ~IDisplayBackend() = default;

  virtual void set_cancel_checker(CancelCheckCallback cb) { (void)cb; }
  virtual void set_consent_wait_callback(ConsentWaitCallback cb) { (void)cb; }

  virtual const char* backend_name() const = 0;
  virtual bool open(const std::string& display_name = "") = 0;
  virtual void close() = 0;

  virtual std::vector<DisplayDescriptor> enumerate_displays() const = 0;
  virtual bool select_display(const std::string& display_id) = 0;
  virtual bool try_set_display_mode(const std::string& display_id, uint32_t width, uint32_t height) = 0;
  virtual void restore_original_mode() = 0;
  virtual bool has_saved_mode() const = 0;
  virtual bool try_set_display_scale(int scale_percent) = 0;
  virtual void restore_original_scale() = 0;
  virtual bool has_saved_scale() const = 0;
  virtual bool can_resize_display() const = 0;
  virtual const DisplayDescriptor& active_display() const = 0;
  virtual CursorMetrics query_cursor_metrics() const = 0;

  // Optional atomic pipeline configuration hook used by backends (e.g. Wayland Mutter)
  // that negotiate virtual monitor resolution and fractional scale together.
  virtual bool configure_stream(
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
      bool& out_virtual_active) {
    if (!select_display(display_id)) {
      return false;
    }
    const std::string active_id = active_display().id;
    out_target_w = 0;
    out_target_h = 0;
    out_virtual_active = false;
    if (use_vdd) {
      out_target_w = req_w;
      out_target_h = req_h;
      if (out_target_w > 0 && out_target_h > 0) {
        (void)try_set_display_mode(active_id, out_target_w, out_target_h);
      }
      out_virtual_active = can_resize_display();
    } else if (has_display_override && override_w > 0 && override_h > 0) {
      out_target_w = override_w;
      out_target_h = override_h;
      (void)try_set_display_mode(active_id, out_target_w, out_target_h);
    } else {
      if (has_saved_mode()) {
        restore_original_mode();
        (void)select_display(active_id);
      }
      out_target_w = req_w;
      out_target_h = req_h;
    }
    if (target_scale_percent > 0) {
      (void)try_set_display_scale(target_scale_percent);
    } else if (has_saved_scale()) {
      restore_original_scale();
    }
    return true;
  }

  virtual bool capture_frame(CapturedFrame& out) = 0;
  virtual bool poll_cursor(uint32_t stream_w, uint32_t stream_h, CursorUpdate& out) = 0;
  virtual void reset_cursor_tracking() = 0;
  virtual bool has_damage() const = 0;
  virtual bool poll_topology_changed(const std::string& preferred_display_id) {
    (void)preferred_display_id;
    return false;
  }
  virtual bool is_alive() const { return true; }
  virtual bool is_session_locked() const { return false; }
  virtual bool is_session_lost() const { return false; }
  virtual bool was_open_failed_locked() const { return false; }
  virtual void set_stay_open_when_locked(bool enabled) { (void)enabled; }

  // Privacy screen mode (paired with virtual display). Backends attempt hardware
  // display-off when mode=off and fall back to black/screensaver curtain overlays.
  virtual void set_privacy_screen(bool enabled) { (void)enabled; }
  // Linux virtual display scaling strategy: false = proportional logical resolution (default),
  // true = HiDPI / fractional supersampling.
  virtual void set_prefer_fractional_scale(bool enabled) { (void)enabled; }
  virtual void tick_privacy() {}

  // Optional persistent-keeper lifecycle hooks (aligned with Windows ldq-vdd-keeper).
  // Backends without a keeper simply close normally.
  virtual void detach_on_disconnect() { close(); }
  virtual void release_on_disconnect() { close(); }
  virtual bool lock_and_release_on_disconnect() {
    close();
    return false;
  }
  virtual bool handles_lock_on_disconnect() const { return false; }
  virtual void sync_keeper_policy(
      bool privacy,
      bool extend,
      bool lock_on_disconnect,
      uint32_t grace_ms,
      uint32_t req_w,
      uint32_t req_h,
      uint32_t req_fps) {
    (void)privacy;
    (void)extend;
    (void)lock_on_disconnect;
    (void)grace_ms;
    (void)req_w;
    (void)req_h;
    (void)req_fps;
  }

  virtual void inject_key_scancode(
      uint16_t scancode,
      bool is_down,
      bool extended,
      bool has_numlock = false,
      bool desired_numlock_on = false) = 0;
  // Host display server auto-repeat delay in ms (used by KeyRepeatGuard to release
  // non-modifier keys before phantom server-side auto-repeat fires during network jitter).
  virtual uint32_t keyboard_repeat_delay_ms() const { return 500; }
  virtual void inject_mouse_move(uint16_t stream_x, uint16_t stream_y, uint32_t stream_w, uint32_t stream_h) = 0;
  virtual void inject_mouse_button(
      uint8_t button, bool is_down, uint16_t stream_x, uint16_t stream_y, uint32_t stream_w, uint32_t stream_h) = 0;
  virtual void inject_mouse_scroll(int16_t dx, int16_t dy) = 0;
  virtual void inject_ascii_text(const std::string& utf8) = 0;
  // Returns true if the backend natively injected non-ASCII UTF-8 text without touching the clipboard.
  virtual bool inject_unicode_text(const std::string& utf8) {
    (void)utf8;
    return false;
  }
  virtual void inject_paste_shortcut() = 0;
  virtual void inject_special_action(uint8_t action) = 0;
  virtual void release_all_held_inputs() = 0;

  // Native compositor clipboard support (e.g. Mutter RemoteDesktop D-Bus clipboard on Wayland).
  virtual bool has_native_clipboard() const { return false; }
  virtual bool start_native_clipboard(ClipboardChangeCallback on_local_change) {
    (void)on_local_change;
    return false;
  }
  virtual void stop_native_clipboard() {}
  virtual void apply_remote_clipboard(const std::string& utf8) { (void)utf8; }
  virtual void paste_unicode_via_native_clipboard(const std::string& utf8) { (void)utf8; }
};

}  // namespace ldq::linux_streamer
