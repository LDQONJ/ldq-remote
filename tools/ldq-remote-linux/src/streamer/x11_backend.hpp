#pragma once

#include "display_backend.hpp"
#include "privacy_config.hpp"
#include "privacy_manager.hpp"
#include "x11_display_config.hpp"

#include <X11/Xlib.h>
#include <X11/extensions/XShm.h>
#include <X11/extensions/Xdamage.h>
#include <X11/extensions/Xrandr.h>
#include <cstdint>
#include <mutex>
#include <set>
#include <string>
#include <sys/shm.h>
#include <unordered_map>
#include <vector>

namespace ldq::linux_streamer {

class X11Backend final : public IDisplayBackend {
 public:
  X11Backend() = default;
  ~X11Backend() override;

  X11Backend(const X11Backend&) = delete;
  X11Backend& operator=(const X11Backend&) = delete;

  const char* backend_name() const override { return "x11"; }
  void set_vdd_ctl_fd(int fd) { vdd_ctl_fd_ = fd; }
  bool open(const std::string& display_name = "") override;
  void close() override;
  bool lock_and_release_on_disconnect() override;
  bool handles_lock_on_disconnect() const override { return vdd_acquired_; }

  std::vector<DisplayDescriptor> enumerate_displays() const override;
  bool select_display(const std::string& display_id) override;
  bool try_set_display_mode(const std::string& display_id, uint32_t width, uint32_t height) override;
  void restore_original_mode() override;
  bool has_saved_mode() const override { return has_saved_mode_; }
  bool try_set_display_scale(int scale_percent) override;
  void restore_original_scale() override;
  bool has_saved_scale() const override { return has_saved_scale_; }
  bool can_resize_display() const override;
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
  const DisplayDescriptor& active_display() const override { return active_disp_; }
  CursorMetrics query_cursor_metrics() const override;

  bool capture_frame(CapturedFrame& out) override;
  bool poll_cursor(uint32_t stream_w, uint32_t stream_h, CursorUpdate& out) override;
  void reset_cursor_tracking() override;

  void inject_key_scancode(
      uint16_t scancode,
      bool is_down,
      bool extended,
      bool has_numlock = false,
      bool desired_numlock_on = false) override;
  uint32_t keyboard_repeat_delay_ms() const override;
  void inject_mouse_move(uint16_t stream_x, uint16_t stream_y, uint32_t stream_w, uint32_t stream_h) override;
  void inject_mouse_button(uint8_t button, bool is_down, uint16_t stream_x, uint16_t stream_y, uint32_t stream_w, uint32_t stream_h) override;
  void inject_mouse_scroll(int16_t dx, int16_t dy) override;
  void inject_ascii_text(const std::string& utf8) override;
  void inject_paste_shortcut() override;
  void inject_special_action(uint8_t action) override;
  void release_all_held_inputs() override;
  bool is_focused_window_terminal();

  int x11_fd() const;
  bool has_shm() const { return shm_attached_; }
  bool has_damage() const override { return damage_ != 0; }
  bool poll_topology_changed(const std::string& preferred_display_id) override;
  void set_privacy_screen(bool enabled) override;
  void set_prefer_fractional_scale(bool enabled) override { prefer_fractional_scale_ = enabled; }
  void tick_privacy() override;

 private:
  struct SavedXrrOutputState {
    RROutput output = None;
    RRCrtc crtc = None;
    RRMode mode = None;
    Rotation rotation = RR_Rotate_0;
    int x = 0;
    int y = 0;
    uint32_t width = 0;
    uint32_t height = 0;
    bool primary = false;
  };

