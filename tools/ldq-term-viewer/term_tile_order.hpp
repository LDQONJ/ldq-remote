#pragma once

#include <algorithm>
#include <cmath>
#include <cstddef>
#include <cstdio>
#include <string>
#include <vector>

#ifdef _WIN32
#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#include <windows.h>
#endif

namespace ldq::termui {

inline std::vector<std::string> defaultTermTileOrder() {
  return {"exit", "new_tab", "sync"};
}

inline std::vector<std::string> parseTermTileOrder(const std::string& raw) {
  std::vector<std::string> out;
  size_t pos = 0;
  while (pos <= raw.size()) {
    size_t comma = raw.find(',', pos);
    std::string token = (comma == std::string::npos) ? raw.substr(pos) : raw.substr(pos, comma - pos);
    size_t start = token.find_first_not_of(" \t\r\n");
    size_t end = token.find_last_not_of(" \t\r\n");
    if (start != std::string::npos && end != std::string::npos) {
      std::string clean = token.substr(start, end - start + 1);
      if (!clean.empty() && std::find(out.begin(), out.end(), clean) == out.end()) {
        out.push_back(std::move(clean));
      }
    }
    if (comma == std::string::npos) break;
    pos = comma + 1;
  }
  return out;
}

inline std::string formatTermTileOrder(const std::vector<std::string>& order) {
  std::string out;
  std::vector<std::string> seen;
  for (const auto& k : order) {
    if (k.empty() || std::find(seen.begin(), seen.end(), k) != seen.end()) continue;
    seen.push_back(k);
    if (!out.empty()) out.push_back(',');
    out += k;
  }
  return out;
}

inline std::vector<std::string> mergeTermTileOrder(
    const std::vector<std::string>& saved,
    const std::vector<std::string>& defaults = defaultTermTileOrder()) {
  std::vector<std::string> out;
  out.reserve(defaults.size());
  for (const auto& k : saved) {
    if (std::find(defaults.begin(), defaults.end(), k) != defaults.end() &&
        std::find(out.begin(), out.end(), k) == out.end()) {
      out.push_back(k);
    }
  }
  for (const auto& k : defaults) {
    if (std::find(out.begin(), out.end(), k) == out.end()) {
      out.push_back(k);
    }
  }
  return out;
}

inline std::vector<std::string> reorderTermTileOrder(
    const std::vector<std::string>& order,
    const std::string& movingKey,
    const std::string& targetKey) {
  if (movingKey.empty() || targetKey.empty() || movingKey == targetKey) return order;
  auto movingIt = std::find(order.begin(), order.end(), movingKey);
  auto targetIt = std::find(order.begin(), order.end(), targetKey);
  if (movingIt == order.end() || targetIt == order.end()) return order;
  const size_t targetIdx = static_cast<size_t>(std::distance(order.begin(), targetIt));
  std::vector<std::string> next = order;
  next.erase(next.begin() + std::distance(order.begin(), movingIt));
  next.insert(next.begin() + static_cast<std::ptrdiff_t>(targetIdx), movingKey);
  return next;
}

inline int computeTermTileSwapTargetIndex(
    int currentIndex,
    float tileWidth,
    float tileGap,
    float dragOffsetX,
    int itemCount) {
  const float step = tileWidth + tileGap;
  if (itemCount <= 1 || currentIndex < 0 || currentIndex >= itemCount || step <= 0.0f) {
    return currentIndex;
  }
  const int deltaSteps = static_cast<int>(std::lround(dragOffsetX / step));
  return std::clamp(currentIndex + deltaSteps, 0, itemCount - 1);
}

#ifdef _WIN32
inline std::wstring termTileOrderPathFromPrefsPath(const std::wstring& prefsPath) {
  size_t slash = prefsPath.find_last_of(L"\\/");
  if (slash == std::wstring::npos) return L"term_tile_order.txt";
  return prefsPath.substr(0, slash + 1) + L"term_tile_order.txt";
}

inline std::string loadTermTileOrderRaw(const std::wstring& path) {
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

inline void saveTermTileOrderRaw(const std::wstring& path, const std::string& raw) {
  const std::wstring tmp = path + L".tmp";
  FILE* fp = _wfopen(tmp.c_str(), L"wb");
  if (!fp) return;
  const bool ok = (std::fwrite(raw.data(), 1, raw.size(), fp) == raw.size());
  std::fclose(fp);
  if (ok) {
    MoveFileExW(tmp.c_str(), path.c_str(), MOVEFILE_REPLACE_EXISTING | MOVEFILE_WRITE_THROUGH);
  }
}
#else
inline std::string termTileOrderPathFromPrefsPath(const std::string& prefsPath) {
  size_t slash = prefsPath.find_last_of('/');
  if (slash == std::string::npos) return "term_tile_order.txt";
  return prefsPath.substr(0, slash + 1) + "term_tile_order.txt";
}

inline std::string loadTermTileOrderRaw(const std::string& path) {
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

inline void saveTermTileOrderRaw(const std::string& path, const std::string& raw) {
  const std::string tmp = path + ".tmp";
  FILE* fp = std::fopen(tmp.c_str(), "wb");
  if (!fp) return;
  const bool ok = (std::fwrite(raw.data(), 1, raw.size(), fp) == raw.size());
  std::fclose(fp);
  if (ok) {
    std::rename(tmp.c_str(), path.c_str());
  }
}
#endif

} // namespace ldq::termui
