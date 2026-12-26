#pragma once

#include "color_schemes.hpp"
#include "mini_json.hpp"

#include <fontconfig/fontconfig.h>
#include <sys/stat.h>
#include <unistd.h>

#include <algorithm>
#include <cctype>
#include <cmath>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <fstream>
#include <map>
#include <set>
#include <sstream>
#include <string>
#include <vector>

namespace ldq::termui {

struct TermPrefs {
  std::string themeOverride = "follow";   // "follow" | "dark" | "light"
  std::string colorSchemeId = "auto";     // "auto" | scheme id
  std::string contrastBoost = "balanced"; // "off" | "balanced" | "high"
  std::string cursorStyle = "bar";        // "bar" | "block" | "underline"
  double fontSizePt = 10.5;               // 5.0..24.0, step 0.5
  double lineHeight = 0.0;                // 0.0 = auto, else 0.90..2.20, step 0.05
  double cellWidth = 0.0;                 // 0.0 = auto, else 0.46..0.90, step 0.02
  std::string termFontLatin;              // "" = auto (JetBrains Mono)
  std::string termFontCjk;                // "" = auto (system fallback)
  bool autoCopySelection = false;
  bool floatOnLeft = false;
  double floatYFraction = 0.38;
  int winWidth = 980;
  int winHeight = 640;
  bool winMaximized = false;
};

struct HudPalette {
  bool isLight = false;
  uint32_t appBg = 0x0A0A0C;
  uint32_t surfaceElevated = 0x1B1B20;
  uint32_t surfaceSubtle = 0x17171B;
  uint32_t hairlineBorder = 0x27272E;
  uint32_t borderStrong = 0x3A3A44;
  uint32_t textPrimary = 0xF4F4F5;
  uint32_t textSecondary = 0xA1A1AA;
  uint32_t textMuted = 0x71717A;
  uint32_t accentPrimary = 0xFAFAFA;
  uint32_t accentOnPrimary = 0x09090B;
  uint32_t statusSuccess = 0x34C759;
  uint32_t statusWarning = 0xF59E0B;
  uint32_t statusDanger = 0xEF4444;
  const char* panelSurfaceRgba = "rgba(17, 17, 22, 0.96)";
  const char* panelBorderRgba = "rgba(58, 58, 68, 0.78)";
  const char* rowHoverRgba = "rgba(39, 39, 46, 0.45)";
  const char* segHoverRgba = "rgba(39, 39, 46, 0.65)";
  const char* chipHover = "#26262E";
  const char* dangerBgRgba = "rgba(239, 68, 68, 0.11)";
  const char* dangerHoverRgba = "rgba(239, 68, 68, 0.22)";
  const char* dangerBorderRgba = "rgba(239, 68, 68, 0.55)";
  const char* fabBgRgba = "rgba(27, 27, 32, 0.86)";
  const char* fabHoverRgba = "rgba(42, 42, 50, 0.96)";
  const char* bannerBg = "#272214";
  const char* bannerFg = "#fcd34d";
  const char* closeHover = "#e81123";
};

inline HudPalette hudPaletteForTheme(bool isLight) {
  if (!isLight) return HudPalette{};
  HudPalette p;
  p.isLight = true;
  p.appBg = 0xF4F5F7;
  p.surfaceElevated = 0xF1F3F6;
  p.surfaceSubtle = 0xF8F9FB;
  p.hairlineBorder = 0xE2E5EB;
  p.borderStrong = 0xCBD0D8;
  p.textPrimary = 0x111827;
  p.textSecondary = 0x4B5563;
  p.textMuted = 0x6B7280;
  p.accentPrimary = 0x18181B;
  p.accentOnPrimary = 0xFFFFFF;
  p.statusSuccess = 0x16A34A;
  p.statusWarning = 0xD97706;
  p.statusDanger = 0xDC2626;
  p.panelSurfaceRgba = "rgba(255, 255, 255, 0.97)";
  p.panelBorderRgba = "rgba(203, 208, 216, 0.95)";
  p.rowHoverRgba = "rgba(15, 23, 42, 0.05)";
  p.segHoverRgba = "rgba(15, 23, 42, 0.08)";
  p.chipHover = "#E5E7EB";
  p.dangerBgRgba = "rgba(220, 38, 38, 0.08)";
  p.dangerHoverRgba = "rgba(220, 38, 38, 0.16)";
  p.dangerBorderRgba = "rgba(220, 38, 38, 0.42)";
  p.fabBgRgba = "rgba(255, 255, 255, 0.88)";
  p.fabHoverRgba = "rgba(241, 243, 246, 0.98)";
  p.bannerBg = "#fffbeb";
  p.bannerFg = "#92400e";
  p.closeHover = "#e81123";
  return p;
}

inline std::string jsonEscape(const std::string& s) {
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
          char buf[8]{};
          std::snprintf(buf, sizeof(buf), "\\u%04x", c);
          out += buf;
        } else {
          out.push_back(static_cast<char>(c));
        }
        break;
    }
  }
  return out;
}