  bool init_capture_resources();
  void destroy_capture_resources();
  void destroy_created_modes();
  void drain_damage_events();
  bool is_greeter_session() const;
  bool send_vdd_ctl_cmd(const std::string& cmd, std::string& reply);
  void ensure_sink_providers_bound();
  std::set<RROutput> snapshot_connected_outputs();
  RROutput find_virtual_xrandr_output(
      const std::string& kind,
      const std::string& drm_conn,
      const std::set<RROutput>& prev_connected,
      std::string& out_name);
  RRMode ensure_vdd_mode_on_output(RROutput output, uint32_t w, uint32_t h, int target_hz);
  void snapshot_physical_topology_once();
  bool apply_vdd_layout(
      uint32_t vw,
      uint32_t vh,
      int target_hz,
      int target_ui_scale,
      bool want_blackout,
      bool want_curtain,
      int& out_vx,
      int& out_vy,
      uint32_t& out_vw,
      uint32_t& out_vh,
      int& out_applied_ui_scale,
      std::vector<ldq::linux_privacy::PhysicalMonitorSpec>& out_phys_specs);
  bool apply_vdd_layout_xrandr(
      uint32_t vw,
      uint32_t vh,
      RRMode vmode,
      bool want_blackout,
      bool want_curtain,
      std::vector<ldq::linux_privacy::PhysicalMonitorSpec>& out_phys_specs);
  bool restore_saved_xrandr_topology();
  bool activate_or_update_virtual_display(uint32_t req_w, uint32_t req_h, uint32_t fps, int target_scale_percent);
  void teardown_virtual_display();
  void refresh_vdd_privacy_mode(bool force);
  std::vector<DisplayDescriptor> enumerate_live_xrandr_displays() const;
  bool apply_screen_and_crtc(
      XRRScreenResources* res,
      RRCrtc crtc,
      RRMode mode,
      Rotation rotation,
      int crtc_x,
      int crtc_y,
      uint32_t mode_w,
      uint32_t mode_h,
      const std::vector<RROutput>& outputs,
      int fb_w,
      int fb_h,
      int mm_w,
      int mm_h,
      bool allow_disable_fallback);
  bool map_stream_to_root(uint16_t sx, uint16_t sy, uint32_t sw, uint32_t sh, int& rx, int& ry) const;
  unsigned int resolve_x11_keycode_locked(uint16_t scancode, bool extended) const;

  Display* cap_dpy_ = nullptr;
  Display* inp_dpy_ = nullptr;
  Window root_ = 0;
  int screen_ = 0;
  std::string display_name_;

  DisplayDescriptor active_disp_{};
  bool use_xfixes_ = false;
  bool use_xtest_ = false;
  bool use_xdamage_ = false;
  bool use_xrandr_ = false;
  int damage_event_base_ = 0;
  int xfixes_event_base_ = 0;
  int xrandr_event_base_ = 0;
  Damage damage_ = 0;
  bool damage_dirty_ = true;
  bool topology_dirty_ = false;
  int64_t last_topology_poll_ms_ = 0;

  bool has_saved_mode_ = false;
  RRCrtc saved_crtc_ = 0;
  RRMode saved_mode_ = 0;
  Rotation saved_rotation_ = RR_Rotate_0;
  int saved_x_ = 0;
  int saved_y_ = 0;
  int saved_screen_w_ = 0;
  int saved_screen_h_ = 0;
  int saved_mm_w_ = 0;
  int saved_mm_h_ = 0;
  std::vector<RROutput> saved_outputs_;
  std::vector<std::pair<RROutput, RRMode>> created_output_modes_;
  bool resize_supported_ = true;
  bool resize_fail_logged_ = false;

  bool has_saved_scale_ = false;
  bool has_saved_xft_dpi_ = false;
  double saved_xft_dpi_ = 96.0;
  bool has_saved_gsettings_scale_ = false;
  double saved_gsettings_scale_ = 1.0;
  int applied_scale_percent_ = 0;

  void apply_privacy_state(bool force);
  void restore_dpms_if_needed();
  void evacuate_windows_from_physical_monitors(bool force_now);
  bool is_single_virtual_output() const;
  bool has_active_prime_sink_output() const;
  void sync_server_cursor_visibility();
  void restore_server_cursor_if_hidden();

