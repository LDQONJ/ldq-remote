#pragma once

#include "display_backend.hpp"
#include "privacy_manager.hpp"

#include <atomic>
#include <condition_variable>
#include <cstdint>
#include <mutex>
#include <set>
#include <string>
#include <thread>
#include <vector>

struct _GMainContext;
struct _GMainLoop;
struct _GDBusConnection;
struct _GVariant;
struct pw_thread_loop;
struct pw_stream;
struct pw_stream_events;
struct spa_pod;

namespace ldq::linux_streamer {

class WaylandMutterBackend final : public IDisplayBackend {
 public:
  WaylandMutterBackend() = default;
  ~WaylandMutterBackend() override;

  WaylandMutterBackend(const WaylandMutterBackend&) = delete;
  WaylandMutterBackend& operator=(const WaylandMutterBackend&) = delete;

  const char* backend_name() const override { return "wayland-mutter"; }
  bool open(const std::string& display_name = "") override;
  void close() override;

  std::vector<DisplayDescriptor> enumerate_displays() const override;
  bool select_display(const std::string& display_id) override;
  bool try_set_display_mode(const std::string& display_id, uint32_t width, uint32_t height) override;
  void restore_original_mode() override;
  bool has_saved_mode() const override { return has_saved_config_; }
  bool try_set_display_scale(int scale_percent) override;
  void restore_original_scale() override;
  bool has_saved_scale() const override { return has_saved_config_; }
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
  bool is_session_lost() const override { return session_lost_.load(); }
  bool was_open_failed_locked() const override { return open_failed_locked_.load(); }
  void set_stay_open_when_locked(bool enabled) override { stay_open_when_locked_.store(enabled); }
  void set_privacy_screen(bool enabled) override;
  void tick_privacy() override;

  // Persistent-keeper integration helpers.
  bool has_active_session() const { return session_started_.load(); }
  bool is_virtual_session_active() const { return session_started_.load() && stream_is_virtual_.load(); }
  bool is_privacy_active() const { return privacy_screen_enabled_.load() && stream_is_virtual_.load(); }
  bool is_curtain_visible() const { return privacy_curtain_.is_visible(); }
  bool is_session_inhibited() const { return session_inhibited_.load(); }
  bool last_error_was_locked() const { return last_error_locked_.load(); }
  bool is_unlock_settled() const;
  bool is_in_lock_cooldown() const;
  bool has_pending_unlock_restore() const { return pending_unlock_restore_.load(); }
  void refresh_lock_state();
  void handle_session_lost_standby();
  void reset_after_session_loss();
  void perform_deferred_unlock_restore();
  std::string virtual_connector() const;
  void set_capture_paused(bool paused) { capture_paused_.store(paused); }
  void set_display_backup_path(const std::string& path);
  static bool restore_display_from_backup_file(const std::string& path);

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

  bool has_native_clipboard() const override { return clipboard_enabled_; }
  bool start_native_clipboard(ClipboardChangeCallback on_local_change) override;
  void stop_native_clipboard() override;
  void apply_remote_clipboard(const std::string& utf8) override;
  void paste_unicode_via_native_clipboard(const std::string& utf8) override;

  // PipeWire C callback trampolines (invoked from pw_stream_events).
  static void on_pw_param_changed(void* userdata, uint32_t id, const spa_pod* param);
  static void on_pw_process(void* userdata);
  static void on_pw_state_changed(void* userdata, int old_state, int state, const char* err);

 private:
  struct ModeInfo {
    std::string id;
    uint32_t width = 0;
    uint32_t height = 0;
    double refresh = 60.0;
    double pref_scale = 1.0;
    std::vector<double> supported_scales;
    bool is_current = false;
    bool is_preferred = false;
  };

  struct MonitorInfo {
    std::string connector;
    std::string vendor;
    std::string product;
    std::string serial;
    std::string display_name;
    bool is_builtin = false;
    std::vector<ModeInfo> modes;
  };

  struct LogicalMonitorInfo {
    int x = 0;
    int y = 0;
    double scale = 1.0;
    uint32_t transform = 0;
    bool primary = false;
    std::vector<std::string> connectors;
  };

  struct DisplayState {
    uint32_t serial = 0;
    int layout_mode = 2;  // Mutter DisplayConfig enum: 1=logical, 2=physical
    std::string renderer;
    std::vector<MonitorInfo> monitors;
    std::vector<LogicalMonitorInfo> logical_monitors;
  };

