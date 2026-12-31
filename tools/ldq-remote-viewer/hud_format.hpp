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
  std::wstring text;
  bool isAlert = false;
  bool isWarning = false;
};

struct HudRect {
  int x = 0;
  int y = 0;
  int w = 0;
  int h = 0;
};

struct QuickTransportSwitch {
  bool available = false;
  bool relayDisabled = false;
  std::string targetKind;
  std::string targetAddr;
  std::wstring label;
};

namespace hud_fmt {

constexpr int kMaxStreamBitrateMbps = 200;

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

inline int scalePx96(int px96, int dpi) {
  return (dpi <= 0) ? px96 : static_cast<int>((static_cast<long long>(px96) * dpi + 48) / 96);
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
      if (s[i] < '0' || s[i] > '9') {
        allDigits = false;
        break;
      }
    }
    if (allDigits) {
      return s.substr(0, firstColon);
    }
  }
  return s;
}

inline std::string formatRouteNodeDisplay(const RouteItem& rt) {
  std::string cleanName = rt.nodeName;
  size_t b = 0;
  size_t e = cleanName.size();
  while (b < e && (cleanName[b] == ' ' || cleanName[b] == '\t' || cleanName[b] == '\r' || cleanName[b] == '\n')) ++b;
  while (e > b && (cleanName[e - 1] == ' ' || cleanName[e - 1] == '\t' || cleanName[e - 1] == '\r' || cleanName[e - 1] == '\n')) --e;
  if (e > b) {
    return cleanName.substr(b, e - b);
  }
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
  if (cand.current != best.current) {
    return cand.current;
  }
  if (cand.reachable != best.reachable) {
    return cand.reachable;
  }
  if (cand.reachable) {
    const bool candHasRtt = cand.rttMs > 0.0;
    const bool bestHasRtt = best.rttMs > 0.0;
    if (candHasRtt != bestHasRtt) {
      return candHasRtt;
    }
    if (candHasRtt && cand.rttMs != best.rttMs) {
      return cand.rttMs < best.rttMs;
    }
    if (cand.lossPct != best.lossPct) {
      return cand.lossPct < best.lossPct;
    }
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
      (telemetry.activeRoute.empty() || containsIgnoreCase(telemetry.modeLabel, "TCP") || containsIgnoreCase(telemetry.modeLabel, "RDP"))) {
    return "RDP 直连";
  }
  if (startsWithIgnoreCase(telemetry.activeRoute, "overlay")) {
    return "vLAN";
  }
  if (startsWithIgnoreCase(telemetry.activeRoute, "lan")) {
    return "LAN";
  }
  if (startsWithIgnoreCase(telemetry.activeRoute, "p2p")) {
    return "P2P";
  }
  if (containsIgnoreCase(telemetry.modeLabel, "vlan")) {
    return "vLAN";
  }
  if (hasStandaloneLanToken(telemetry.modeLabel)) {
    return "LAN";
  }
  return "P2P";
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

inline std::wstring formatProtocolShortLabel(const std::string& sessionProtocol) {
  return (sessionProtocol == "DIRECT_STREAM") ? L"串流模式" : L"RDP";
}

inline std::wstring formatTransportShortLabel(const std::string& transportMode) {
  if (transportMode == "RELAY_ONLY") return L"服务器中继";
  if (transportMode == "DIRECT_TCP") return L"RDP 直连";
  return L"UDP P2P";
}

inline std::wstring validateNetworkChannelBlocker(
    const std::string& sessionProtocol,
    const std::string& transportMode,
    const std::string& host,
    const std::string& username,
    bool hasPassword,
    size_t selectedRelayCount,
    bool hasLegacyFallbackRelay,
    bool hasTunnelToken) {
  if (sessionProtocol == "RDP" && (username.empty() || !hasPassword)) {
    return L"切换为 RDP 模式前请先填写用户名和登录密码";
  }
  if (transportMode == "DIRECT_TCP") {
    if (sessionProtocol == "DIRECT_STREAM") {
      return L"串流模式不支持无隧道 IP 直连，请选择 UDP P2P 或服务器中继";
    }
    if (host.empty()) {
      return L"RDP 直连模式请先填写被控设备 IP / 域名";
    }
    return {};
  }
  if (selectedRelayCount == 0 && !hasLegacyFallbackRelay) {
    if (transportMode == "RELAY_ONLY") {
      return L"当前为「中继模式」，请至少选择一个中转节点";
    }
    if (!hasTunnelToken) {
      return L"未配对主机请至少选择一个中转节点";
    }
  }
  return {};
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
      out.label = (cfg.transportMode == "P2P_FIRST") ? L"切回 P2P" : L"切至 P2P";
    } else {
      out.relayDisabled = telemetry.relayDisabled || (firstDisabledRelay != nullptr);
      out.targetKind = firstDisabledRelay ? firstDisabledRelay->kind : "relay-v4";
      out.targetAddr = firstDisabledRelay ? firstDisabledRelay->addr : "";
      out.label = L"切至中继";
    }
    return out;
  }
  out.available = true;
  out.targetKind = bestCandidate->kind;
  out.targetAddr = bestCandidate->addr;
  if (relayActive && cfg.transportMode == "P2P_FIRST") {
    out.label = L"切回 P2P";
  } else if (relayActive) {
    out.label = L"切至 P2P";
  } else {
    out.label = L"切至中继";
  }
  return out;
}

