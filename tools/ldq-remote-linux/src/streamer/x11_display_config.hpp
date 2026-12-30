#pragma once

#include <cstdint>
#include <string>
#include <utility>
#include <vector>

struct _GDBusConnection;

namespace ldq::linux_streamer {

struct X11MutterMode {
  std::string id;
  uint32_t width = 0;
  uint32_t height = 0;
  double refresh = 60.0;
  std::vector<double> supported_scales;
  bool is_current = false;
  bool is_preferred = false;
};

struct X11MutterMonitor {
  std::string connector;
  std::string vendor;
  std::string product;
  std::string serial;
  std::string display_name;
  std::vector<X11MutterMode> modes;
};

struct X11MutterLogicalMonitor {
  int x = 0;
  int y = 0;
  double scale = 1.0;
  uint32_t transform = 0;
  bool primary = false;
  std::vector<std::string> connectors;
};

struct X11MutterState {
  uint32_t serial = 0;
  uint32_t layout_mode = 2;  // 1 = logical, 2 = physical (default on X11)
  bool global_scale_required = true;
  std::vector<X11MutterMonitor> monitors;
  std::vector<X11MutterLogicalMonitor> logical_monitors;
};

struct X11MutterApplyLogical {
  int x = 0;
  int y = 0;
  double scale = 1.0;
  uint32_t transform = 0;
  bool primary = false;
  std::vector<std::pair<std::string, std::string>> connector_modes;  // (connector, mode_id)
};

class X11MutterDisplayClient {
 public:
  X11MutterDisplayClient() = default;
  ~X11MutterDisplayClient();

  X11MutterDisplayClient(const X11MutterDisplayClient&) = delete;
  X11MutterDisplayClient& operator=(const X11MutterDisplayClient&) = delete;

  bool is_available();
  bool get_current_state(X11MutterState& out);
  bool apply_monitors_config(uint32_t serial, const std::vector<X11MutterApplyLogical>& layout);
  bool restore_saved_state(const X11MutterState& saved);
  bool evacuate_windows_via_gnome_overlay(
      const std::string& target_connector,
      uint32_t& out_moved,
      bool& out_unsupported);

  static std::string default_backup_path();
  static bool save_backup_file(const std::string& path, const X11MutterState& state);
  static bool remove_backup_file(const std::string& path);
  static bool restore_from_backup_file(const std::string& path);

  static bool mode_supports_scale(const X11MutterMode& mode, double scale);
  static bool find_mode_for_size(
      const X11MutterMonitor& mon,
      uint32_t width,
      uint32_t height,
      std::string& out_mode_id,
      const X11MutterMode** out_mode = nullptr,
      double target_hz = 60.0);
  static std::string current_or_preferred_mode_id(const X11MutterMonitor& mon);
  static std::vector<X11MutterApplyLogical> build_restore_layout(
      const X11MutterState& saved,
      const X11MutterState& current);

 private:
  bool ensure_connected();

  _GDBusConnection* conn_ = nullptr;
  bool probed_ = false;
  bool available_ = false;
};

}  // namespace ldq::linux_streamer
