#pragma once

#include <winsock2.h>
#include <ws2tcpip.h>
#include <windows.h>

#include <algorithm>
#include <atomic>
#include <cctype>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <map>
#include <mutex>
#include <string>
#include <thread>
#include <vector>

namespace ldq_viewer {

struct RouteItem {
  std::string kind;
  std::string label;
  std::string addr;
  bool reachable = false;
  double rttMs = 0.0;
  double lossPct = 0.0;
  bool current = false;
  bool relayDisabled = false;
  std::string nodeName;
};

struct PortForwardRule {
  std::string id;
  std::string name;
  std::string direction = "forward";  // "forward" | "reverse"
  bool enabled = true;
  int localPort = 0;
  int remotePort = 0;
  std::string remoteHost = "127.0.0.1";
  std::string localHost = "127.0.0.1";
};

struct RelayPoolOption {
  std::string id;
  std::string name;
  std::string addr;
  bool p2pOnly = false;
};

struct PortForwardStatus {
  std::string ruleId;
  std::string direction;
  bool enabled = false;
  bool active = false;
  int localPort = 0;
  int remotePort = 0;
  int activeConns = 0;
  uint64_t bytesTx = 0;
  uint64_t bytesRx = 0;
  std::string error;
};

struct ViewerTelemetry {
  bool connected = false;
  bool relayDisabled = false;
  bool reverseForwardUnsupported = false;
  bool hasPortForwards = false;
  bool hasNetworkConfig = false;
  bool hasAutoSwitchRelay = false;
  bool hasAggressivePunch = false;
  bool hasIdlePrewarmMode = false;
  bool hasPunchStrength = false;
  bool hasRelayPool = false;
  bool hasRelayPoolIds = false;
  std::string sessionProtocol;
  std::string transportMode;
  bool autoSwitchRelay = true;
  bool aggressivePunch = true;
  std::string idlePrewarmMode;
  std::string punchStrength;
  std::string tunnelServer;
  int tunnelPort = 34880;
  std::string tunnelRoom;
  bool hasTunnelToken = false;
  bool hasPassword = false;
  std::string host;
  int port = 0;
  std::vector<std::string> relayPoolIds;
  std::vector<RelayPoolOption> relayPool;
  bool hasTheme = false;
  bool lightTheme = false;
  std::string themeMode;
  bool hasUiFont = false;
  std::string uiFont;
  std::string modeLabel;
  std::string activeRoute;
  std::string activeAddr;
  double rttMs = -1.0;
  double minRttMs = -1.0;
  double jitterMs = 0.0;
  double lossPct = 0.0;
  int64_t retransTotal = -1;
  uint64_t rxBytesPerSec = 0;
  uint64_t txBytesPerSec = 0;
  uint64_t totalRxBytes = 0;
  uint64_t totalTxBytes = 0;
  int64_t startedAtMs = 0;
  std::string peerFingerprintShort;
  std::string notice;
  std::vector<RouteItem> routes;
  std::vector<PortForwardRule> portForwards;
  std::vector<PortForwardStatus> portForwardStatuses;
};

struct DisplayOverrideConfig {
  int width = 0;
  int height = 0;
  int scalePercent = 0;
  bool followWindow = false;

  bool isEmpty() const { return !followWindow && (width <= 0 || height <= 0) && scalePercent <= 0; }
  void normalize() {
    if (followWindow) {
      width = 0;
      height = 0;
    } else if (width >= 320 && width <= 7680 && height >= 240 && height <= 4320) {
      width &= ~1;
      height &= ~1;
    } else {
      width = 0;
      height = 0;
    }
    scalePercent = (scalePercent <= 0) ? 0 : std::clamp(scalePercent, 100, 300);
  }
};

struct HostHardwareEncoderItem {
  std::string id;
  std::string vendor;
  std::string adapterName;
  std::string encoderName;
  bool supportsHevc = true;
  bool supportsH264 = true;
};

struct HostVideoEncoderCapabilities {
  bool supported = false;
  bool detected = false;
  bool cpuAvailable = true;
  std::vector<HostHardwareEncoderItem> hardwareEncoders;
};

struct ViewerConfig {
  std::string ctrlAddr;
  std::string ctrlToken;
  std::string profileId;
  std::string profileName;
  std::string hostOs;
  std::string sessionProtocol = "RDP";
  std::string host;
  int port = 3389;
  std::string username;
  std::string domain;
  std::string password;
  std::string unlockPassword;
  std::string transportMode = "P2P_FIRST";
  int width = 0;         // 0 = fit window / monitor
  int height = 0;        // 0 = fit window / monitor
  int hostScreenWidth = 0;
  int hostScreenHeight = 0;
  std::string androidResolutionMode = "auto";
  std::string linuxScaleMode = "proportional";
  int scalePercent = 0;  // 0 = default (100%)
  bool fullscreen = true;
  bool redirectAudio = true;
  int audioVolume = 100;
  bool redirectMicrophone = false;
  std::string microphoneCodec = "pcm";
  bool showMicFloatingButton = false;
  bool muteWhenUnfocused = false;
  bool redirectClipboard = true;
  bool dynamicResolution = true;
  bool interceptSystemKeys = true;
  int streamFps = 60;
  int targetBitrateMbps = 0;
  bool preferHevc = true;
  std::string videoEncoder;
  HostVideoEncoderCapabilities hostVideoEncoders{};
  bool useVirtualDisplay = true;
  bool privacyScreen = false;
  bool autoUnlockWindows = true;
  bool lockOnDisconnect = false;
  bool requireAuthBeforeConnect = false;
  bool blockHostInput = false;
  bool androidKeepUnlocked = false;
  bool androidDimScreen = false;
  bool androidBottomNav = false;
  std::string selectedDisplayId;
  std::map<std::string, DisplayOverrideConfig> displayOverrides;
  std::string themeMode = "dark";
  bool lightTheme = false;
  std::string uiFont;
  bool autoSwitchRelay = true;
  bool aggressivePunch = true;
  std::string idlePrewarmMode = "lan";
  std::string punchStrength = "auto";
  std::string tunnelServer;
  int tunnelPort = 34880;
  std::string tunnelRoom = "win-pc";
  bool hasTunnelToken = false;
  bool hasPassword = false;
  std::vector<std::string> relayPoolIds;
  std::vector<RelayPoolOption> relayPool;
  std::vector<PortForwardRule> portForwards;

