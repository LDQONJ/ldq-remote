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
  std::string contrastBoost = "balanced"; // "off" | "balanced" | "high"
  std::string cursorStyle = "bar";      // "bar" | "block" | "underline"
  float fontSizePt = 10.5f;             // 5.0..24.0pt (step 0.5pt, matching Windows Terminal pt units)
  float lineHeight = 0.0f;              // 0.0 = auto (font ascent+descent+lineGap), else 0.90..2.20 (step 0.05, multiple of font size)
  float cellWidth = 0.0f;               // 0.0 = auto (font advance), else 0.46..0.90 (step 0.02, multiple of font size)
  std::string termFontLatin = "";       // "" = auto (JetBrains Mono / Cascadia Mono / Consolas)
  std::string termFontCjk = "";         // "" = auto (system fallback)
  bool autoCopySelection = false;
  bool inlineSuggestEnabled = true;
  bool notifyEnabled = true;
  bool notifyAttention = true;
  bool notifyDesktop = true;
  bool notifyTabBadge = true;
  bool notifySound = false;
  bool notifyOnBell = true;
  bool floatOnLeft = false;
  float floatYFraction = 0.38f;
  int winWidthDip = 980;
  int winHeightDip = 620;
  bool winMaximized = false;
  bool hasWinPos = false;
  int winX = 0;
  int winY = 0;
};

inline float clampSnapFontSizePt(double pt) {
  if (!std::isfinite(pt)) return 10.5f;
  double clamped = std::clamp(pt, 5.0, 24.0);
  return static_cast<float>(std::round(clamped * 2.0) * 0.5);
}

inline std::wstring formatFontSizePtWide(float pt) {
  int halves = static_cast<int>(std::lround(clampSnapFontSizePt(pt) * 2.0f));
  int whole = halves / 2;
  if ((halves % 2) == 0) return std::to_wstring(whole) + L"pt";
  return std::to_wstring(whole) + L".5pt";
}

inline float clampSnapLineHeight(double lh) {
  if (!std::isfinite(lh) || lh <= 0.01) return 0.0f;
  double clamped = std::clamp(lh, 0.90, 2.20);
  return static_cast<float>(std::round(clamped * 20.0) / 20.0);
}

inline std::wstring formatLineHeightWide(float lh) {
  float v = clampSnapLineHeight(lh);
  if (v <= 0.0f) return L"自动";
  int hundredths = static_cast<int>(std::lround(v * 100.0f));
  int whole = hundredths / 100;
  int frac = std::abs(hundredths % 100);
  if (frac == 0) return std::to_wstring(whole) + L".0";
  if (frac % 10 == 0) return std::to_wstring(whole) + L"." + std::to_wstring(frac / 10);
  std::wstring fs = std::to_wstring(frac);
  if (fs.size() < 2) fs = L"0" + fs;
  return std::to_wstring(whole) + L"." + fs;
}

inline float clampSnapCellWidth(double cw) {
  if (!std::isfinite(cw) || cw <= 0.01) return 0.0f;
  double clamped = std::clamp(cw, 0.46, 0.90);
  return static_cast<float>(std::round(clamped * 50.0) / 50.0);
}

