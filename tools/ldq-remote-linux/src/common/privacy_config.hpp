#pragma once

#include <algorithm>
#include <cctype>
#include <cmath>
#include <cstdint>
#include <cstdlib>
#include <filesystem>
#include <fstream>
#include <sstream>
#include <string>
#include <sys/stat.h>
#include <unistd.h>
#include <unordered_map>
#include <vector>

namespace ldq::linux_privacy {

enum class PrivacyFitMode {
  Contain = 0,
  Cover = 1,
  Center = 2,
  Stretch = 3,
};

struct PrivacyDisplayConfig {
  PrivacyFitMode fit_mode = PrivacyFitMode::Contain;
  double cover_offset_x = 0.5;
  double cover_offset_y = 0.5;
  std::string selected_id;
  std::string image_path;
};

struct PrivacyActiveConfig {
  bool screensaver_mode = false;
  PrivacyFitMode fit_mode = PrivacyFitMode::Contain;
  std::string selected_id = "builtin-logo";
  std::string image_path;
  std::unordered_map<std::string, PrivacyDisplayConfig> display_configs;
};

struct PrivacyRect {
  double x = 0.0;
  double y = 0.0;
  double w = 0.0;
  double h = 0.0;
};

struct PrivacyFileStamp {
  bool exists = false;
  uint64_t size = 0;
  int64_t mtime_sec = 0;
  int64_t mtime_nsec = 0;

  bool operator==(const PrivacyFileStamp& o) const {
    return exists == o.exists && size == o.size &&
           mtime_sec == o.mtime_sec && mtime_nsec == o.mtime_nsec;
  }
  bool operator!=(const PrivacyFileStamp& o) const { return !(*this == o); }
};

struct PhysicalMonitorSpec {
  std::string connector;
  std::string vendor;
  std::string product;
  int x = 0;
  int y = 0;
  uint32_t phys_w = 0;
  uint32_t phys_h = 0;
  int scale_percent = 100;

  static std::string sanitize_field(const std::string& s) {
    std::string out;
    out.reserve(s.size());
    for (char ch : s) {
      if (ch == '|' || ch == '\r' || ch == '\n') {
        out.push_back(' ');
      } else {
        out.push_back(ch);
      }
    }
    return out;
  }

  std::string serialize() const {
    std::ostringstream os;
    os << sanitize_field(connector) << '|'
       << sanitize_field(vendor) << '|'
       << sanitize_field(product) << '|'
       << x << '|' << y << '|'
       << phys_w << '|' << phys_h << '|'
       << scale_percent;
    return os.str();
  }

