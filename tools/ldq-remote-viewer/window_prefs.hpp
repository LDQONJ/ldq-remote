#pragma once

#include <windows.h>
#include <shlobj.h>

#include <algorithm>
#include <cctype>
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

inline void clampWindowPosToWorkArea(
    int savedX,
    int savedY,
    int winW,
    int winH,
    int workLeft,
    int workTop,
    int workRight,
    int workBottom,
    int& outX,
    int& outY) {
  const int maxX = std::max(workLeft, workRight - std::max(1, winW));
  const int maxY = std::max(workTop, workBottom - std::max(1, winH));
  outX = std::clamp(savedX, workLeft, maxX);
  outY = std::clamp(savedY, workTop, maxY);
}

inline std::string makeWindowPrefsKey(const std::string& profileId, bool isAndroidHost) {
  if (!profileId.empty()) return profileId;
  return isAndroidHost ? "default_android" : "default_desktop";
}

inline std::wstring getViewerWindowPrefsPath() {
  PWSTR appData = nullptr;
  std::wstring dir;
  if (SUCCEEDED(SHGetKnownFolderPath(FOLDERID_RoamingAppData, 0, nullptr, &appData)) && appData) {
    dir = appData;
    CoTaskMemFree(appData);
  } else {
    wchar_t buf[MAX_PATH] = {};
    if (GetEnvironmentVariableW(L"APPDATA", buf, MAX_PATH) > 0) dir = buf;
  }
  if (dir.empty()) return L"viewer_prefs.json";
  dir += L"\\ldq-remote";
  CreateDirectoryW(dir.c_str(), nullptr);
  return dir + L"\\viewer_prefs.json";
}

inline std::string wpEscapeJson(const std::string& s) {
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

inline void wpSkipWs(const std::string& s, size_t& pos) {
  while (pos < s.size() && (s[pos] == ' ' || s[pos] == '\t' || s[pos] == '\r' || s[pos] == '\n')) {
    ++pos;
  }
}

inline bool wpParseJsonString(const std::string& s, size_t& pos, std::string& out) {
  wpSkipWs(s, pos);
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
        case 'u': {
          if (pos + 4 > s.size()) return false;
          unsigned code = 0;
          for (int i = 0; i < 4; ++i) {
            char h = s[pos++];
            code <<= 4;
            if (h >= '0' && h <= '9') code |= static_cast<unsigned>(h - '0');
            else if (h >= 'a' && h <= 'f') code |= static_cast<unsigned>(h - 'a' + 10);
            else if (h >= 'A' && h <= 'F') code |= static_cast<unsigned>(h - 'A' + 10);
            else return false;
          }
          if (code <= 0x7F) {
            out.push_back(static_cast<char>(code));
          } else if (code <= 0x7FF) {
            out.push_back(static_cast<char>(0xC0 | (code >> 6)));
            out.push_back(static_cast<char>(0x80 | (code & 0x3F)));
          } else {
            out.push_back(static_cast<char>(0xE0 | (code >> 12)));
            out.push_back(static_cast<char>(0x80 | ((code >> 6) & 0x3F)));
            out.push_back(static_cast<char>(0x80 | (code & 0x3F)));
          }
          break;
        }
        default:
          return false;
      }
    } else {
      out.push_back(c);
    }
  }
  return false;
}

inline bool wpParseInt(const std::string& s, size_t& pos, int& out) {
  wpSkipWs(s, pos);
  const char* start = s.c_str() + pos;
  char* end = nullptr;
  long v = std::strtol(start, &end, 10);
  if (end == start) return false;
  pos = static_cast<size_t>(end - s.c_str());
  out = static_cast<int>(v);
  return true;
}

inline bool wpParseBool(const std::string& s, size_t& pos, bool& out) {
  wpSkipWs(s, pos);
  if (s.compare(pos, 4, "true") == 0) {
    pos += 4;
    out = true;
    return true;
  }
  if (s.compare(pos, 5, "false") == 0) {
    pos += 5;
    out = false;
    return true;
  }
  return false;
}