inline double clampSnapFontSizePt(double pt) {
  if (!std::isfinite(pt)) return 10.5;
  return std::round(std::clamp(pt, 5.0, 24.0) * 2.0) * 0.5;
}

inline double clampSnapLineHeight(double lh) {
  if (!std::isfinite(lh) || lh <= 0.01) return 0.0;
  return std::round(std::clamp(lh, 0.90, 2.20) * 20.0) / 20.0;
}

inline double clampSnapCellWidth(double cw) {
  if (!std::isfinite(cw) || cw <= 0.01) return 0.0;
  return std::round(std::clamp(cw, 0.46, 0.90) * 50.0) / 50.0;
}

inline std::string formatFontSizePt(double pt) {
  int halves = static_cast<int>(std::lround(clampSnapFontSizePt(pt) * 2.0));
  char buf[32]{};
  if (halves % 2 == 0) std::snprintf(buf, sizeof(buf), "%dpt", halves / 2);
  else std::snprintf(buf, sizeof(buf), "%d.5pt", halves / 2);
  return std::string(buf);
}

inline std::string formatLineHeight(double lh) {
  double v = clampSnapLineHeight(lh);
  if (v <= 0.0) return "自动";
  int hundredths = static_cast<int>(std::lround(v * 100.0));
  char buf[32]{};
  if (hundredths % 10 == 0) std::snprintf(buf, sizeof(buf), "%d.%d", hundredths / 100, (hundredths % 100) / 10);
  else std::snprintf(buf, sizeof(buf), "%d.%02d", hundredths / 100, hundredths % 100);
  return std::string(buf);
}

inline std::string formatCellWidth(double cw) {
  double v = clampSnapCellWidth(cw);
  if (v <= 0.0) return "自动";
  int hundredths = static_cast<int>(std::lround(v * 100.0));
  char buf[32]{};
  std::snprintf(buf, sizeof(buf), "%d.%02d", hundredths / 100, hundredths % 100);
  return std::string(buf);
}

inline int contrastBoostToMode(const std::string& cb) {
  if (cb == "off") return 0;
  if (cb == "high") return 2;
  return 1;
}

inline std::string prefsFilePath() {
  const char* xdg = std::getenv("XDG_CONFIG_HOME");
  std::string base;
  if (xdg && xdg[0] != '\0') {
    base = std::string(xdg) + "/ldq-remote";
  } else {
    const char* home = std::getenv("HOME");
    if (!home || home[0] == '\0') return {};
    base = std::string(home) + "/.config/ldq-remote";
  }
  mkdir(base.c_str(), 0700);
  return base + "/terminal_prefs_linux.json";
}

inline TermPrefs loadTermPrefs() {
  TermPrefs p;
  std::string path = prefsFilePath();
  if (path.empty()) return p;
  std::ifstream ifs(path);
  if (!ifs) return p;
  std::ostringstream oss;
  oss << ifs.rdbuf();
  ldq::json::Value v;
  if (!ldq::json::parse(oss.str(), v) || !v.isObject()) return p;
  auto ov = v.getString("themeOverride", p.themeOverride);
  if (ov == "follow" || ov == "dark" || ov == "light") p.themeOverride = ov;
  auto sc = v.getString("colorSchemeId", p.colorSchemeId);
  if (sc == "auto" || findColorScheme(sc)) p.colorSchemeId = sc;
  auto cb = v.getString("contrastBoost", p.contrastBoost);
  if (cb == "off" || cb == "balanced" || cb == "high") p.contrastBoost = cb;
  auto cs = v.getString("cursorStyle", p.cursorStyle);
  if (cs == "bar" || cs == "block" || cs == "underline") p.cursorStyle = cs;
  p.fontSizePt = clampSnapFontSizePt(v.getNumber("fontSizePt", p.fontSizePt));
  p.lineHeight = clampSnapLineHeight(v.getNumber("lineHeight", p.lineHeight));
  p.cellWidth = clampSnapCellWidth(v.getNumber("cellWidth", p.cellWidth));
  p.termFontLatin = v.getString("termFontLatin", "");
  p.termFontCjk = v.getString("termFontCjk", "");
  p.autoCopySelection = v.getBool("autoCopySelection", false);
  p.floatOnLeft = v.getBool("floatOnLeft", false);
  p.floatYFraction = std::clamp(v.getNumber("floatYFraction", 0.46), 0.08, 0.90);
  p.winWidth = std::clamp(static_cast<int>(v.getNumber("winWidth", 980)), 520, 3840);
  p.winHeight = std::clamp(static_cast<int>(v.getNumber("winHeight", 640)), 320, 2160);
  p.winMaximized = v.getBool("winMaximized", false);
  return p;
}

