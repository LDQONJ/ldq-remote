#pragma once

#include "dxgi_capture.hpp"
#include "vdd_keeper_client.hpp"

#include <atomic>
#include <chrono>
#include <condition_variable>
#include <cstdint>
#include <map>
#include <mutex>
#include <string>
#include <thread>
#include <vector>

namespace ldq {

struct DisplayModeOption {
  uint32_t width = 0;
  uint32_t height = 0;
};

struct HostDisplayDescriptor {
  std::string id;
  std::wstring gdi_device;
  std::string name;
  bool is_virtual = false;
  bool is_primary = false;
  int pos_x = 0;
  int pos_y = 0;
  uint32_t width = 0;
  uint32_t height = 0;
  uint32_t native_width = 0;
  uint32_t native_height = 0;
  uint32_t scale_percent = 100;
  uint32_t native_scale_percent = 100;
  uint32_t refresh_rate = 60;
  std::vector<DisplayModeOption> modes;
};

struct SavedPhysicalOverride {
  std::string display_id;
  std::wstring gdi_device;
  bool mode_overridden = false;
  DEVMODEW saved_dm{};
  bool dpi_overridden = false;
  LUID saved_adapter{};
  UINT32 saved_source_id = 0;
  int32_t saved_dpi_rel = 0;
  uint32_t native_width = 0;
  uint32_t native_height = 0;
  uint32_t native_scale_percent = 100;
};

class VirtualDisplayManager {
 public:
  VirtualDisplayManager() = default;
  ~VirtualDisplayManager();

  VirtualDisplayManager(const VirtualDisplayManager&) = delete;
  VirtualDisplayManager& operator=(const VirtualDisplayManager&) = delete;

  static bool is_driver_ready();
  static bool ensure_driver_ready_with_recovery();
  static bool is_default_desktop_active();
  static bool is_privacy_screensaver_configured();
  static bool restore_backup_if_present();
  static void query_active_display_counts(size_t& out_physical, size_t& out_vdd);
  static void set_fast_shutdown(bool enabled);
  static bool is_fast_shutdown_active();
  static bool is_open_cooldown_active();
  static int run_window_clamp_self_test();
  static int run_vdd_restore_self_test();
  static int run_dpi_scale_self_test();
  static int run_extend_position_self_test();

  bool activate(
      uint32_t req_w,
      uint32_t req_h,
      uint32_t req_fps,
      bool privacy_mode,
      std::wstring& out_gdi_device,
      DesktopRect& out_rect,
      bool extend_mode = false,
      uint8_t extend_placement = 0);

  bool reconfigure(
      uint32_t req_w,
      uint32_t req_h,
      uint32_t req_fps,
      bool privacy_mode,
      std::wstring& out_gdi_device,
      DesktopRect& out_rect,
      bool extend_mode = false,
      uint8_t extend_placement = 0);

  bool activate_fallback(
      uint32_t req_w,
      uint32_t req_h,
      uint32_t req_fps,
      std::wstring& out_gdi_device,
      DesktopRect& out_rect,
      bool* out_mode_changed = nullptr,
      bool persist_missing_mode = true);

  bool reconfigure_fallback(
      uint32_t req_w,
      uint32_t req_h,
      uint32_t req_fps,
      std::wstring& out_gdi_device,
      DesktopRect& out_rect,
      bool* out_mode_changed = nullptr,
      bool persist_missing_mode = false);

  void deactivate();
  void deactivate_and_lock();
  void detach_for_keeper_hold();
  void release_stale_keeper_display_if_any();
  void sync_keeper_policy(
      bool privacy,
      bool extend,
      bool lock_on_disconnect,
      uint32_t grace_ms,
      uint32_t req_w,
      uint32_t req_h,
      uint32_t req_fps,
      bool ensure_connected_for_lock = false,
      bool curtain = false);
  bool is_keeper_backed() const { return keeper_backed_; }
  bool has_keeper_connection() const { return keeper_.is_connected(); }
  bool is_privacy_curtain_active() const { return privacy_curtain_active_; }
  size_t clamp_offscreen_windows_if_privacy();
  bool apply_display_scale_percent(const wchar_t* gdi_device, uint32_t scale_percent);
  void restore_display_scale_if_needed();

