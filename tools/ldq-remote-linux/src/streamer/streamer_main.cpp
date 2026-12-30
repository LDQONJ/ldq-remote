#include "audio_capture.hpp"
#include "caret_probe.hpp"
#include "clipboard_sync.hpp"
#include "display_backend.hpp"
#include "key_repeat_guard.hpp"
#include "microphone_sink.hpp"
#include "protocol.hpp"
#include "vdd_keeper_protocol.hpp"
#include "video_encoder.hpp"
#include "x11_backend.hpp"
#ifdef LDQ_ENABLE_WAYLAND_MUTTER
#include "wayland_keeper_backend.hpp"
#include "wayland_mutter_backend.hpp"
#endif
#ifdef LDQ_ENABLE_WAYLAND_PORTAL
#include "wayland_portal_backend.hpp"
#endif

#include <algorithm>
#include <atomic>
#include <cctype>
#include <chrono>
#include <cmath>
#include <condition_variable>
#include <csignal>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <deque>
#include <memory>
#include <mutex>
#include <sstream>
#include <string>
#include <thread>
#include <unordered_map>
#include <unordered_set>
#include <vector>

namespace {

using namespace ldq;
using namespace ldq::linux_streamer;

std::atomic<bool> g_shutdown{false};
std::atomic<int> g_listen_fd{-1};
int g_vdd_ctl_fd = -1;

void on_signal(int) {
  g_shutdown.store(true);
}

bool is_hex_token_valid(const std::string& token) {
  if (token.size() < 32 || token.size() > 128 || (token.size() % 2) != 0) {
    return false;
  }
  for (unsigned char ch : token) {
    if (!std::isxdigit(ch)) return false;
  }
  return true;
}

// Read "AUTH <token>\n" directly via POSIX read() without C stdio buffering so
// --watch-stdin can safely monitor raw fd EOF afterwards.
bool read_auth_token_from_stdin(std::string& out_token) {
  out_token.clear();
  std::string line;
  line.reserve(140);
  char ch = 0;
  while (line.size() < 256) {
    ssize_t n = ::read(STDIN_FILENO, &ch, 1);
    if (n < 0) {
      if (errno == EINTR) continue;
      return false;
    }
    if (n == 0) {
      break;
    }
    if (ch == '\n') break;
    if (ch != '\r') line.push_back(ch);
  }
  constexpr const char kPrefix[] = "AUTH ";
  constexpr size_t kPrefixLen = sizeof(kPrefix) - 1;
  if (line.size() <= kPrefixLen || line.compare(0, kPrefixLen, kPrefix) != 0) {
    return false;
  }
  std::string tok = line.substr(kPrefixLen);
  if (!is_hex_token_valid(tok)) {
    return false;
  }
  out_token = std::move(tok);
  return true;
}

std::string json_escape(const std::string& s) {
  std::string out;
  out.reserve(s.size() + 8);
  for (char c : s) {
    switch (c) {
      case '"': out += "\\\""; break;
      case '\\': out += "\\\\"; break;
      case '\n': out += "\\n"; break;
      case '\r': out += "\\r"; break;
      case '\t': out += "\\t"; break;
      default: out.push_back(c); break;
    }
  }
  return out;
}

bool parse_json_string(const std::string& js, const char* key, std::string& out) {
  std::string pat = std::string("\"") + key + "\"";
  auto kpos = js.find(pat);
  if (kpos == std::string::npos) return false;
  auto colon = js.find(':', kpos + pat.size());
  if (colon == std::string::npos) return false;
  auto q1 = js.find('"', colon + 1);
  if (q1 == std::string::npos) return false;
  auto q2 = js.find('"', q1 + 1);
  if (q2 == std::string::npos) return false;
  out = js.substr(q1 + 1, q2 - q1 - 1);
  return true;
}

bool parse_json_int(const std::string& js, const char* key, int& out) {
  std::string pat = std::string("\"") + key + "\"";
  auto kpos = js.find(pat);
  if (kpos == std::string::npos) return false;
  auto colon = js.find(':', kpos + pat.size());
  if (colon == std::string::npos) return false;
  size_t i = colon + 1;
  while (i < js.size() && std::isspace(static_cast<unsigned char>(js[i]))) ++i;
  if (i >= js.size() || (!std::isdigit(static_cast<unsigned char>(js[i])) && js[i] != '-')) return false;
  out = std::atoi(js.c_str() + i);
  return true;
}

bool parse_listen_addr(const std::string& addr, std::string& host, uint16_t& port) {
  if (addr.empty()) return false;
  auto colon = addr.rfind(':');
  if (colon == std::string::npos || colon + 1 >= addr.size()) return false;
  host = addr.substr(0, colon);
  if (!host.empty() && host.front() == '[' && host.back() == ']') {
    host = host.substr(1, host.size() - 2);
  }
  int p = std::atoi(addr.substr(colon + 1).c_str());
  if (p <= 0 || p > 65535) return false;
  port = static_cast<uint16_t>(p);
  return true;
}

int create_tcp_listener(const std::string& addr) {
  std::string host;
  uint16_t port = 0;
  if (!parse_listen_addr(addr, host, port)) {
    return -1;
  }
  int fd = ::socket(AF_INET, SOCK_STREAM, 0);
  if (fd < 0) return -1;

  int one = 1;
  ::setsockopt(fd, SOL_SOCKET, SO_REUSEADDR, &one, sizeof(one));

  struct sockaddr_in sa{};
  sa.sin_family = AF_INET;
  sa.sin_port = htons(port);
  if (host.empty() || host == "0.0.0.0") {
    sa.sin_addr.s_addr = htonl(INADDR_ANY);
  } else if (::inet_pton(AF_INET, host.c_str(), &sa.sin_addr) != 1) {
    ::close(fd);
    return -1;
  }

  if (::bind(fd, reinterpret_cast<struct sockaddr*>(&sa), sizeof(sa)) != 0) {
    ::close(fd);
    return -1;
  }
  if (::listen(fd, 4) != 0) {
    ::close(fd);
    return -1;
  }
  return fd;
}

struct SessionConfig {
  uint32_t req_w = 0;
  uint32_t req_h = 0;
  uint32_t fps = 60;
  uint32_t bitrate_bps = 12000000;
  uint32_t congestion_cap_bps = 0;
  uint32_t stream_scale_percent = 0;
  uint8_t linux_scale_mode = LINUX_SCALE_MODE_WIRE_NONE;
  bool prefer_hevc = false;
  bool use_vdd = false;
  bool privacy_screen = false;
  bool enable_cursor_cache = false;
  bool redirect_audio = false;
  bool lock_on_disconnect = false;
  bool has_display_select = false;
  std::string selected_display_id;
  uint32_t display_override_w = 0;
  uint32_t display_override_h = 0;
  uint32_t display_override_scale = 0;
  std::string encoder_pref;

  uint32_t effective_bitrate_bps() const {
    return (congestion_cap_bps > 0) ? std::min(bitrate_bps, congestion_cap_bps) : bitrate_bps;
  }