  bool isMacHost() const {
    return hostOs == "darwin" || hostOs == "macos" || hostOs == "mac";
  }
  bool isLinuxHost() const {
    return hostOs == "linux";
  }
  bool isAndroidHost() const {
    return hostOs == "android";
  }
  bool isWindowsHost() const {
    return hostOs.empty() || hostOs == "windows" || hostOs == "win";
  }
  bool supportsStreamMicrophone() const {
    return isWindowsHost() || isLinuxHost() || isMacHost();
  }
  bool isStreamOnlyHost() const {
    return isMacHost() || isAndroidHost();
  }
  DisplayOverrideConfig overrideForDisplay(const std::string& dispId) const {
    auto it = displayOverrides.find(dispId);
    if (it == displayOverrides.end()) return {};
    DisplayOverrideConfig c = it->second;
    c.normalize();
    return c;
  }
  void setDisplayOverride(const std::string& dispId, int w, int h, int sc, bool followWindow = false) {
    if (dispId.empty() || dispId == "vdd") {
      if (followWindow) {
        width = 0;
        height = 0;
        dynamicResolution = true;
      } else if (w >= 0 && h >= 0) {
        width = w;
        height = h;
      }
      scalePercent = sc;
      return;
    }
    DisplayOverrideConfig c{followWindow ? 0 : w, followWindow ? 0 : h, sc, followWindow};
    c.normalize();
    if (c.isEmpty()) {
      displayOverrides.erase(dispId);
    } else {
      displayOverrides[dispId] = c;
    }
  }
};

namespace json_lite {

inline void skipWs(const std::string& s, size_t& pos) {
  while (pos < s.size() && (s[pos] == ' ' || s[pos] == '\t' || s[pos] == '\r' || s[pos] == '\n')) {
    ++pos;
  }
}

inline void appendUtf8(std::string& out, uint32_t cp) {
  if (cp <= 0x7F) {
    out.push_back(static_cast<char>(cp));
  } else if (cp <= 0x7FF) {
    out.push_back(static_cast<char>(0xC0 | (cp >> 6)));
    out.push_back(static_cast<char>(0x80 | (cp & 0x3F)));
  } else if (cp <= 0xFFFF) {
    out.push_back(static_cast<char>(0xE0 | (cp >> 12)));
    out.push_back(static_cast<char>(0x80 | ((cp >> 6) & 0x3F)));
    out.push_back(static_cast<char>(0x80 | (cp & 0x3F)));
  } else {
    out.push_back(static_cast<char>(0xF0 | (cp >> 18)));
    out.push_back(static_cast<char>(0x80 | ((cp >> 12) & 0x3F)));
    out.push_back(static_cast<char>(0x80 | ((cp >> 6) & 0x3F)));
    out.push_back(static_cast<char>(0x80 | (cp & 0x3F)));
  }
}

inline int hexDigit(char c) {
  if (c >= '0' && c <= '9') return c - '0';
  if (c >= 'a' && c <= 'f') return 10 + (c - 'a');
  if (c >= 'A' && c <= 'F') return 10 + (c - 'A');
  return -1;
}

inline bool parseString(const std::string& s, size_t& pos, std::string& out) {
  skipWs(s, pos);
  if (pos >= s.size() || s[pos] != '"') return false;
  ++pos;
  out.clear();
  while (pos < s.size()) {
    char c = s[pos++];
    if (c == '"') return true;
    if (c == '\\') {
      if (pos >= s.size()) return false;
      char esc = s[pos++];
      switch (esc) {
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
          uint32_t cp = 0;
          for (int i = 0; i < 4; ++i) {
            int d = hexDigit(s[pos++]);
            if (d < 0) return false;
            cp = (cp << 4) | static_cast<uint32_t>(d);
          }
          if (cp >= 0xD800 && cp <= 0xDBFF && pos + 6 <= s.size() && s[pos] == '\\' && s[pos + 1] == 'u') {
            uint32_t lo = 0;
            bool ok = true;
            for (int i = 0; i < 4; ++i) {
              int d = hexDigit(s[pos + 2 + i]);
              if (d < 0) { ok = false; break; }
              lo = (lo << 4) | static_cast<uint32_t>(d);
            }
            if (ok && lo >= 0xDC00 && lo <= 0xDFFF) {
              pos += 6;
              cp = 0x10000 + (((cp - 0xD800) << 10) | (lo - 0xDC00));
            }
          }
          appendUtf8(out, cp);
          break;
        }
        default: out.push_back(esc); break;
      }
    } else {
      out.push_back(c);
    }
  }
  return false;
}

inline bool skipValue(const std::string& s, size_t& pos);

inline bool skipContainer(const std::string& s, size_t& pos, char openCh, char closeCh) {
  if (pos >= s.size() || s[pos] != openCh) return false;
  ++pos;
  int depth = 1;
  bool inStr = false;
  while (pos < s.size() && depth > 0) {
    char c = s[pos++];
    if (inStr) {
      if (c == '\\' && pos < s.size()) {
        ++pos;
      } else if (c == '"') {
        inStr = false;
      }
    } else {
      if (c == '"') inStr = true;
      else if (c == openCh) ++depth;
      else if (c == closeCh) --depth;
    }
  }
  return depth == 0;
}

inline bool skipValue(const std::string& s, size_t& pos) {
  skipWs(s, pos);
  if (pos >= s.size()) return false;
  char c = s[pos];
  if (c == '"') {
    std::string dummy;
    return parseString(s, pos, dummy);
  }
  if (c == '{') return skipContainer(s, pos, '{', '}');
  if (c == '[') return skipContainer(s, pos, '[', ']');
  while (pos < s.size() && s[pos] != ',' && s[pos] != '}' && s[pos] != ']' &&
         s[pos] != ' ' && s[pos] != '\t' && s[pos] != '\r' && s[pos] != '\n') {
    ++pos;
  }
  return true;
}

inline std::string readRawScalar(const std::string& s, size_t& pos) {
  skipWs(s, pos);
  size_t start = pos;
  while (pos < s.size() && s[pos] != ',' && s[pos] != '}' && s[pos] != ']' &&
         s[pos] != ' ' && s[pos] != '\t' && s[pos] != '\r' && s[pos] != '\n') {
    ++pos;
  }
  return s.substr(start, pos - start);
}

inline std::string escapeString(const std::string& raw) {
  std::string out;
  out.reserve(raw.size() + 8);
  out.push_back('"');
  for (unsigned char ch : raw) {
    switch (ch) {
      case '"': out += "\\\""; break;
      case '\\': out += "\\\\"; break;
      case '\b': out += "\\b"; break;
      case '\f': out += "\\f"; break;
      case '\n': out += "\\n"; break;
      case '\r': out += "\\r"; break;
      case '\t': out += "\\t"; break;
      default:
        if (ch < 0x20) {
          char buf[8];
          std::snprintf(buf, sizeof(buf), "\\u%04x", ch);
          out += buf;
        } else {
          out.push_back(static_cast<char>(ch));
        }
        break;
    }
  }
  out.push_back('"');
  return out;
}

template <typename Fn>
inline bool iterateObject(const std::string& obj, Fn&& onField) {
  size_t pos = 0;
  skipWs(obj, pos);
  if (pos >= obj.size() || obj[pos] != '{') return false;
  ++pos;
  while (pos < obj.size()) {
    skipWs(obj, pos);
    if (pos < obj.size() && obj[pos] == '}') {
      ++pos;
      return true;
    }
    std::string key;
    if (!parseString(obj, pos, key)) return false;
    skipWs(obj, pos);
    if (pos >= obj.size() || obj[pos] != ':') return false;
    ++pos;
    skipWs(obj, pos);
    if (pos >= obj.size()) return false;
    if (obj[pos] == '"') {
      std::string val;
      if (!parseString(obj, pos, val)) return false;
      onField(key, val, false, true);
    } else if (obj[pos] == '{' || obj[pos] == '[') {
      size_t start = pos;
      if (!skipValue(obj, pos)) return false;
      onField(key, obj.substr(start, pos - start), true, false);
    } else {
      std::string raw = readRawScalar(obj, pos);
      onField(key, raw, false, false);
    }
    skipWs(obj, pos);
    if (pos < obj.size() && obj[pos] == ',') {
      ++pos;
    }
  }
  return false;
}

}  // namespace json_lite

inline bool isReservedHostPort(int port) {
  return port == 3389 || port == 34880 || port == 34881 || port == 34890;
}

inline std::vector<PortForwardRule> normalizePortForwardRules(std::vector<PortForwardRule> rules) {
  std::vector<PortForwardRule> out;
  out.reserve(rules.size());
  for (size_t i = 0; i < rules.size(); ++i) {
    PortForwardRule r = std::move(rules[i]);
    if (r.id.empty()) {
      char buf[32];
      std::snprintf(buf, sizeof(buf), "pf-%zu", i + 1);
      r.id = buf;
    }
    if (r.direction != "reverse") {
      r.direction = "forward";
    }
    if (r.remoteHost.empty()) r.remoteHost = "127.0.0.1";
    if (r.localHost.empty()) r.localHost = "127.0.0.1";
    out.push_back(std::move(r));
  }
  return out;
}

inline bool validatePortForwardRules(const std::vector<PortForwardRule>& rules, std::string& errOut) {
  errOut.clear();
  std::vector<int> usedLocalFwd;
  std::vector<int> usedRemoteRev;
  for (const auto& r : rules) {
    if (r.localPort < 1 || r.localPort > 65535 || r.remotePort < 1 || r.remotePort > 65535) {
      errOut = "端口号必须在 1 到 65535 之间";
      return false;
    }
    bool isRev = (r.direction == "reverse");
    if (r.enabled) {
      if (isRev) {
        if (isReservedHostPort(r.remotePort)) {
          errOut = "被控端端口与内置远控服务端口（3389/34880/34881/34890）冲突";
          return false;
        }
        if (std::find(usedRemoteRev.begin(), usedRemoteRev.end(), r.remotePort) != usedRemoteRev.end()) {
          errOut = "启用中的反向映射被控端端口不能重复";
          return false;
        }
        usedRemoteRev.push_back(r.remotePort);
      } else {
        if (std::find(usedLocalFwd.begin(), usedLocalFwd.end(), r.localPort) != usedLocalFwd.end()) {
          errOut = "启用中的正向映射本地端口不能重复";
          return false;
        }
        usedLocalFwd.push_back(r.localPort);
      }
    }
  }
  return true;
}

