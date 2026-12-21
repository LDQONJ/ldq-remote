#pragma once

#include "color_schemes.hpp"
#include "mini_json.hpp"

#include <windows.h>
#include <shlobj.h>

#include <algorithm>
#include <cmath>
#include <cstdint>
#include <fstream>
#include <sstream>
#include <string>

namespace ldq::termui {

struct TermPrefs {
  std::string themeOverride = "follow"; // "follow" | "dark" | "light"
  std::string colorSchemeId = "auto";
  std::string cursorStyle = "bar";      // "bar" | "block" | "underline"
  int fontSize = 14;                    // 10..26
  float lineHeight = 1.2f;              // 0.90..2.20 (multiple of font size, matching Windows Terminal)
  std::string termFontLatin = "";       // "" = auto (Cascadia Mono / Consolas)
  std::string termFontCjk = "";         // "" = auto (system fallback)
  bool autoCopySelection = false;
  bool floatOnLeft = false;
  float floatYFraction = 0.38f;
  int winWidthDip = 980;
  int winHeightDip = 620;
  bool winMaximized = false;
};

inline std::wstring getPrefsPath() {
  PWSTR appData = nullptr;
  std::wstring dir;
  if (SUCCEEDED(SHGetKnownFolderPath(FOLDERID_RoamingAppData, 0, nullptr, &appData)) && appData) {
    dir = appData;
    CoTaskMemFree(appData);
  } else {
    wchar_t buf[MAX_PATH] = {};
    if (GetEnvironmentVariableW(L"APPDATA", buf, MAX_PATH) > 0) dir = buf;
  }
  if (dir.empty()) return L"terminal_prefs.json";
  dir += L"\\ldq-remote";
  CreateDirectoryW(dir.c_str(), nullptr);
  return dir + L"\\terminal_prefs.json";
}

inline TermPrefs loadPrefs() {
  TermPrefs p;
  std::ifstream f(getPrefsPath().c_str(), std::ios::binary);
  if (!f) return p;
  std::ostringstream ss;
  ss << f.rdbuf();
  ldq::json::Value v;
  if (!ldq::json::parse(ss.str(), v) || !v.isObject()) return p;
  auto ov = v.getString("themeOverride", p.themeOverride);
  if (ov == "follow" || ov == "dark" || ov == "light") p.themeOverride = ov;
  auto sc = v.getString("colorSchemeId", p.colorSchemeId);
  if (sc == "auto" || findColorScheme(sc)) p.colorSchemeId = sc;
  auto cs = v.getString("cursorStyle", p.cursorStyle);
  if (cs == "bar" || cs == "block" || cs == "underline") p.cursorStyle = cs;
  p.fontSize = std::clamp(static_cast<int>(v.getInt("fontSize", p.fontSize)), 10, 26);
  double lh = v.getNumber("lineHeight", p.lineHeight);
  if (std::isfinite(lh)) p.lineHeight = std::round(std::clamp(static_cast<float>(lh), 0.90f, 2.20f) * 20.0f) / 20.0f;
  p.termFontLatin = v.getString("termFontLatin", p.termFontLatin);
  p.termFontCjk = v.getString("termFontCjk", p.termFontCjk);
  p.autoCopySelection = v.getBool("autoCopySelection", p.autoCopySelection);
  p.floatOnLeft = v.getBool("floatOnLeft", p.floatOnLeft);
  double yf = v.getNumber("floatYFraction", p.floatYFraction);
  if (std::isfinite(yf)) p.floatYFraction = std::clamp(static_cast<float>(yf), 0.0f, 1.0f);
  p.winWidthDip = std::clamp(static_cast<int>(v.getInt("winWidthDip", p.winWidthDip)), 560, 4096);
  p.winHeightDip = std::clamp(static_cast<int>(v.getInt("winHeightDip", p.winHeightDip)), 360, 2160);
  p.winMaximized = v.getBool("winMaximized", p.winMaximized);
  return p;
}

inline void savePrefs(const TermPrefs& p) {
  auto obj = ldq::json::Value::object();
  obj.objVal["themeOverride"] = ldq::json::Value::string(p.themeOverride);
  obj.objVal["colorSchemeId"] = ldq::json::Value::string(p.colorSchemeId);
  obj.objVal["cursorStyle"] = ldq::json::Value::string(p.cursorStyle);
  obj.objVal["fontSize"] = ldq::json::Value::number(p.fontSize);
  obj.objVal["lineHeight"] = ldq::json::Value::number(p.lineHeight);
  obj.objVal["termFontLatin"] = ldq::json::Value::string(p.termFontLatin);
  obj.objVal["termFontCjk"] = ldq::json::Value::string(p.termFontCjk);
  obj.objVal["autoCopySelection"] = ldq::json::Value::boolean(p.autoCopySelection);
  obj.objVal["floatOnLeft"] = ldq::json::Value::boolean(p.floatOnLeft);
  obj.objVal["floatYFraction"] = ldq::json::Value::number(p.floatYFraction);
  obj.objVal["winWidthDip"] = ldq::json::Value::number(p.winWidthDip);
  obj.objVal["winHeightDip"] = ldq::json::Value::number(p.winHeightDip);
  obj.objVal["winMaximized"] = ldq::json::Value::boolean(p.winMaximized);
  std::string raw = ldq::json::stringify(obj);
  std::wstring path = getPrefsPath();
  std::wstring tmp = path + L".tmp";
  {
    std::ofstream f(tmp.c_str(), std::ios::binary | std::ios::trunc);
    if (!f) return;
    f.write(raw.data(), static_cast<std::streamsize>(raw.size()));
  }
  MoveFileExW(tmp.c_str(), path.c_str(), MOVEFILE_REPLACE_EXISTING | MOVEFILE_WRITE_THROUGH);
}

} // namespace ldq::termui