  bool apply_video_config(const uint8_t* body, size_t len, bool& bitrate_dirty, bool& audio_dirty) {
    bitrate_dirty = false;
    audio_dirty = false;
    if (len < 7) return false;
    uint32_t raw_w = read_u16be(body + 0);
    uint32_t raw_h = read_u16be(body + 2);
    uint32_t raw_fps = body[4];
    uint32_t raw_mbps = body[5];
    uint8_t flags = body[6];

    uint32_t next_w = raw_w > 0 ? std::clamp<uint32_t>(raw_w, 320, 4096) & ~1U : 0;
    uint32_t next_h = raw_h > 0 ? std::clamp<uint32_t>(raw_h, 240, 4096) & ~1U : 0;
    uint32_t next_fps = raw_fps > 0 ? std::clamp<uint32_t>(raw_fps, 15, 120) : fps;
    uint32_t next_bps = raw_mbps > 0 ? std::clamp<uint32_t>(raw_mbps, 1, 200) * 1000000U : bitrate_bps;
    uint32_t next_scale = stream_scale_percent;
    if (len >= 9) {
      uint32_t raw_scale = read_u16be(body + 7);
      next_scale = (raw_scale == 0) ? 0 : std::clamp<uint32_t>(raw_scale, 100, 300);
    }
    uint8_t next_linux_scale_mode = linux_scale_mode;
    if (len >= 10 && (flags & CFG_FLAG_EXTEND_DISPLAY) == 0) {
      if (body[9] == LINUX_SCALE_MODE_WIRE_PROPORTIONAL || body[9] == LINUX_SCALE_MODE_WIRE_FRACTIONAL) {
        next_linux_scale_mode = body[9];
      }
    }
    bool next_hevc = (flags & CFG_FLAG_HEVC) != 0;
    bool next_vdd = (flags & CFG_FLAG_VIRTUAL_DISPLAY) != 0;
    bool next_priv = next_vdd && ((flags & CFG_FLAG_PRIVACY_SCREEN) != 0);
    bool next_audio = (flags & CFG_FLAG_AUDIO_REDIRECT) != 0;

    bool reinit = (next_w != req_w || next_h != req_h || next_fps != fps ||
                   next_hevc != prefer_hevc || next_vdd != use_vdd ||
                   next_priv != privacy_screen ||
                   next_scale != stream_scale_percent ||
                   next_linux_scale_mode != linux_scale_mode);
    if (next_bps != bitrate_bps) {
      bitrate_dirty = true;
    }
    if (next_audio != redirect_audio) {
      audio_dirty = true;
    }
    if (next_priv) {
      if (has_display_select && !selected_display_id.empty() && selected_display_id != "vdd") {
        selected_display_id = "vdd";
        reinit = true;
      }
    } else if (use_vdd && !next_vdd && selected_display_id == "vdd") {
      selected_display_id.clear();
      display_override_w = 0;
      display_override_h = 0;
      display_override_scale = 0;
      reinit = true;
    }
    if (next_vdd && !use_vdd) {
      display_override_w = 0;
      display_override_h = 0;
    }
    if (next_scale != stream_scale_percent) {
      display_override_scale = 0;
    }
    req_w = next_w;
    req_h = next_h;
    fps = next_fps;
    bitrate_bps = next_bps;
    congestion_cap_bps = 0;
    stream_scale_percent = next_scale;
    linux_scale_mode = next_linux_scale_mode;
    prefer_hevc = next_hevc;
    use_vdd = next_vdd;
    privacy_screen = next_priv;
    enable_cursor_cache = (flags & CFG_FLAG_CURSOR_CACHE) != 0;
    redirect_audio = next_audio;
    lock_on_disconnect = (flags & CFG_FLAG_LOCK_ON_DISCONNECT) != 0;
    return reinit;
  }

  bool apply_select_display(const uint8_t* body, size_t len) {
    if (!body || len == 0 || len > 8192) return false;
    std::string js(reinterpret_cast<const char*>(body), len);
    std::string id;
    if (!parse_json_string(js, "displayId", id) && !parse_json_string(js, "id", id)) {
      return false;
    }
    int w = 0, h = 0, sc = 0;
    parse_json_int(js, "width", w);
    parse_json_int(js, "height", h);
    parse_json_int(js, "scalePercent", sc);
    uint32_t nw = (w > 0 && h > 0 && w <= 7680 && h <= 4320) ? (static_cast<uint32_t>(w) & ~1U) : 0;
    uint32_t nh = (w > 0 && h > 0 && w <= 7680 && h <= 4320) ? (static_cast<uint32_t>(h) & ~1U) : 0;
    uint32_t nsc = sc > 0 ? static_cast<uint32_t>(std::clamp(sc, 100, 300)) : 0;

    bool changed = !has_display_select || selected_display_id != id ||
                   display_override_w != nw || display_override_h != nh ||
                   display_override_scale != nsc;
    if (nsc == 0 && (nsc != display_override_scale || (!id.empty() && id != "vdd"))) {
      stream_scale_percent = 0;
    }
    has_display_select = true;
    selected_display_id = id;
    display_override_w = nw;
    display_override_h = nh;
    display_override_scale = nsc;
    return changed;
  }

  bool apply_set_encoder(const uint8_t* body, size_t len) {
    if (!body || len == 0 || len > 4096) return false;
    std::string js(reinterpret_cast<const char*>(body), len);
    std::string raw_enc;
    if (!parse_json_string(js, "encoder", raw_enc)) return false;
    std::string norm = normalize_encoder_preference(raw_enc);
    if (norm == encoder_pref) return false;
    encoder_pref = std::move(norm);
    return true;
  }
};

struct CursorCacheFifo {
  // Windows viewer (direct_stream_host.cpp) stores at most 32 shapes in FIFO order
  // (SHAPE_REF cache hits do not promote entries in cursorLru_). Keep a strictly smaller
  // 24-entry FIFO here with identical non-promoting hit semantics so the streamer never
  // sends SHAPE_REF for a hash the viewer has already evicted.
  static constexpr size_t kCapacity = 24;
  std::deque<uint32_t> order;
  std::unordered_set<uint32_t> hashes;

  void clear() {
    order.clear();
    hashes.clear();
  }

  bool contains(uint32_t h) const {
    return hashes.find(h) != hashes.end();
  }

  void insert(uint32_t h) {
    if (hashes.find(h) != hashes.end()) return;
    while (order.size() >= kCapacity) {
      hashes.erase(order.back());
      order.pop_back();
    }
    order.push_front(h);
    hashes.insert(h);
  }
};

struct SessionShared {
  int sock = -1;
  std::mutex send_mu;
  std::mutex cfg_mu;
  SessionConfig cfg;

  std::atomic<bool> stop{false};
  std::atomic<bool> force_idr{true};
  std::atomic<bool> idr_requested{false};
  std::atomic<bool> config_dirty{false};
  std::atomic<bool> bitrate_dirty{false};
  std::atomic<bool> user_bitrate_dirty{false};
  std::atomic<bool> audio_dirty{false};
  std::atomic<bool> audio_restart{false};
  std::atomic<int> pace_delay_ms{0};
  std::atomic<bool> policy_dirty{false};
  std::atomic<bool> explicit_extend_disconnect{false};
  std::atomic<bool> lock_on_exit{false};
  std::atomic<bool> virtual_mode_active{false};
  std::atomic<uint32_t> stream_w{0};
  std::atomic<uint32_t> stream_h{0};

  uint16_t last_cursor_ref_px = 0;
  uint16_t last_host_scale_pct = 0;
  std::string last_display_list_json;
  std::string last_encoder_list_json;
  CursorCacheFifo cursor_cache;
  uint8_t next_cursor_seq = 0;

  std::mutex caret_mu;
  std::condition_variable caret_cv;
  bool caret_wake = false;
  bool ime_toggle_pending = false;
  uint8_t ime_toggle_target = IME_MODE_UNKNOWN;
  DesktopRect caret_rect{};
  KeyRepeatGuard key_guard;