  std::vector<HostDisplayDescriptor> enumerate_displays(bool hide_physical_for_privacy) const;
  bool resolve_display_gdi(const std::string& display_id, std::wstring& out_gdi, bool* out_is_virtual = nullptr) const;
  std::string resolve_display_id_for_gdi(const std::wstring& gdi_device) const;
  bool apply_physical_display_mode(
      const std::string& display_id,
      uint32_t req_w,
      uint32_t req_h,
      uint32_t req_fps,
      std::wstring& out_gdi,
      bool* out_changed = nullptr);
  bool apply_physical_display_scale(const std::string& display_id, uint32_t scale_percent);
  void restore_all_physical_overrides();
  bool has_physical_overrides() const { return !physical_overrides_.empty(); }

  bool is_active() const { return vdd_index_ >= 0; }
  bool is_fallback_active() const { return fallback_active_; }
  bool has_fallback_virtual_display() const;
  bool is_privacy_active() const { return privacy_active_; }
  bool is_extend_active() const { return extend_active_; }
  bool is_primary_active() const;
  bool query_active_mode_size(uint32_t& out_w, uint32_t& out_h) const;
  const std::wstring& gdi_device() const { return vdd_gdi_device_; }
  const std::wstring& active_gdi_device() const { return is_active() ? vdd_gdi_device_ : fallback_gdi_device_; }

 private:
  bool open_and_start_keepalive();
  void stop_keepalive_and_close();
  bool replug_vdd_monitor();
  bool snapshot_physical_topology();
  bool apply_topology(bool privacy_mode, uint32_t req_w = 0, uint32_t req_h = 0);
  bool set_virtual_monitor_mode(uint32_t req_w, uint32_t req_h, uint32_t req_fps, bool set_primary, DesktopRect& out_rect);
  bool apply_fallback_display_mode(
      uint32_t req_w,
      uint32_t req_h,
      uint32_t req_fps,
      std::wstring& out_gdi_device,
      DesktopRect& out_rect,
      bool* out_mode_changed,
      bool persist_missing_mode);
  void restore_fallback_display_if_needed();
  void wait_topology_cooldown(int min_ms);
  bool find_vdd_target_path(DISPLAYCONFIG_PATH_INFO& out_path, std::wstring& out_gdi_device);

  static std::wstring backup_file_path();
  static bool write_backup_file(const std::vector<DISPLAYCONFIG_PATH_INFO>& paths, const std::vector<DISPLAYCONFIG_MODE_INFO>& modes);
  static bool read_backup_file(std::vector<DISPLAYCONFIG_PATH_INFO>& paths, std::vector<DISPLAYCONFIG_MODE_INFO>& modes);
  static void delete_backup_file();
  static std::wstring physical_override_backup_file_path();
  static bool restore_physical_override_backup_if_present();
  void persist_physical_override_backup() const;

  void* vdd_handle_ = nullptr;
  VddKeeperClient keeper_;
  bool keeper_backed_ = false;
  int vdd_index_ = -1;
  bool privacy_active_ = false;
  bool privacy_curtain_active_ = false;
  bool extend_active_ = false;
  uint8_t extend_placement_ = 0;
  bool topology_modified_ = false;
  std::wstring vdd_gdi_device_;

  bool fallback_active_ = false;
  bool fallback_mode_overridden_ = false;
  std::wstring fallback_gdi_device_;
  DEVMODEW fallback_saved_dm_{};

  std::vector<DISPLAYCONFIG_PATH_INFO> backup_paths_;
  std::vector<DISPLAYCONFIG_MODE_INFO> backup_modes_;

  std::mutex ioctl_mu_;
  std::mutex keepalive_mu_;
  std::condition_variable keepalive_cv_;
  std::atomic<bool> keepalive_stop_{false};
  std::thread keepalive_thread_;
  std::chrono::steady_clock::time_point last_topology_change_at_{};
  bool has_topology_timestamp_ = false;
  bool dpi_overridden_ = false;
  bool dpi_saved_is_physical_ = false;
  LUID dpi_saved_adapter_{};
  UINT32 dpi_saved_source_id_ = 0;
  int32_t dpi_saved_rel_ = 0;
  uint32_t rejected_hz_w_ = 0;
  uint32_t rejected_hz_h_ = 0;
  uint32_t rejected_hz_cur_ = 0;
  uint32_t rejected_hz_req_ = 0;
  std::map<std::string, SavedPhysicalOverride> physical_overrides_;
};

}  // namespace ldq