inline std::wstring formatCellWidthWide(float cw) {
  float v = clampSnapCellWidth(cw);
  if (v <= 0.0f) return L"自动";
  int hundredths = static_cast<int>(std::lround(v * 100.0f));
  int whole = hundredths / 100;
  int frac = std::abs(hundredths % 100);
  std::wstring fs = std::to_wstring(frac);
  if (fs.size() < 2) fs = L"0" + fs;
  return std::to_wstring(whole) + L"." + fs;
}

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
  auto cb = v.getString("contrastBoost", p.contrastBoost);
  if (cb == "off" || cb == "balanced" || cb == "high") p.contrastBoost = cb;
  auto cs = v.getString("cursorStyle", p.cursorStyle);
  if (cs == "bar" || cs == "block" || cs == "underline") p.cursorStyle = cs;
  if (v.get("fontSizePt") != nullptr) {
    p.fontSizePt = clampSnapFontSizePt(v.getNumber("fontSizePt", p.fontSizePt));
  } else if (v.get("fontSize") != nullptr) {
    // Migrate legacy integer DIP (px) setting to nearest 0.5pt (1px = 0.75pt).
    double px = v.getNumber("fontSize", 14.0);
    p.fontSizePt = clampSnapFontSizePt(px * 0.75);
  }
  p.lineHeight = clampSnapLineHeight(v.getNumber("lineHeight", p.lineHeight));
  p.cellWidth = clampSnapCellWidth(v.getNumber("cellWidth", p.cellWidth));
  p.termFontLatin = v.getString("termFontLatin", p.termFontLatin);
  p.termFontCjk = v.getString("termFontCjk", p.termFontCjk);
  p.autoCopySelection = v.getBool("autoCopySelection", p.autoCopySelection);
  p.inlineSuggestEnabled = v.getBool("inlineSuggestEnabled", p.inlineSuggestEnabled);
  p.notifyEnabled = v.getBool("notifyEnabled", p.notifyEnabled);
  p.notifyAttention = v.getBool("notifyAttention", p.notifyAttention);
  p.notifyDesktop = v.getBool("notifyDesktop", p.notifyDesktop);
  p.notifyTabBadge = v.getBool("notifyTabBadge", p.notifyTabBadge);
  p.notifySound = v.getBool("notifySound", p.notifySound);
  p.notifyOnBell = v.getBool("notifyOnBell", p.notifyOnBell);
  p.floatOnLeft = v.getBool("floatOnLeft", p.floatOnLeft);
  double yf = v.getNumber("floatYFraction", p.floatYFraction);
  if (std::isfinite(yf)) p.floatYFraction = std::clamp(static_cast<float>(yf), 0.0f, 1.0f);
  p.winWidthDip = std::clamp(static_cast<int>(v.getInt("winWidthDip", p.winWidthDip)), 560, 4096);
  p.winHeightDip = std::clamp(static_cast<int>(v.getInt("winHeightDip", p.winHeightDip)), 360, 2160);
  p.winMaximized = v.getBool("winMaximized", p.winMaximized);
  if (v.objVal.find("winX") != v.objVal.end() && v.objVal.find("winY") != v.objVal.end()) {
    p.winX = std::clamp(static_cast<int>(v.getInt("winX", 0)), -32768, 32768);
    p.winY = std::clamp(static_cast<int>(v.getInt("winY", 0)), -32768, 32768);
    p.hasWinPos = true;
  }
  return p;
}

inline void savePrefs(const TermPrefs& p) {
  auto obj = ldq::json::Value::object();
  obj.objVal["themeOverride"] = ldq::json::Value::string(p.themeOverride);
  obj.objVal["colorSchemeId"] = ldq::json::Value::string(p.colorSchemeId);
  obj.objVal["contrastBoost"] = ldq::json::Value::string(p.contrastBoost);
  obj.objVal["cursorStyle"] = ldq::json::Value::string(p.cursorStyle);
  obj.objVal["fontSizePt"] = ldq::json::Value::number(p.fontSizePt);
  obj.objVal["fontSize"] = ldq::json::Value::number(static_cast<int>(std::lround(p.fontSizePt * (96.0f / 72.0f))));
  obj.objVal["lineHeight"] = ldq::json::Value::number(p.lineHeight);
  obj.objVal["cellWidth"] = ldq::json::Value::number(p.cellWidth);
  obj.objVal["termFontLatin"] = ldq::json::Value::string(p.termFontLatin);
  obj.objVal["termFontCjk"] = ldq::json::Value::string(p.termFontCjk);
  obj.objVal["autoCopySelection"] = ldq::json::Value::boolean(p.autoCopySelection);
  obj.objVal["inlineSuggestEnabled"] = ldq::json::Value::boolean(p.inlineSuggestEnabled);
  obj.objVal["notifyEnabled"] = ldq::json::Value::boolean(p.notifyEnabled);
  obj.objVal["notifyAttention"] = ldq::json::Value::boolean(p.notifyAttention);
  obj.objVal["notifyDesktop"] = ldq::json::Value::boolean(p.notifyDesktop);
  obj.objVal["notifyTabBadge"] = ldq::json::Value::boolean(p.notifyTabBadge);
  obj.objVal["notifySound"] = ldq::json::Value::boolean(p.notifySound);
  obj.objVal["notifyOnBell"] = ldq::json::Value::boolean(p.notifyOnBell);
  obj.objVal["floatOnLeft"] = ldq::json::Value::boolean(p.floatOnLeft);
  obj.objVal["floatYFraction"] = ldq::json::Value::number(p.floatYFraction);
  obj.objVal["winWidthDip"] = ldq::json::Value::number(p.winWidthDip);
  obj.objVal["winHeightDip"] = ldq::json::Value::number(p.winHeightDip);
  obj.objVal["winMaximized"] = ldq::json::Value::boolean(p.winMaximized);
  if (p.hasWinPos) {
    obj.objVal["winX"] = ldq::json::Value::number(std::clamp(p.winX, -32768, 32768));
    obj.objVal["winY"] = ldq::json::Value::number(std::clamp(p.winY, -32768, 32768));
  }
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