  void wake_caret() {
    {
      std::lock_guard<std::mutex> lk(caret_mu);
      caret_wake = true;
    }
    caret_cv.notify_one();
  }
};

void compute_stream_dimensions(
    uint32_t cap_w, uint32_t cap_h, uint32_t req_w, uint32_t req_h, uint32_t& out_w, uint32_t& out_h) {
  if (cap_w == 0 || cap_h == 0) {
    out_w = 1280;
    out_h = 720;
    return;
  }
  if (req_w > 0 && req_h > 0 && cap_w >= req_w && cap_h >= req_h) {
    const double cap_ratio = static_cast<double>(cap_w) / static_cast<double>(cap_h);
    const double req_ratio = static_cast<double>(req_w) / static_cast<double>(req_h);
    // Avoid 2px rounding drift when downscaling a Retina-supersampled virtual display
    // whose aspect ratio matches the client viewport within 0.5%.
    if (std::fabs(cap_ratio - req_ratio) / req_ratio <= 0.005) {
      out_w = std::max<uint32_t>(320, req_w & ~1U);
      out_h = std::max<uint32_t>(240, req_h & ~1U);
      return;
    }
  }
  double scale = 1.0;
  if (req_w > 0 && req_h > 0) {
    scale = std::min(1.0,
                     std::min(static_cast<double>(req_w) / static_cast<double>(cap_w),
                              static_cast<double>(req_h) / static_cast<double>(cap_h)));
  }
  const uint32_t w = static_cast<uint32_t>(std::lround(static_cast<double>(cap_w) * scale));
  const uint32_t h = static_cast<uint32_t>(std::lround(static_cast<double>(cap_h) * scale));
  out_w = std::max<uint32_t>(320, w & ~1U);
  out_h = std::max<uint32_t>(240, h & ~1U);
}

bool send_caret_pos(SessionShared& s, const CaretFocusSample& c) {
  uint8_t payload[7]{};
  payload[0] = c.valid ? CARET_FLAG_VALID : 0;
  write_u16be(payload + 1, c.x);
  write_u16be(payload + 3, c.y);
  write_u16be(payload + 5, c.height);
  std::lock_guard<std::mutex> lk(s.send_mu);
  if (s.stop.load() || g_shutdown.load() || s.sock < 0) {
    return false;
  }
  return send_packet(s.sock, MSG_CARET_POS, payload, sizeof(payload));
}

bool send_ime_state(SessionShared& s, const HostImeStateSample& ime) {
  uint8_t payload[2]{};
  payload[0] = ime.mode;
  payload[1] = static_cast<uint8_t>(
      (ime.caps_lock ? IME_FLAG_CAPS_LOCK : 0) |
      (ime.conversion_open ? IME_FLAG_CONVERSION_OPEN : 0));
  std::lock_guard<std::mutex> lk(s.send_mu);
  if (s.stop.load() || g_shutdown.load() || s.sock < 0) {
    return false;
  }
  return send_packet(s.sock, MSG_IME_STATE, payload, sizeof(payload));
}

void caret_probe_loop(SessionShared& s) {
  LinuxCaretProbeSession probe_session;
  CaretValidityDebouncer debouncer(450);
  HostImeStateSample last_ime{};
  bool has_sent_ime = false;

  while (!s.stop.load() && !g_shutdown.load()) {
    bool woken = false;
    bool do_ime_toggle = false;
    uint8_t ime_toggle_target = IME_MODE_UNKNOWN;
    {
      std::unique_lock<std::mutex> lk(s.caret_mu);
      s.caret_cv.wait_for(lk, std::chrono::milliseconds(160), [&]() {
        return s.caret_wake || s.ime_toggle_pending || s.stop.load() || g_shutdown.load();
      });
      woken = s.caret_wake;
      s.caret_wake = false;
      if (s.ime_toggle_pending) {
        do_ime_toggle = true;
        ime_toggle_target = s.ime_toggle_target;
        s.ime_toggle_pending = false;
      }
    }
    if (s.stop.load() || g_shutdown.load()) break;
    if (do_ime_toggle) {
      (void)probe_session.toggle_ime_mode(ime_toggle_target);
      woken = false;
    } else if (woken) {
      // Brief settle lets target app finish scrolling/re-positioning caret after Key/Enter/Click.
      std::this_thread::sleep_for(std::chrono::milliseconds(20));
      if (s.stop.load() || g_shutdown.load()) break;
    }

    DesktopRect rect{};
    {
      std::lock_guard<std::mutex> lk(s.caret_mu);
      rect = s.caret_rect;
    }
    const uint32_t sw = s.stream_w.load();
    const uint32_t sh = s.stream_h.load();
    if (rect.width > 0 && rect.height > 0 && sw > 0 && sh > 0) {
      CaretFocusSample cur = probe_session.probe(rect, sw, sh);
      const int64_t now_ms = std::chrono::duration_cast<std::chrono::milliseconds>(
                                 std::chrono::steady_clock::now().time_since_epoch())
                                 .count();
      CaretFocusSample emit{};
      if (debouncer.filter(cur, now_ms, emit)) {
        if (send_caret_pos(s, emit)) {
          std::printf("[caret] valid=%d src=%s x=%u y=%u h=%u rw=%u stream=%ux%u\n",
                      emit.valid ? 1 : 0,
                      emit.source ? emit.source : "none",
                      emit.x,
                      emit.y,
                      emit.height,
                      emit.raw_width,
                      sw,
                      sh);
          std::fflush(stdout);
        }
      }
    }

    HostImeStateSample cur_ime = probe_session.probe_ime_state();
    if (!has_sent_ime || cur_ime != last_ime) {
      if (send_ime_state(s, cur_ime)) {
        last_ime = cur_ime;
        has_sent_ime = true;
      }
    }
  }
}

bool send_video_info(
    SessionShared& s,
    const DisplayDescriptor& d,
    const VideoEncoder& enc,
    const CursorMetrics& cm,
    bool virtual_active) {
  uint8_t payload[14]{};
  write_u16be(payload + 0, static_cast<uint16_t>(std::min<uint32_t>(65535, d.width)));
  write_u16be(payload + 2, static_cast<uint16_t>(std::min<uint32_t>(65535, d.height)));
  write_u16be(payload + 4, static_cast<uint16_t>(std::min<uint32_t>(65535, enc.width())));
  write_u16be(payload + 6, static_cast<uint16_t>(std::min<uint32_t>(65535, enc.height())));
  payload[8] = static_cast<uint8_t>(std::min<uint32_t>(120, enc.fps()));
  uint8_t flags = enc.is_hevc() ? VIDEO_INFO_FLAG_HEVC : 0;
  if (!virtual_active) {
    flags |= VIDEO_INFO_FLAG_DISCRETE_RESOLUTION;
  }
  payload[9] = flags;
  write_u16be(payload + 10, cm.ref_height_px);
  write_u16be(payload + 12, cm.scale_percent);
  std::lock_guard<std::mutex> lk(s.send_mu);
  s.last_cursor_ref_px = cm.ref_height_px;
  s.last_host_scale_pct = cm.scale_percent;
  // Viewer resets latestCursorShapeSeq_ on MSG_VIDEO_INFO; clear our cache and restart seq
  // so the first cursor update after resize/reconfig sends a full reliable shape packet.
  s.cursor_cache.clear();
  s.next_cursor_seq = 0;
  return send_packet(s.sock, MSG_VIDEO_INFO, payload, sizeof(payload));
}

bool send_cursor_metrics_if_changed(SessionShared& s, const CursorMetrics& cm) {
  std::lock_guard<std::mutex> lk(s.send_mu);
  if (cm.ref_height_px == s.last_cursor_ref_px && cm.scale_percent == s.last_host_scale_pct) {
    return true;
  }
  s.last_cursor_ref_px = cm.ref_height_px;
  s.last_host_scale_pct = cm.scale_percent;
  uint8_t payload[4]{};
  write_u16be(payload + 0, cm.ref_height_px);
  write_u16be(payload + 2, cm.scale_percent);
  return send_packet(s.sock, MSG_CURSOR_METRICS, payload, sizeof(payload));
}

bool send_display_list(
    SessionShared& s,
    const std::string& active_id,
    const std::vector<DisplayDescriptor>& list,
    bool virtual_active,
    bool force) {
  std::ostringstream oss;
  oss << "{\"activeDisplayId\":\"" << json_escape(active_id) << "\",\"displays\":[";
  for (size_t i = 0; i < list.size(); ++i) {
    const auto& d = list[i];
    if (i > 0) oss << ',';
    const bool is_virt = virtual_active && d.id == active_id;
    oss << "{\"id\":\"" << json_escape(d.id)
        << "\",\"name\":\"" << json_escape(d.name)
        << "\",\"isVirtual\":" << (is_virt ? "true" : "false")
        << ",\"isPrimary\":" << (d.is_primary ? "true" : "false")
        << ",\"width\":" << d.width << ",\"height\":" << d.height
        << ",\"nativeWidth\":" << d.native_width << ",\"nativeHeight\":" << d.native_height
        << ",\"scalePercent\":" << d.scale_percent << ",\"nativeScalePercent\":" << d.native_scale_percent
        << ",\"refreshRate\":" << d.refresh_hz
        << ",\"modes\":[";
    for (size_t m = 0; m < d.modes.size(); ++m) {
      if (m > 0) oss << ',';
      oss << "{\"w\":" << d.modes[m].width << ",\"h\":" << d.modes[m].height << "}";
    }
    oss << "]}";
  }
  oss << "]}";
  std::string js = oss.str();

  std::lock_guard<std::mutex> lk(s.send_mu);
  if (!force && js == s.last_display_list_json) return true;
  s.last_display_list_json = js;
  return send_packet(s.sock, MSG_DISPLAY_LIST, reinterpret_cast<const uint8_t*>(js.data()), js.size());
}

bool send_encoder_list(
    SessionShared& s,
    const EncoderInventory& inv,
    const std::string& pref,
    const VideoEncoder& enc,
    bool force) {
  std::ostringstream oss;
  oss << "{\"preferredEncoder\":\"" << json_escape(normalize_encoder_preference(pref))
      << "\",\"activeEncoder\":\"" << json_escape(enc.active_encoder_id())
      << "\",\"activeEncoderName\":\"" << json_escape(enc.active_encoder_name())
      << "\",\"activeCodec\":\"" << (enc.is_hevc() ? "HEVC" : "H264")
      << "\",\"activeIsHardware\":" << (enc.is_hardware() ? "true" : "false")
      << ",\"cpuAvailable\":" << (inv.cpu_available ? "true" : "false")
      << ",\"hardwareEncoders\":[";
  for (size_t i = 0; i < inv.hardware_encoders.size(); ++i) {
    const auto& h = inv.hardware_encoders[i];
    if (i > 0) oss << ',';
    oss << "{\"id\":\"" << json_escape(h.id)
        << "\",\"vendor\":\"" << json_escape(h.vendor)
        << "\",\"adapterName\":\"" << json_escape(h.adapter_name)
        << "\",\"encoderName\":\"" << json_escape(h.encoder_name)
        << "\",\"supportsHevc\":" << (h.supports_hevc ? "true" : "false")
        << ",\"supportsH264\":" << (h.supports_h264 ? "true" : "false") << "}";
  }
  oss << "]}";
  std::string js = oss.str();

  std::lock_guard<std::mutex> lk(s.send_mu);
  if (!force && js == s.last_encoder_list_json) return true;
  s.last_encoder_list_json = js;
  return send_packet(s.sock, MSG_ENCODER_LIST, reinterpret_cast<const uint8_t*>(js.data()), js.size());
}

bool send_video_frame(SessionShared& s, const EncodedPacket& pkt, uint32_t seq) {
  if (pkt.data.empty()) return true;
  std::vector<uint8_t> payload(13 + pkt.data.size());
  payload[0] = static_cast<uint8_t>((pkt.is_idr ? VIDEO_FLAG_IDR : 0) |
                                    (pkt.is_hevc ? VIDEO_FLAG_HEVC : 0));
  write_u64be(payload.data() + 1, static_cast<uint64_t>(pkt.pts_us));
  write_u32be(payload.data() + 9, seq);
  std::memcpy(payload.data() + 13, pkt.data.data(), pkt.data.size());
  std::lock_guard<std::mutex> lk(s.send_mu);
  return send_packet(s.sock, MSG_VIDEO_FRAME, payload.data(), payload.size());
}

bool send_cursor_update(SessionShared& s, const CursorUpdate& c) {
  std::lock_guard<std::mutex> lk(s.send_mu);
  bool cache_enabled = false;
  {
    std::lock_guard<std::mutex> clk(s.cfg_mu);
    cache_enabled = s.cfg.enable_cursor_cache;
  }
  if (!cache_enabled) {
    s.cursor_cache.clear();
  }

  uint8_t base_flags = static_cast<uint8_t>(
      (c.visible ? CURSOR_FLAG_VISIBLE : 0) |
      (c.position_changed ? 0 : CURSOR_FLAG_NO_POS));

  bool has_shape = c.shape_changed && !c.rgba.empty();
  if (!has_shape) {
    uint8_t payload[13]{};
    payload[0] = base_flags;
    write_u16be(payload + 1, c.x);
    write_u16be(payload + 3, c.y);
    write_u16be(payload + 5, c.shape_w);
    write_u16be(payload + 7, c.shape_h);
    write_u16be(payload + 9, c.hot_x);
    write_u16be(payload + 11, c.hot_y);
    return send_packet(s.sock, MSG_CURSOR_STATE, payload, sizeof(payload));
  }

  if (cache_enabled && c.shape_hash != 0) {
    // shapeSeq MUST advance monotonically on BOTH cache miss and cache hit;
    // the viewer drops SHAPE_REF updates whose seq is <= latestCursorShapeSeq_.
    const uint8_t seq = s.next_cursor_seq++;
    if (s.cursor_cache.contains(c.shape_hash)) {
      uint8_t payload[18]{};
      payload[0] = static_cast<uint8_t>(base_flags | CURSOR_FLAG_SHAPE_REF);
      write_u16be(payload + 1, c.x);
      write_u16be(payload + 3, c.y);
      write_u16be(payload + 5, c.shape_w);
      write_u16be(payload + 7, c.shape_h);
      write_u16be(payload + 9, c.hot_x);
      write_u16be(payload + 11, c.hot_y);
      write_u32be(payload + 13, c.shape_hash);
      payload[17] = seq;
      return send_packet(s.sock, MSG_CURSOR_STATE, payload, sizeof(payload));
    }
    s.cursor_cache.insert(c.shape_hash);

    std::vector<uint8_t> payload(18 + c.rgba.size());
    payload[0] = static_cast<uint8_t>(base_flags | CURSOR_FLAG_HAS_SHAPE | CURSOR_FLAG_CACHE_STORE);
    write_u16be(payload.data() + 1, c.x);
    write_u16be(payload.data() + 3, c.y);
    write_u16be(payload.data() + 5, c.shape_w);
    write_u16be(payload.data() + 7, c.shape_h);
    write_u16be(payload.data() + 9, c.hot_x);
    write_u16be(payload.data() + 11, c.hot_y);
    write_u32be(payload.data() + 13, c.shape_hash);
    payload[17] = seq;
    std::memcpy(payload.data() + 18, c.rgba.data(), c.rgba.size());
    return send_packet(s.sock, MSG_CURSOR_STATE, payload.data(), payload.size());
  }

  std::vector<uint8_t> payload(13 + c.rgba.size());
  payload[0] = static_cast<uint8_t>(base_flags | CURSOR_FLAG_HAS_SHAPE);
  write_u16be(payload.data() + 1, c.x);
  write_u16be(payload.data() + 3, c.y);
  write_u16be(payload.data() + 5, c.shape_w);
  write_u16be(payload.data() + 7, c.shape_h);
  write_u16be(payload.data() + 9, c.hot_x);
  write_u16be(payload.data() + 11, c.hot_y);
  std::memcpy(payload.data() + 13, c.rgba.data(), c.rgba.size());
  return send_packet(s.sock, MSG_CURSOR_STATE, payload.data(), payload.size());
}

bool verify_client_auth(int fd, const std::string& expected_token) {
  if (expected_token.empty()) return true;
  auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(1500);
  while (!g_shutdown.load()) {
    auto now = std::chrono::steady_clock::now();
    if (now >= deadline) return false;
    int rem_ms = static_cast<int>(std::clamp<int64_t>(
        std::chrono::duration_cast<std::chrono::milliseconds>(deadline - now).count(), 1, 250));
    if (!wait_fd_readable(fd, rem_ms)) continue;
    uint8_t hdr[5]{};
    if (!recv_exact(fd, hdr, sizeof(hdr))) return false;
    uint32_t msg_len = read_u32be(hdr);
    uint8_t msg_type = hdr[4];
    if (msg_type != MSG_AUTH || msg_len < 33 || msg_len > 256) return false;
    std::string got(msg_len - 1, '\0');
    if (!recv_exact(fd, reinterpret_cast<uint8_t*>(got.data()), got.size())) return false;
    return constant_time_equals(got, expected_token);
  }
  return false;
}

bool is_pure_ascii_text(const std::string& s) {
  for (unsigned char c : s) {
    if (c == '\n' || c == '\r' || c == '\t' || (c >= 0x20 && c <= 0x7E)) {
      continue;
    }
    return false;
  }
  return true;
}

bool send_session_ended_fd(int sock, const char* reason, const char* by = "") {
  std::string js = std::string("{\"reason\":\"") + json_escape(reason ? reason : "") +
                   "\",\"by\":\"" + json_escape(by ? by : "") + "\"}";
  return send_packet(sock, MSG_SESSION_ENDED,
                     reinterpret_cast<const uint8_t*>(js.data()), js.size());
}

bool send_session_ended(SessionShared& s, const char* reason, const char* by = "") {
  std::lock_guard<std::mutex> lk(s.send_mu);
  return send_session_ended_fd(s.sock, reason, by);
}

std::unique_ptr<IDisplayBackend> create_display_backend(const std::string& pref, bool& out_locked) {
  out_locked = false;
  std::string norm = pref;
  std::transform(norm.begin(), norm.end(), norm.begin(),
                 [](unsigned char c) { return static_cast<char>(std::tolower(c)); });

  const char* sess_type = std::getenv("XDG_SESSION_TYPE");
  const char* wl_disp = std::getenv("WAYLAND_DISPLAY");
  const bool env_prefers_wayland =
      (sess_type && std::strcmp(sess_type, "wayland") == 0) || (wl_disp && wl_disp[0] != '\0');

#ifdef LDQ_ENABLE_WAYLAND_MUTTER
  if (norm == "wayland" || norm == "mutter" || norm == "auto") {
    // In auto mode, try Mutter Wayland first for zero-prompt virtual displays & fractional scaling on GNOME.
    if (norm == "wayland" || norm == "mutter" || env_prefers_wayland || std::getenv("DBUS_SESSION_BUS_ADDRESS") != nullptr) {
      // Prefer the detached ldq-vdd-keeper daemon (aligned with Windows) so Meta-0 and privacy
      // state survive streamer restarts, .deb upgrades, and brief network drops with zero flicker.
      auto keeper = std::make_unique<WaylandKeeperBackend>();
      if (keeper->open()) {
        return keeper;
      }
      if (keeper->was_open_failed_locked()) {
        out_locked = true;
        return nullptr;
      }
      auto wl = std::make_unique<WaylandMutterBackend>();
      if (wl->open()) {
        return wl;
      }
      if (wl->was_open_failed_locked()) {
        out_locked = true;
        return nullptr;
      }
      if (norm == "mutter") {
        std::fprintf(stderr, "[session] explicit Mutter Wayland backend requested but failed to open\n");
        std::fflush(stderr);
        return nullptr;
      }
    }
  }
#else
  if (norm == "mutter") {
    std::fprintf(stderr, "[session] binary built without LDQ_ENABLE_WAYLAND_MUTTER\n");
    std::fflush(stderr);
    return nullptr;
  }
#endif

#ifdef LDQ_ENABLE_WAYLAND_PORTAL
  if (norm == "wayland" || norm == "portal" || norm == "auto") {
    // Generic Wayland backend via XDG Desktop Portal (KDE Plasma, Hyprland, Sway/wlroots, COSMIC, etc.).
    if (norm == "wayland" || norm == "portal" || env_prefers_wayland) {
      auto portal = std::make_unique<WaylandPortalBackend>();
      if (portal->open()) {
        return portal;
      }
      if (norm == "wayland" || norm == "portal") {
        std::fprintf(stderr, "[session] explicit Wayland/Portal backend requested but failed to open\n");
        std::fflush(stderr);
        return nullptr;
      }
    }
  }
#else
  (void)env_prefers_wayland;
  if (norm == "wayland" || norm == "portal") {
    std::fprintf(stderr, "[session] binary built without LDQ_ENABLE_WAYLAND_PORTAL\n");
    std::fflush(stderr);
    return nullptr;
  }
#endif

  auto x11 = std::make_unique<X11Backend>();
  if (g_vdd_ctl_fd >= 0) {
    x11->set_vdd_ctl_fd(g_vdd_ctl_fd);
  }
  if (x11->open()) {
    return x11;
  }
  return nullptr;
}

void recv_loop(SessionShared& s, IDisplayBackend& backend, ClipboardSync& clipboard) {
  std::vector<uint8_t> body;
  MicrophoneSink mic_sink;
  auto send_mic_status = [&s](uint32_t request, uint8_t status) {
    uint8_t packet[5]{};
    write_u32be(packet, request);
    packet[4] = status;
    std::lock_guard<std::mutex> lk(s.send_mu);
    if (s.stop.load() || g_shutdown.load() || s.sock < 0) return;
    if (!send_packet(s.sock, MSG_MIC_STATUS, packet, sizeof(packet))) {
      s.stop.store(true);
    }
  };
  while (!s.stop.load() && !g_shutdown.load()) {
    if (!wait_fd_readable(s.sock, 100)) {
      const int64_t now_ms = std::chrono::duration_cast<std::chrono::milliseconds>(
                                 std::chrono::steady_clock::now().time_since_epoch())
                                 .count();
      mic_sink.expire(now_ms);
      continue;
    }
    uint8_t hdr[5]{};
    if (!recv_exact(s.sock, hdr, sizeof(hdr))) {
      s.stop.store(true);
      break;
    }
    uint32_t msg_len = read_u32be(hdr);
    uint8_t msg_type = hdr[4];
    if (msg_len == 0 || msg_len > kMaxPacketBytes) {
      s.stop.store(true);
      break;
    }
    body.resize(msg_len - 1);
    if (!body.empty() && !recv_exact(s.sock, body.data(), body.size())) {
      s.stop.store(true);
      break;
    }

    switch (msg_type) {
      case MSG_HELLO:
      case MSG_SET_VIDEO_CONFIG: {
        bool br_dirty = false;
        bool au_dirty = false;
        bool reinit = false;
        {
          std::lock_guard<std::mutex> lk(s.cfg_mu);
          const bool prev_lock = s.cfg.lock_on_disconnect;
          reinit = s.cfg.apply_video_config(body.data(), body.size(), br_dirty, au_dirty);
          if (s.cfg.lock_on_disconnect != prev_lock) {
            s.policy_dirty.store(true);
          }
        }
        if (reinit) {
          s.config_dirty.store(true);
          s.force_idr.store(true);
        } else if (br_dirty) {
          s.user_bitrate_dirty.store(true);
          s.bitrate_dirty.store(true);
        }
        if (au_dirty) {
          s.audio_dirty.store(true);
          s.audio_restart.store(true);
        }
        break;
      }

      case MSG_SELECT_DISPLAY: {
        std::lock_guard<std::mutex> lk(s.cfg_mu);
        if (s.cfg.apply_select_display(body.data(), body.size())) {
          s.config_dirty.store(true);
          s.force_idr.store(true);
        }
        break;
      }

      case MSG_SET_VIDEO_ENCODER: {
        std::lock_guard<std::mutex> lk(s.cfg_mu);
        if (s.cfg.apply_set_encoder(body.data(), body.size())) {
          s.config_dirty.store(true);
          s.force_idr.store(true);
        }
        break;
      }

      case MSG_REQUEST_IDR:
        s.idr_requested.store(true);
        break;

      case MSG_SET_BITRATE_CAP:
        if (body.size() >= 4) {
          uint32_t cap = std::clamp<uint32_t>(read_u32be(body.data()), 500000, 200000000);
          int pace = body.size() >= 6 ? std::clamp<int>(read_u16be(body.data() + 4), 0, 80) : 0;
          {
            std::lock_guard<std::mutex> lk(s.cfg_mu);
            if (s.cfg.congestion_cap_bps != cap) {
              s.cfg.congestion_cap_bps = cap;
              s.bitrate_dirty.store(true);
            }
          }
          s.pace_delay_ms.store(pace);
        }
        break;

      case MSG_KEY_EVENT:
        if (body.size() >= 3) {
          uint16_t sc = read_u16be(body.data());
          uint8_t kf = body[2];
          const int64_t now_ms = std::chrono::duration_cast<std::chrono::milliseconds>(
                                     std::chrono::steady_clock::now().time_since_epoch())
                                     .count();
          s.key_guard.handle_key(
              sc,
              (kf & KEY_FLAG_DOWN) != 0,
              (kf & KEY_FLAG_EXTENDED) != 0,
              (kf & KEY_FLAG_HAS_NUMLOCK) != 0,
              (kf & KEY_FLAG_NUMLOCK_ON) != 0,
              now_ms,
              backend.keyboard_repeat_delay_ms(),
              [&](uint16_t k_sc, bool k_down, bool k_ext, bool k_hnl, bool k_nl) {
                backend.inject_key_scancode(k_sc, k_down, k_ext, k_hnl, k_nl);
              });
          s.wake_caret();
        }
        break;

      case MSG_MOUSE_MOVE:
        if (body.size() >= 4) {
          backend.inject_mouse_move(read_u16be(body.data()), read_u16be(body.data() + 2),
                                    s.stream_w.load(), s.stream_h.load());
        }
        break;

      case MSG_MOUSE_BUTTON:
        if (body.size() >= 6) {
          backend.inject_mouse_button(body[0], body[1] != 0,
                                      read_u16be(body.data() + 2), read_u16be(body.data() + 4),
                                      s.stream_w.load(), s.stream_h.load());
          s.wake_caret();
        }
        break;

      case MSG_MOUSE_SCROLL:
        if (body.size() >= 4) {
          backend.inject_mouse_scroll(read_i16be(body.data()), read_i16be(body.data() + 2));
        }
        break;

      case MSG_SPECIAL_ACTION:
        if (!body.empty()) {
          uint8_t act = body[0];
          if (act == SPECIAL_DISCONNECT_LOCK) {
            s.lock_on_exit.store(true);
            s.stop.store(true);
          } else if (act == SPECIAL_EXTEND_DISCONNECT) {
            s.explicit_extend_disconnect.store(true);
            s.stop.store(true);
          } else {
            backend.inject_special_action(act);
          }
        }
        break;

      case MSG_CLIPBOARD_TEXT:
        if (!body.empty() && body.size() <= kMaxClipboardUtf8Bytes) {
          std::string txt(reinterpret_cast<const char*>(body.data()), body.size());
          if (backend.has_native_clipboard()) {
            backend.apply_remote_clipboard(txt);
          } else {
            clipboard.apply_remote_text(txt);
          }
        }
        break;

      case MSG_TEXT_INPUT:
        if (!body.empty() && body.size() <= kMaxTextInputUtf8Bytes) {
          std::string txt(reinterpret_cast<const char*>(body.data()), body.size());
          if (is_pure_ascii_text(txt)) {
            backend.inject_ascii_text(txt);
          } else if (!backend.inject_unicode_text(txt)) {
            if (backend.has_native_clipboard()) {
              backend.paste_unicode_via_native_clipboard(txt);
            } else {
              clipboard.paste_unicode_text(txt, [&backend]() { backend.inject_paste_shortcut(); });
            }
          }
          s.wake_caret();
        }
        break;

      case MSG_IME_TOGGLE:
        if (!body.empty()) {
          {
            std::lock_guard<std::mutex> lk(s.caret_mu);
            s.ime_toggle_target = body[0];
            s.ime_toggle_pending = true;
          }
          s.caret_cv.notify_one();
        }
        break;

      case MSG_MIC_CONTROL:
      case MSG_MIC_FRAME:
        mic_sink.receive(msg_type, body, send_mic_status);
        break;

      default:
        break;
    }
  }
}

void handle_session(int client_fd, const std::string& auth_token, const std::string& backend_pref) {
  int one = 1;
  ::setsockopt(client_fd, IPPROTO_TCP, TCP_NODELAY, &one, sizeof(one));

  if (!verify_client_auth(client_fd, auth_token)) {
    std::fprintf(stderr, "[auth] rejected unauthenticated local client\n");
    std::fflush(stderr);
    return;
  }
  std::printf("[main] client connected\n");
  std::fflush(stdout);

  bool open_locked = false;
  auto backend = create_display_backend(backend_pref, open_locked);
  if (!backend) {
    if (open_locked) {
      std::fprintf(stderr, "[session] host session locked/inhibited; sending host_locked without fallback\n");
      std::fflush(stderr);
      (void)send_session_ended_fd(client_fd, "host_locked");
      std::this_thread::sleep_for(std::chrono::milliseconds(150));
      return;
    }
    std::fprintf(stderr, "[session] failed to open display backend (pref=%s)\n", backend_pref.c_str());
    std::fflush(stderr);
    return;
  }
  std::printf("[session] active display backend: %s\n", backend->backend_name());
  std::fflush(stdout);

  SessionShared shared;
  shared.sock = client_fd;
  const EncoderInventory enc_inv = enumerate_available_encoders();

  backend->set_cancel_checker([&]() -> bool {
    if (g_shutdown.load() || shared.stop.load()) return true;
    pollfd pfd{};
    pfd.fd = client_fd;
    pfd.events = POLLHUP | POLLERR;
#ifdef POLLRDHUP
    pfd.events |= POLLRDHUP;
#endif
    int pr = ::poll(&pfd, 1, 0);
    if (pr > 0 && (pfd.revents & (POLLHUP | POLLERR
#ifdef POLLRDHUP
                                  | POLLRDHUP
#endif
                                  )) != 0) {
      return true;
    }
    return false;
  });
  backend->set_consent_wait_callback([&](int timeout_sec) {
    char host_buf[128]{};
    std::string host_name;
    if (::gethostname(host_buf, sizeof(host_buf) - 1) == 0) {
      host_name = host_buf;
    }
    std::string escaped;
    escaped.reserve(host_name.size());
    for (char c : host_name) {
      if (c == '"' || c == '\\') escaped.push_back('\\');
      if (static_cast<unsigned char>(c) >= 0x20) escaped.push_back(c);
    }
    std::string json = "{\"timeoutSec\":" + std::to_string(timeout_sec > 0 ? timeout_sec : 120);
    if (!escaped.empty()) {
      json += ",\"hostName\":\"" + escaped + "\"";
    }
    json += "}";
    std::lock_guard<std::mutex> lk(shared.send_mu);
    (void)send_packet(shared.sock, MSG_HOST_AWAITING_CONSENT,
                      reinterpret_cast<const uint8_t*>(json.data()),
                      json.size());
  });

  // Drain initial HELLO / SET_VIDEO_CONFIG / SELECT_DISPLAY / SET_VIDEO_ENCODER before opening encoder.
  // Wait longer if SET_VIDEO_CONFIG has not arrived yet so we do not transiently disable privacy screen.
  bool saw_video_cfg = false;
  for (int i = 0; i < 8; ++i) {
    const int wait_ms = (i == 0) ? 500 : (saw_video_cfg ? 25 : 150);
    if (!wait_fd_readable(client_fd, wait_ms)) break;
    uint8_t hdr[5]{};
    if (!recv_exact(client_fd, hdr, sizeof(hdr))) return;
    uint32_t msg_len = read_u32be(hdr);
    uint8_t msg_type = hdr[4];
    if (msg_len == 0 || msg_len > kMaxPacketBytes) return;
    std::vector<uint8_t> body(msg_len - 1);
    if (!body.empty() && !recv_exact(client_fd, body.data(), body.size())) return;
    std::lock_guard<std::mutex> lk(shared.cfg_mu);
    if (msg_type == MSG_HELLO || msg_type == MSG_SET_VIDEO_CONFIG) {
      bool dummy_br = false;
      bool dummy_au = false;
      shared.cfg.apply_video_config(body.data(), body.size(), dummy_br, dummy_au);
      if (msg_type == MSG_SET_VIDEO_CONFIG) saw_video_cfg = true;
    } else if (msg_type == MSG_SELECT_DISPLAY) {
      (void)shared.cfg.apply_select_display(body.data(), body.size());
    } else if (msg_type == MSG_SET_VIDEO_ENCODER) {
      (void)shared.cfg.apply_set_encoder(body.data(), body.size());
    }
  }

  VideoEncoder enc;
  auto init_pipeline = [&](bool force_meta) -> bool {
    SessionConfig cfg_copy;
    {
      std::lock_guard<std::mutex> lk(shared.cfg_mu);
      cfg_copy = shared.cfg;
    }
    const int target_scale = (cfg_copy.display_override_scale > 0)
                                 ? static_cast<int>(cfg_copy.display_override_scale)
                                 : static_cast<int>(cfg_copy.stream_scale_percent);
    uint32_t target_w = 0;
    uint32_t target_h = 0;
    bool virtual_active = false;
    backend->set_privacy_screen(cfg_copy.use_vdd && cfg_copy.privacy_screen);
    backend->set_prefer_fractional_scale(cfg_copy.linux_scale_mode == LINUX_SCALE_MODE_WIRE_FRACTIONAL);
    if (!backend->configure_stream(
            cfg_copy.selected_display_id,
            cfg_copy.use_vdd,
            cfg_copy.has_display_select,
            cfg_copy.display_override_w,
            cfg_copy.display_override_h,
            cfg_copy.req_w,
            cfg_copy.req_h,
            target_scale,
            cfg_copy.fps,
            target_w,
            target_h,
            virtual_active)) {
      return false;
    }
    shared.virtual_mode_active.store(virtual_active);
    backend->sync_keeper_policy(
        cfg_copy.use_vdd && cfg_copy.privacy_screen,
        false,
        cfg_copy.lock_on_disconnect,
        ldq::vdd_keeper::kDefaultGraceMs,
        cfg_copy.req_w,
        cfg_copy.req_h,
        cfg_copy.fps);
    const auto& disp = backend->active_display();
    uint32_t sw = 0, sh = 0;
    compute_stream_dimensions(disp.width, disp.height, target_w, target_h, sw, sh);
    const std::string norm_pref = normalize_encoder_preference(cfg_copy.encoder_pref);
    const bool enc_matches =
        enc.is_open() &&
        enc.src_width() == disp.width &&
        enc.src_height() == disp.height &&
        enc.width() == sw &&
        enc.height() == sh &&
        enc.fps() == cfg_copy.fps &&
        enc.prefer_hevc() == cfg_copy.prefer_hevc &&
        enc.encoder_pref() == norm_pref;
    if (!enc_matches) {
      if (!enc.init(disp.width, disp.height, sw, sh, cfg_copy.fps,
                    cfg_copy.effective_bitrate_bps(), cfg_copy.prefer_hevc, cfg_copy.encoder_pref)) {
        return false;
      }
    } else if (enc.bitrate_bps() != cfg_copy.effective_bitrate_bps()) {
      (void)enc.update_bitrate(cfg_copy.effective_bitrate_bps(), true);
    }
    shared.stream_w.store(sw);
    shared.stream_h.store(sh);
    {
      DesktopRect c_rect{};
      c_rect.left = disp.x;
      c_rect.top = disp.y;
      if (std::strcmp(backend->backend_name(), "x11") != 0 && disp.scale_percent > 100) {
        c_rect.width = std::max(
            1, static_cast<int>(std::lround(static_cast<double>(disp.width) * 100.0 / disp.scale_percent)));
        c_rect.height = std::max(
            1, static_cast<int>(std::lround(static_cast<double>(disp.height) * 100.0 / disp.scale_percent)));
      } else {
        c_rect.width = static_cast<int>(disp.width);
        c_rect.height = static_cast<int>(disp.height);
      }
      std::lock_guard<std::mutex> clk(shared.caret_mu);
      shared.caret_rect = c_rect;
      shared.caret_wake = true;
    }
    shared.caret_cv.notify_one();
    shared.force_idr.store(true);
    const CursorMetrics cm = backend->query_cursor_metrics();
    if (!send_video_info(shared, disp, enc, cm, virtual_active)) return false;
    auto displays = backend->enumerate_displays();
    if (!send_display_list(shared, disp.id, displays, virtual_active, force_meta)) return false;
    if (!send_encoder_list(shared, enc_inv, cfg_copy.encoder_pref, enc, force_meta)) return false;
    return true;
  };

  if (!init_pipeline(true)) {
    if (backend->is_session_locked()) {
      std::fprintf(stderr, "[session] host session locked during pipeline init; sending host_locked\n");
      std::fflush(stderr);
      (void)send_session_ended(shared, "host_locked");
      std::this_thread::sleep_for(std::chrono::milliseconds(150));
      return;
    }
    std::fprintf(stderr, "[session] failed to initialize capture/encode pipeline\n");
    std::fflush(stderr);
    return;
  }

  ClipboardSync clipboard;
  auto on_clip_local = [&shared](const std::string& utf8) {
    if (shared.stop.load() || g_shutdown.load() || utf8.empty()) return;
    std::lock_guard<std::mutex> lk(shared.send_mu);
    (void)send_packet(shared.sock, MSG_CLIPBOARD_TEXT,
                      reinterpret_cast<const uint8_t*>(utf8.data()), utf8.size());
  };
  if (backend->has_native_clipboard()) {
    backend->start_native_clipboard(on_clip_local);
  } else {
    clipboard.start(on_clip_local);
  }

  AudioCapture audio;
  auto sync_audio = [&]() {
    bool want_audio = false;
    {
      std::lock_guard<std::mutex> lk(shared.cfg_mu);
      want_audio = shared.cfg.redirect_audio;
    }
    const bool force_restart = shared.audio_restart.exchange(false);
    if (want_audio && (!audio.is_running() || force_restart)) {
      audio.start([&shared](uint8_t msg_type, const uint8_t* payload, size_t len) {
        if (shared.stop.load() || g_shutdown.load()) return;
        std::lock_guard<std::mutex> lk(shared.send_mu);
        (void)send_packet(shared.sock, msg_type, payload, len);
      });
    } else if (!want_audio && audio.is_running()) {
      audio.stop();
    }
  };
  sync_audio();

  std::thread rx_thread([&]() { recv_loop(shared, *backend, clipboard); });
  std::thread caret_thread([&]() { caret_probe_loop(shared); });

  const auto session_start = std::chrono::steady_clock::now();
  auto next_encode_at = session_start;
  auto last_encoded_at = session_start - std::chrono::seconds(1);
  auto last_real_dirty_at = session_start;
  auto last_idr_sent_at = session_start - std::chrono::seconds(5);
  auto last_bitrate_reconfig_at = session_start - std::chrono::seconds(5);
  auto last_meta_check = session_start;
  auto last_privacy_check = session_start;
  uint32_t frame_seq = 0;
  int warmup_frames = 6;
  bool logged_first_frame = false;
  std::vector<EncodedPacket> pkts;
  pkts.reserve(4);

  while (!shared.stop.load() && !g_shutdown.load()) {
    if (!backend->is_alive()) {
      if (backend->is_session_locked()) {
        std::fprintf(stderr, "[session] host session locked; sending host_locked and closing session cleanly\n");
        std::fflush(stderr);
        (void)send_session_ended(shared, "host_locked");
        std::this_thread::sleep_for(std::chrono::milliseconds(150));
      } else {
        std::fprintf(stderr, "[session] display backend disconnected; closing session cleanly\n");
        std::fflush(stderr);
      }
      shared.stop.store(true);
      break;
    }
    {
      std::string preferred_id;
      {
        std::lock_guard<std::mutex> lk(shared.cfg_mu);
        if (shared.cfg.has_display_select) {
          preferred_id = shared.cfg.selected_display_id;
        }
      }
      if (backend->poll_topology_changed(preferred_id)) {
        shared.config_dirty.store(true);
        shared.force_idr.store(true);
      }
    }
    if (shared.config_dirty.exchange(false)) {
      if (!init_pipeline(true)) {
        if (backend->is_session_locked()) {
          std::fprintf(stderr, "[session] host session locked during reconfig; sending host_locked\n");
          std::fflush(stderr);
          (void)send_session_ended(shared, "host_locked");
          std::this_thread::sleep_for(std::chrono::milliseconds(150));
        }
        shared.stop.store(true);
        break;
      }
      warmup_frames = 6;
      last_idr_sent_at = std::chrono::steady_clock::now() - std::chrono::seconds(5);
      next_encode_at = std::chrono::steady_clock::now();
    }
    if (shared.bitrate_dirty.load()) {
      auto br_now = std::chrono::steady_clock::now();
      bool user_br = shared.user_bitrate_dirty.load();
      // Apply user slider changes immediately; debounce congestion cap churn to avoid codec restarts/IDR storms.
      if (user_br || (br_now - last_bitrate_reconfig_at) >= std::chrono::milliseconds(3000)) {
        shared.bitrate_dirty.store(false);
        shared.user_bitrate_dirty.store(false);
        uint32_t eff_bps = 0;
        {
          std::lock_guard<std::mutex> lk(shared.cfg_mu);
          eff_bps = shared.cfg.effective_bitrate_bps();
        }
        if (enc.update_bitrate(eff_bps, user_br)) {
          last_bitrate_reconfig_at = br_now;
          shared.force_idr.store(true);
        }
      }
    }
    if (shared.audio_dirty.exchange(false)) {
      sync_audio();
    }
    if (shared.policy_dirty.exchange(false)) {
      SessionConfig cfg_copy;
      {
        std::lock_guard<std::mutex> lk(shared.cfg_mu);
        cfg_copy = shared.cfg;
      }
      backend->sync_keeper_policy(
          cfg_copy.use_vdd && cfg_copy.privacy_screen,
          false,
          cfg_copy.lock_on_disconnect,
          ldq::vdd_keeper::kDefaultGraceMs,
          cfg_copy.req_w,
          cfg_copy.req_h,
          cfg_copy.fps);
    }

    auto now = std::chrono::steady_clock::now();
    {
      const int64_t now_ms =
          std::chrono::duration_cast<std::chrono::milliseconds>(now.time_since_epoch()).count();
      shared.key_guard.tick(
          now_ms,
          [&](uint16_t k_sc, bool k_down, bool k_ext, bool k_hnl, bool k_nl) {
            backend->inject_key_scancode(k_sc, k_down, k_ext, k_hnl, k_nl);
          });
    }
    if (now - last_privacy_check >= std::chrono::milliseconds(500)) {
      last_privacy_check = now;
      backend->tick_privacy();
    }
    if (now - last_meta_check >= std::chrono::seconds(3)) {
      last_meta_check = now;
      auto displays = backend->enumerate_displays();
      (void)send_display_list(shared, backend->active_display().id, displays, shared.virtual_mode_active.load(), false);
      (void)send_cursor_metrics_if_changed(shared, backend->query_cursor_metrics());
    }

    CursorUpdate cur{};
    if (backend->poll_cursor(enc.width(), enc.height(), cur)) {
      if (!send_cursor_update(shared, cur)) {
        shared.stop.store(true);
        break;
      }
    }

    // Coalesce loss-driven MSG_REQUEST_IDR requests with a 450ms cooldown to prevent
    // repeated large IDR bursts from saturating lossy WAN links.
    bool idr_req_ready = shared.idr_requested.load() &&
                         (now - last_idr_sent_at) >= std::chrono::milliseconds(450);
    bool want_idr = shared.force_idr.load() || idr_req_ready;
    // Aligned with Windows streamer: right after motion stops (within 1.2s of the last dirty frame),
    // emit fast refinement P-frames every 150ms (hardware) / 300ms (CPU) so compressed motion
    // blur immediately snaps back to crisp desktop text; on steady idle screens drop to ~2.5fps
    // keepalive (tiny skipped P-frames, <1 KB/s) so older clients never misclassify idle as a stall.
    const bool recently_dirty = (now - last_real_dirty_at) < std::chrono::milliseconds(1200);
    const auto keepalive_interval = enc.is_hardware()
                                        ? (recently_dirty ? std::chrono::milliseconds(150)
                                                          : std::chrono::milliseconds(400))
                                        : (recently_dirty ? std::chrono::milliseconds(300)
                                                          : std::chrono::milliseconds(400));
    bool keepalive = (now - last_encoded_at) >= keepalive_interval;
    bool slot_due = (now >= next_encode_at);

    if (want_idr || warmup_frames > 0 || keepalive || slot_due) {
      CapturedFrame frame{};
      if (backend->capture_frame(frame) && frame.data) {
        if (frame.dirty) {
          last_real_dirty_at = now;
        }
        if (want_idr || warmup_frames > 0 || keepalive || frame.dirty || !backend->has_damage()) {
          bool do_idr = shared.force_idr.exchange(false);
          if (idr_req_ready) {
            shared.idr_requested.store(false);
            do_idr = true;
          }
          if (warmup_frames > 0) --warmup_frames;
          auto enc_t0 = std::chrono::steady_clock::now();
          int64_t pts_us = std::chrono::duration_cast<std::chrono::microseconds>(enc_t0 - session_start).count();
          pkts.clear();
          const bool prev_hevc = enc.is_hevc();
          const std::string prev_enc_id = enc.active_encoder_id();
          if (enc.encode_bgra(frame.data, frame.stride, frame.width, frame.height, pts_us, do_idr, pkts)) {
            if (enc.is_hevc() != prev_hevc || enc.active_encoder_id() != prev_enc_id) {
              std::string cur_pref;
              {
                std::lock_guard<std::mutex> lk(shared.cfg_mu);
                cur_pref = shared.cfg.encoder_pref;
              }
              (void)send_video_info(shared, backend->active_display(), enc,
                                    backend->query_cursor_metrics(), shared.virtual_mode_active.load());
              (void)send_encoder_list(shared, enc_inv, cur_pref, enc, true);
            }
            for (const auto& ep : pkts) {
              ++frame_seq;
              last_encoded_at = std::chrono::steady_clock::now();
              if (ep.is_idr) {
                last_idr_sent_at = last_encoded_at;
              }
              if (!logged_first_frame) {
                logged_first_frame = true;
                std::printf("[session] first video packet sent (%zu bytes, idr=%d, codec=%s, hevc=%d)\n",
                            ep.data.size(), ep.is_idr ? 1 : 0, enc.codec_name().c_str(), ep.is_hevc ? 1 : 0);
                std::fflush(stdout);
              }
              if (!send_video_frame(shared, ep, frame_seq)) {
                shared.stop.store(true);
                break;
              }
            }
          }
          // Aligned with Windows streamer: advance from the scheduled slot (adding pace_delay_ms
          // to the interval rather than sleeping before encoding) so encode latency never halves
          // 30fps, while clamping after idle so frames never burst back-to-back.
          auto frame_interval = std::chrono::microseconds(1000000 / std::max<uint32_t>(15, enc.fps()));
          auto paced_interval = frame_interval +
                                std::chrono::milliseconds(std::clamp(shared.pace_delay_ms.load(), 0, 80));
          next_encode_at += paced_interval;
          if (next_encode_at < enc_t0) {
            next_encode_at = enc_t0 + paced_interval;
          }
        } else if (std::strcmp(backend->backend_name(), "x11") == 0) {
          // On X11, pace idle diff checks at the configured frame rate instead of spinning at 250Hz
          // when a compositor emits continuous no-op XDamage events. On Wayland backends, dirty checks
          // are a cheap atomic counter read, so leave the slot due and encode immediately when a new
          // compositor frame arrives (avoids 30fps -> 15fps phase-slip halving).
          auto frame_interval = std::chrono::microseconds(1000000 / std::max<uint32_t>(15, enc.fps()));
          next_encode_at += frame_interval;
          auto after_check = std::chrono::steady_clock::now();
          if (next_encode_at < after_check) {
            next_encode_at = after_check + frame_interval;
          }
        }
      }
    }

    std::this_thread::sleep_for(std::chrono::milliseconds(1));
  }

  shared.stop.store(true);
  shared.caret_cv.notify_all();
  ::shutdown(client_fd, SHUT_RDWR);
  if (rx_thread.joinable()) rx_thread.join();
  if (caret_thread.joinable()) caret_thread.join();
  audio.stop();
  clipboard.stop();
  backend->stop_native_clipboard();

  shared.key_guard.reset();
  backend->release_all_held_inputs();
  // Disconnect semantics aligned with Windows ldq-vdd-keeper:
  // - Explicit extend disconnect -> release virtual display immediately.
  // - Explicit disconnect lock -> lock session FIRST while curtain/off is active, then release.
  // - Unexpected disconnect or daemon shutdown/upgrade (g_shutdown) -> detach so keeper holds
  //   Meta-0 + privacy state across grace_ms (2.5s) or update HOLD (20s).
  bool should_lock_locally = false;
  if (shared.explicit_extend_disconnect.load()) {
    backend->release_on_disconnect();
  } else if (shared.lock_on_exit.load()) {
    if (!backend->lock_and_release_on_disconnect() && !backend->handles_lock_on_disconnect()) {
      should_lock_locally = true;
    }
  } else {
    backend->detach_on_disconnect();
    if (!backend->handles_lock_on_disconnect() && !g_shutdown.load()) {
      std::lock_guard<std::mutex> lk(shared.cfg_mu);
      should_lock_locally = shared.cfg.lock_on_disconnect;
    }
  }
  if (should_lock_locally) {
    int lock_rc = std::system("loginctl lock-session 2>/dev/null || true");
    (void)lock_rc;
  }
  std::printf("[main] client disconnected\n");
  std::fflush(stdout);
}

void print_usage() {
  std::printf(
      "LDQ Remote Linux Streamer (Wayland Mutter + XDG Portal + X11)\n"
      "Usage: ldq-remote-streamer [options]\n\n"
      "Options:\n"
      "  --listen <addr>         Listen address (default: 127.0.0.1:34890)\n"
      "  --backend <mode>        Display backend: auto | wayland | mutter | portal | x11 (default: auto)\n"
      "  --vdd-ctl-fd <fd>       Inherited Unix socket fd for root-managed X11 virtual display control\n"
      "  --restore-x11-displays  Restore saved X11 Mutter display layout backup if present and exit\n"
      "  --watch-stdin           Exit automatically when stdin closes\n"
      "  --require-auth-stdin    Read \"AUTH <token>\" from stdin before accepting sessions\n"
      "  --list-encoders         Probe available hardware/CPU encoders and print JSON\n"
      "  --caret-self-test       Run caret/IME probe self-tests and exit\n"
      "  --encoder-self-test     Run hardware/CPU video encoder self-tests and exit\n"
      "  --mic-self-test         Run virtual microphone sink self-tests and exit\n"
      "  --help, -h              Show this help\n");
}

}  // namespace