  static bool parse(const std::string& line, PhysicalMonitorSpec& out) {
    out = PhysicalMonitorSpec{};
    std::vector<std::string> parts;
    size_t start = 0;
    while (true) {
      size_t pos = line.find('|', start);
      if (pos == std::string::npos) {
        parts.push_back(line.substr(start));
        break;
      }
      parts.push_back(line.substr(start, pos - start));
      start = pos + 1;
    }
    if (parts.size() < 8) return false;
    out.connector = parts[0];
    out.vendor = parts[1];
    out.product = parts[2];
    out.x = std::atoi(parts[3].c_str());
    out.y = std::atoi(parts[4].c_str());
    out.phys_w = static_cast<uint32_t>(std::max(0, std::atoi(parts[5].c_str())));
    out.phys_h = static_cast<uint32_t>(std::max(0, std::atoi(parts[6].c_str())));
    out.scale_percent = std::clamp(std::atoi(parts[7].c_str()), 50, 400);
    return !out.connector.empty();
  }
};

inline std::string trim_ascii(const std::string& s) {
  size_t b = 0;
  size_t e = s.size();
  while (b < e && std::isspace(static_cast<unsigned char>(s[b]))) ++b;
  while (e > b && std::isspace(static_cast<unsigned char>(s[e - 1]))) --e;
  return s.substr(b, e - b);
}

inline std::string to_lower_ascii(std::string s) {
  std::transform(s.begin(), s.end(), s.begin(), [](unsigned char ch) {
    return static_cast<char>(std::tolower(ch));
  });
  return s;
}

inline double clamp_privacy_offset(double v) {
  if (!std::isfinite(v)) return 0.5;
  return std::clamp(v, 0.0, 1.0);
}

inline PrivacyFitMode parse_privacy_fit_mode(const std::string& raw) {
  const std::string v = to_lower_ascii(trim_ascii(raw));
  if (v == "cover") return PrivacyFitMode::Cover;
  if (v == "center") return PrivacyFitMode::Center;
  if (v == "stretch") return PrivacyFitMode::Stretch;
  return PrivacyFitMode::Contain;
}

inline bool is_virtual_monitor_fields(
    const std::string& connector,
    const std::string& vendor,
    const std::string& product) {
  const std::string vlow = to_lower_ascii(trim_ascii(vendor));
  if (vlow == "metavendor") return true;
  const std::string plow = to_lower_ascii(trim_ascii(product));
  if (plow.find("virtual") != std::string::npos) return true;
  const std::string clow = to_lower_ascii(trim_ascii(connector));
  return clow.rfind("meta-", 0) == 0 || clow.rfind("virtual", 0) == 0;
}

inline PrivacyRect compute_privacy_fit_rect(
    double dst_w,
    double dst_h,
    double src_w,
    double src_h,
    PrivacyFitMode fit,
    double cover_offset_x = 0.5,
    double cover_offset_y = 0.5) {
  const double dw = std::max(1.0, dst_w);
  const double dh = std::max(1.0, dst_h);
  const double sw = std::max(1.0, src_w);
  const double sh = std::max(1.0, src_h);
  switch (fit) {
    case PrivacyFitMode::Stretch:
      return {0.0, 0.0, dw, dh};
    case PrivacyFitMode::Center:
      return {(dw - sw) * 0.5, (dh - sh) * 0.5, sw, sh};
    case PrivacyFitMode::Cover: {
      const double s = std::max(dw / sw, dh / sh);
      const double w = sw * s;
      const double h = sh * s;
      const double ox = clamp_privacy_offset(cover_offset_x);
      const double oy = clamp_privacy_offset(cover_offset_y);
      const double ov_x = std::max(0.0, w - dw);
      const double ov_y = std::max(0.0, h - dh);
      return {-ov_x * ox, -ov_y * oy, w, h};
    }
    case PrivacyFitMode::Contain:
    default: {
      const double s = std::min(dw / sw, dh / sh);
      const double w = sw * s;
      const double h = sh * s;
      return {(dw - w) * 0.5, (dh - h) * 0.5, w, h};
    }
  }
}

inline PrivacyDisplayConfig resolve_display_privacy_config(
    const PrivacyActiveConfig& cfg,
    const std::string& display_id) {
  if (!display_id.empty()) {
    auto it = cfg.display_configs.find(to_lower_ascii(trim_ascii(display_id)));
    if (it != cfg.display_configs.end()) {
      PrivacyDisplayConfig out = it->second;
      if (out.selected_id.empty()) {
        out.selected_id = cfg.selected_id;
        out.image_path = cfg.image_path;
      }
      return out;
    }
  }
  return PrivacyDisplayConfig{cfg.fit_mode, 0.5, 0.5, cfg.selected_id, cfg.image_path};
}

inline std::string default_privacy_config_dir() {
  const char* xdg = std::getenv("XDG_CONFIG_HOME");
  if (xdg && xdg[0] != '\0') {
    return std::string(xdg) + "/ldq-remote";
  }
  const char* home = std::getenv("HOME");
  if (home && home[0] != '\0') {
    return std::string(home) + "/.config/ldq-remote";
  }
  return "/tmp/ldq-remote";
}

inline std::string default_privacy_conf_path() {
  return default_privacy_config_dir() + "/privacy_active.conf";
}

inline std::string sibling_settings_json_path(const std::string& conf_path) {
  std::filesystem::path p(conf_path);
  return (p.parent_path() / "privacy_settings.json").string();
}

inline PrivacyFileStamp stat_privacy_file(const std::string& path) {
  PrivacyFileStamp st{};
  if (path.empty()) return st;
  struct stat sb{};
  if (::stat(path.c_str(), &sb) != 0) {
    return st;
  }
  st.exists = true;
  st.size = static_cast<uint64_t>(sb.st_size);
  st.mtime_sec = static_cast<int64_t>(sb.st_mtim.tv_sec);
  st.mtime_nsec = static_cast<int64_t>(sb.st_mtim.tv_nsec);
  return st;
}

inline bool load_mode_fallback_from_json(const std::string& json_path, PrivacyActiveConfig& cfg) {
  std::ifstream ifs(json_path);
  if (!ifs.is_open()) return false;
  std::ostringstream ss;
  ss << ifs.rdbuf();
  const std::string js = ss.str();

  auto find_str = [&](const char* key, std::string& out) -> bool {
    const std::string pat = std::string("\"") + key + "\"";
    size_t kpos = js.find(pat);
    if (kpos == std::string::npos) return false;
    size_t colon = js.find(':', kpos + pat.size());
    if (colon == std::string::npos) return false;
    size_t q1 = js.find('"', colon + 1);
    if (q1 == std::string::npos) return false;
    size_t q2 = js.find('"', q1 + 1);
    if (q2 == std::string::npos) return false;
    out = js.substr(q1 + 1, q2 - q1 - 1);
    return true;
  };

  std::string mode;
  if (find_str("mode", mode)) {
    cfg.screensaver_mode = (to_lower_ascii(trim_ascii(mode)) == "screensaver");
  }
  std::string fit;
  if (find_str("fitMode", fit)) {
    cfg.fit_mode = parse_privacy_fit_mode(fit);
  }
  return true;
}

inline PrivacyActiveConfig load_privacy_active_config(
    const std::string& path = default_privacy_conf_path()) {
  PrivacyActiveConfig cfg{};
  std::ifstream ifs(path);
  if (!ifs.is_open()) {
    (void)load_mode_fallback_from_json(sibling_settings_json_path(path), cfg);
    return cfg;
  }

  std::string line;
  while (std::getline(ifs, line)) {
    if (!line.empty() && line.back() == '\r') line.pop_back();
    if (line.empty() || line[0] == '#') continue;
    size_t eq = line.find('=');
    if (eq == std::string::npos) continue;
    const std::string key = trim_ascii(line.substr(0, eq));
    const std::string val = line.substr(eq + 1);
    const std::string val_trim = trim_ascii(val);

    if (key == "mode") {
      cfg.screensaver_mode = (to_lower_ascii(val_trim) == "screensaver");
    } else if (key == "fit") {
      cfg.fit_mode = parse_privacy_fit_mode(val_trim);
    } else if (key == "selected") {
      cfg.selected_id = val_trim.empty() ? "builtin-logo" : val_trim;
    } else if (key == "image_path") {
      cfg.image_path = val_trim;
    } else if (key.rfind("display.", 0) == 0 && key.size() > 8) {
      const std::string dkey = to_lower_ascii(trim_ascii(key.substr(8)));
      if (dkey.empty()) continue;
      // Format: fit,offsetX,offsetY,selectedId
      std::vector<std::string> parts;
      size_t start = 0;
      for (int i = 0; i < 3; ++i) {
        size_t comma = val.find(',', start);
        if (comma == std::string::npos) break;
        parts.push_back(val.substr(start, comma - start));
        start = comma + 1;
      }
      parts.push_back(val.substr(start));
      PrivacyDisplayConfig dc = cfg.display_configs[dkey];
      if (!parts.empty()) dc.fit_mode = parse_privacy_fit_mode(parts[0]);
      if (parts.size() >= 2) dc.cover_offset_x = clamp_privacy_offset(std::strtod(parts[1].c_str(), nullptr));
      if (parts.size() >= 3) dc.cover_offset_y = clamp_privacy_offset(std::strtod(parts[2].c_str(), nullptr));
      if (parts.size() >= 4) dc.selected_id = trim_ascii(parts[3]);
      cfg.display_configs[dkey] = std::move(dc);
    } else if (key.rfind("display_img.", 0) == 0 && key.size() > 12) {
      const std::string dkey = to_lower_ascii(trim_ascii(key.substr(12)));
      if (dkey.empty()) continue;
      cfg.display_configs[dkey].image_path = val_trim;
    }
  }
  return cfg;
}

inline std::string read_first_line_trimmed(const std::filesystem::path& p) {
  std::ifstream ifs(p);
  if (!ifs.is_open()) return {};
  std::string line;
  std::getline(ifs, line);
  return trim_ascii(line);
}

// Inspects /sys/class/drm/card*-<connector>/{status,enabled,dpms}.
// Returns true ONLY when at least one matching connected DRM connector was found
// AND every connected physical connector reports enabled != "enabled" or dpms != "On".
inline bool check_drm_physical_outputs_off(
    const std::vector<std::string>& physical_connectors,
    bool& out_found_any) {
  out_found_any = false;
  if (physical_connectors.empty()) {
    return false;
  }

  std::unordered_map<std::string, bool> want_set;
  for (const auto& c : physical_connectors) {
    const std::string trimmed = trim_ascii(c);
    if (!trimmed.empty()) {
      want_set[trimmed] = false;
    }
  }
  if (want_set.empty()) {
    return false;
  }

  const std::filesystem::path drm_root("/sys/class/drm");
  std::error_code ec;
  if (!std::filesystem::exists(drm_root, ec)) {
    return false;
  }

  size_t connected_count = 0;
  size_t off_count = 0;
  for (const auto& entry : std::filesystem::directory_iterator(drm_root, ec)) {
    if (ec) break;
    const std::string name = entry.path().filename().string();
    if (name.rfind("card", 0) != 0) continue;
    size_t dash = name.find('-');
    if (dash == std::string::npos || dash + 1 >= name.size()) continue;
    const std::string conn = name.substr(dash + 1);
    auto it = want_set.find(conn);
    if (it == want_set.end()) continue;

    const std::string status = to_lower_ascii(read_first_line_trimmed(entry.path() / "status"));
    if (status == "disconnected") {
      it->second = true;
      continue;
    }
    it->second = true;
    ++connected_count;

    const std::string enabled = to_lower_ascii(read_first_line_trimmed(entry.path() / "enabled"));
    const std::string dpms = to_lower_ascii(read_first_line_trimmed(entry.path() / "dpms"));
    const bool is_off = (enabled == "disabled") || (!dpms.empty() && dpms != "on");
    if (is_off) {
      ++off_count;
    }
  }

  if (connected_count == 0) {
    return false;
  }
  out_found_any = true;
  return off_count == connected_count;
}

inline std::string find_privacy_curtain_binary() {
  char exe_buf[4096]{};
  ssize_t n = ::readlink("/proc/self/exe", exe_buf, sizeof(exe_buf) - 1);
  if (n > 0) {
    exe_buf[n] = '\0';
    std::filesystem::path self_dir = std::filesystem::path(exe_buf).parent_path();
    std::filesystem::path sibling = self_dir / "ldq-privacy-curtain";
    std::error_code ec;
    if (std::filesystem::is_regular_file(sibling, ec)) {
      return sibling.string();
    }
  }
  return {};
}

}  // namespace ldq::linux_privacy
