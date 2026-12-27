#pragma once

#include "display_backend.hpp"
#include "privacy_manager.hpp"
#include "wayland_clipboard_sync.hpp"

#include <atomic>
#include <condition_variable>
#include <cstdint>
#include <mutex>
#include <set>
#include <string>
#include <thread>
#include <unordered_map>
#include <vector>

struct _GMainContext;
struct _GMainLoop;
struct _GDBusConnection;
struct _GVariant;
struct pw_thread_loop;
struct pw_context;
struct pw_core;
struct pw_stream;
struct spa_hook;
struct spa_pod;

namespace ldq::linux_streamer {

// Generic Wayland display/input/clipboard backend powered by standard XDG Desktop Portal
// (org.freedesktop.portal.RemoteDesktop + ScreenCast + Clipboard + PipeWire).
// Works across KDE Plasma 6, Hyprland, Sway/wlroots, COSMIC, GNOME, and other portals.
// When kscreen-doctor is available (KDE Plasma), also supports display enumeration,
// fractional scaling, and mode switching without recreating the Portal session.
class WaylandPortalBackend final : public IDisplayBackend {
 public:
  WaylandPortalBackend() = default;
  ~WaylandPortalBackend() override;

  WaylandPortalBackend(const WaylandPortalBackend&) = delete;
  WaylandPortalBackend& operator=(const WaylandPortalBackend&) = delete;

  const char* backend_name() const override { return "wayland-portal"; }
  void set_cancel_checker(CancelCheckCallback cb) override { cancel_checker_ = std::move(cb); }
  void set_consent_wait_callback(ConsentWaitCallback cb) override { consent_wait_cb_ = std::move(cb); }
  bool open(const std::string& display_name = "") override;
  void close() override;

  std::vector<DisplayDescriptor> enumerate_displays() const override;
  bool select_display(const std::string& display_id) override;
  bool try_set_display_mode(const std::string& display_id, uint32_t width, uint32_t height) override;
  void restore_original_mode() override;
  bool has_saved_mode() const override { return has_saved_mode_; }
  bool try_set_display_scale(int scale_percent) override;
  void restore_original_scale() override;
  bool has_saved_scale() const override { return has_saved_scale_; }
  bool can_resize_display() const override { return has_kscreen_; }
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
  void set_privacy_screen(bool enabled) override;
  void tick_privacy() override;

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

  bool has_native_clipboard() const override { return clipboard_enabled_ || wl_clip_available_; }
  bool start_native_clipboard(ClipboardChangeCallback on_local_change) override;
  void stop_native_clipboard() override;
  void apply_remote_clipboard(const std::string& utf8) override;
  void paste_unicode_via_native_clipboard(const std::string& utf8) override;

  // PipeWire C callback trampolines.
  static void on_pw_param_changed(void* userdata, uint32_t id, const spa_pod* param);
  static void on_pw_process(void* userdata);
  static void on_pw_state_changed(void* userdata, int old_state, int state, const char* err);

 private:
  struct KScreenMode {
    std::string id;
    uint32_t width = 0;
    uint32_t height = 0;
    int refresh_hz = 60;
  };

  struct KScreenOutput {
    std::string name;
    bool enabled = false;
    bool connected = false;
    int priority = 0;
    int x = 0;
    int y = 0;
    uint32_t width = 0;
    uint32_t height = 0;
    double scale = 1.0;
    int rotation = 1;  // KScreen Rotation enum: 1=None, 2=Left, 4=Inverted, 8=Right
    std::string current_mode_id;
    std::string preferred_mode_id;
    std::vector<KScreenMode> modes;
  };

  struct PortalStreamInfo {
    uint32_t node_id = 0;
    int pos_x = 0;
    int pos_y = 0;
    uint32_t width = 0;
    uint32_t height = 0;
    uint32_t source_type = 1;
    std::string output_id;
  };

  struct PendingRequest {
    std::mutex mu;
    std::condition_variable cv;
    bool done = false;
    uint32_t response = 2;
    _GVariant* results = nullptr;
    std::string request_path;
  };

