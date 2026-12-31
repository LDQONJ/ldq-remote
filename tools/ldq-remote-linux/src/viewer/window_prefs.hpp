#pragma once

#include <sys/stat.h>
#include <unistd.h>

#include <algorithm>
#include <cmath>
#include <cstdio>
#include <cstdlib>
#include <map>
#include <string>

namespace ldq_viewer {

struct SavedWindowGeom {
  int widthDip = 0;
  int heightDip = 0;
  bool maximized = false;
};

struct SavedWindowPos {
  int x = 0;
  int y = 0;
  bool valid = false;
};

struct ViewerPrefsData {
  std::map<std::string, SavedWindowGeom> windows;
  SavedWindowPos lastPos{};
};

inline std::string makeWindowPrefsKey(const std::string& profileId, bool isAndroidHost) {
  if (!profileId.empty()) return profileId;
  return isAndroidHost ? "default_android" : "default_desktop";
}

inline void ensureDirRecursive(const std::string& dir) {
  if (dir.empty()) return;
  size_t pos = 1;
  while ((pos = dir.find('/', pos)) != std::string::npos) {
    std::string sub = dir.substr(0, pos);
    ::mkdir(sub.c_str(), 0700);
    ++pos;
  }
  ::mkdir(dir.c_str(), 0700);
}

inline std::string getViewerWindowPrefsPath() {
  std::string base;
  if (const char* xdg = std::getenv("XDG_CONFIG_HOME"); xdg && *xdg) {
    base = xdg;
  } else if (const char* home = std::getenv("HOME"); home && *home) {
    base = std::string(home) + "/.config";
  } else {
    return "/tmp/ldq_viewer_prefs.json";
  }
  std::string dir = base + "/ldq-remote";
  ensureDirRecursive(dir);
  return dir + "/viewer_prefs.json";
}

namespace wp_detail {

inline std::string escapeJson(const std::string& s) {
  std::string out;
  out.reserve(s.size() + 8);
  for (unsigned char c : s) {
    switch (c) {
      case '"': out += "\\\""; break;
      case '\\': out += "\\\\"; break;
      case '\b': out += "\\b"; break;
      case '\f': out += "\\f"; break;
      case '\n': out += "\\n"; break;
      case '\r': out += "\\r"; break;
      case '\t': out += "\\t"; break;
      default:
        if (c < 0x20) {
          char buf[8];
          std::snprintf(buf, sizeof(buf), "\\u%04x", static_cast<unsigned>(c));
          out += buf;
        } else {
          out.push_back(static_cast<char>(c));
        }
        break;
    }
  }
  return out;
}

inline void skipWs(const std::string& s, size_t& pos) {
  while (pos < s.size() && (s[pos] == ' ' || s[pos] == '\t' || s[pos] == '\r' || s[pos] == '\n')) ++pos;
}

inline bool parseJsonString(const std::string& s, size_t& pos, std::string& out) {
  skipWs(s, pos);
  if (pos >= s.size() || s[pos] != '"') return false;
  ++pos;
  out.clear();
  while (pos < s.size()) {
    char c = s[pos++];
    if (c == '"') return true;
    if (c == '\\') {
      if (pos >= s.size()) return false;
      char e = s[pos++];
      switch (e) {
        case '"': out.push_back('"'); break;
        case '\\': out.push_back('\\'); break;
        case '/': out.push_back('/'); break;
        case 'b': out.push_back('\b'); break;
        case 'f': out.push_back('\f'); break;
        case 'n': out.push_back('\n'); break;
        case 'r': out.push_back('\r'); break;
        case 't': out.push_back('\t'); break;
        default: out.push_back(e); break;
      }
    } else {
      out.push_back(c);
    }
  }
  return false;
}

inline bool parseInt(const std::string& s, size_t& pos, int& out) {
  skipWs(s, pos);
  const char* start = s.c_str() + pos;
  char* end = nullptr;
  long v = std::strtol(start, &end, 10);
  if (end == start) return false;
  pos = static_cast<size_t>(end - s.c_str());
  out = static_cast<int>(v);
  return true;
}

inline bool parseBool(const std::string& s, size_t& pos, bool& out) {
  skipWs(s, pos);
  if (s.compare(pos, 4, "true") == 0) { pos += 4; out = true; return true; }
  if (s.compare(pos, 5, "false") == 0) { pos += 5; out = false; return true; }
  return false;
}

inline void skipJsonValue(const std::string& s, size_t& pos) {
  skipWs(s, pos);
  if (pos >= s.size()) return;
  if (s[pos] == '"') {
    std::string dummy;
    parseJsonString(s, pos, dummy);
    return;
  }
  if (s[pos] == '{' || s[pos] == '[') {
    const char openCh = s[pos++];
    const char closeCh = (openCh == '{') ? '}' : ']';
    int depth = 1;
    while (pos < s.size() && depth > 0) {
      if (s[pos] == '"') {
        std::string dummy;
        if (!parseJsonString(s, pos, dummy)) break;
        continue;
      }
      if (s[pos] == openCh) ++depth;
      else if (s[pos] == closeCh) --depth;
      ++pos;
    }
    return;
  }
  while (pos < s.size() && s[pos] != ',' && s[pos] != '}' && s[pos] != ']') ++pos;
}

}  // namespace wp_detail

inline ViewerPrefsData loadViewerPrefsData(const std::string& path) {
  ViewerPrefsData data{};
  FILE* fp = std::fopen(path.c_str(), "rb");
  if (!fp) return data;
  std::string raw;
  char buf[4096];
  size_t n = 0;
  while ((n = std::fread(buf, 1, sizeof(buf), fp)) > 0) {
    raw.append(buf, n);
    if (raw.size() > 1024 * 1024) break;
  }
  std::fclose(fp);

  size_t pos = 0;
  wp_detail::skipWs(raw, pos);
  if (pos >= raw.size() || raw[pos++] != '{') return data;
  while (pos < raw.size()) {
    wp_detail::skipWs(raw, pos);
    if (pos >= raw.size() || raw[pos] == '}') break;
    if (raw[pos] == ',') { ++pos; continue; }
    std::string topKey;
    if (!wp_detail::parseJsonString(raw, pos, topKey)) break;
    wp_detail::skipWs(raw, pos);
    if (pos >= raw.size() || raw[pos++] != ':') break;
    wp_detail::skipWs(raw, pos);
    if (topKey == "windows" && pos < raw.size() && raw[pos] == '{') {
      ++pos;
      while (pos < raw.size()) {
        wp_detail::skipWs(raw, pos);
        if (pos >= raw.size() || raw[pos] == '}') { if (pos < raw.size()) ++pos; break; }
        if (raw[pos] == ',') { ++pos; continue; }
        std::string k;
        if (!wp_detail::parseJsonString(raw, pos, k)) return data;
        wp_detail::skipWs(raw, pos);
        if (pos >= raw.size() || raw[pos++] != ':') return data;
        wp_detail::skipWs(raw, pos);
        if (pos >= raw.size() || raw[pos++] != '{') return data;
        SavedWindowGeom g{};
        while (pos < raw.size()) {
          wp_detail::skipWs(raw, pos);
          if (pos >= raw.size() || raw[pos] == '}') { if (pos < raw.size()) ++pos; break; }
          if (raw[pos] == ',') { ++pos; continue; }
          std::string fk;
          if (!wp_detail::parseJsonString(raw, pos, fk)) return data;
          wp_detail::skipWs(raw, pos);
          if (pos >= raw.size() || raw[pos++] != ':') return data;
          if (fk == "w") {
            int v = 0;
            if (!wp_detail::parseInt(raw, pos, v)) return data;
            g.widthDip = v;
          } else if (fk == "h") {
            int v = 0;
            if (!wp_detail::parseInt(raw, pos, v)) return data;
            g.heightDip = v;
          } else if (fk == "max") {
            bool b = false;
            if (!wp_detail::parseBool(raw, pos, b)) return data;
            g.maximized = b;
          } else {
            wp_detail::skipJsonValue(raw, pos);
          }
        }
        if (g.widthDip >= 200 && g.heightDip >= 200) {
          g.widthDip = std::clamp(g.widthDip, 200, 8192);
          g.heightDip = std::clamp(g.heightDip, 200, 8192);
          data.windows[k] = g;
        }
      }
    } else if (topKey == "lastPos" && pos < raw.size() && raw[pos] == '{') {
      ++pos;
      bool hasX = false, hasY = false;
      int lx = 0, ly = 0;
      while (pos < raw.size()) {
        wp_detail::skipWs(raw, pos);
        if (pos >= raw.size() || raw[pos] == '}') { if (pos < raw.size()) ++pos; break; }
        if (raw[pos] == ',') { ++pos; continue; }
        std::string fk;
        if (!wp_detail::parseJsonString(raw, pos, fk)) return data;
        wp_detail::skipWs(raw, pos);
        if (pos >= raw.size() || raw[pos++] != ':') return data;
        if (fk == "x") {
          if (!wp_detail::parseInt(raw, pos, lx)) return data;
          hasX = true;
        } else if (fk == "y") {
          if (!wp_detail::parseInt(raw, pos, ly)) return data;
          hasY = true;
        } else {
          wp_detail::skipJsonValue(raw, pos);
        }
      }
      if (hasX && hasY) {
        data.lastPos.x = std::clamp(lx, -32768, 32768);
        data.lastPos.y = std::clamp(ly, -32768, 32768);
        data.lastPos.valid = true;
      }
    } else {
      wp_detail::skipJsonValue(raw, pos);
    }
  }
  return data;
}

inline void saveViewerPrefsData(const std::string& path, const ViewerPrefsData& data) {
  std::string out = "{\n  \"windows\": {\n";
  size_t idx = 0;
  for (const auto& kv : data.windows) {
    out += "    \"" + wp_detail::escapeJson(kv.first) + "\": {\"w\": " +
           std::to_string(kv.second.widthDip) + ", \"h\": " +
           std::to_string(kv.second.heightDip) + ", \"max\": " +
           (kv.second.maximized ? "true" : "false") + "}";
    if (++idx < data.windows.size()) out.push_back(',');
    out.push_back('\n');
  }
  out += "  }";
  if (data.lastPos.valid) {
    out += ",\n  \"lastPos\": {\"x\": " +
           std::to_string(std::clamp(data.lastPos.x, -32768, 32768)) +
           ", \"y\": " +
           std::to_string(std::clamp(data.lastPos.y, -32768, 32768)) + "}";
  }
  out += "\n}\n";

  const std::string tmp = path + ".tmp";
  FILE* fp = std::fopen(tmp.c_str(), "wb");
  if (!fp) return;
  const bool ok = (std::fwrite(out.data(), 1, out.size(), fp) == out.size());
  std::fclose(fp);
  if (ok) {
    ::rename(tmp.c_str(), path.c_str());
  }
}

inline std::map<std::string, SavedWindowGeom> loadAllViewerWindowGeoms(const std::string& path) {
  return loadViewerPrefsData(path).windows;
}

inline bool loadViewerWindowGeom(const std::string& key, SavedWindowGeom& out) {
  auto data = loadViewerPrefsData(getViewerWindowPrefsPath());
  auto it = data.windows.find(key);
  if (it == data.windows.end()) return false;
  out = it->second;
  return true;
}

inline bool loadViewerLastWindowPos(SavedWindowPos& out) {
  auto data = loadViewerPrefsData(getViewerWindowPrefsPath());
  if (!data.lastPos.valid) return false;
  out = data.lastPos;
  return true;
}

inline void saveViewerWindowGeomAndPos(
    const std::string& key,
    const SavedWindowGeom& geom,
    const SavedWindowPos& lastPos) {
  const std::string path = getViewerWindowPrefsPath();
  auto data = loadViewerPrefsData(path);
  if (!key.empty() && geom.widthDip >= 200 && geom.heightDip >= 200) {
    SavedWindowGeom clamped{};
    clamped.widthDip = std::clamp(geom.widthDip, 200, 8192);
    clamped.heightDip = std::clamp(geom.heightDip, 200, 8192);
    clamped.maximized = geom.maximized;
    data.windows[key] = clamped;
  }
  if (lastPos.valid) {
    data.lastPos.x = std::clamp(lastPos.x, -32768, 32768);
    data.lastPos.y = std::clamp(lastPos.y, -32768, 32768);
    data.lastPos.valid = true;
  }
  saveViewerPrefsData(path, data);
}

inline void saveViewerWindowGeom(const std::string& key, const SavedWindowGeom& geom) {
  if (key.empty() || geom.widthDip < 200 || geom.heightDip < 200) return;
  saveViewerWindowGeomAndPos(key, geom, SavedWindowPos{});
}

inline std::string getHudHeroTileOrderPath() {
  const std::string prefsPath = getViewerWindowPrefsPath();
  size_t slash = prefsPath.find_last_of('/');
  if (slash == std::string::npos) return "hud_tile_order.txt";
  return prefsPath.substr(0, slash + 1) + "hud_tile_order.txt";
}

inline std::string loadHudHeroTileOrderRaw() {
  const std::string path = getHudHeroTileOrderPath();
  FILE* fp = std::fopen(path.c_str(), "rb");
  if (!fp) return {};
  std::string raw;
  char buf[512];
  size_t n = 0;
  while ((n = std::fread(buf, 1, sizeof(buf), fp)) > 0) {
    raw.append(buf, n);
    if (raw.size() > 8192) break;
  }
  std::fclose(fp);
  return raw;
}

inline void saveHudHeroTileOrderRaw(const std::string& raw) {
  const std::string path = getHudHeroTileOrderPath();
  const std::string tmp = path + ".tmp";
  FILE* fp = std::fopen(tmp.c_str(), "wb");
  if (!fp) return;
  const bool ok = (std::fwrite(raw.data(), 1, raw.size(), fp) == raw.size());
  std::fclose(fp);
  if (ok) {
    ::rename(tmp.c_str(), path.c_str());
  }
}

inline std::string getHudCapsuleFractionPath() {
  const std::string prefsPath = getViewerWindowPrefsPath();
  size_t slash = prefsPath.find_last_of('/');
  if (slash == std::string::npos) return "hud_capsule_fraction.txt";
  return prefsPath.substr(0, slash + 1) + "hud_capsule_fraction.txt";
}

inline double loadHudCapsuleFraction(double fallback = 0.5) {
  const std::string path = getHudCapsuleFractionPath();
  FILE* fp = std::fopen(path.c_str(), "rb");
  if (!fp) return std::clamp(fallback, 0.0, 1.0);
  char buf[64]{};
  const size_t n = std::fread(buf, 1, sizeof(buf) - 1, fp);
  std::fclose(fp);
  if (n == 0) return std::clamp(fallback, 0.0, 1.0);
  char* endPtr = nullptr;
  const double val = std::strtod(buf, &endPtr);
  if (endPtr == buf || !std::isfinite(val)) return std::clamp(fallback, 0.0, 1.0);
  return std::clamp(val, 0.0, 1.0);
}

inline void saveHudCapsuleFraction(double fraction) {
  const double clamped = std::clamp(fraction, 0.0, 1.0);
  char buf[32]{};
  const int len = std::snprintf(buf, sizeof(buf), "%.4f", clamped);
  if (len <= 0) return;
  const std::string path = getHudCapsuleFractionPath();
  const std::string tmp = path + ".tmp";
  FILE* fp = std::fopen(tmp.c_str(), "wb");
  if (!fp) return;
  const bool ok = (std::fwrite(buf, 1, static_cast<size_t>(len), fp) == static_cast<size_t>(len));
  std::fclose(fp);
  if (ok) {
    ::rename(tmp.c_str(), path.c_str());
  }
}

}  // namespace ldq_viewer