inline uint64_t resolveEffectiveRxBytesPerSec(
    const ViewerConfig& cfg,
    const ViewerTelemetry& telemetry,
    double streamRxMbps) {
  if (telemetry.rxBytesPerSec > 0) return telemetry.rxBytesPerSec;
  if (cfg.sessionProtocol == "DIRECT_STREAM" && streamRxMbps > 0.0) {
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
  if (isAdaptingResolution || isTempSuspended) {
    return HudNoticeTone::Warning;
  }
  if (statusNotice.empty()) {
    return HudNoticeTone::Info;
  }
  if (statusNotice.find("\xE6\x9A\x82\xE4\xB8\x8D\xE6\x8F\x90\xE4\xBE\x9B\xE4\xB8\xAD\xE7\xBB\xA7\xE6\x9C\x8D\xE5\x8A\xA1") != std::string::npos ||
      statusNotice.find("\xE4\xBB\x85\xE6\x8F\x90\xE4\xBE\x9BP2P") != std::string::npos ||
      statusNotice.find("\xE6\x9A\x82\xE5\x81\x9C") != std::string::npos ||
      statusNotice.find("\xE6\xAD\xA3\xE5\x9C\xA8\xE9\x80\x82\xE9\x85\x8D\xE5\x88\x86\xE8\xBE\xA8\xE7\x8E\x87") != std::string::npos) {
    return HudNoticeTone::Warning;
  }
  if (statusNotice.find("\xE5\xA4\xB1\xE8\xB4\xA5") != std::string::npos ||
      statusNotice.find("\xE9\x94\x99\xE8\xAF\xAF") != std::string::npos ||
      statusNotice.find("\xE4\xB8\x8D\xE5\x8F\xAF\xE8\xBE\xBE") != std::string::npos ||
      statusNotice.find("\xE4\xB8\x8D\xE5\x8F\xAF\xE7\x94\xA8") != std::string::npos) {
    return HudNoticeTone::Danger;
  }
  return HudNoticeTone::Info;
}

inline bool shouldShowSubpageStatusBanner(
    int activeTab,
    const std::string& statusNotice,
    bool isAdaptingResolution,
    bool isTempSuspended) {
  if (activeTab == 0 || statusNotice.empty()) {
    return false;
  }
  const HudNoticeTone tone = classifyStatusNoticeTone(statusNotice, isAdaptingResolution, isTempSuspended);
  return activeTab == 3 || tone != HudNoticeTone::Info || isAdaptingResolution || isTempSuspended;
}

inline int64_t resolveEffectiveRetransTotal(int64_t streamRetransTotal, const ViewerTelemetry& telemetry) {
  if (streamRetransTotal >= 0) return streamRetransTotal;
  if (telemetry.retransTotal >= 0) return telemetry.retransTotal;
  return 0;
}

inline std::wstring formatRetransDetail(int64_t streamRetransTotal, const ViewerTelemetry& telemetry) {
  return L"\u91CD\u4F20 " + std::to_wstring(resolveEffectiveRetransTotal(streamRetransTotal, telemetry));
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
  bool isStream = (cfg.sessionProtocol == "DIRECT_STREAM");

  lines.push_back({utf8ToWide(formatElapsedHms(elapsedSeconds)), false});
  lines.push_back({utf8ToWide(resolveHudTransportModeLabel(cfg, telemetry)), false});

  std::string codec = isStream
      ? (streamCodecTag.empty()
             ? (cfg.preferHevc ? "HEVC" : "H.264")
             : (streamCodecTag == "H264" ? "H.264" : streamCodecTag))
      : "RDP";
  std::string protoLine = isStream ? ("串流 " + codec) : "RDP 桌面";
  lines.push_back({utf8ToWide(protoLine), false});

  if (isStream) {
    int fpsInt = static_cast<int>(std::llround(streamFpsNow > 0.5 ? streamFpsNow : static_cast<double>(cfg.streamFps)));
    lines.push_back({utf8ToWide(std::to_string(std::max(0, fpsInt)) + " fps"), false});
  }

  uint64_t rxBps = resolveEffectiveRxBytesPerSec(cfg, telemetry, streamRxMbps);
  lines.push_back({utf8ToWide(formatBitrateSpaced(rxBps)), false});

  if (telemetry.rttMs >= 0.0) {
    char rttBuf[32];
    std::snprintf(rttBuf, sizeof(rttBuf), "%.0f ms", telemetry.rttMs);
    lines.push_back({utf8ToWide(rttBuf), telemetry.rttMs > kHudRttAlertThresholdMs});

    if (telemetry.jitterMs >= 0.0) {
      char jitBuf[32];
      std::snprintf(jitBuf, sizeof(jitBuf), "%.1f ms jit.", telemetry.jitterMs);
      lines.push_back({utf8ToWide(jitBuf), false});
    }
  } else {
    lines.push_back({L"-- ms", false});
  }

  char lossBuf[32];
  std::snprintf(lossBuf, sizeof(lossBuf), "%.1f%% loss", std::max(0.0, telemetry.lossPct));
  lines.push_back({utf8ToWide(lossBuf), telemetry.lossPct > kHudLossAlertThresholdPercent});

  char resBuf[40];
  std::snprintf(resBuf, sizeof(resBuf), "%dx%d", std::max(0, actualW), std::max(0, actualH));
  lines.push_back({utf8ToWide(resBuf), false});

  std::string net = networkLabel.empty() ? "Network" : networkLabel;
  lines.push_back({utf8ToWide(net), false});

  return lines;
}

inline HudRect computeTopLeftHudRect(
    int clientX,
    int clientY,
    int clientW,
    int clientH,
    int hudW,
    int hudH,
    int dpi) {
  int padL = scalePx96(10, dpi);
  int padT = scalePx96(8, dpi);
  int w = std::min(hudW, std::max(0, clientW - padL));
  int h = std::min(hudH, std::max(0, clientH - padT));
  return {clientX + padL, clientY + padT, std::max(1, w), std::max(1, h)};
}

inline HudRect computeRightCapsuleRect(
    int clientX,
    int clientY,
    int clientW,
    int clientH,
    int capW,
    int capH,
    float yFraction,
    int dpi) {
  int marginR = scalePx96(8, dpi);
  int marginV = scalePx96(8, dpi);
  float clampedFrac = std::clamp(yFraction, 0.0f, 1.0f);
  int x = std::max(clientX + marginR, clientX + clientW - capW - marginR);
  int minY = clientY + marginV;
  int maxY = std::max(minY, clientY + clientH - capH - marginV);
  int y = minY + static_cast<int>(std::lround(static_cast<float>(maxY - minY) * clampedFrac));
  return {x, y, capW, capH};
}

inline HudRect computeRightImeSwitchButtonRect(
    int clientX,
    int clientY,
    int clientW,
    int clientH,
    const HudRect& capRc,
    int btnSize,
    int dpi) {
  int marginR = scalePx96(8, dpi);
  int marginV = scalePx96(8, dpi);
  int gap = scalePx96(8, dpi);
  int x = std::max(clientX + marginR, clientX + clientW - btnSize - marginR);
  int minY = clientY + marginV;
  int maxY = std::max(minY, clientY + clientH - btnSize - marginV);
  int y = capRc.y + capRc.h + gap;
  if (y > maxY) {
    y = std::clamp(capRc.y - gap - btnSize, minY, maxY);
  }
  return {x, y, btnSize, btnSize};
}

inline HudRect computeAnchoredRightPanelRect(
    int clientX,
    int clientY,
    int clientW,
    int clientH,
    int panW,
    int panH,
    int capH,
    float yFraction,
    int dpi) {
  int margin = scalePx96(10, dpi);
  int capMarginV = scalePx96(8, dpi);
  int x = std::max(clientX + margin, clientX + clientW - panW - margin);
  int maxH = std::max(scalePx96(180, dpi), clientH - margin * 2);
  int h = std::min(panH, maxH);
  int minY = clientY + margin;
  int maxY = std::max(minY, clientY + clientH - h - margin);

  float clampedFrac = std::clamp(yFraction, 0.0f, 1.0f);
  int capMinY = clientY + capMarginV;
  int capMaxY = std::max(capMinY, clientY + clientH - capH - capMarginV);
  int capY = capMinY + static_cast<int>(std::lround(static_cast<float>(capMaxY - capMinY) * clampedFrac));
  double anchorOnCapsuleY = static_cast<double>(capY) + static_cast<double>(std::max(1, capH)) * clampedFrac;
  int desiredY = static_cast<int>(std::lround(anchorOnCapsuleY - static_cast<double>(h) * clampedFrac));
  int y = std::clamp(desiredY, minY, maxY);
  return {x, y, panW, h};
}

constexpr int kDefaultControlPanelWidthDp = 380;
constexpr int kHeroTileMinWidthDp = 74;

inline int computePanelQuickTileWidth(
    int availableWidthPx,
    int tileCount,
    int spacingPx,
    int minTileWidthPx) {
  if (tileCount <= 0 || availableWidthPx <= 0) return minTileWidthPx;
  const int totalGaps = spacingPx * std::max(0, tileCount - 1);
  const int evenW = (availableWidthPx - totalGaps) / tileCount;
  return std::max(evenW, minTileWidthPx);
}

inline bool shouldDockControlPanelOutsideRight(
    bool isAndroidHost,
    bool isFullscreen,
    bool isFloating,
    int clientW,
    int desiredPanelW,
    int dpi) {
  if (isFullscreen || isFloating) return false;
  if (isAndroidHost) return true;
  return clientW > 0 && clientW < desiredPanelW + scalePx96(48, dpi);
}

inline int computeControlPanelWidth(
    bool dockOutsideRight,
    int clientW,
    int workW,
    int dpi) {
  const int desiredW = scalePx96(kDefaultControlPanelWidthDp, dpi);
  if (dockOutsideRight) {
    if (workW > 0) {
      const int maxWorkW = std::max(scalePx96(280, dpi), workW - scalePx96(20, dpi));
      return std::min(desiredW, maxWorkW);
    }
    return desiredW;
  }
  const int safeClientW = (clientW > 0) ? clientW : scalePx96(1280, dpi);
  const int minW = std::min(scalePx96(310, dpi), std::max(280, safeClientW - scalePx96(20, dpi)));
  const int maxW = std::max(scalePx96(310, dpi), safeClientW - scalePx96(20, dpi));
  return std::clamp(desiredW, minW, maxW);
}

inline HudRect computeRightDockedPanelRect(
    int anchorRight,
    int clientY,
    int clientH,
    int workX,
    int workY,
    int workW,
    int workH,
    int panW,
    int panH,
    int capH,
    float yFraction,
    int dpi) {
  const int gap = scalePx96(8, dpi);
  const int screenMargin = scalePx96(10, dpi);
  const int capMarginV = scalePx96(8, dpi);

  const int desiredX = anchorRight + gap;
  const int minX = workX + screenMargin;
  const int maxX = std::max(minX, workX + workW - panW - screenMargin);
  const int x = std::clamp(desiredX, minX, maxX);

  const int maxH = std::max(scalePx96(260, dpi), workH - screenMargin * 2);
  const int h = std::min(panH, maxH);

  const float clampedFrac = std::clamp(yFraction, 0.0f, 1.0f);
  const int capMinY = clientY + capMarginV;
  const int capMaxY = std::max(capMinY, clientY + clientH - capH - capMarginV);
  const int capY = capMinY + static_cast<int>(std::lround(static_cast<float>(capMaxY - capMinY) * clampedFrac));
  const double anchorOnCapsuleY = static_cast<double>(capY) + static_cast<double>(std::max(1, capH)) * clampedFrac;
  const int desiredY = static_cast<int>(std::lround(anchorOnCapsuleY - static_cast<double>(h) * clampedFrac));

  const int minY = workY + screenMargin;
  const int maxY = std::max(minY, workY + workH - h - screenMargin);
  const int y = std::clamp(desiredY, minY, maxY);
  return {x, y, panW, h};
}

inline int computePanelAnchorLocalX(
    int panelX,
    int panelW,
    int capsuleX,
    int capsuleW,
    int dpi) {
  const int pad = scalePx96(16, dpi);
  const int capCenterX = capsuleX + capsuleW / 2;
  return std::clamp(capCenterX - panelX, pad, std::max(pad, panelW - pad));
}

struct PanelDockAnimFrame {
  float scaleX = 1.0f;
  float scaleY = 1.0f;
  float alpha = 1.0f;
};

inline PanelDockAnimFrame evaluatePanelDockAnimation(bool closing, double rawProgress) {
  const double t = std::clamp(rawProgress, 0.0, 1.0);
  if (!closing) {
    if (t >= 1.0) return {1.0f, 1.0f, 1.0f};
    const double u = t - 1.0;
    constexpr double c1 = 0.85;
    constexpr double c3 = c1 + 1.0;
    const double spring = 1.0 + c3 * u * u * u + c1 * u * u;
    const float sx = static_cast<float>(std::clamp(0.16 + (1.0 - 0.16) * spring, 0.12, 1.05));
    const float sy = static_cast<float>(std::clamp(0.10 + (1.0 - 0.10) * spring, 0.08, 1.05));
    const float alpha = std::clamp(static_cast<float>(0.18 + t * 2.6), 0.0f, 1.0f);
    return {sx, sy, alpha};
  }
  if (t >= 1.0) return {0.16f, 0.10f, 0.0f};
  const double ease = 1.0 - std::pow(1.0 - t, 2.15);
  const float sx = static_cast<float>(std::clamp(1.0 - (1.0 - 0.16) * ease, 0.12, 1.0));
  const float sy = static_cast<float>(std::clamp(1.0 - (1.0 - 0.10) * ease, 0.08, 1.0));
  const float alpha = std::clamp(static_cast<float>(1.0 - std::pow(t, 1.65)), 0.0f, 1.0f);
  return {sx, sy, alpha};
}

inline HudRect computeTopRightPanelRect(
    int clientX,
    int clientY,
    int clientW,
    int clientH,
    int panW,
    int panH,
    int dpi) {
  return computeAnchoredRightPanelRect(clientX, clientY, clientW, clientH, panW, panH, 0, 0.0f, dpi);
}

inline int computeAndroidBottomNavBarHeightPx(int dpi) {
  return scalePx96(40, dpi);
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

inline HudRect computeAndroidBottomNavRect(
    int clientScreenX,
    int clientScreenY,
    const stream::AspectFitRect& fit,
    int navHeightPx) {
  const int safeW = std::max(1, fit.w);
  const int safeH = std::max(1, navHeightPx);
  return {clientScreenX + fit.x, clientScreenY + fit.y + fit.h, safeW, safeH};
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
  return {"disconnect", "fullscreen", "audio", "reconnect", "cad", "view_only", "floating", "rotate"};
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
    int dragOffsetXPx,
    int itemCount) {
  const int stepPx = tileWidthPx + tileGapPx;
  if (itemCount <= 1 || currentIndex < 0 || currentIndex >= itemCount || stepPx <= 0) {
    return currentIndex;
  }
  const int deltaSteps = static_cast<int>(std::lround(static_cast<double>(dragOffsetXPx) / static_cast<double>(stepPx)));
  return std::clamp(currentIndex + deltaSteps, 0, itemCount - 1);
}

inline int computeHeroTileAutoScrollDeltaPx(
    int pointerX,
    int viewportLeft,
    int viewportRight,
    int edgePx,
    int maxStepPx) {
  if (viewportRight <= viewportLeft || edgePx <= 0 || maxStepPx <= 0) return 0;
  if (pointerX < viewportLeft + edgePx) {
    const double ratio = std::clamp(
        static_cast<double>(viewportLeft + edgePx - pointerX) / static_cast<double>(edgePx),
        0.0, 1.0);
    return -std::max(2, static_cast<int>(std::lround(ratio * static_cast<double>(maxStepPx))));
  }
  if (pointerX > viewportRight - edgePx) {
    const double ratio = std::clamp(
        static_cast<double>(pointerX - (viewportRight - edgePx)) / static_cast<double>(edgePx),
        0.0, 1.0);
    return std::max(2, static_cast<int>(std::lround(ratio * static_cast<double>(maxStepPx))));
  }
  return 0;
}

}  // namespace hud_fmt
}  // namespace ldq_viewer