  // D-Bus lifecycle & Portal request helper.
  void dbus_thread_main();
  uint32_t subscribe_on_dbus_thread(
      const char* sender,
      const char* iface,
      const char* member,
      const char* object_path,
      void* callback,
      void* user_data,
      void (*free_fn)(void*));
  bool probe_portal_capabilities();
  bool call_portal_request(
      const char* iface,
      const char* method,
      const std::string& session_handle,
      const char* parent_window,
      _GVariant* options_dict,
      int timeout_ms,
      uint32_t& out_response,
      _GVariant*& out_results);
  bool open_pipewire_remote_fd(int& out_fd);
  bool ensure_session_started(bool allow_virtual, uint32_t fps);
  bool start_portal_session_once(bool allow_virtual, const std::string& restore_token, bool& out_token_rejected);
  void close_portal_session();

  bool connect_pipewire_fd(int pw_fd, uint32_t node_id, uint32_t fps);
  void disconnect_pipewire();
  void handle_pw_param_changed(uint32_t id, const spa_pod* param);
  void handle_pw_process();

  // D-Bus signal handlers.
  void on_session_closed();
  void on_clipboard_signal(const char* signal_name, _GVariant* params);
  void handle_selection_owner_changed(_GVariant* params);
  void handle_selection_transfer(const std::string& mime_type, uint32_t serial);
  void read_remote_selection_async(const std::string& mime_type);
  void write_selection_async(uint32_t serial, std::string data);
  void set_clipboard_internal(const std::string& utf8, bool suppress_echo);

  // Restore token persistence.
  static std::string restore_token_path();
  static std::string load_restore_token();
  static void save_restore_token(const std::string& token);
  static void clear_restore_token();

  // Optional KDE KScreen display helper.
  bool query_kscreen_outputs(std::vector<KScreenOutput>& out) const;
  void resolve_kscreen_native_info(
      const KScreenOutput& o,
      uint32_t cur_w,
      uint32_t cur_h,
      uint32_t& out_nat_w,
      uint32_t& out_nat_h,
      int& out_nat_scale_pct) const;
  void refresh_active_display_from_kscreen();
  bool apply_kscreen_scale(const std::string& output_name, double scale) const;
  bool apply_kscreen_mode(const std::string& output_name, const std::string& mode_id, int rotation = 0) const;

  bool map_stream_to_pointer(uint16_t sx, uint16_t sy, uint32_t sw, uint32_t sh, double& px, double& py) const;
  bool is_cancelled() const;
  static std::string normalize_utf8(const std::string& raw);

  CancelCheckCallback cancel_checker_;
  ConsentWaitCallback consent_wait_cb_;

  // D-Bus / GLib event loop state.
  std::thread dbus_thread_;
  std::mutex dbus_init_mu_;
  std::condition_variable dbus_init_cv_;
  bool dbus_init_done_ = false;
  bool dbus_init_ok_ = false;
  std::atomic<bool> shutting_down_{false};
  std::atomic<bool> session_lost_{false};
  std::atomic<bool> pw_tearing_down_{false};

  _GMainContext* gctx_ = nullptr;
  _GMainLoop* gloop_ = nullptr;
  _GDBusConnection* bus_ = nullptr;
  std::string bus_sender_sanitized_;
  std::atomic<uint64_t> token_seq_{0};

  // Discovered portal capabilities.
  uint32_t sc_version_ = 0;
  uint32_t sc_source_types_ = 0;
  uint32_t sc_cursor_modes_ = 0;
  uint32_t rd_version_ = 0;
  uint32_t rd_device_types_ = 0;
  bool portal_has_clipboard_ = false;

  // Active portal session.
  std::string session_handle_;
  uint32_t sub_session_closed_ = 0;
  uint32_t sub_clip_owner_ = 0;
  uint32_t sub_clip_xfer_ = 0;
  bool session_started_ = false;
  uint32_t approved_devices_ = 0;
  PortalStreamInfo active_stream_{};
  // Bounds cached by the xdg-desktop-portal frontend from RemoteDesktop.Start().
  uint32_t portal_stream_w_ = 0;
  uint32_t portal_stream_h_ = 0;
  std::mutex active_req_mu_;
  std::string active_req_path_;