  bool query_display_state(DisplayState& out) const;
  bool apply_monitors_config(
      uint32_t serial,
      const std::vector<std::pair<LogicalMonitorInfo, std::vector<std::pair<std::string, std::string>>>>& layout) const;
  bool apply_single_monitor_config(
      const std::string& connector,
      const std::string& mode_id,
      double scale,
      uint32_t transform = 0) const;
  bool get_mutter_power_save_mode(int& out_mode) const;
  bool set_mutter_power_save_mode(int mode) const;
  bool pulse_mutter_power_save_mode(const std::vector<std::string>& phys_conns);
  bool is_gnome_overlay_available() const;
  bool gnome_overlay_show(
      const std::string& mode,
      const std::string& conf_path,
      const std::vector<std::string>& phys_conns,
      uint32_t& out_count,
      uint32_t& out_seq) const;
  bool gnome_overlay_ping(bool& out_active, uint32_t& out_count, std::string& out_mode, uint32_t& out_seq) const;
  bool gnome_overlay_get_state_json(std::string& out_json) const;
  bool wait_gnome_overlay_committed(
      const std::vector<ldq::linux_privacy::PhysicalMonitorSpec>& expected_specs,
      uint32_t base_seq,
      int timeout_ms) const;
  bool verify_applied_physical_layout(
      const std::vector<std::pair<LogicalMonitorInfo, std::vector<std::pair<std::string, std::string>>>>& layout,
      int timeout_ms) const;
  void gnome_overlay_hide() const;
  bool gnome_overlay_evacuate_windows(const std::string& target_conn, uint32_t& out_moved) const;
  bool build_virtual_plus_physical_layout(
      const DisplayState& cur,
      const std::string& vconn,
      const std::string& vmode_id,
      uint32_t v_phys_w,
      uint32_t v_phys_h,
      double vscale,
      std::vector<std::pair<LogicalMonitorInfo, std::vector<std::pair<std::string, std::string>>>>& out_layout,
      std::vector<ldq::linux_privacy::PhysicalMonitorSpec>& out_phys_specs) const;
  bool apply_virtual_plus_physical_layout(
      const std::string& vconn,
      const std::string& vmode_id,
      uint32_t v_phys_w,
      uint32_t v_phys_h,
      double vscale,
      std::vector<ldq::linux_privacy::PhysicalMonitorSpec>& out_phys_specs) const;
  std::vector<std::string> collect_saved_physical_connectors() const;
  void apply_privacy_state_for_virtual(
      const std::string& vconn,
      const std::string& vmode_id,
      uint32_t aligned_w,
      uint32_t aligned_h,
      double chosen_sc);
  void save_initial_display_config_once(const DisplayState& st, bool allow_refresh = false);
  void save_display_backup_to_disk(const DisplayState& st, int power_save_mode) const;
  void remove_display_backup_file() const;
  void restore_saved_display_config();
  bool ensure_fractional_scaling_enabled(double target_scale);
  void restore_saved_experimental_features();
  bool query_screensaver_active(bool& out_active) const;
  void schedule_monitors_changed_reconcile();
  void handle_monitors_changed_timer();
  static bool extract_monitor_layout_state(
      const DisplayState& st,
      const std::string& connector,
      double& out_scale,
      uint32_t& out_w,
      uint32_t& out_h,
      bool& out_sole_logical);

  bool ensure_sessions_started(bool want_virtual, const std::string& connector, uint32_t target_w, uint32_t target_h, uint32_t fps);
  void stop_sessions();
  bool connect_pipewire(uint32_t node_id, bool fixed_size, uint32_t target_w, uint32_t target_h, uint32_t fps);
  bool resize_pipewire_virtual(uint32_t target_w, uint32_t target_h, uint32_t fps);
  void disconnect_pipewire();

  void dbus_thread_main();
  void on_dbus_signal(
      const char* sender,
      const char* path,
      const char* iface,
      const char* signal_name,
      _GVariant* params);
  void handle_selection_owner_changed(_GVariant* params);
  void handle_selection_transfer(const std::string& mime_type, uint32_t serial);
  void handle_rd_properties_changed(_GVariant* params);
  void read_remote_selection_async(const std::string& mime_type);
  void write_selection_async(uint32_t serial, std::string data);

  void handle_pw_param_changed(uint32_t id, const spa_pod* param);
  void handle_pw_process();

  static bool is_virtual_monitor_info(const MonitorInfo& m);
  static bool is_remote_virtual_monitor_info(const MonitorInfo& m);
  static double pick_closest_scale(const std::vector<double>& supported, double target);
  static void align_virtual_dimensions_for_scale(uint32_t req_w, uint32_t req_h, int scale_pct, uint32_t& out_w, uint32_t& out_h);
  static std::string normalize_utf8(const std::string& raw);

  bool map_stream_to_pointer(uint16_t sx, uint16_t sy, uint32_t sw, uint32_t sh, double& px, double& py) const;
  bool is_numlock_on() const;
  void set_clipboard_internal(const std::string& utf8, bool suppress_echo);