inline void saveTermPrefs(const TermPrefs& p) {
  std::string path = prefsFilePath();
  if (path.empty()) return;
  std::ostringstream oss;
  oss << "{\n"
      << "  \"themeOverride\": \"" << jsonEscape(p.themeOverride) << "\",\n"
      << "  \"colorSchemeId\": \"" << jsonEscape(p.colorSchemeId) << "\",\n"
      << "  \"contrastBoost\": \"" << jsonEscape(p.contrastBoost) << "\",\n"
      << "  \"cursorStyle\": \"" << jsonEscape(p.cursorStyle) << "\",\n"
      << "  \"fontSizePt\": " << p.fontSizePt << ",\n"
      << "  \"lineHeight\": " << p.lineHeight << ",\n"
      << "  \"cellWidth\": " << p.cellWidth << ",\n"
      << "  \"termFontLatin\": \"" << jsonEscape(p.termFontLatin) << "\",\n"
      << "  \"termFontCjk\": \"" << jsonEscape(p.termFontCjk) << "\",\n"
      << "  \"autoCopySelection\": " << (p.autoCopySelection ? "true" : "false") << ",\n"
      << "  \"floatOnLeft\": " << (p.floatOnLeft ? "true" : "false") << ",\n"
      << "  \"floatYFraction\": " << p.floatYFraction << ",\n"
      << "  \"winWidth\": " << p.winWidth << ",\n"
      << "  \"winHeight\": " << p.winHeight << ",\n"
      << "  \"winMaximized\": " << (p.winMaximized ? "true" : "false") << "\n"
      << "}\n";
  std::ofstream ofs(path, std::ios::trunc);
  if (ofs) ofs << oss.str();
}

inline bool registerBundledJetBrainsFonts(const std::string& exeDir) {
  static const char* kFontFiles[] = {
      "JetBrainsMono-Regular.ttf",
      "JetBrainsMono-Bold.ttf",
      "JetBrainsMono-Italic.ttf",
      "JetBrainsMono-BoldItalic.ttf",
  };
  std::vector<std::string> dirs;
  if (!exeDir.empty()) dirs.push_back(exeDir + "/fonts");
  dirs.push_back("/opt/ldq-remote/fonts");
  dirs.push_back("/usr/share/fonts/ldq-remote");

  FcConfig* cfg = FcConfigGetCurrent();
  if (!cfg) return false;
  bool loadedAny = false;
  for (const auto& dir : dirs) {
    bool dirFound = false;
    for (const char* fn : kFontFiles) {
      std::string full = dir + "/" + fn;
      if (::access(full.c_str(), R_OK) == 0) {
        if (FcConfigAppFontAddFile(cfg, reinterpret_cast<const FcChar8*>(full.c_str()))) {
          loadedAny = true;
          dirFound = true;
        }
      }
    }
    if (dirFound) break;
  }
  return loadedAny;
}

struct SystemFontItem {
  std::string family;
  std::string displayName;
  bool isMono = false;
  bool hasCjk = false;
};

inline bool asciiCaseInsensitiveLess(const std::string& a, const std::string& b) {
  size_t n = std::min(a.size(), b.size());
  for (size_t i = 0; i < n; ++i) {
    unsigned char ca = static_cast<unsigned char>(a[i]);
    unsigned char cb = static_cast<unsigned char>(b[i]);
    int la = (ca < 128) ? std::tolower(ca) : static_cast<int>(ca);
    int lb = (cb < 128) ? std::tolower(cb) : static_cast<int>(cb);
    if (la != lb) return la < lb;
  }
  return a.size() < b.size();
}