inline void wpSkipJsonValue(const std::string& s, size_t& pos) {
  wpSkipWs(s, pos);
  if (pos >= s.size()) return;
  if (s[pos] == '"') {
    std::string dummy;
    wpParseJsonString(s, pos, dummy);
    return;
  }
  if (s[pos] == '{' || s[pos] == '[') {
    const char openCh = s[pos++];
    const char closeCh = (openCh == '{') ? '}' : ']';
    int depth = 1;
    while (pos < s.size() && depth > 0) {
      if (s[pos] == '"') {
        std::string dummy;
        if (!wpParseJsonString(s, pos, dummy)) break;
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

inline ViewerPrefsData loadViewerPrefsData(const std::wstring& path) {
  ViewerPrefsData data{};
  FILE* fp = _wfopen(path.c_str(), L"rb");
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
  wpSkipWs(raw, pos);
  if (pos >= raw.size() || raw[pos++] != '{') return data;
  while (pos < raw.size()) {
    wpSkipWs(raw, pos);
    if (pos >= raw.size() || raw[pos] == '}') break;
    if (raw[pos] == ',') { ++pos; continue; }
    std::string topKey;
    if (!wpParseJsonString(raw, pos, topKey)) break;
    wpSkipWs(raw, pos);
    if (pos >= raw.size() || raw[pos++] != ':') break;
    wpSkipWs(raw, pos);
    if (topKey == "windows" && pos < raw.size() && raw[pos] == '{') {
      ++pos;
      while (pos < raw.size()) {
        wpSkipWs(raw, pos);
        if (pos >= raw.size() || raw[pos] == '}') { if (pos < raw.size()) ++pos; break; }
        if (raw[pos] == ',') { ++pos; continue; }
        std::string k;
        if (!wpParseJsonString(raw, pos, k)) return data;
        wpSkipWs(raw, pos);
        if (pos >= raw.size() || raw[pos++] != ':') return data;
        wpSkipWs(raw, pos);
        if (pos >= raw.size() || raw[pos++] != '{') return data;
        SavedWindowGeom g{};
        while (pos < raw.size()) {
          wpSkipWs(raw, pos);
          if (pos >= raw.size() || raw[pos] == '}') { if (pos < raw.size()) ++pos; break; }
          if (raw[pos] == ',') { ++pos; continue; }
          std::string fk;
          if (!wpParseJsonString(raw, pos, fk)) return data;
          wpSkipWs(raw, pos);
          if (pos >= raw.size() || raw[pos++] != ':') return data;
          if (fk == "w") {
            int v = 0;
            if (!wpParseInt(raw, pos, v)) return data;
            g.widthDip = v;
          } else if (fk == "h") {
            int v = 0;
            if (!wpParseInt(raw, pos, v)) return data;
            g.heightDip = v;
          } else if (fk == "max") {
            bool b = false;
            if (!wpParseBool(raw, pos, b)) return data;
            g.maximized = b;
          } else {
            wpSkipJsonValue(raw, pos);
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
        wpSkipWs(raw, pos);
        if (pos >= raw.size() || raw[pos] == '}') { if (pos < raw.size()) ++pos; break; }
        if (raw[pos] == ',') { ++pos; continue; }
        std::string fk;
        if (!wpParseJsonString(raw, pos, fk)) return data;
        wpSkipWs(raw, pos);
        if (pos >= raw.size() || raw[pos++] != ':') return data;
        if (fk == "x") {
          if (!wpParseInt(raw, pos, lx)) return data;
          hasX = true;
        } else if (fk == "y") {
          if (!wpParseInt(raw, pos, ly)) return data;
          hasY = true;
        } else {
          wpSkipJsonValue(raw, pos);
        }
      }
      if (hasX && hasY) {
        data.lastPos.x = std::clamp(lx, -32768, 32768);
        data.lastPos.y = std::clamp(ly, -32768, 32768);
        data.lastPos.valid = true;
      }
    } else {
      wpSkipJsonValue(raw, pos);
    }
  }
  return data;
}

inline void saveViewerPrefsData(const std::wstring& path, const ViewerPrefsData& data) {
  std::string out = "{\n  \"windows\": {\n";
  size_t idx = 0;
  for (const auto& kv : data.windows) {
    out += "    \"" + wpEscapeJson(kv.first) + "\": {\"w\": " +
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

  const std::wstring tmp = path + L".tmp";
  FILE* fp = _wfopen(tmp.c_str(), L"wb");
  if (!fp) return;
  const bool ok = (std::fwrite(out.data(), 1, out.size(), fp) == out.size());
  std::fclose(fp);
  if (ok) {
    MoveFileExW(tmp.c_str(), path.c_str(), MOVEFILE_REPLACE_EXISTING | MOVEFILE_WRITE_THROUGH);
  }
}

inline std::map<std::string, SavedWindowGeom> loadAllViewerWindowGeoms(const std::wstring& path) {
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
  const std::wstring path = getViewerWindowPrefsPath();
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

inline std::wstring getHudHeroTileOrderPath() {
  std::wstring prefsPath = getViewerWindowPrefsPath();
  size_t slash = prefsPath.find_last_of(L"\\/");
  if (slash == std::wstring::npos) return L"hud_tile_order.txt";
  return prefsPath.substr(0, slash + 1) + L"hud_tile_order.txt";
}

inline std::string loadHudHeroTileOrderRaw() {
  const std::wstring path = getHudHeroTileOrderPath();
  FILE* fp = _wfopen(path.c_str(), L"rb");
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
  const std::wstring path = getHudHeroTileOrderPath();
  const std::wstring tmp = path + L".tmp";
  FILE* fp = _wfopen(tmp.c_str(), L"wb");
  if (!fp) return;
  const bool ok = (std::fwrite(raw.data(), 1, raw.size(), fp) == raw.size());
  std::fclose(fp);
  if (ok) {
    MoveFileExW(tmp.c_str(), path.c_str(), MOVEFILE_REPLACE_EXISTING | MOVEFILE_WRITE_THROUGH);
  }
}

inline std::wstring getHudCapsuleFractionPath() {
  std::wstring prefsPath = getViewerWindowPrefsPath();
  size_t slash = prefsPath.find_last_of(L"\\/");
  if (slash == std::wstring::npos) return L"hud_capsule_fraction.txt";
  return prefsPath.substr(0, slash + 1) + L"hud_capsule_fraction.txt";
}

inline float loadHudCapsuleFraction(float fallback = 0.5f) {
  const std::wstring path = getHudCapsuleFractionPath();
  FILE* fp = _wfopen(path.c_str(), L"rb");
  if (!fp) return std::clamp(fallback, 0.0f, 1.0f);
  char buf[64]{};
  const size_t n = std::fread(buf, 1, sizeof(buf) - 1, fp);
  std::fclose(fp);
  if (n == 0) return std::clamp(fallback, 0.0f, 1.0f);
  char* endPtr = nullptr;
  const float val = std::strtof(buf, &endPtr);
  if (endPtr == buf || !std::isfinite(val)) return std::clamp(fallback, 0.0f, 1.0f);
  return std::clamp(val, 0.0f, 1.0f);
}

inline void saveHudCapsuleFraction(float fraction) {
  const float clamped = std::clamp(fraction, 0.0f, 1.0f);
  char buf[32]{};
  const int len = std::snprintf(buf, sizeof(buf), "%.4f", clamped);
  if (len <= 0) return;
  const std::wstring path = getHudCapsuleFractionPath();
  const std::wstring tmp = path + L".tmp";
  FILE* fp = _wfopen(tmp.c_str(), L"wb");
  if (!fp) return;
  const bool ok = (std::fwrite(buf, 1, static_cast<size_t>(len), fp) == static_cast<size_t>(len));
  std::fclose(fp);
  if (ok) {
    MoveFileExW(tmp.c_str(), path.c_str(), MOVEFILE_REPLACE_EXISTING | MOVEFILE_WRITE_THROUGH);
  }
}

} // namespace ldq_viewer