inline PortForwardRule parsePortForwardRuleJson(const std::string& obj) {
  PortForwardRule r;
  json_lite::iterateObject(obj, [&](const std::string& k, const std::string& v, bool, bool) {
    if (k == "id") r.id = v;
    else if (k == "name") r.name = v;
    else if (k == "direction") r.direction = (v == "reverse") ? "reverse" : "forward";
    else if (k == "enabled") r.enabled = (v == "true");
    else if (k == "localPort") r.localPort = std::atoi(v.c_str());
    else if (k == "remotePort") r.remotePort = std::atoi(v.c_str());
    else if (k == "remoteHost") r.remoteHost = v;
    else if (k == "localHost") r.localHost = v;
  });
  return r;
}

inline void parsePortForwardRuleArrayJson(const std::string& arr, std::vector<PortForwardRule>& out) {
  out.clear();
  size_t pos = 0;
  json_lite::skipWs(arr, pos);
  if (pos >= arr.size() || arr[pos] != '[') return;
  ++pos;
  while (pos < arr.size()) {
    json_lite::skipWs(arr, pos);
    if (pos < arr.size() && arr[pos] == ']') break;
    if (arr[pos] == '{') {
      size_t start = pos;
      if (!json_lite::skipContainer(arr, pos, '{', '}')) break;
      out.push_back(parsePortForwardRuleJson(arr.substr(start, pos - start)));
    } else {
      if (!json_lite::skipValue(arr, pos)) break;
    }
    json_lite::skipWs(arr, pos);
    if (pos < arr.size() && arr[pos] == ',') ++pos;
  }
  out = normalizePortForwardRules(std::move(out));
}

inline PortForwardStatus parsePortForwardStatusJson(const std::string& obj) {
  PortForwardStatus st;
  json_lite::iterateObject(obj, [&](const std::string& k, const std::string& v, bool, bool) {
    if (k == "ruleId") st.ruleId = v;
    else if (k == "direction") st.direction = v;
    else if (k == "enabled") st.enabled = (v == "true");
    else if (k == "active") st.active = (v == "true");
    else if (k == "localPort") st.localPort = std::atoi(v.c_str());
    else if (k == "remotePort") st.remotePort = std::atoi(v.c_str());
    else if (k == "activeConns") st.activeConns = std::atoi(v.c_str());
    else if (k == "bytesTx") st.bytesTx = std::strtoull(v.c_str(), nullptr, 10);
    else if (k == "bytesRx") st.bytesRx = std::strtoull(v.c_str(), nullptr, 10);
    else if (k == "error") st.error = v;
  });
  return st;
}

inline void parsePortForwardStatusArrayJson(const std::string& arr, std::vector<PortForwardStatus>& out) {
  out.clear();
  size_t pos = 0;
  json_lite::skipWs(arr, pos);
  if (pos >= arr.size() || arr[pos] != '[') return;
  ++pos;
  while (pos < arr.size()) {
    json_lite::skipWs(arr, pos);
    if (pos < arr.size() && arr[pos] == ']') break;
    if (arr[pos] == '{') {
      size_t start = pos;
      if (!json_lite::skipContainer(arr, pos, '{', '}')) break;
      out.push_back(parsePortForwardStatusJson(arr.substr(start, pos - start)));
    } else {
      if (!json_lite::skipValue(arr, pos)) break;
    }
    json_lite::skipWs(arr, pos);
    if (pos < arr.size() && arr[pos] == ',') ++pos;
  }
}

inline std::string serializePortForwardRulesJson(const std::vector<PortForwardRule>& rules) {
  std::vector<PortForwardRule> norm = normalizePortForwardRules(rules);
  std::string out = "[";
  for (size_t i = 0; i < norm.size(); ++i) {
    const auto& r = norm[i];
    if (i > 0) out.push_back(',');
    char ports[96];
    std::snprintf(ports, sizeof(ports), ",\"localPort\":%d,\"remotePort\":%d", r.localPort, r.remotePort);
    out += "{\"id\":" + json_lite::escapeString(r.id) +
           ",\"name\":" + json_lite::escapeString(r.name) +
           ",\"direction\":" + json_lite::escapeString(r.direction) +
           ",\"enabled\":" + std::string(r.enabled ? "true" : "false") +
           ports +
           ",\"remoteHost\":" + json_lite::escapeString(r.remoteHost) +
           ",\"localHost\":" + json_lite::escapeString(r.localHost) + "}";
  }
  out.push_back(']');
  return out;
}

inline void parseStringArrayJson(const std::string& arr, std::vector<std::string>& out) {
  out.clear();
  size_t pos = 0;
  json_lite::skipWs(arr, pos);
  if (pos >= arr.size() || arr[pos] != '[') return;
  ++pos;
  while (pos < arr.size()) {
    json_lite::skipWs(arr, pos);
    if (pos < arr.size() && arr[pos] == ']') break;
    if (arr[pos] == '"') {
      std::string s;
      if (!json_lite::parseString(arr, pos, s)) break;
      if (!s.empty()) out.push_back(std::move(s));
    } else {
      if (!json_lite::skipValue(arr, pos)) break;
    }
    json_lite::skipWs(arr, pos);
    if (pos < arr.size() && arr[pos] == ',') ++pos;
  }
}

inline RelayPoolOption parseRelayPoolOptionJson(const std::string& obj) {
  RelayPoolOption entry;
  json_lite::iterateObject(obj, [&](const std::string& k, const std::string& v, bool, bool) {
    if (k == "id") entry.id = v;
    else if (k == "name") entry.name = v;
    else if (k == "addr") entry.addr = v;
    else if (k == "p2pOnly") entry.p2pOnly = (v == "true");
  });
  return entry;
}

inline void parseRelayPoolArrayJson(const std::string& arr, std::vector<RelayPoolOption>& out) {
  out.clear();
  size_t pos = 0;
  json_lite::skipWs(arr, pos);
  if (pos >= arr.size() || arr[pos] != '[') return;
  ++pos;
  while (pos < arr.size()) {
    json_lite::skipWs(arr, pos);
    if (pos < arr.size() && arr[pos] == ']') break;
    if (arr[pos] == '{') {
      size_t start = pos;
      if (!json_lite::skipContainer(arr, pos, '{', '}')) break;
      RelayPoolOption entry = parseRelayPoolOptionJson(arr.substr(start, pos - start));
      if (!entry.id.empty()) out.push_back(std::move(entry));
    } else {
      if (!json_lite::skipValue(arr, pos)) break;
    }
    json_lite::skipWs(arr, pos);
    if (pos < arr.size() && arr[pos] == ',') ++pos;
  }
}

inline void parseDisplayOverridesJson(
    const std::string& obj,
    std::map<std::string, DisplayOverrideConfig>& out) {
  out.clear();
  json_lite::iterateObject(obj, [&](const std::string& k, const std::string& v, bool isCont, bool) {
    if (k.empty() || k.size() > 256 || !isCont) return;
    DisplayOverrideConfig ov{};
    json_lite::iterateObject(v, [&](const std::string& ok, const std::string& ovVal, bool, bool) {
      if (ok == "width") ov.width = std::atoi(ovVal.c_str());
      else if (ok == "height") ov.height = std::atoi(ovVal.c_str());
      else if (ok == "scalePercent") ov.scalePercent = std::atoi(ovVal.c_str());
      else if (ok == "followWindow") ov.followWindow = (ovVal == "true");
    });
    ov.normalize();
    if (!ov.isEmpty()) {
      out[k] = ov;
    }
  });
}

inline std::string serializeDisplayOverridesJson(const std::map<std::string, DisplayOverrideConfig>& overrides) {
  std::string js = "{";
  bool first = true;
  for (const auto& kv : overrides) {
    if (kv.first.empty() || kv.first.size() > 256) continue;
    DisplayOverrideConfig c = kv.second;
    c.normalize();
    if (c.isEmpty()) continue;
    if (!first) js.push_back(',');
    first = false;
    js += json_lite::escapeString(kv.first);
    js += ":{\"width\":" + std::to_string(c.width) +
          ",\"height\":" + std::to_string(c.height) +
          ",\"scalePercent\":" + std::to_string(c.scalePercent);
    if (c.followWindow) {
      js += ",\"followWindow\":true";
    }
    js += "}";
  }
  js.push_back('}');
  return js;
}

