#pragma once

#include <X11/Xlib.h>
#include <X11/extensions/XShm.h>
#include <X11/extensions/Xdamage.h>
#include <X11/extensions/Xrandr.h>
#include <cstdint>
#include <mutex>
#include <set>
#include <string>
#include <sys/shm.h>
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

class X11Backend {
 public:
  X11Backend() = default;
  ~X11Backend();

  X11Backend(const X11Backend&) = delete;
  X11Backend& operator=(const X11Backend&) = delete;

  bool open(const std::string& display_name = "");
  void close();

  std::vector<DisplayDescriptor> enumerate_displays() const;
  bool select_display(const std::string& display_id);
  bool try_set_display_mode(const std::string& display_id, uint32_t width, uint32_t height);
  void restore_original_mode();
  bool has_saved_mode() const { return has_saved_mode_; }
  bool try_set_display_scale(int scale_percent);
  void restore_original_scale();
  bool has_saved_scale() const { return has_saved_scale_; }
  bool can_resize_display() const { return resize_supported_; }
  const DisplayDescriptor& active_display() const { return active_disp_; }
  CursorMetrics query_cursor_metrics() const;

  bool capture_frame(CapturedFrame& out);
  bool poll_cursor(uint32_t stream_w, uint32_t stream_h, CursorUpdate& out);
  void reset_cursor_tracking();

  void inject_key_scancode(
      uint16_t scancode,
      bool is_down,
      bool extended,
      bool has_numlock = false,
      bool desired_numlock_on = false);
  void inject_mouse_move(uint16_t stream_x, uint16_t stream_y, uint32_t stream_w, uint32_t stream_h);
  void inject_mouse_button(uint8_t button, bool is_down, uint16_t stream_x, uint16_t stream_y, uint32_t stream_w, uint32_t stream_h);
  void inject_mouse_scroll(int16_t dx, int16_t dy);
  void inject_ascii_text(const std::string& utf8);
  void inject_paste_shortcut();
  void inject_special_action(uint8_t action);
  void release_all_held_inputs();
  bool is_focused_window_terminal();

  int x11_fd() const;
  bool has_shm() const { return shm_attached_; }
  bool has_damage() const { return damage_ != 0; }

 private:
  bool init_capture_resources();
  void destroy_capture_resources();
  void destroy_created_modes();
  void drain_damage_events();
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

  Display* cap_dpy_ = nullptr;
  Display* inp_dpy_ = nullptr;
  Window root_ = 0;
  int screen_ = 0;
  std::string display_name_;

  DisplayDescriptor active_disp_{};
  bool use_xfixes_ = false;
  bool use_xtest_ = false;
  bool use_xdamage_ = false;
  int damage_event_base_ = 0;
  int xfixes_event_base_ = 0;
  Damage damage_ = 0;
  bool damage_dirty_ = true;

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

  bool shm_attached_ = false;
  bool shm_disabled_ = false;
  XShmSegmentInfo shm_info_{};
  XImage* shm_img_ = nullptr;
  XImage* fallback_img_ = nullptr;
  std::vector<uint8_t> prev_frame_buf_;
  uint32_t prev_frame_w_ = 0;
  uint32_t prev_frame_h_ = 0;
  bool has_prev_frame_ = false;

  std::mutex inp_mu_;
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