inline std::string pickFontDisplayName(FcPattern* font, const std::string& canon) {
  if (!font) return canon;
  std::string fallbackZh;
  for (int i = 0;; ++i) {
    FcChar8* fam = nullptr;
    if (FcPatternGetString(font, FC_FAMILY, i, &fam) != FcResultMatch || !fam) break;
    FcChar8* lang = nullptr;
    if (FcPatternGetString(font, FC_FAMILYLANG, i, &lang) == FcResultMatch && lang) {
      std::string l(reinterpret_cast<const char*>(lang));
      std::transform(l.begin(), l.end(), l.begin(), [](unsigned char c) {
        return c < 128 ? static_cast<char>(std::tolower(c)) : static_cast<char>(c);
      });
      if (l == "zh-cn" || l == "zh-hans" || l == "zh-hans-cn") {
        std::string disp(reinterpret_cast<const char*>(fam));
        if (!disp.empty()) return disp;
      }
      if (fallbackZh.empty() && (l == "zh" || l.rfind("zh-", 0) == 0)) {
        std::string disp(reinterpret_cast<const char*>(fam));
        if (!disp.empty()) fallbackZh = disp;
      }
    }
  }
  return fallbackZh.empty() ? canon : fallbackZh;
}

inline std::string pickFontCanonicalName(FcPattern* font) {
  if (!font) return {};
  std::string first;
  for (int i = 0;; ++i) {
    FcChar8* fam = nullptr;
    if (FcPatternGetString(font, FC_FAMILY, i, &fam) != FcResultMatch || !fam) break;
    std::string name(reinterpret_cast<const char*>(fam));
    if (first.empty()) first = name;
    FcChar8* lang = nullptr;
    if (FcPatternGetString(font, FC_FAMILYLANG, i, &lang) == FcResultMatch && lang) {
      std::string l(reinterpret_cast<const char*>(lang));
      std::transform(l.begin(), l.end(), l.begin(), [](unsigned char c) {
        return c < 128 ? static_cast<char>(std::tolower(c)) : static_cast<char>(c);
      });
      if (l == "en" || l == "en-us") return name;
    }
  }
  return first;
}

inline void listSystemFontLists(std::vector<SystemFontItem>& latinOut,
                                std::vector<SystemFontItem>& cjkOut) {
  latinOut.clear();
  cjkOut.clear();
  latinOut.push_back({"", "自动（默认）", true, true});
  cjkOut.push_back({"", "自动（默认）", false, true});

  std::set<std::string> monoSet;
  for (int spacing : {FC_MONO, FC_DUAL, FC_CHARCELL}) {
    FcPattern* mpat = FcPatternCreate();
    FcPatternAddInteger(mpat, FC_SPACING, spacing);
    FcObjectSet* mos = FcObjectSetBuild(FC_FAMILY, FC_FAMILYLANG, nullptr);
    if (FcFontSet* fs = FcFontList(nullptr, mpat, mos)) {
      for (int i = 0; i < fs->nfont; ++i) {
        std::string canon = pickFontCanonicalName(fs->fonts[i]);
        if (!canon.empty()) monoSet.insert(canon);
      }
      FcFontSetDestroy(fs);
    }
    FcObjectSetDestroy(mos);
    FcPatternDestroy(mpat);
  }

  std::set<std::string> cjkSet;
  {
    FcPattern* cpat = FcPatternCreate();
    FcCharSet* cs = FcCharSetCreate();
    FcCharSetAddChar(cs, 0x4E2Du);  // '中' (matches Windows HasCharacter(0x4E2D))
    FcPatternAddCharSet(cpat, FC_CHARSET, cs);
    FcObjectSet* cos = FcObjectSetBuild(FC_FAMILY, FC_FAMILYLANG, nullptr);
    if (FcFontSet* fs = FcFontList(nullptr, cpat, cos)) {
      for (int i = 0; i < fs->nfont; ++i) {
        std::string canon = pickFontCanonicalName(fs->fonts[i]);
        if (!canon.empty()) cjkSet.insert(canon);
      }
      FcFontSetDestroy(fs);
    }
    FcObjectSetDestroy(cos);
    FcCharSetDestroy(cs);
    FcPatternDestroy(cpat);
  }

  std::map<std::string, SystemFontItem> byFamily;
  {
    FcPattern* apat = FcPatternCreate();
    FcObjectSet* aos = FcObjectSetBuild(FC_FAMILY, FC_FAMILYLANG, FC_SPACING, nullptr);
    if (FcFontSet* fs = FcFontList(nullptr, apat, aos)) {
      for (int i = 0; i < fs->nfont; ++i) {
        std::string canon = pickFontCanonicalName(fs->fonts[i]);
        if (canon.empty() || canon[0] == '@') continue;
        std::string disp = pickFontDisplayName(fs->fonts[i], canon);
        bool isMono = (monoSet.count(canon) != 0);
        int sp = 0;
        if (FcPatternGetInteger(fs->fonts[i], FC_SPACING, 0, &sp) == FcResultMatch &&
            (sp == FC_MONO || sp == FC_DUAL || sp == FC_CHARCELL)) {
          isMono = true;
        }
        bool hasCjk = (cjkSet.count(canon) != 0);
        auto it = byFamily.find(canon);
        if (it == byFamily.end()) {
          byFamily.emplace(canon, SystemFontItem{canon, disp, isMono, hasCjk});
        } else {
          if (isMono) it->second.isMono = true;
          if (hasCjk) it->second.hasCjk = true;
          if (it->second.displayName == canon && disp != canon) {
            it->second.displayName = disp;
          }
        }
      }
      FcFontSetDestroy(fs);
    }
    FcObjectSetDestroy(aos);
    FcPatternDestroy(apat);
  }

  for (const auto& [_, item] : byFamily) {
    latinOut.push_back(item);
    if (item.hasCjk) cjkOut.push_back(item);
  }

  if (latinOut.size() > 1) {
    std::sort(latinOut.begin() + 1, latinOut.end(),
              [](const SystemFontItem& a, const SystemFontItem& b) {
                if (a.isMono != b.isMono) return a.isMono;
                if (a.displayName != b.displayName) {
                  return asciiCaseInsensitiveLess(a.displayName, b.displayName);
                }
                return asciiCaseInsensitiveLess(a.family, b.family);
              });
  }
  if (cjkOut.size() > 1) {
    std::sort(cjkOut.begin() + 1, cjkOut.end(),
              [](const SystemFontItem& a, const SystemFontItem& b) {
                if (a.displayName != b.displayName) {
                  return asciiCaseInsensitiveLess(a.displayName, b.displayName);
                }
                return asciiCaseInsensitiveLess(a.family, b.family);
              });
  }
}