inline std::string serializeVideoEncoderCapabilitiesJson(const HostVideoEncoderCapabilities& caps) {
  std::string js = "{";
  js += "\"supported\":" + std::string(caps.supported ? "true" : "false");
  js += ",\"detected\":" + std::string(caps.detected ? "true" : "false");
  js += ",\"cpuAvailable\":" + std::string(caps.cpuAvailable ? "true" : "false");
  js += ",\"hardwareEncoders\":[";
  for (size_t i = 0; i < caps.hardwareEncoders.size(); ++i) {
    const auto& hw = caps.hardwareEncoders[i];
    if (i > 0) js.push_back(',');
    js += "{\"id\":" + json_lite::escapeString(hw.id);
    js += ",\"vendor\":" + json_lite::escapeString(hw.vendor);
    js += ",\"adapterName\":" + json_lite::escapeString(hw.adapterName);
    js += ",\"encoderName\":" + json_lite::escapeString(hw.encoderName);
    js += ",\"supportsHevc\":" + std::string(hw.supportsHevc ? "true" : "false");
    js += ",\"supportsH264\":" + std::string(hw.supportsH264 ? "true" : "false");
    js.push_back('}');
  }
  js += "]}";
  return js;
}

inline bool videoEncoderCapabilitiesEqual(const HostVideoEncoderCapabilities& a, const HostVideoEncoderCapabilities& b) {
  if (a.supported != b.supported || a.detected != b.detected || a.cpuAvailable != b.cpuAvailable ||
      a.hardwareEncoders.size() != b.hardwareEncoders.size()) {
    return false;
  }
  for (size_t i = 0; i < a.hardwareEncoders.size(); ++i) {
    const auto& ha = a.hardwareEncoders[i];
    const auto& hb = b.hardwareEncoders[i];
    if (ha.id != hb.id || ha.vendor != hb.vendor || ha.adapterName != hb.adapterName ||
        ha.encoderName != hb.encoderName || ha.supportsHevc != hb.supportsHevc || ha.supportsH264 != hb.supportsH264) {
      return false;
    }
  }
  return true;
}