  struct EvacuateAtoms {
    bool initialized = false;
    Atom net_client_list = None;
    Atom net_current_desktop = None;
    Atom net_workarea = None;
    Atom net_wm_pid = None;
    Atom net_wm_window_type = None;
    Atom net_wm_state = None;
    Atom net_moveresize_window = None;
    Atom gtk_frame_extents = None;
    Atom net_frame_extents = None;
    Atom type_desktop = None;
    Atom type_dock = None;
    Atom type_splash = None;
    Atom type_notification = None;
    Atom type_tooltip = None;
    Atom type_combo = None;
    Atom type_dnd = None;
    Atom type_popup_menu = None;
    Atom type_dropdown_menu = None;
    Atom type_menu = None;
    Atom state_hidden = None;
    Atom state_skip_taskbar = None;
    Atom state_skip_pager = None;
    Atom state_max_horz = None;
    Atom state_max_vert = None;
    Atom state_fullscreen = None;
  };
  struct EvacuateCooldown {
    int64_t until_ms = 0;
    int attempts = 0;
  };
  EvacuateAtoms evac_atoms_{};
  std::unordered_map<Window, EvacuateCooldown> evacuate_cooldowns_;
  bool gnome_evacuate_unsupported_ = false;

  int vdd_ctl_fd_ = -1;  // borrowed fd from ldq-remote-service; not closed here
  X11MutterDisplayClient mutter_disp_;
  PrivacyCurtainClient privacy_curtain_;
  bool vdd_acquired_ = false;
  std::string vdd_kind_;
  std::string vdd_drm_conn_;
  std::string vdd_xrandr_name_;
  RROutput vdd_xrandr_output_ = None;
  uint32_t vdd_active_w_ = 0;
  uint32_t vdd_active_h_ = 0;
  uint32_t vdd_req_w_ = 0;
  uint32_t vdd_req_h_ = 0;
  int vdd_req_scale_pct_ = 0;
  bool vdd_req_fractional_scale_ = false;
  int vdd_mutter_ui_scale_ = 1;
  int vdd_effective_scale_pct_ = 100;
  uint32_t vdd_active_fps_ = 60;
  int vdd_req_mode_hz_ = 60;
  int vdd_applied_mode_hz_ = 60;
  bool vdd_blackout_active_ = false;
  bool vdd_curtain_active_ = false;
  bool vdd_used_mutter_ = false;
  bool vdd_pipeline_dirty_ = false;
  bool has_saved_vdd_topology_ = false;
  X11MutterState saved_mutter_state_{};
  std::vector<SavedXrrOutputState> saved_xrr_outputs_;
  int saved_xrr_fb_w_ = 0;
  int saved_xrr_fb_h_ = 0;
  int saved_xrr_mm_w_ = 0;
  int saved_xrr_mm_h_ = 0;
  std::vector<DisplayDescriptor> saved_physical_displays_;

  bool privacy_screen_enabled_ = false;
  bool prefer_fractional_scale_ = false;
  bool privacy_last_screensaver_ = false;
  bool privacy_screensaver_warned_ = false;
  bool privacy_greeter_warned_ = false;
  bool scale_physical_warned_ = false;
  bool dpms_forced_off_ = false;
  bool dpms_was_enabled_ = false;
  bool server_cursor_hidden_ = false;
  ldq::linux_privacy::PrivacyFileStamp privacy_conf_stamp_{};
  ldq::linux_privacy::PrivacyFileStamp privacy_json_stamp_{};

  bool shm_attached_ = false;
  bool shm_disabled_ = false;
  XShmSegmentInfo shm_info_{};
  XImage* shm_img_ = nullptr;
  XImage* fallback_img_ = nullptr;
  std::vector<uint8_t> prev_frame_buf_;
  uint32_t prev_frame_w_ = 0;
  uint32_t prev_frame_h_ = 0;
  bool has_prev_frame_ = false;
  int64_t last_shm_capture_ms_ = 0;

  mutable std::mutex inp_mu_;
  mutable uint32_t cached_repeat_delay_ms_ = 500;
  mutable int64_t last_repeat_delay_query_ms_ = 0;
  std::set<unsigned int> held_keys_;
  std::set<unsigned int> held_buttons_;
  int scroll_accum_x_ = 0;
  int scroll_accum_y_ = 0;

  int last_cur_x_ = -1;
  int last_cur_y_ = -1;
  uint32_t last_cur_hash_ = 0;
  unsigned long last_cur_serial_ = 0;
  uint64_t last_shape_check_ms_ = 0;
  uint16_t last_cur_w_ = 0;
  uint16_t last_cur_h_ = 0;
  uint16_t last_cur_hot_x_ = 0;
  uint16_t last_cur_hot_y_ = 0;
};

}  // namespace ldq::linux_streamer