inline std::vector<std::string> listMonospaceFonts() {
  std::set<std::string> names;
  FcPattern* pat = FcPatternCreate();
  FcPatternAddInteger(pat, FC_SPACING, FC_MONO);
  FcObjectSet* os = FcObjectSetBuild(FC_FAMILY, nullptr);
  if (FcFontSet* fs = FcFontList(nullptr, pat, os)) {
    for (int i = 0; i < fs->nfont; ++i) {
      FcChar8* fam = nullptr;
      if (FcPatternGetString(fs->fonts[i], FC_FAMILY, 0, &fam) == FcResultMatch && fam) {
        std::string s(reinterpret_cast<const char*>(fam));
        if (!s.empty() && s.find("CJK") == std::string::npos &&
            s.find("Emoji") == std::string::npos &&
            s.find("SignWriting") == std::string::npos) {
          names.insert(s);
        }
      }
    }
    FcFontSetDestroy(fs);
  }
  FcObjectSetDestroy(os);
  FcPatternDestroy(pat);
  return std::vector<std::string>(names.begin(), names.end());
}

inline std::vector<std::string> listCjkFonts() {
  std::set<std::string> names;
  FcPattern* pat = FcPatternCreate();
  FcLangSet* ls = FcLangSetCreate();
  FcLangSetAdd(ls, reinterpret_cast<const FcChar8*>("zh-cn"));
  FcPatternAddLangSet(pat, FC_LANG, ls);
  FcObjectSet* os = FcObjectSetBuild(FC_FAMILY, nullptr);
  if (FcFontSet* fs = FcFontList(nullptr, pat, os)) {
    for (int i = 0; i < fs->nfont; ++i) {
      FcChar8* fam = nullptr;
      if (FcPatternGetString(fs->fonts[i], FC_FAMILY, 0, &fam) == FcResultMatch && fam) {
        std::string s(reinterpret_cast<const char*>(fam));
        if (!s.empty()) names.insert(s);
      }
    }
    FcFontSetDestroy(fs);
  }
  FcObjectSetDestroy(os);
  FcLangSetDestroy(ls);
  FcPatternDestroy(pat);
  return std::vector<std::string>(names.begin(), names.end());
}

}  // namespace ldq::termui