int main(int argc, char** argv) {
  std::string listen_addr = "127.0.0.1:34890";
  std::string backend_pref = "auto";
  bool watch_stdin = false;
  bool require_auth = false;

  for (int i = 1; i < argc; ++i) {
    std::string arg(argv[i]);
    if (arg == "--listen" && i + 1 < argc) {
      listen_addr = argv[++i];
    } else if (arg == "--backend" && i + 1 < argc) {
      backend_pref = argv[++i];
    } else if (arg == "--vdd-ctl-fd" && i + 1 < argc) {
      g_vdd_ctl_fd = std::atoi(argv[++i]);
    } else if (arg == "--restore-x11-displays") {
      const bool ok = X11MutterDisplayClient::restore_from_backup_file(
          X11MutterDisplayClient::default_backup_path());
      return ok ? 0 : 1;
    } else if (arg == "--watch-stdin") {
      watch_stdin = true;
    } else if (arg == "--require-auth-stdin") {
      require_auth = true;
    } else if (arg == "--list-encoders") {
      const EncoderInventory inv = enumerate_available_encoders();
      std::printf("%s\n", format_encoder_inventory_json(inv).c_str());
      return 0;
    } else if (arg == "--caret-self-test") {
      return run_caret_probe_self_test();
    } else if (arg == "--encoder-self-test") {
      return run_video_encoder_self_test();
    } else if (arg == "--mic-self-test") {
      return run_microphone_sink_self_test();
    } else if (arg == "--help" || arg == "-h") {
      print_usage();
      return 0;
    }
  }

  std::signal(SIGPIPE, SIG_IGN);
  std::signal(SIGINT, on_signal);
  std::signal(SIGTERM, on_signal);

  std::string auth_token;
  if (require_auth) {
    if (!read_auth_token_from_stdin(auth_token)) {
      std::fprintf(stderr, "[auth] failed to read valid AUTH token from stdin\n");
      return 2;
    }
  }

  std::thread stdin_watcher;
  if (watch_stdin) {
    stdin_watcher = std::thread([]() {
      char buf[64];
      while (!g_shutdown.load()) {
        if (!wait_fd_readable(STDIN_FILENO, 250)) continue;
        ssize_t n = ::read(STDIN_FILENO, buf, sizeof(buf));
        if (n == 0 || (n < 0 && errno != EINTR)) {
          g_shutdown.store(true);
          break;
        }
      }
    });
  }

  int lfd = create_tcp_listener(listen_addr);
  if (lfd < 0) {
    std::fprintf(stderr, "[main] failed to listen on %s: %s\n", listen_addr.c_str(), std::strerror(errno));
    g_shutdown.store(true);
    if (stdin_watcher.joinable()) stdin_watcher.join();
    return 1;
  }
  g_listen_fd.store(lfd);
  std::printf("[main] listening on %s\n", listen_addr.c_str());
  std::fflush(stdout);

  while (!g_shutdown.load()) {
    if (!wait_fd_readable(lfd, 250)) continue;
    int cfd = ::accept(lfd, nullptr, nullptr);
    if (cfd < 0) {
      if (errno == EINTR || errno == EAGAIN || errno == EWOULDBLOCK) continue;
      break;
    }
    handle_session(cfd, auth_token, backend_pref);
    ::close(cfd);
  }

  ::close(lfd);
  g_listen_fd.store(-1);
  if (stdin_watcher.joinable()) stdin_watcher.join();
  return 0;
}