  // D-Bus thread and session state.
  std::thread dbus_thread_;
  std::mutex dbus_init_mu_;
  std::condition_variable dbus_init_cv_;
  bool dbus_init_done_ = false;
  bool dbus_init_ok_ = false;
  std::atomic<bool> shutting_down_{false};
  std::atomic<bool> session_lost_{false};
  std::atomic<bool> pw_tearing_down_{false};
  std::atomic<bool> stay_open_when_locked_{false};
  std::atomic<bool> session_locked_{false};
  std::atomic<bool> session_inhibited_{false};
  std::atomic<bool> open_failed_locked_{false};
  std::atomic<bool> last_error_locked_{false};
  std::atomic<bool> pending_unlock_restore_{false};
  std::atomic<uint64_t> lock_cooldown_until_ms_{0};
  std::atomic<uint64_t> unlock_settle_until_ms_{0};
  bool display_probed_ = false;

  _GMainContext* gctx_ = nullptr;
  _GMainLoop* gloop_ = nullptr;
  _GDBusConnection* bus_ = nullptr;
  uint32_t sub_pw_added_ = 0;
  uint32_t sub_rd_closed_ = 0;
  uint32_t sub_sel_owner_ = 0;
  uint32_t sub_sel_xfer_ = 0;
  uint32_t sub_rd_props_ = 0;
  uint32_t sub_mon_changed_ = 0;
  uint32_t sub_screensaver_ = 0;
  uint32_t mon_reconcile_timer_id_ = 0;

  std::string rd_session_path_;
  std::string rd_session_id_;
  std::string sc_session_path_;
  std::string sc_stream_path_;
  std::atomic<bool> session_started_{false};
  std::atomic<bool> stream_is_virtual_{false};
  std::atomic<bool> stream_is_virtual_atomic_{false};
  std::string stream_connector_;

  std::mutex node_mu_;
  std::condition_variable node_cv_;
  uint32_t pw_node_id_ = 0;
  bool pw_node_ready_ = false;

  // PipeWire thread loop & stream.
  pw_thread_loop* pw_loop_ = nullptr;
  pw_stream* pw_stream_ = nullptr;
  uint32_t pw_fps_ = 60;
  std::mutex fmt_mu_;
  std::condition_variable fmt_cv_;
  uint32_t negotiated_w_ = 0;
  uint32_t negotiated_h_ = 0;
  uint32_t negotiated_fmt_ = 0;
  uint64_t format_gen_ = 0;

  // Captured video frame double buffer.
  std::atomic<bool> capture_paused_{false};
  std::mutex frame_mu_;
  std::vector<uint8_t> latest_frame_;
  std::vector<uint8_t> out_frame_;
  uint32_t frame_w_ = 0;
  uint32_t frame_h_ = 0;
  int frame_stride_ = 0;
  uint32_t out_frame_w_ = 0;
  uint32_t out_frame_h_ = 0;
  int out_frame_stride_ = 0;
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

  // Display state & restore snapshot.
  mutable std::mutex disp_mu_;
  DisplayDescriptor active_disp_{};
  std::atomic<double> active_scale_{1.0};
  std::atomic<uint32_t> active_phys_w_{0};
  std::atomic<uint32_t> active_phys_h_{0};
  std::atomic<uint64_t> monitors_changed_gen_{0};
  std::string desired_vconn_;
  std::string desired_vmode_;
  double desired_vscale_ = 1.0;
  bool desired_vsole_ = true;
  uint64_t enforce_vconfig_until_ms_ = 0;
  int enforce_vconfig_retries_ = 0;
  bool headless_virtual_host_ = false;
  bool has_saved_config_ = false;
  DisplayState saved_config_{};
  bool has_saved_experimental_features_ = false;
  std::vector<std::string> saved_experimental_features_;
  std::string display_backup_path_;

  // Privacy screen state.
  std::atomic<bool> privacy_screen_enabled_{false};
  std::atomic<bool> privacy_applied_initialized_{false};
  bool privacy_applied_screensaver_ = false;
  bool privacy_fallback_black_ = false;
  std::atomic<bool> privacy_frozen_screensaver_{false};
  bool privacy_used_powersave_pulse_ = false;
  bool privacy_using_gnome_overlay_ = false;
  bool privacy_overlay_missing_logged_ = false;
  mutable bool gnome_evacuate_unsupported_ = false;
  uint64_t last_privacy_mon_gen_ = 0;
  uint64_t last_privacy_heal_ms_ = 0;
  ldq::linux_privacy::PrivacyFileStamp privacy_conf_stamp_{};
  ldq::linux_privacy::PrivacyFileStamp privacy_json_stamp_{};
  std::string privacy_applied_conf_content_;
  PrivacyCurtainClient privacy_curtain_;

  // Input state.
  std::mutex inp_mu_;
  std::set<uint32_t> held_keys_;
  std::set<int32_t> held_buttons_;
  int scroll_accum_x_ = 0;
  int scroll_accum_y_ = 0;
  std::atomic<bool> numlock_known_{false};
  std::atomic<bool> numlock_state_{false};

  // Native Wayland clipboard state.
  bool clipboard_enabled_ = false;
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
