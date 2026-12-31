#pragma once

#include <algorithm>
#include <cmath>
#include <cstddef>
#include <cstdint>
#include <cstdio>
#include <string>
#include <unordered_map>
#include <vector>

#include "stream_protocol.hpp"
#include "viewer_protocol.hpp"

namespace ldq_viewer {

constexpr double kHudRttAlertThresholdMs = 100.0;
constexpr double kHudLossAlertThresholdPercent = 10.0;

struct HudLine {
  std::string text;
  bool isAlert = false;
  bool isWarning = false;
};

struct QuickTransportSwitch {
  bool available = false;
  bool relayDisabled = false;
  std::string targetKind;
  std::string targetAddr;
  std::string label;
};

namespace hud_fmt {

constexpr int kDefaultControlPanelWidthDp = 380;
constexpr int kMaxStreamBitrateMbps = 200;

inline bool shouldDockControlPanelOutsideRight(
    bool isAndroidHost,
    bool isFullscreen,
    bool isFloating,
    int clientW,
    int desiredPanelW) {
  if (isFullscreen || isFloating) return false;
  if (isAndroidHost) return true;
  return clientW > 0 && clientW < desiredPanelW + 48;
}

inline int computeControlPanelWidth(
    bool dockOutsideRight,
    int clientW,
    int workW) {
  const int desiredW = kDefaultControlPanelWidthDp;
  if (dockOutsideRight) {
    if (workW > 0) {
      const int maxWorkW = std::max(280, workW - 20);
      return std::min(desiredW, maxWorkW);
    }
    return desiredW;
  }
  const int safeClientW = (clientW > 0) ? clientW : 1280;
  const int minW = std::min(300, std::max(260, safeClientW - 24));
  const int maxW = std::max(300, std::min(desiredW, safeClientW - 24));
  return std::clamp(desiredW, minW, maxW);
}

inline float bitrateMbpsToSliderFrac(int mbps) {
  const int clamped = std::clamp(mbps, 1, kMaxStreamBitrateMbps);
  const double span = static_cast<double>(kMaxStreamBitrateMbps - 1);
  return static_cast<float>(std::clamp(std::sqrt(static_cast<double>(clamped - 1) / span), 0.0, 1.0));
}

inline int sliderFracToBitrateMbps(float frac) {
  const double f = static_cast<double>(std::clamp(frac, 0.0f, 1.0f));
  const double span = static_cast<double>(kMaxStreamBitrateMbps - 1);
  return std::clamp(static_cast<int>(std::lround(1.0 + span * f * f)), 1, kMaxStreamBitrateMbps);
}

inline std::string toLowerAscii(std::string s) {
  for (char& c : s) {
    if (c >= 'A' && c <= 'Z') c = static_cast<char>(c - 'A' + 'a');
  }
  return s;
}

inline bool startsWithIgnoreCase(const std::string& s, const char* prefix) {
  std::string sl = toLowerAscii(s);
  std::string pl = toLowerAscii(prefix ? prefix : "");
  return sl.size() >= pl.size() && sl.compare(0, pl.size(), pl) == 0;
}

inline bool containsIgnoreCase(const std::string& s, const char* sub) {
  if (!sub || !*sub) return false;
  std::string sl = toLowerAscii(s);
  std::string pl = toLowerAscii(sub);
  return sl.find(pl) != std::string::npos;
}

inline std::string formatElapsedHms(int64_t elapsedSeconds) {
  int64_t safe = elapsedSeconds < 0 ? 0 : elapsedSeconds;
  int64_t h = safe / 3600;
  int64_t m = (safe % 3600) / 60;
  int64_t s = safe % 60;
  char buf[32];
  std::snprintf(buf, sizeof(buf), "%02lld:%02lld:%02lld",
                static_cast<long long>(h),
                static_cast<long long>(m),
                static_cast<long long>(s));
  return std::string(buf);
}

inline std::string formatBitrateSpaced(uint64_t bytesPerSec) {
  double bitsPerSec = static_cast<double>(bytesPerSec) * 8.0;
  char buf[48];
  if (bitsPerSec >= 1000000.0) {
    std::snprintf(buf, sizeof(buf), "%.1f Mbps", bitsPerSec / 1000000.0);
  } else if (bitsPerSec >= 1000.0) {
    std::snprintf(buf, sizeof(buf), "%.1f Kbps", bitsPerSec / 1000.0);
  } else {
    std::snprintf(buf, sizeof(buf), "%llu B/s", static_cast<unsigned long long>(bytesPerSec));
  }
  return std::string(buf);
}

inline std::string formatBytesTotal(uint64_t bytes) {
  char buf[48];
  if (bytes >= 1073741824ULL) {
    std::snprintf(buf, sizeof(buf), "%.2f GB", static_cast<double>(bytes) / 1073741824.0);
  } else if (bytes >= 1048576ULL) {
    std::snprintf(buf, sizeof(buf), "%.1f MB", static_cast<double>(bytes) / 1048576.0);
  } else if (bytes >= 1024ULL) {
    std::snprintf(buf, sizeof(buf), "%.1f KB", static_cast<double>(bytes) / 1024.0);
  } else {
    std::snprintf(buf, sizeof(buf), "%llu B", static_cast<unsigned long long>(bytes));
  }
  return std::string(buf);
}

inline std::string formatRouteAddrForDisplay(const std::string& raw) {
  size_t b = 0;
  size_t e = raw.size();
  while (b < e && (raw[b] == ' ' || raw[b] == '\t' || raw[b] == '\r' || raw[b] == '\n')) ++b;
  while (e > b && (raw[e - 1] == ' ' || raw[e - 1] == '\t' || raw[e - 1] == '\r' || raw[e - 1] == '\n')) --e;
  if (b >= e) return "";
  std::string s = raw.substr(b, e - b);
  if (s.front() == '[') {
    size_t closeIdx = s.find(']');
    if (closeIdx != std::string::npos && closeIdx > 1) {
      return s.substr(1, closeIdx - 1);
    }
  }
  size_t firstColon = s.find(':');
  size_t lastColon = s.rfind(':');
  if (firstColon != std::string::npos && firstColon == lastColon && firstColon > 0 && firstColon + 1 < s.size()) {
    bool allDigits = true;
    for (size_t i = firstColon + 1; i < s.size(); ++i) {
      if (s[i] < '0' || s[i] > '9') { allDigits = false; break; }
    }
    if (allDigits) return s.substr(0, firstColon);
  }
  return s;
}

inline std::string formatRouteNodeDisplay(const RouteItem& rt) {
  std::string cleanName = rt.nodeName;
  size_t b = 0;
  size_t e = cleanName.size();
  while (b < e && (cleanName[b] == ' ' || cleanName[b] == '\t' || cleanName[b] == '\r' || cleanName[b] == '\n')) ++b;
  while (e > b && (cleanName[e - 1] == ' ' || cleanName[e - 1] == '\t' || cleanName[e - 1] == '\r' || cleanName[e - 1] == '\n')) --e;
  if (e > b) return cleanName.substr(b, e - b);
  return formatRouteAddrForDisplay(rt.addr);
}

inline int routeDisplaySortRank(const std::string& kind) {
  std::string lower = toLowerAscii(kind);
  if (startsWithIgnoreCase(lower, "relay")) return 4;
  bool isV6 = (lower.size() >= 2 && lower.compare(lower.size() - 2, 2, "v6") == 0);
  bool isLan = startsWithIgnoreCase(lower, "lan-") || startsWithIgnoreCase(lower, "direct-");
  if (!isV6 && isLan) return 0;
  if (!isV6) return 1;
  if (isLan) return 2;
  return 3;
}

inline bool routeOutranksForDisplay(const RouteItem& cand, const RouteItem& best) {
  if (cand.current != best.current) return cand.current;
  if (cand.reachable != best.reachable) return cand.reachable;
  if (cand.reachable) {
    const bool candHasRtt = cand.rttMs > 0.0;
    const bool bestHasRtt = best.rttMs > 0.0;
    if (candHasRtt != bestHasRtt) return candHasRtt;
    if (candHasRtt && cand.rttMs != best.rttMs) return cand.rttMs < best.rttMs;
    if (cand.lossPct != best.lossPct) return cand.lossPct < best.lossPct;
  }
  return false;
}

inline std::vector<RouteItem> sortRoutesForDisplay(std::vector<RouteItem> routes) {
  std::vector<RouteItem> deduped;
  deduped.reserve(routes.size());
  std::unordered_map<std::string, size_t> indexByKey;
  for (const auto& rt : routes) {
    const std::string lowerKind = toLowerAscii(rt.kind);
    if (startsWithIgnoreCase(lowerKind, "relay")) {
      deduped.push_back(rt);
      continue;
    }
    const std::string hostDisp = toLowerAscii(formatRouteNodeDisplay(rt));
    if (hostDisp.empty()) {
      deduped.push_back(rt);
      continue;
    }
    const std::string key = lowerKind + "|" + hostDisp;
    auto it = indexByKey.find(key);
    if (it != indexByKey.end()) {
      if (routeOutranksForDisplay(rt, deduped[it->second])) {
        deduped[it->second] = rt;
      }
      continue;
    }
    indexByKey.emplace(key, deduped.size());
    deduped.push_back(rt);
  }
  std::stable_sort(deduped.begin(), deduped.end(), [](const RouteItem& a, const RouteItem& b) {
    return routeDisplaySortRank(a.kind) < routeDisplaySortRank(b.kind);
  });
  return deduped;
}

inline std::vector<RouteItem> filterMonitorRoutesForDisplay(const std::vector<RouteItem>& routes) {
  std::vector<RouteItem> filtered;
  filtered.reserve(routes.size());
  for (const auto& rt : routes) {
    if (rt.relayDisabled) continue;
    filtered.push_back(rt);
  }
  return sortRoutesForDisplay(std::move(filtered));
}

inline bool isRelayRouteActive(const ViewerConfig& cfg, const ViewerTelemetry& telemetry) {
  if (startsWithIgnoreCase(telemetry.activeRoute, "relay")) return true;
  if (telemetry.modeLabel.find("中继") != std::string::npos || containsIgnoreCase(telemetry.modeLabel, "relay")) {
    return true;
  }
  return telemetry.activeRoute.empty() && telemetry.modeLabel.empty() && cfg.transportMode == "RELAY_ONLY";
}

inline bool isAsciiAlphaNum(char c) {
  return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9');
}

inline bool hasStandaloneLanToken(const std::string& label) {
  std::string lower = toLowerAscii(label);
  for (size_t pos = 0; (pos = lower.find("lan", pos)) != std::string::npos; pos += 3) {
    bool leftOk = (pos == 0) || !isAsciiAlphaNum(lower[pos - 1]);
    bool rightOk = (pos + 3 >= lower.size()) || !isAsciiAlphaNum(lower[pos + 3]);
    if (leftOk && rightOk) return true;
  }
  return false;
}

inline std::string resolveHudTransportModeLabel(const ViewerConfig& cfg, const ViewerTelemetry& telemetry) {
  if (isRelayRouteActive(cfg, telemetry)) {
    bool isAuto = !telemetry.modeLabel.empty()
        ? (telemetry.modeLabel.find("自动") != std::string::npos || containsIgnoreCase(telemetry.modeLabel, "auto"))
        : (cfg.transportMode == "P2P_FIRST");
    return isAuto ? "Relay (Auto)" : "Relay";
  }
  if (cfg.transportMode == "DIRECT_TCP" &&
      (telemetry.activeRoute.empty() ||
       containsIgnoreCase(telemetry.modeLabel, "tcp") ||
       containsIgnoreCase(telemetry.modeLabel, "rdp") ||
       telemetry.modeLabel.find("直连") != std::string::npos)) {
    return "RDP 直连";
  }
  if (startsWithIgnoreCase(telemetry.activeRoute, "overlay")) return "vLAN";
  if (startsWithIgnoreCase(telemetry.activeRoute, "lan")) return "LAN";
  if (startsWithIgnoreCase(telemetry.activeRoute, "p2p")) return "P2P";
  if (containsIgnoreCase(telemetry.modeLabel, "vlan")) return "vLAN";
  if (hasStandaloneLanToken(telemetry.modeLabel)) return "LAN";
  return "P2P";
}

inline std::string formatElapsedMmSs(int64_t totalSeconds) {
  if (totalSeconds < 0) totalSeconds = 0;
  int64_t mins = totalSeconds / 60;
  int64_t secs = totalSeconds % 60;
  char buf[32];
  std::snprintf(buf, sizeof(buf), "%02lld:%02lld",
                static_cast<long long>(mins), static_cast<long long>(secs));
  return std::string(buf);
}

inline bool isSessionRelayDisabled(const ViewerTelemetry& telemetry) {
  if (telemetry.relayDisabled) return true;
  bool hasRelayRoute = false;
  for (const auto& r : telemetry.routes) {
    if (!startsWithIgnoreCase(r.kind, "relay")) continue;
    hasRelayRoute = true;
    if (!r.relayDisabled) return false;
  }
  return hasRelayRoute;
}

inline bool isTargetRouteRelayDisabled(
    const ViewerTelemetry& telemetry,
    const std::string& kind,
    const std::string& addr) {
  if (!startsWithIgnoreCase(kind, "relay")) return false;
  if (!addr.empty()) {
    bool matched = false;
    for (const auto& r : telemetry.routes) {
      if (!startsWithIgnoreCase(r.kind, "relay")) continue;
      if (r.addr == addr) {
        matched = true;
        if (!r.relayDisabled) return false;
      }
    }
    if (matched) return true;
  }
  return isSessionRelayDisabled(telemetry);
}

inline QuickTransportSwitch resolveQuickTransportSwitch(
    const ViewerConfig& cfg,
    const ViewerTelemetry& telemetry) {
  QuickTransportSwitch out{};
  bool relayActive = isRelayRouteActive(cfg, telemetry);
  const RouteItem* bestCandidate = nullptr;
  const RouteItem* firstDisabledRelay = nullptr;
  for (const auto& r : telemetry.routes) {
    if (r.current) continue;
    bool isRelayCand = startsWithIgnoreCase(r.kind, "relay");
    if (!relayActive && isRelayCand && r.relayDisabled) {
      if (!firstDisabledRelay) firstDisabledRelay = &r;
      continue;
    }
    if (!r.reachable) continue;
    if (relayActive ? !isRelayCand : isRelayCand) {
      if (!bestCandidate || r.rttMs < bestCandidate->rttMs) {
        bestCandidate = &r;
      }
    }
  }
  if (!bestCandidate) {
    out.available = true;
    if (relayActive) {
      out.targetKind = "p2p-v4";
      out.targetAddr = "";
      out.label = (cfg.transportMode == "P2P_FIRST") ? "切回 P2P" : "切至 P2P";
    } else {
      out.relayDisabled = telemetry.relayDisabled || (firstDisabledRelay != nullptr);
      out.targetKind = firstDisabledRelay ? firstDisabledRelay->kind : "relay-v4";
      out.targetAddr = firstDisabledRelay ? firstDisabledRelay->addr : "";
      out.label = "切至中继";
    }
    return out;
  }
  out.available = true;
  out.targetKind = bestCandidate->kind;
  out.targetAddr = bestCandidate->addr;
  if (relayActive && cfg.transportMode == "P2P_FIRST") {
    out.label = "切回 P2P";
  } else if (relayActive) {
    out.label = "切至 P2P";
  } else {
    out.label = "切至中继";
  }
  return out;
}

inline uint64_t resolveEffectiveRxBytesPerSec(
    const ViewerConfig& cfg,
    const ViewerTelemetry& telemetry,
    double streamRxMbps) {
  (void)cfg;
  if (telemetry.rxBytesPerSec > 0) return telemetry.rxBytesPerSec;
  if (streamRxMbps > 0.0) {
    return static_cast<uint64_t>(streamRxMbps * 125000.0);
  }
  return 0;
}

enum class HudNoticeTone {
  Info = 0,
  Warning = 1,
  Danger = 2,
};

inline HudNoticeTone classifyStatusNoticeTone(
    const std::string& statusNotice,
    bool isAdaptingResolution,
    bool isTempSuspended) {
  if (isAdaptingResolution || isTempSuspended) return HudNoticeTone::Warning;
  if (statusNotice.empty()) return HudNoticeTone::Info;
  if (statusNotice.find("暂不提供中继服务") != std::string::npos ||
      statusNotice.find("仅提供P2P") != std::string::npos ||
      statusNotice.find("暂停") != std::string::npos ||
      statusNotice.find("正在适配分辨率") != std::string::npos) {
    return HudNoticeTone::Warning;
  }
  if (statusNotice.find("失败") != std::string::npos ||
      statusNotice.find("错误") != std::string::npos ||
      statusNotice.find("不可达") != std::string::npos ||
      statusNotice.find("不可用") != std::string::npos) {
    return HudNoticeTone::Danger;
  }
  return HudNoticeTone::Info;
}

inline int64_t resolveEffectiveRetransTotal(int64_t streamRetransTotal, const ViewerTelemetry& telemetry) {
  if (streamRetransTotal >= 0) return streamRetransTotal;
  if (telemetry.retransTotal >= 0) return telemetry.retransTotal;
  return 0;
}

inline std::vector<HudLine> buildNetworkHudLines(
    const ViewerConfig& cfg,
    const ViewerTelemetry& telemetry,
    int actualW,
    int actualH,
    int64_t elapsedSeconds,
    double streamFpsNow,
    double streamRxMbps,
    const std::string& streamCodecTag,
    const std::string& networkLabel) {
  std::vector<HudLine> lines;

  lines.push_back({formatElapsedHms(elapsedSeconds), false, false});
  lines.push_back({resolveHudTransportModeLabel(cfg, telemetry), false, false});

  std::string codec = streamCodecTag.empty()
      ? (cfg.preferHevc ? "HEVC" : "H.264")
      : (streamCodecTag == "H264" ? "H.264" : streamCodecTag);
  lines.push_back({"串流 " + codec, false, false});

  int fpsInt = static_cast<int>(std::llround(streamFpsNow > 0.5 ? streamFpsNow : static_cast<double>(cfg.streamFps)));
  lines.push_back({std::to_string(std::max(0, fpsInt)) + " fps", false, false});

  uint64_t rxBps = resolveEffectiveRxBytesPerSec(cfg, telemetry, streamRxMbps);
  lines.push_back({formatBitrateSpaced(rxBps), false, false});

  if (telemetry.rttMs >= 0.0) {
    char rttBuf[32];
    std::snprintf(rttBuf, sizeof(rttBuf), "%.0f ms", telemetry.rttMs);
    lines.push_back({rttBuf, telemetry.rttMs > kHudRttAlertThresholdMs, false});

    if (telemetry.jitterMs >= 0.0) {
      char jitBuf[32];
      std::snprintf(jitBuf, sizeof(jitBuf), "%.1f ms jit.", telemetry.jitterMs);
      lines.push_back({jitBuf, false, false});
    }
  } else {
    lines.push_back({"-- ms", false, false});
  }

  char lossBuf[32];
  std::snprintf(lossBuf, sizeof(lossBuf), "%.1f%% loss", std::max(0.0, telemetry.lossPct));
  lines.push_back({lossBuf, telemetry.lossPct > kHudLossAlertThresholdPercent, false});

  char resBuf[40];
  std::snprintf(resBuf, sizeof(resBuf), "%dx%d", std::max(0, actualW), std::max(0, actualH));
  lines.push_back({resBuf, false, false});

  lines.push_back({networkLabel.empty() ? "Network" : networkLabel, false, false});

  return lines;
}

inline int resolveAndroidBottomNavTabIndex(double xPx, double barWidthPx) {
  const double safeW = std::max(1.0, barWidthPx);
  const double frac = std::clamp(xPx / safeW, 0.0, 0.9999);
  if (frac < (1.0 / 3.0)) return 0;
  if (frac < (2.0 / 3.0)) return 1;
  return 2;
}

inline uint8_t androidBottomNavActionForTab(int tabIndex) {
  if (tabIndex == 0) return stream::SPECIAL_ANDROID_RECENTS;
  if (tabIndex == 1) return stream::SPECIAL_ANDROID_HOME;
  return stream::SPECIAL_ANDROID_BACK;
}

inline void computeAndroidBottomNavCanvasSwipePoint(
    bool isStart,
    double downXPx,
    double downYPx,
    double currentXPx,
    double currentYPx,
    int canvasWidthPx,
    int canvasHeightPx,
    double& outX,
    double& outY) {
  const double maxX = static_cast<double>(std::max(0, canvasWidthPx - 1));
  const double maxY = static_cast<double>(std::max(0, canvasHeightPx - 1));
  if (isStart) {
    outX = std::clamp(downXPx, 0.0, maxX);
    outY = maxY;
  } else {
    const double upwardTravel = std::max(0.0, downYPx - currentYPx);
    outX = std::clamp(currentXPx, 0.0, maxX);
    outY = std::clamp(maxY - upwardTravel, 0.0, maxY);
  }
}

inline std::vector<std::string> defaultHeroTileOrder() {
  return {"disconnect", "fullscreen", "audio", "view_only", "floating", "rotate"};
}

inline std::vector<std::string> parseHeroTileOrder(const std::string& raw) {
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

inline std::string formatHeroTileOrder(const std::vector<std::string>& order) {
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

inline std::vector<std::string> mergeHeroTileOrder(
    const std::vector<std::string>& saved,
    const std::vector<std::string>& defaults = defaultHeroTileOrder()) {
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

inline std::vector<std::string> reorderHeroFullOrderByVisibleSwap(
    const std::vector<std::string>& fullOrder,
    const std::string& movingKey,
    const std::string& targetKey) {
  if (movingKey.empty() || targetKey.empty() || movingKey == targetKey) return fullOrder;
  auto movingIt = std::find(fullOrder.begin(), fullOrder.end(), movingKey);
  auto targetIt = std::find(fullOrder.begin(), fullOrder.end(), targetKey);
  if (movingIt == fullOrder.end() || targetIt == fullOrder.end()) return fullOrder;
  const size_t targetIdx = static_cast<size_t>(std::distance(fullOrder.begin(), targetIt));
  std::vector<std::string> next = fullOrder;
  next.erase(next.begin() + std::distance(fullOrder.begin(), movingIt));
  next.insert(next.begin() + static_cast<std::ptrdiff_t>(targetIdx), movingKey);
  return next;
}

inline int computeHeroTileSwapTargetIndex(
    int currentIndex,
    int tileWidthPx,
    int tileGapPx,
    double dragOffsetXPx,
    int itemCount) {
  const int stepPx = tileWidthPx + tileGapPx;
  if (itemCount <= 1 || currentIndex < 0 || currentIndex >= itemCount || stepPx <= 0) {
    return currentIndex;
  }
  const int deltaSteps = static_cast<int>(std::lround(dragOffsetXPx / static_cast<double>(stepPx)));
  return std::clamp(currentIndex + deltaSteps, 0, itemCount - 1);
}

inline double computeHeroTileAutoScrollDeltaPx(
    double pointerX,
    double viewportLeft,
    double viewportRight,
    double edgePx,
    double maxStepPx) {
  if (viewportRight <= viewportLeft || edgePx <= 0.0 || maxStepPx <= 0.0) return 0.0;
  if (pointerX < viewportLeft + edgePx) {
    const double ratio = std::clamp((viewportLeft + edgePx - pointerX) / edgePx, 0.0, 1.0);
    return -std::max(2.0, ratio * maxStepPx);
  }
  if (pointerX > viewportRight - edgePx) {
    const double ratio = std::clamp((pointerX - (viewportRight - edgePx)) / edgePx, 0.0, 1.0);
    return std::max(2.0, ratio * maxStepPx);
  }
  return 0.0;
}

}  // namespace hud_fmt
}  // namespace ldq_viewer