inline std::string normalizeViewerVideoEncoder(const std::string& raw) {
  std::string s;
  s.reserve(raw.size());
  for (unsigned char ch : raw) {
    if (ch <= ' ') continue;
    s.push_back(static_cast<char>(std::tolower(ch)));
  }
  if (s.empty() || s == "auto" || s == "hw" || s == "hardware" || s == "gpu") return "";
  if (s == "cpu" || s == "sw" || s == "software") return "cpu";
  if (s == "nvidia" || s == "nvenc" || s == "gpu:nvidia") return "gpu:nvidia";
  if (s == "intel" || s == "qsv" || s == "quicksync" || s == "gpu:intel") return "gpu:intel";
  if (s == "amd" || s == "amf" || s == "radeon" || s == "gpu:amd") return "gpu:amd";
  if (s == "qualcomm" || s == "adreno" || s == "qcom" || s == "gpu:qualcomm") return "gpu:qualcomm";
  if (s == "vaapi" || s == "gpu:vaapi") return "gpu:vaapi";
  if (s.rfind("gpu:", 0) == 0) {
    std::string suffix = s.substr(4);
    if (!suffix.empty() && suffix.size() <= 32) {
      bool ok = true;
      for (char ch : suffix) {
        if (!((ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '-')) {
          ok = false;
          break;
        }
      }
      if (ok) return "gpu:" + suffix;
    }
  }
  return "";
}

inline void parseVideoEncoderCapabilitiesJson(
    const std::string& obj,
    HostVideoEncoderCapabilities& out) {
  out = {};
  json_lite::iterateObject(obj, [&](const std::string& k, const std::string& v, bool isCont, bool) {
    if (k == "supported" && !isCont) {
      out.supported = (v == "true");
    } else if (k == "detected" && !isCont) {
      out.detected = (v == "true");
    } else if (k == "cpuAvailable" && !isCont) {
      out.cpuAvailable = (v == "true");
    } else if (k == "hardwareEncoders" && isCont) {
      size_t pos = 0;
      json_lite::skipWs(v, pos);
      if (pos >= v.size() || v[pos] != '[') return;
      ++pos;
      while (pos < v.size()) {
        json_lite::skipWs(v, pos);
        if (pos < v.size() && v[pos] == ']') break;
        if (v[pos] == '{') {
          size_t start = pos;
          if (!json_lite::skipContainer(v, pos, '{', '}')) break;
          HostHardwareEncoderItem item{};
          json_lite::iterateObject(v.substr(start, pos - start), [&](const std::string& hk, const std::string& hv, bool, bool) {
            if (hk == "id") item.id = normalizeViewerVideoEncoder(hv);
            else if (hk == "vendor") item.vendor = hv;
            else if (hk == "adapterName") item.adapterName = hv;
            else if (hk == "encoderName") item.encoderName = hv;
            else if (hk == "supportsHevc") item.supportsHevc = (hv == "true");
            else if (hk == "supportsH264") item.supportsH264 = (hv == "true");
          });
          if (item.id.empty() && !item.vendor.empty()) {
            item.id = normalizeViewerVideoEncoder("gpu:" + item.vendor);
          }
          if (item.id.rfind("gpu:", 0) == 0) {
            if (item.vendor.empty()) item.vendor = item.id.substr(4);
            out.hardwareEncoders.push_back(std::move(item));
          }
        } else {
          if (!json_lite::skipValue(v, pos)) break;
        }
        json_lite::skipWs(v, pos);
        if (pos < v.size() && v[pos] == ',') ++pos;
      }
    }
  });
}

inline std::string normalizeViewerFontFamily(const std::string& raw) {
  std::string clean;
  clean.reserve(raw.size());
  for (unsigned char ch : raw) {
    if (ch < 0x20 || ch == 0x7f) continue;
    if (ch == '"' || ch == '\'' || ch == ';' || ch == '{' || ch == '}' ||
        ch == '\\' || ch == '/' || ch == '<' || ch == '>') {
      continue;
    }
    clean.push_back(static_cast<char>(ch));
  }
  size_t start = 0;
  while (start < clean.size() && (clean[start] == ' ' || clean[start] == '\t')) ++start;
  size_t end = clean.size();
  while (end > start && (clean[end - 1] == ' ' || clean[end - 1] == '\t')) --end;
  clean = clean.substr(start, end - start);
  if (clean.size() > 128) {
    clean.resize(128);
  }
  return clean;
}

inline std::string normalizeViewerMicrophoneCodec(const std::string& raw) {
  std::string s;
  s.reserve(raw.size());
  for (unsigned char ch : raw) {
    if (ch <= ' ') continue;
    s.push_back(static_cast<char>(std::tolower(ch)));
  }
  return (s == "opus") ? "opus" : "pcm";
}

inline int clampViewerAudioVolume(int raw) {
  return std::clamp(raw, 0, 100);
}

inline bool parseViewerConfigJson(const std::string& line, ViewerConfig& cfg) {
  return json_lite::iterateObject(line, [&](const std::string& k, const std::string& v, bool isCont, bool) {
    if (k == "ctrlAddr") cfg.ctrlAddr = v;
    else if (k == "ctrlToken") cfg.ctrlToken = v;
    else if (k == "profileId") cfg.profileId = v;
    else if (k == "profileName") cfg.profileName = v;
    else if (k == "hostOs") cfg.hostOs = v;
    else if (k == "sessionProtocol") cfg.sessionProtocol = v.empty() ? "RDP" : v;
    else if (k == "host") cfg.host = v;
    else if (k == "port") cfg.port = std::atoi(v.c_str());
    else if (k == "username") cfg.username = v;
    else if (k == "domain") cfg.domain = v;
    else if (k == "password") cfg.password = v;
    else if (k == "unlockPassword") cfg.unlockPassword = v;
    else if (k == "transportMode") cfg.transportMode = v;
    else if (k == "width") cfg.width = std::atoi(v.c_str());
    else if (k == "height") cfg.height = std::atoi(v.c_str());
    else if (k == "hostScreenWidth") cfg.hostScreenWidth = std::atoi(v.c_str());
    else if (k == "hostScreenHeight") cfg.hostScreenHeight = std::atoi(v.c_str());
    else if (k == "androidResolutionMode" && !v.empty()) cfg.androidResolutionMode = v;
    else if (k == "linuxScaleMode" && !v.empty()) cfg.linuxScaleMode = v;
    else if (k == "scalePercent") cfg.scalePercent = std::atoi(v.c_str());
    else if (k == "fullscreen") cfg.fullscreen = (v == "true");
    else if (k == "redirectAudio") cfg.redirectAudio = (v == "true");
    else if (k == "audioVolume") cfg.audioVolume = clampViewerAudioVolume(std::atoi(v.c_str()));
    else if (k == "redirectMicrophone") cfg.redirectMicrophone = (v == "true");
    else if (k == "microphoneCodec") cfg.microphoneCodec = normalizeViewerMicrophoneCodec(v);
    else if (k == "showMicFloatingButton") cfg.showMicFloatingButton = (v == "true");
    else if (k == "muteWhenUnfocused") cfg.muteWhenUnfocused = (v == "true");
    else if (k == "redirectClipboard") cfg.redirectClipboard = (v == "true");
    else if (k == "dynamicResolution") cfg.dynamicResolution = (v == "true");
    else if (k == "interceptSystemKeys") cfg.interceptSystemKeys = (v == "true");
    else if (k == "streamFps") cfg.streamFps = std::atoi(v.c_str());
    else if (k == "targetBitrateMbps") cfg.targetBitrateMbps = std::atoi(v.c_str());
    else if (k == "preferHevc") cfg.preferHevc = (v == "true");
    else if (k == "videoEncoder") cfg.videoEncoder = normalizeViewerVideoEncoder(v);
    else if (k == "hostVideoEncoders" && isCont) parseVideoEncoderCapabilitiesJson(v, cfg.hostVideoEncoders);
    else if (k == "useVirtualDisplay") cfg.useVirtualDisplay = (v == "true");
    else if (k == "privacyScreen") cfg.privacyScreen = (v == "true");
    else if (k == "autoUnlockWindows") cfg.autoUnlockWindows = (v == "true");
    else if (k == "lockOnDisconnect") cfg.lockOnDisconnect = (v == "true");
    else if (k == "requireAuthBeforeConnect") cfg.requireAuthBeforeConnect = (v == "true");
    else if (k == "blockHostInput") cfg.blockHostInput = (v == "true");
    else if (k == "androidKeepUnlocked") cfg.androidKeepUnlocked = (v == "true");
    else if (k == "androidDimScreen") cfg.androidDimScreen = (v == "true");
    else if (k == "androidBottomNav") cfg.androidBottomNav = (v == "true");
    else if (k == "selectedDisplayId") cfg.selectedDisplayId = v;
    else if (k == "displayOverrides" && isCont) parseDisplayOverridesJson(v, cfg.displayOverrides);
    else if (k == "themeMode" && !v.empty()) cfg.themeMode = v;
    else if (k == "lightTheme") cfg.lightTheme = (v == "true");
    else if (k == "uiFont") cfg.uiFont = normalizeViewerFontFamily(v);
    else if (k == "autoSwitchRelay") cfg.autoSwitchRelay = (v == "true");
    else if (k == "aggressivePunch") cfg.aggressivePunch = (v == "true");
    else if (k == "idlePrewarmMode" && !v.empty()) cfg.idlePrewarmMode = v;
    else if (k == "punchStrength" && !v.empty()) cfg.punchStrength = v;
    else if (k == "tunnelServer") cfg.tunnelServer = v;
    else if (k == "tunnelPort") cfg.tunnelPort = std::atoi(v.c_str());
    else if (k == "tunnelRoom" && !v.empty()) cfg.tunnelRoom = v;
    else if (k == "hasTunnelToken") cfg.hasTunnelToken = (v == "true");
    else if (k == "hasPassword") cfg.hasPassword = (v == "true");
    else if (k == "relayPoolIds" && isCont) parseStringArrayJson(v, cfg.relayPoolIds);
    else if (k == "relayPool" && isCont) parseRelayPoolArrayJson(v, cfg.relayPool);
    else if (k == "portForwards" && isCont) parsePortForwardRuleArrayJson(v, cfg.portForwards);
  });
}

inline RouteItem parseRouteItemJson(const std::string& obj) {
  RouteItem item;
  json_lite::iterateObject(obj, [&](const std::string& k, const std::string& v, bool, bool) {
    if (k == "kind") item.kind = v;
    else if (k == "label") item.label = v;
    else if (k == "nodeName") item.nodeName = v;
    else if (k == "addr") item.addr = v;
    else if (k == "reachable") item.reachable = (v == "true");
    else if (k == "relayDisabled") item.relayDisabled = (v == "true");
    else if (k == "rttMs") item.rttMs = std::atof(v.c_str());
    else if (k == "lossPct") item.lossPct = std::atof(v.c_str());
    else if (k == "current") item.current = (v == "true");
  });
  return item;
}

inline void parseRouteArrayJson(const std::string& arr, std::vector<RouteItem>& out) {
  out.clear();
  size_t pos = 0;
  json_lite::skipWs(arr, pos);
  if (pos >= arr.size() || arr[pos] != '[') return;
  ++pos;
  while (pos < arr.size()) {
    json_lite::skipWs(arr, pos);
    if (pos < arr.size() && arr[pos] == ']') break;
    if (arr[pos] == '{') {
      size_t start = pos;
      if (!json_lite::skipContainer(arr, pos, '{', '}')) break;
      out.push_back(parseRouteItemJson(arr.substr(start, pos - start)));
    } else {
      if (!json_lite::skipValue(arr, pos)) break;
    }
    json_lite::skipWs(arr, pos);
    if (pos < arr.size() && arr[pos] == ',') ++pos;
  }
}

struct ControlMessage {
  std::string cmd;
  ViewerTelemetry telemetry;
  std::string reconnectHost;
  int reconnectPort = 0;
  int waitSec = 0;
  std::string message;
  std::string sessionEndedReason;
  std::string sessionEndedBy;
  bool interceptEnabled = true;
  bool hasInterceptEnabled = false;
  int width = 0;
  int height = 0;
  int hostScreenWidth = 0;
  int hostScreenHeight = 0;
  std::string androidResolutionMode;
  std::string linuxScaleMode;
  int scalePercent = 0;
  int streamFps = 60;
  int targetBitrateMbps = 0;
  bool preferHevc = true;
  bool hasVideoEncoder = false;
  std::string videoEncoder;
  bool useVirtualDisplay = true;
  bool privacyScreen = false;
  bool redirectAudio = true;
  bool hasAudioVolume = false;
  int audioVolume = 100;
  bool hasMicrophoneCodec = false;
  std::string microphoneCodec = "pcm";
  bool hasShowMicFloatingButton = false;
  bool showMicFloatingButton = false;
  bool hasMuteWhenUnfocused = false;
  bool muteWhenUnfocused = false;
  bool hasRedirectClipboard = false;
  bool redirectClipboard = true;
  bool lockOnDisconnect = false;
  bool hasRequireAuthBeforeConnect = false;
  bool requireAuthBeforeConnect = false;
  bool blockHostInput = false;
  bool hasAndroidKeepUnlocked = false;
  bool androidKeepUnlocked = false;
  bool hasAndroidDimScreen = false;
  bool androidDimScreen = false;
  bool hasAndroidBottomNav = false;
  bool androidBottomNav = false;
  bool hasSelectedDisplayId = false;
  std::string selectedDisplayId;
  bool hasDisplayOverrides = false;
  std::map<std::string, DisplayOverrideConfig> displayOverrides;
  bool hasTheme = false;
  std::string themeMode;
  bool lightTheme = false;
  bool hasUiFont = false;
  std::string uiFont;
};

inline bool parseControlMessageJson(const std::string& line, ControlMessage& msg) {
  return json_lite::iterateObject(line, [&](const std::string& k, const std::string& v, bool isCont, bool) {
    if (k == "cmd") msg.cmd = v;
    else if (k == "connected") msg.telemetry.connected = (v == "true");
    else if (k == "relayDisabled") msg.telemetry.relayDisabled = (v == "true");
    else if (k == "modeLabel") msg.telemetry.modeLabel = v;
    else if (k == "activeRoute") msg.telemetry.activeRoute = v;
    else if (k == "activeAddr") msg.telemetry.activeAddr = v;
    else if (k == "rttMs") msg.telemetry.rttMs = std::atof(v.c_str());
    else if (k == "minRttMs") msg.telemetry.minRttMs = std::atof(v.c_str());
    else if (k == "jitterMs") msg.telemetry.jitterMs = std::atof(v.c_str());
    else if (k == "lossPct") msg.telemetry.lossPct = std::atof(v.c_str());
    else if (k == "retransTotal") msg.telemetry.retransTotal = std::strtoll(v.c_str(), nullptr, 10);
    else if (k == "rxBytesPerSec") msg.telemetry.rxBytesPerSec = std::strtoull(v.c_str(), nullptr, 10);
    else if (k == "txBytesPerSec") msg.telemetry.txBytesPerSec = std::strtoull(v.c_str(), nullptr, 10);
    else if (k == "totalRxBytes") msg.telemetry.totalRxBytes = std::strtoull(v.c_str(), nullptr, 10);
    else if (k == "totalTxBytes") msg.telemetry.totalTxBytes = std::strtoull(v.c_str(), nullptr, 10);
    else if (k == "startedAtMs") msg.telemetry.startedAtMs = std::strtoll(v.c_str(), nullptr, 10);
    else if (k == "peerFingerprintShort") msg.telemetry.peerFingerprintShort = v;
    else if (k == "notice") msg.telemetry.notice = v;
    else if (k == "routes" && isCont) parseRouteArrayJson(v, msg.telemetry.routes);
    else if (k == "sessionProtocol" && !v.empty()) {
      msg.telemetry.sessionProtocol = v;
      msg.telemetry.hasNetworkConfig = true;
    } else if (k == "transportMode" && !v.empty()) {
      msg.telemetry.transportMode = v;
      msg.telemetry.hasNetworkConfig = true;
    } else if (k == "autoSwitchRelay") {
      msg.telemetry.autoSwitchRelay = (v == "true");
      msg.telemetry.hasAutoSwitchRelay = true;
    } else if (k == "aggressivePunch") {
      msg.telemetry.aggressivePunch = (v == "true");
      msg.telemetry.hasAggressivePunch = true;
    } else if (k == "idlePrewarmMode" && !v.empty()) {
      msg.telemetry.idlePrewarmMode = v;
      msg.telemetry.hasIdlePrewarmMode = true;
    } else if (k == "punchStrength" && !v.empty()) {
      msg.telemetry.punchStrength = v;
      msg.telemetry.hasPunchStrength = true;
    } else if (k == "tunnelServer") {
      msg.telemetry.tunnelServer = v;
    } else if (k == "tunnelPort") {
      msg.telemetry.tunnelPort = std::atoi(v.c_str());
    } else if (k == "tunnelRoom" && !v.empty()) {
      msg.telemetry.tunnelRoom = v;
    } else if (k == "hasTunnelToken") {
      msg.telemetry.hasTunnelToken = (v == "true");
    } else if (k == "hasPassword") {
      msg.telemetry.hasPassword = (v == "true");
    } else if (k == "host") {
      if (!v.empty()) msg.telemetry.host = v;
      msg.reconnectHost = v;
    } else if (k == "port") {
      const int pv = std::atoi(v.c_str());
      msg.telemetry.port = pv;
      msg.reconnectPort = pv;
    } else if (k == "relayPoolIds" && isCont) {
      msg.telemetry.hasRelayPoolIds = true;
      parseStringArrayJson(v, msg.telemetry.relayPoolIds);
    } else if (k == "relayPool" && isCont) {
      msg.telemetry.hasRelayPool = true;
      parseRelayPoolArrayJson(v, msg.telemetry.relayPool);
    }
    else if (k == "portForwards" && isCont) {
      msg.telemetry.hasPortForwards = true;
      parsePortForwardRuleArrayJson(v, msg.telemetry.portForwards);
    }
    else if (k == "portForwardStatuses" && isCont) parsePortForwardStatusArrayJson(v, msg.telemetry.portForwardStatuses);
    else if (k == "reverseForwardUnsupported") msg.telemetry.reverseForwardUnsupported = (v == "true");
    else if (k == "waitSec") msg.waitSec = std::atoi(v.c_str());
    else if (k == "message") msg.message = v;
    else if (k == "reason") msg.sessionEndedReason = v;
    else if (k == "by") msg.sessionEndedBy = v;
    else if (k == "enabled") {
      msg.interceptEnabled = (v == "true");
      msg.hasInterceptEnabled = true;
    }
    else if (k == "width") msg.width = std::atoi(v.c_str());
    else if (k == "height") msg.height = std::atoi(v.c_str());
    else if (k == "hostScreenWidth") msg.hostScreenWidth = std::atoi(v.c_str());
    else if (k == "hostScreenHeight") msg.hostScreenHeight = std::atoi(v.c_str());
    else if (k == "androidResolutionMode") msg.androidResolutionMode = v;
    else if (k == "linuxScaleMode") msg.linuxScaleMode = v;
    else if (k == "scalePercent") msg.scalePercent = std::atoi(v.c_str());
    else if (k == "streamFps") msg.streamFps = std::atoi(v.c_str());
    else if (k == "targetBitrateMbps") msg.targetBitrateMbps = std::atoi(v.c_str());
    else if (k == "preferHevc") msg.preferHevc = (v == "true");
    else if (k == "videoEncoder") {
      msg.videoEncoder = normalizeViewerVideoEncoder(v);
      msg.hasVideoEncoder = true;
    }
    else if (k == "useVirtualDisplay") msg.useVirtualDisplay = (v == "true");
    else if (k == "privacyScreen") msg.privacyScreen = (v == "true");
    else if (k == "redirectAudio") msg.redirectAudio = (v == "true");
    else if (k == "audioVolume") {
      msg.audioVolume = clampViewerAudioVolume(std::atoi(v.c_str()));
      msg.hasAudioVolume = true;
    }
    else if (k == "microphoneCodec") {
      msg.microphoneCodec = normalizeViewerMicrophoneCodec(v);
      msg.hasMicrophoneCodec = true;
    }
    else if (k == "showMicFloatingButton") {
      msg.showMicFloatingButton = (v == "true");
      msg.hasShowMicFloatingButton = true;
    }
    else if (k == "muteWhenUnfocused") {
      msg.muteWhenUnfocused = (v == "true");
      msg.hasMuteWhenUnfocused = true;
    }
    else if (k == "redirectClipboard") {
      msg.redirectClipboard = (v == "true");
      msg.hasRedirectClipboard = true;
    }
    else if (k == "lockOnDisconnect") msg.lockOnDisconnect = (v == "true");
    else if (k == "requireAuthBeforeConnect") {
      msg.requireAuthBeforeConnect = (v == "true");
      msg.hasRequireAuthBeforeConnect = true;
    }
    else if (k == "blockHostInput") msg.blockHostInput = (v == "true");
    else if (k == "androidKeepUnlocked") {
      msg.androidKeepUnlocked = (v == "true");
      msg.hasAndroidKeepUnlocked = true;
    } else if (k == "androidDimScreen") {
      msg.androidDimScreen = (v == "true");
      msg.hasAndroidDimScreen = true;
    } else if (k == "androidBottomNav") {
      msg.androidBottomNav = (v == "true");
      msg.hasAndroidBottomNav = true;
    } else if (k == "selectedDisplayId") {
      msg.selectedDisplayId = v;
      msg.hasSelectedDisplayId = true;
    } else if (k == "displayOverrides" && isCont) {
      parseDisplayOverridesJson(v, msg.displayOverrides);
      msg.hasDisplayOverrides = true;
    } else if (k == "themeMode") {
      msg.themeMode = v;
      msg.telemetry.themeMode = v;
    } else if (k == "lightTheme") {
      const bool lt = (v == "true");
      msg.lightTheme = lt;
      msg.hasTheme = true;
      msg.telemetry.lightTheme = lt;
      msg.telemetry.hasTheme = true;
    } else if (k == "uiFont") {
      const std::string cleanFont = normalizeViewerFontFamily(v);
      msg.uiFont = cleanFont;
      msg.hasUiFont = true;
      msg.telemetry.uiFont = cleanFont;
      msg.telemetry.hasUiFont = true;
    }
  });
}

inline std::string normalizeViewerThemeMode(const std::string& raw) {
  std::string s;
  s.reserve(raw.size());
  for (unsigned char ch : raw) {
    if (ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n') continue;
    s.push_back(static_cast<char>(std::tolower(ch)));
  }
  if (s == "light") return "light";
  if (s == "system" || s == "auto") return "system";
  return "dark";
}

inline bool detectWindowsAppsUseLightTheme() {
  HMODULE adv = ::LoadLibraryW(L"advapi32.dll");
  if (!adv) return true;
  using RegOpenKeyExWFn = LONG(WINAPI*)(HKEY, LPCWSTR, DWORD, REGSAM, PHKEY);
  using RegQueryValueExWFn = LONG(WINAPI*)(HKEY, LPCWSTR, LPDWORD, LPDWORD, LPBYTE, LPDWORD);
  using RegCloseKeyFn = LONG(WINAPI*)(HKEY);
  auto openFn = reinterpret_cast<RegOpenKeyExWFn>(::GetProcAddress(adv, "RegOpenKeyExW"));
  auto queryFn = reinterpret_cast<RegQueryValueExWFn>(::GetProcAddress(adv, "RegQueryValueExW"));
  auto closeFn = reinterpret_cast<RegCloseKeyFn>(::GetProcAddress(adv, "RegCloseKey"));
  bool isLight = true;
  if (openFn && queryFn && closeFn) {
    HKEY key = nullptr;
    if (openFn(HKEY_CURRENT_USER,
               L"Software\\Microsoft\\Windows\\CurrentVersion\\Themes\\Personalize",
               0, KEY_QUERY_VALUE, &key) == ERROR_SUCCESS && key) {
      DWORD val = 1;
      DWORD type = 0;
      DWORD size = sizeof(val);
      if (queryFn(key, L"AppsUseLightTheme", nullptr, &type, reinterpret_cast<LPBYTE>(&val), &size) == ERROR_SUCCESS &&
          (type == REG_DWORD || type == REG_BINARY) && size >= sizeof(DWORD)) {
        isLight = (val != 0);
      }
      closeFn(key);
    }
  }
  ::FreeLibrary(adv);
  return isLight;
}

inline bool resolveViewerEffectiveLightTheme(const std::string& mode, bool fallbackLight, bool systemLight) {
  if (mode.empty()) return fallbackLight;
  const std::string norm = normalizeViewerThemeMode(mode);
  if (norm == "light") return true;
  if (norm == "system") return systemLight;
  return false;
}

inline std::wstring utf8ToWide(const std::string& s) {
  if (s.empty()) return {};
  int n = MultiByteToWideChar(CP_UTF8, 0, s.c_str(), static_cast<int>(s.size()), nullptr, 0);
  if (n <= 0) return {};
  std::wstring out(static_cast<size_t>(n), L'\0');
  MultiByteToWideChar(CP_UTF8, 0, s.c_str(), static_cast<int>(s.size()), &out[0], n);
  return out;
}

inline std::string wideToUtf8(const std::wstring& ws) {
  if (ws.empty()) return {};
  int n = WideCharToMultiByte(CP_UTF8, 0, ws.c_str(), static_cast<int>(ws.size()), nullptr, 0, nullptr, nullptr);
  if (n <= 0) return {};
  std::string out(static_cast<size_t>(n), '\0');
  WideCharToMultiByte(CP_UTF8, 0, ws.c_str(), static_cast<int>(ws.size()), &out[0], n, nullptr, nullptr);
  return out;
}

class DesktopControlClient {
 public:
  DesktopControlClient() = default;
  ~DesktopControlClient() { close(); }

  using MsgCallback = void (*)(const ControlMessage& msg, void* user);

  bool start(const std::string& addr, const std::string& token, MsgCallback cb, void* user) {
    if (addr.empty()) return false;
    WSADATA wsa{};
    if (WSAStartup(MAKEWORD(2, 2), &wsa) != 0) return false;
    wsaInitialized_ = true;

    std::string host = addr;
    std::string portStr;
    size_t colon = addr.rfind(':');
    if (colon != std::string::npos) {
      host = addr.substr(0, colon);
      portStr = addr.substr(colon + 1);
    }
    if (!host.empty() && host.front() == '[' && host.back() == ']') {
      host = host.substr(1, host.size() - 2);
    }

    addrinfo hints{};
    hints.ai_family = AF_UNSPEC;
    hints.ai_socktype = SOCK_STREAM;
    hints.ai_protocol = IPPROTO_TCP;
    addrinfo* res = nullptr;
    if (getaddrinfo(host.c_str(), portStr.c_str(), &hints, &res) != 0 || !res) {
      return false;
    }

    SOCKET s = INVALID_SOCKET;
    for (addrinfo* p = res; p != nullptr; p = p->ai_next) {
      s = ::socket(p->ai_family, p->ai_socktype, p->ai_protocol);
      if (s == INVALID_SOCKET) continue;
      if (::connect(s, p->ai_addr, static_cast<int>(p->ai_addrlen)) == 0) {
        break;
      }
      ::closesocket(s);
      s = INVALID_SOCKET;
    }
    freeaddrinfo(res);
    if (s == INVALID_SOCKET) return false;

    sock_ = s;
    cb_ = cb;
    user_ = user;
    stop_.store(false);

    std::string hello = "{\"cmd\":\"hello\",\"token\":" + json_lite::escapeString(token) + "}";
    sendLine(hello);

    readerThread_ = std::thread([this]() { readLoop(); });
    return true;
  }

  void sendLine(const std::string& jsonLine) {
    std::lock_guard<std::mutex> lk(writeMu_);
    if (sock_ == INVALID_SOCKET) return;
    std::string msg = jsonLine + "\n";
    size_t off = 0;
    while (off < msg.size()) {
      int n = ::send(sock_, msg.data() + off, static_cast<int>(msg.size() - off), 0);
      if (n <= 0) break;
      off += static_cast<size_t>(n);
    }
  }

  void sendSwitchRoute(const std::string& kind, const std::string& addr) {
    sendLine("{\"cmd\":\"switch_route\",\"kind\":" + json_lite::escapeString(kind) +
             ",\"addr\":" + json_lite::escapeString(addr) + "}");
  }

  void sendSaveDisplay(
      int width,
      int height,
      int scalePercent,
      bool fullscreen,
      bool interceptSystemKeys,
      bool muteWhenUnfocused = false,
      int audioVolume = 100,
      const std::string& microphoneCodec = "pcm",
      bool showMicFloatingButton = false) {
    std::string line = "{\"cmd\":\"save_display\"";
    line += ",\"width\":" + std::to_string(width);
    line += ",\"height\":" + std::to_string(height);
    line += ",\"scalePercent\":" + std::to_string(scalePercent);
    line += ",\"fullscreen\":" + std::string(fullscreen ? "true" : "false");
    line += ",\"interceptSystemKeys\":" + std::string(interceptSystemKeys ? "true" : "false");
    line += ",\"audioVolume\":" + std::to_string(clampViewerAudioVolume(audioVolume));
    line += ",\"microphoneCodec\":" + json_lite::escapeString(normalizeViewerMicrophoneCodec(microphoneCodec));
    line += ",\"showMicFloatingButton\":" + std::string(showMicFloatingButton ? "true" : "false");
    line += ",\"muteWhenUnfocused\":" + std::string(muteWhenUnfocused ? "true" : "false");
    line += "}";
    sendLine(line);
  }

  void sendSaveStreamDisplay(const ViewerConfig& cfg, bool fullscreen) {
    const std::string androidMode = cfg.isAndroidHost() ? cfg.androidResolutionMode : "";
    const std::string linuxScaleMode = cfg.isLinuxHost() ? cfg.linuxScaleMode : "";
    const bool keepUnlocked = cfg.isAndroidHost() && cfg.androidKeepUnlocked;
    const bool dimScreen = cfg.isAndroidHost() && cfg.androidDimScreen;
    const bool bottomNav = cfg.isAndroidHost() && cfg.androidBottomNav;
    std::string line = "{\"cmd\":\"save_display\"";
    line += ",\"width\":" + std::to_string(cfg.width);
    line += ",\"height\":" + std::to_string(cfg.height);
    line += ",\"hostScreenWidth\":" + std::to_string(cfg.hostScreenWidth);
    line += ",\"hostScreenHeight\":" + std::to_string(cfg.hostScreenHeight);
    line += ",\"androidResolutionMode\":" + json_lite::escapeString(androidMode);
    line += ",\"linuxScaleMode\":" + json_lite::escapeString(linuxScaleMode);
    line += ",\"scalePercent\":" + std::to_string(cfg.scalePercent);
    line += ",\"fullscreen\":" + std::string(fullscreen ? "true" : "false");
    line += ",\"interceptSystemKeys\":" + std::string(cfg.interceptSystemKeys ? "true" : "false");
    line += ",\"streamFps\":" + std::to_string(cfg.streamFps);
    line += ",\"targetBitrateMbps\":" + std::to_string(cfg.targetBitrateMbps);
    line += ",\"preferHevc\":" + std::string(cfg.preferHevc ? "true" : "false");
    if (!cfg.isAndroidHost() && !cfg.isMacHost()) {
      line += ",\"videoEncoder\":" + json_lite::escapeString(normalizeViewerVideoEncoder(cfg.videoEncoder));
      if (cfg.hostVideoEncoders.detected) {
        line += ",\"hostVideoEncoders\":" + serializeVideoEncoderCapabilitiesJson(cfg.hostVideoEncoders);
      }
    }
    line += ",\"useVirtualDisplay\":" + std::string(cfg.useVirtualDisplay ? "true" : "false");
    line += ",\"privacyScreen\":" + std::string(cfg.privacyScreen ? "true" : "false");
    line += ",\"redirectAudio\":" + std::string(cfg.redirectAudio ? "true" : "false");
    line += ",\"audioVolume\":" + std::to_string(clampViewerAudioVolume(cfg.audioVolume));
    line += ",\"microphoneCodec\":" + json_lite::escapeString(normalizeViewerMicrophoneCodec(cfg.microphoneCodec));
    line += ",\"showMicFloatingButton\":" + std::string(cfg.showMicFloatingButton ? "true" : "false");
    line += ",\"muteWhenUnfocused\":" + std::string(cfg.muteWhenUnfocused ? "true" : "false");
    line += ",\"redirectClipboard\":" + std::string(cfg.redirectClipboard ? "true" : "false");
    line += ",\"lockOnDisconnect\":" + std::string(cfg.lockOnDisconnect ? "true" : "false");
    line += ",\"blockHostInput\":" + std::string(cfg.blockHostInput ? "true" : "false");
    line += ",\"androidKeepUnlocked\":" + std::string(keepUnlocked ? "true" : "false");
    line += ",\"androidDimScreen\":" + std::string(dimScreen ? "true" : "false");
    line += ",\"androidBottomNav\":" + std::string(bottomNav ? "true" : "false");
    if (!cfg.isAndroidHost()) {
      line += ",\"selectedDisplayId\":" + json_lite::escapeString(cfg.selectedDisplayId);
      line += ",\"displayOverrides\":" + serializeDisplayOverridesJson(cfg.displayOverrides);
    }
    line += "}";
    sendLine(line);
  }

  void sendDisconnect() {
    sendLine("{\"cmd\":\"disconnect\"}");
  }

  void sendSetRequireAuth(bool enabled) {
    sendLine(std::string("{\"cmd\":\"set_require_auth\",\"requireAuthBeforeConnect\":") +
             (enabled ? "true" : "false") + "}");
  }

  void sendRetryReconnect() {
    sendLine("{\"cmd\":\"retry_reconnect\"}");
  }

  void sendReconnectSession() {
    sendLine("{\"cmd\":\"reconnect_session\"}");
  }

  struct NetworkConfigUpdate {
    bool hasSessionProtocol = false;
    std::string sessionProtocol;
    bool hasTransportMode = false;
    std::string transportMode;
    bool hasAutoSwitchRelay = false;
    bool autoSwitchRelay = true;
    bool hasAggressivePunch = false;
    bool aggressivePunch = true;
    bool hasIdlePrewarmMode = false;
    std::string idlePrewarmMode;
    bool hasPunchStrength = false;
    std::string punchStrength;
    bool hasRelayPoolIds = false;
    std::vector<std::string> relayPoolIds;
    bool hasTunnelRoom = false;
    std::string tunnelRoom;
    bool hasHost = false;
    std::string host;
    int port = 0;
    bool hasUsername = false;
    std::string username;
    bool hasDomain = false;
    std::string domain;
    bool hasPassword = false;
    std::string password;
    bool reconnectNow = false;
  };

  static std::string buildApplyNetworkConfigJson(const NetworkConfigUpdate& u) {
    std::string out = "{\"cmd\":\"apply_network_config\",\"reconnectNow\":";
    out += (u.reconnectNow ? "true" : "false");
    if (u.hasSessionProtocol) out += ",\"sessionProtocol\":" + json_lite::escapeString(u.sessionProtocol);
    if (u.hasTransportMode) out += ",\"transportMode\":" + json_lite::escapeString(u.transportMode);
    if (u.hasAutoSwitchRelay) out += std::string(",\"autoSwitchRelay\":") + (u.autoSwitchRelay ? "true" : "false");
    if (u.hasAggressivePunch) out += std::string(",\"aggressivePunch\":") + (u.aggressivePunch ? "true" : "false");
    if (u.hasIdlePrewarmMode && !u.idlePrewarmMode.empty()) out += ",\"idlePrewarmMode\":" + json_lite::escapeString(u.idlePrewarmMode);
    if (u.hasPunchStrength && !u.punchStrength.empty()) out += ",\"punchStrength\":" + json_lite::escapeString(u.punchStrength);
    if (u.hasRelayPoolIds) {
      out += ",\"relayPoolIds\":[";
      for (size_t i = 0; i < u.relayPoolIds.size(); ++i) {
        if (i > 0) out.push_back(',');
        out += json_lite::escapeString(u.relayPoolIds[i]);
      }
      out.push_back(']');
    }
    if (u.hasTunnelRoom) out += ",\"tunnelRoom\":" + json_lite::escapeString(u.tunnelRoom);
    if (u.hasHost) out += ",\"host\":" + json_lite::escapeString(u.host);
    if (u.port > 0) {
      char pbuf[32];
      std::snprintf(pbuf, sizeof(pbuf), ",\"port\":%d", u.port);
      out += pbuf;
    }
    if (u.hasUsername) out += ",\"username\":" + json_lite::escapeString(u.username);
    if (u.hasDomain) out += ",\"domain\":" + json_lite::escapeString(u.domain);
    if (u.hasPassword) out += ",\"password\":" + json_lite::escapeString(u.password);
    out.push_back('}');
    return out;
  }

  void sendApplyNetworkConfig(const NetworkConfigUpdate& u) {
    sendLine(buildApplyNetworkConfigJson(u));
  }

  void sendSetPortForwards(const std::vector<PortForwardRule>& rules) {
    sendLine("{\"cmd\":\"set_port_forwards\",\"portForwards\":" + serializePortForwardRulesJson(rules) + "}");
  }

  static std::string buildOpenFileTransferJson() {
    return "{\"cmd\":\"open_file_transfer\"}";
  }

  static std::string buildUploadDroppedFilesJson(const std::vector<std::string>& paths) {
    std::string out = "{\"cmd\":\"upload_dropped_files\",\"paths\":[";
    for (size_t i = 0; i < paths.size(); ++i) {
      if (i > 0) out.push_back(',');
      out += json_lite::escapeString(paths[i]);
    }
    out += "]}";
    return out;
  }

  void sendOpenFileTransfer() {
    sendLine(buildOpenFileTransferJson());
  }

  void sendUploadDroppedFiles(const std::vector<std::string>& paths) {
    if (paths.empty()) return;
    sendLine(buildUploadDroppedFilesJson(paths));
  }

  void close() {
    stop_.store(true);
    {
      std::lock_guard<std::mutex> lk(writeMu_);
      if (sock_ != INVALID_SOCKET) {
        ::shutdown(sock_, SD_BOTH);
        ::closesocket(sock_);
        sock_ = INVALID_SOCKET;
      }
    }
    if (readerThread_.joinable()) {
      readerThread_.join();
    }
    if (wsaInitialized_) {
      WSACleanup();
      wsaInitialized_ = false;
    }
  }

 private:
  void readLoop() {
    std::string accum;
    char buf[4096];
    while (!stop_.load()) {
      int n = ::recv(sock_, buf, sizeof(buf), 0);
      if (n <= 0) break;
      accum.append(buf, static_cast<size_t>(n));
      size_t nl;
      while ((nl = accum.find('\n')) != std::string::npos) {
        std::string line = accum.substr(0, nl);
        accum.erase(0, nl + 1);
        if (!line.empty() && line.back() == '\r') line.pop_back();
        if (line.empty()) continue;
        ControlMessage msg;
        if (parseControlMessageJson(line, msg) && cb_) {
          cb_(msg, user_);
        }
      }
    }
  }

  SOCKET sock_ = INVALID_SOCKET;
  std::mutex writeMu_;
  std::thread readerThread_;
  std::atomic<bool> stop_{false};
  bool wsaInitialized_ = false;
  MsgCallback cb_ = nullptr;
  void* user_ = nullptr;
};

}  // namespace ldq_viewer