  // PipeWire state (connected through Portal OpenPipeWireRemote FD).
  pw_thread_loop* pw_loop_ = nullptr;
  pw_context* pw_ctx_ = nullptr;
  pw_core* pw_core_ = nullptr;
  pw_stream* pw_stream_ = nullptr;
  spa_hook* pw_stream_listener_ = nullptr;
  uint32_t pw_fps_ = 60;

  std::mutex fmt_mu_;
  std::condition_variable fmt_cv_;
  uint32_t negotiated_w_ = 0;
  uint32_t negotiated_h_ = 0;
  uint32_t negotiated_fmt_ = 0;
  uint64_t format_gen_ = 0;

  // Double-buffered video frame.
  std::mutex frame_mu_;
  std::vector<uint8_t> latest_frame_;
  std::vector<uint8_t> out_frame_;
  uint32_t frame_w_ = 0;
  uint32_t frame_h_ = 0;
  int frame_stride_ = 0;
  bool frame_dirty_ = false;

  // Cursor state from SPA_META_Cursor.
  std::mutex cur_mu_;
  bool cur_has_data_ = false;
  bool cur_visible_ = false;
  bool cur_pos_dirty_ = false;
  bool cur_shape_dirty_ = false;
  int cur_x_ = 0;
  int cur_y_ = 0;
  uint16_t cur_w_ = 0;
  uint16_t cur_h_ = 0;
  uint16_t cur_hot_x_ = 0;
  uint16_t cur_hot_y_ = 0;
  uint32_t cur_hash_ = 0;
  uint64_t cur_empty_since_ms_ = 0;
  std::vector<uint8_t> cur_rgba_;
  int last_sent_cur_x_ = -1;
  int last_sent_cur_y_ = -1;
  uint32_t last_sent_cur_hash_ = 0;
  bool last_sent_cur_visible_ = false;

  // Display / KScreen state.
  bool privacy_screen_enabled_ = false;
  bool privacy_last_screensaver_ = false;
  ldq::linux_privacy::PrivacyFileStamp privacy_conf_stamp_{};
  ldq::linux_privacy::PrivacyFileStamp privacy_json_stamp_{};
  PrivacyCurtainClient privacy_curtain_;

  bool has_kscreen_ = false;
  mutable std::mutex disp_mu_;
  DisplayDescriptor active_disp_{};
  mutable std::unordered_map<std::string, int> baseline_scale_pct_;
  std::atomic<double> active_scale_{1.0};
  std::atomic<double> coord_w_{0.0};
  std::atomic<double> coord_h_{0.0};
  bool has_saved_scale_ = false;
  std::string saved_scale_output_;
  double saved_scale_val_ = 1.0;
  bool has_saved_mode_ = false;
  std::string saved_mode_output_;
  std::string saved_mode_id_;
  int saved_mode_rotation_ = 1;
  uint32_t saved_mode_w_ = 0;
  uint32_t saved_mode_h_ = 0;
  std::atomic<int> active_rotation_{1};

  // Input tracking.
  std::mutex inp_mu_;
  std::set<int32_t> held_keys_;
  std::set<int32_t> held_buttons_;
  int scroll_accum_x_ = 0;
  int scroll_accum_y_ = 0;
  bool kde_fake_input_scroll_bug_ = false;

  // Portal Clipboard state (with native Wayland ext-data-control-v1 fallback when Portal clipboard=0).
  bool clipboard_enabled_ = false;
  bool wl_clip_available_ = false;
  WaylandClipboardSync wl_clip_;
  std::mutex clip_mu_;
  ClipboardChangeCallback clip_cb_;
  std::string owned_clip_text_;
  std::string last_sent_clip_text_;
  uint64_t clip_suppress_until_ms_ = 0;
  uint64_t clip_gen_ = 0;
  std::mutex clip_worker_mu_;
  std::condition_variable clip_worker_cv_;
  int active_clip_workers_ = 0;
};

}  // namespace ldq::linux_streamer
