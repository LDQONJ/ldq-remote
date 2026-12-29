#include "protocol.hpp"
#include "dxgi_capture.hpp"
#include "mf_encoder.hpp"
#include "input_inject.hpp"
#include "virtual_display.hpp"
#include "audio_capture.hpp"
#include "microphone_sink.hpp"
#include "clipboard_sync.hpp"

#include <algorithm>
#include <atomic>
#include <cctype>
#include <chrono>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <mutex>
#include <string>
#include <thread>
#include <vector>
#include <mmsystem.h>

#pragma comment(lib, "ws2_32.lib")

namespace ldq {

namespace {

class ScopedTimerResolution {
 public:
  explicit ScopedTimerResolution(UINT period_ms) : period_ms_(period_ms) {
    active_ = (::timeBeginPeriod(period_ms_) == TIMERR_NOERROR);
  }
  ~ScopedTimerResolution() {
    if (active_) {
      ::timeEndPeriod(period_ms_);
    }
  }
  ScopedTimerResolution(const ScopedTimerResolution&) = delete;
  ScopedTimerResolution& operator=(const ScopedTimerResolution&) = delete;

 private:
  UINT period_ms_ = 1;
  bool active_ = false;
};

class ScopedThreadCaptureBoost {
 public:
  ScopedThreadCaptureBoost() {
    HANDLE thr = ::GetCurrentThread();
    prev_prio_ = ::GetThreadPriority(thr);
    ::SetThreadPriority(thr, THREAD_PRIORITY_HIGHEST);

    avrt_mod_ = ::LoadLibraryW(L"avrt.dll");
    if (!avrt_mod_) return;

    using FnSetChars = HANDLE(WINAPI*)(LPCWSTR, LPDWORD);
    using FnSetPrio = BOOL(WINAPI*)(HANDLE, int);
    auto fn_set_chars = reinterpret_cast<FnSetChars>(
        ::GetProcAddress(avrt_mod_, "AvSetMmThreadCharacteristicsW"));
    auto fn_set_prio = reinterpret_cast<FnSetPrio>(
        ::GetProcAddress(avrt_mod_, "AvSetMmThreadPriority"));
    if (fn_set_chars) {
      DWORD task_idx = 0;
      avrt_handle_ = fn_set_chars(L"Capture", &task_idx);
      if (!avrt_handle_) {
        task_idx = 0;
        avrt_handle_ = fn_set_chars(L"Games", &task_idx);
      }
      if (avrt_handle_ && fn_set_prio) {
        // AVRT_PRIORITY_HIGH = 1: preserve capture/encode CPU slice during 100% host load.
        fn_set_prio(avrt_handle_, 1);
      }
    }
  }

  ~ScopedThreadCaptureBoost() {
    if (avrt_handle_ && avrt_mod_) {
      using FnRevert = BOOL(WINAPI*)(HANDLE);
      auto fn_revert = reinterpret_cast<FnRevert>(
          ::GetProcAddress(avrt_mod_, "AvRevertMmThreadCharacteristics"));
      if (fn_revert) {
        fn_revert(avrt_handle_);
      }
      avrt_handle_ = nullptr;
    }
    if (avrt_mod_) {
      ::FreeLibrary(avrt_mod_);
      avrt_mod_ = nullptr;
    }
    if (prev_prio_ != THREAD_PRIORITY_ERROR_RETURN) {
      ::SetThreadPriority(::GetCurrentThread(), prev_prio_);
    }
  }

  ScopedThreadCaptureBoost(const ScopedThreadCaptureBoost&) = delete;
  ScopedThreadCaptureBoost& operator=(const ScopedThreadCaptureBoost&) = delete;

 private:
  int prev_prio_ = THREAD_PRIORITY_ERROR_RETURN;
  HMODULE avrt_mod_ = nullptr;
  HANDLE avrt_handle_ = nullptr;
};

void configure_streamer_power_and_priority(bool high_priority) {
  static bool power_throttling_configured = false;
  static int last_high_priority = -1;

  if (!power_throttling_configured) {
    power_throttling_configured = true;
    struct StreamerPowerThrottlingState {
      ULONG Version;
      ULONG ControlMask;
      ULONG StateMask;
    };
    constexpr DWORD kProcessPowerThrottling = 4;
    constexpr ULONG kPowerThrottlingCurrentVersion = 1;
    constexpr ULONG kPowerThrottlingExecutionSpeed = 0x1;
    constexpr ULONG kPowerThrottlingIgnoreTimerResolution = 0x4;

    HMODULE k32 = ::GetModuleHandleW(L"kernel32.dll");
    if (k32) {
      using FnSetProcInfo = BOOL(WINAPI*)(HANDLE, int, LPVOID, DWORD);
      auto fn_set_proc_info = reinterpret_cast<FnSetProcInfo>(
          ::GetProcAddress(k32, "SetProcessInformation"));
      if (fn_set_proc_info) {
        // Separate calls: Windows 10 rejects 0x4 (IgnoreTimerResolution), which would abort 0x1 (EcoQoS).
        StreamerPowerThrottlingState exec_off{
            kPowerThrottlingCurrentVersion, kPowerThrottlingExecutionSpeed, 0};
        fn_set_proc_info(::GetCurrentProcess(), kProcessPowerThrottling, &exec_off,
                         sizeof(exec_off));

        StreamerPowerThrottlingState timer_honor{
            kPowerThrottlingCurrentVersion, kPowerThrottlingIgnoreTimerResolution, 0};
        fn_set_proc_info(::GetCurrentProcess(), kProcessPowerThrottling, &timer_honor,
                         sizeof(timer_honor));
      }
    }
  }

  int target = high_priority ? 1 : 0;
  if (last_high_priority == target) return;
  last_high_priority = target;

  DWORD prio_cls = high_priority ? HIGH_PRIORITY_CLASS : ABOVE_NORMAL_PRIORITY_CLASS;
  if (::SetPriorityClass(::GetCurrentProcess(), prio_cls)) {
    std::printf("[sched] process priority class -> %s\n",
                high_priority ? "HIGH" : "ABOVE_NORMAL");
  }
}

struct StreamConfig {
  uint32_t width = 1920;
  uint32_t height = 1080;
  uint32_t fps = 60;
  uint32_t bitrate_bps = 12000000;
  uint32_t congestion_cap_bps = 0;
  uint32_t stream_scale_percent = 0; // 0 = keep Windows current/default DPI scaling
  bool prefer_hevc = true;
  bool use_vdd = false;
  bool extend_display = false;
  uint8_t extend_placement = EXTEND_PLACEMENT_RIGHT;
  bool privacy_screen = false;
  bool enable_cursor_cache = false;
  bool redirect_audio = false;
  bool lock_on_disconnect = false;
  bool block_host_input = false;
  bool has_display_select = false;
  std::string selected_display_id;
  uint32_t display_override_w = 0;
  uint32_t display_override_h = 0;
  uint32_t display_override_scale = 0;
  bool has_encoder_select = false;
  std::string encoder_pref;

  uint32_t effective_bitrate_bps() const {
    return (congestion_cap_bps > 0) ? std::min(bitrate_bps, congestion_cap_bps) : bitrate_bps;
  }
};

std::atomic<bool> g_shutdown_requested{false};
std::mutex g_sock_mu;
SOCKET g_listen_sock = INVALID_SOCKET;
SOCKET g_client_sock = INVALID_SOCKET;
std::string g_auth_token;
std::string g_encoder_preference;

bool is_hex_token_valid(const std::string& token) {
  if (token.size() < 32 || token.size() > 128 || (token.size() % 2) != 0) {
    return false;
  }
  for (unsigned char ch : token) {
    if (!std::isxdigit(ch)) {
      return false;
    }
  }
  return true;
}

bool constant_time_equals(const std::string& a, const std::string& b) {
  if (a.size() != b.size()) {
    return false;
  }
  unsigned char diff = 0;
  for (size_t i = 0; i < a.size(); ++i) {
    diff |= static_cast<unsigned char>(a[i]) ^ static_cast<unsigned char>(b[i]);
  }
  return diff == 0;
}

void clear_auth_token() {
  if (!g_auth_token.empty()) {
    ::SecureZeroMemory(g_auth_token.data(), g_auth_token.size());
    g_auth_token.clear();
  }
}

bool read_auth_token_from_stdin(std::string& out_token) {
  out_token.clear();
  HANDLE hin = ::GetStdHandle(STD_INPUT_HANDLE);
  if (!hin || hin == INVALID_HANDLE_VALUE) {
    return false;
  }
  std::string line;
  line.reserve(140);
  char ch = 0;
  DWORD nread = 0;
  while (line.size() < 256) {
    if (!::ReadFile(hin, &ch, 1, &nread, nullptr) || nread == 0) {
      return false;
    }
    if (ch == '\n') {
      break;
    }
    if (ch != '\r') {
      line.push_back(ch);
    }
  }
  constexpr const char kPrefix[] = "AUTH ";
  constexpr size_t kPrefixLen = sizeof(kPrefix) - 1;
  if (line.size() <= kPrefixLen || line.compare(0, kPrefixLen, kPrefix) != 0) {
    if (!line.empty()) ::SecureZeroMemory(line.data(), line.size());
    return false;
  }
  std::string token = line.substr(kPrefixLen);
  ::SecureZeroMemory(line.data(), line.size());
  if (!is_hex_token_valid(token)) {
    if (!token.empty()) ::SecureZeroMemory(token.data(), token.size());
    return false;
  }
  out_token = std::move(token);
  return true;
}

void trigger_graceful_shutdown() {
  if (g_shutdown_requested.exchange(true)) {
    return;
  }
  VirtualDisplayManager::set_fast_shutdown(true);
  std::lock_guard<std::mutex> lk(g_sock_mu);
  if (g_client_sock != INVALID_SOCKET) {
    ::shutdown(g_client_sock, SD_BOTH);
    ::closesocket(g_client_sock);
    g_client_sock = INVALID_SOCKET;
  }
  if (g_listen_sock != INVALID_SOCKET) {
    ::closesocket(g_listen_sock);
    g_listen_sock = INVALID_SOCKET;
  }
}

BOOL WINAPI console_ctrl_handler(DWORD ctrl_type) {
  switch (ctrl_type) {
    case CTRL_C_EVENT:
    case CTRL_BREAK_EVENT:
    case CTRL_CLOSE_EVENT:
    case CTRL_SHUTDOWN_EVENT:
      trigger_graceful_shutdown();
      return TRUE;
    default:
      return FALSE;
  }
}

void start_stdin_watchdog() {
  std::thread([]() {
    HANDLE hin = ::GetStdHandle(STD_INPUT_HANDLE);
    if (!hin || hin == INVALID_HANDLE_VALUE) {
      return;
    }
    char buf[16]{};
    DWORD nread = 0;
    while (!g_shutdown_requested.load()) {
      if (!::ReadFile(hin, buf, sizeof(buf), &nread, nullptr) || nread == 0) {
        trigger_graceful_shutdown();
        break;
      }
    }
  }).detach();
}

struct CursorShapeCache {
  static constexpr size_t kCapacity = 32;
  struct Entry {
    uint64_t hash = 0;
    uint32_t shape_id = 0;
  };
  std::vector<Entry> entries;

  void clear() { entries.clear(); }

  bool touch_or_insert(uint64_t hash, uint32_t shape_id) {
    for (size_t i = 0; i < entries.size(); ++i) {
      if (entries[i].hash == hash) {
        Entry e = entries[i];
        entries.erase(entries.begin() + static_cast<ptrdiff_t>(i));
        entries.push_back(e);
        return true;
      }
    }
    if (entries.size() >= kCapacity) {
      entries.erase(entries.begin());
    }
    entries.push_back(Entry{hash, shape_id});
    return false;
  }
};

struct SessionShared {
  std::mutex mu;
  StreamConfig cfg;
  bool config_dirty = false;
  bool bitrate_dirty = false;
  bool audio_dirty = false;
  bool scale_dirty = false;
  bool input_block_dirty = false;
  bool display_select_dirty = false;
  bool encoder_dirty = false;
  std::string last_display_list_json;
  std::string last_encoder_list_json;
  std::atomic<bool> enable_cursor_cache{false};
  std::atomic<uint32_t> pace_delay_ms{0};
  std::atomic<bool> force_idr{true};
  std::atomic<bool> stop{false};
  std::atomic<bool> explicit_disconnect_lock{false};
  std::atomic<bool> explicit_extend_disconnect{false};

  std::mutex unlock_mu;
  bool unlock_dispatched = false;
  std::thread unlock_thread;
  std::atomic<uint32_t> unlock_settle_ms{150};
  std::vector<uint8_t> pending_unlock_pw;

  std::mutex send_mu;
  SOCKET sock = INVALID_SOCKET;
  ClipboardSyncSession* clipboard_sync = nullptr;
  uint32_t capture_w = 0;
  uint32_t capture_h = 0;
  uint32_t stream_w = 1920;
  uint32_t stream_h = 1080;
  std::atomic<bool> vdd_active{false};
  DesktopRect desktop_rect{};
  std::mutex caret_mu;
  std::condition_variable caret_cv;
  bool caret_wake = false;
  bool ime_toggle_pending = false;
  uint8_t ime_toggle_target = IME_MODE_UNKNOWN;
  CursorShapeCache cursor_cache;
  uint8_t next_cursor_shape_seq = 0;
  uint16_t last_cursor_ref_height_px = 0;
  uint16_t last_host_scale_percent = 0;
  std::atomic<uint32_t> perf_cursor_full{0};
  std::atomic<uint32_t> perf_cursor_ref{0};

  void notify_caret_probe() {
    {
      std::lock_guard<std::mutex> lk(caret_mu);
      caret_wake = true;
    }
    caret_cv.notify_one();
  }

  void request_ime_toggle(uint8_t target_mode) {
    {
      std::lock_guard<std::mutex> lk(caret_mu);
      ime_toggle_pending = true;
      ime_toggle_target = target_mode;
      caret_wake = true;
    }
    caret_cv.notify_one();
  }

  ~SessionShared() {
    if (!pending_unlock_pw.empty()) {
      ::SecureZeroMemory(pending_unlock_pw.data(), pending_unlock_pw.size());
      pending_unlock_pw.clear();
    }
    std::thread ut;
    {
      std::lock_guard<std::mutex> lk(unlock_mu);
      if (unlock_thread.joinable()) {
        ut = std::move(unlock_thread);
      }
    }
    if (ut.joinable()) {
      ut.join();
    }
  }
};

struct DisconnectOutcome {
  bool lock_on_disconnect = false;
  bool explicit_disconnect_lock = false;
  bool authenticated = false;
  bool explicit_extend_disconnect = false;
};

bool verify_client_auth(SOCKET client_sock) {
  if (g_auth_token.empty()) {
    return true;
  }
  auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(1500);
  while (!g_shutdown_requested.load()) {
    auto now = std::chrono::steady_clock::now();
    if (now >= deadline) {
      return false;
    }
    auto rem_ms = std::chrono::duration_cast<std::chrono::milliseconds>(deadline - now).count();
    long wait_ms = rem_ms > 250 ? 250L : static_cast<long>(rem_ms);
    if (wait_ms < 1) {
      wait_ms = 1;
    }
    ::fd_set rfds;
    FD_ZERO(&rfds);
    FD_SET(client_sock, &rfds);
    timeval tv{0, wait_ms * 1000L};
    int sel = ::select(0, &rfds, nullptr, nullptr, &tv);
    if (sel < 0) {
      return false;
    }
    if (sel == 0) {
      continue;
    }
    uint8_t hdr[5]{};
    if (!recv_exact(client_sock, hdr, sizeof(hdr))) {
      return false;
    }
    uint32_t msg_len = read_u32be(hdr);
    uint8_t msg_type = hdr[4];
    if (msg_type != MSG_AUTH || msg_len < 33 || msg_len > 256) {
      return false;
    }
    std::string candidate(msg_len - 1, '\0');
    if (!recv_exact(client_sock, reinterpret_cast<uint8_t*>(candidate.data()), candidate.size())) {
      ::SecureZeroMemory(candidate.data(), candidate.size());
      return false;
    }
    const bool ok = constant_time_equals(candidate, g_auth_token);
    ::SecureZeroMemory(candidate.data(), candidate.size());
    return ok;
  }
  return false;
}

void dispatch_unlock_once(SessionShared& s, const uint8_t* payload, size_t len) {
  if (!payload || len == 0 || len > 512) return;
  while (len > 0 && payload[len - 1] == 0) {
    --len;
  }
  if (len == 0) return;
  std::lock_guard<std::mutex> lk(s.unlock_mu);
  if (s.unlock_dispatched) return;
  s.unlock_dispatched = true;
  const uint32_t settle_ms = s.unlock_settle_ms.load();
  s.unlock_thread = std::thread([pw = std::string(reinterpret_cast<const char*>(payload), len), settle_ms]() mutable {
    std::string secret;
    secret.swap(pw);
    if (!pw.empty()) {
      ::SecureZeroMemory(&pw[0], pw.size());
      pw.clear();
    }
    attempt_auto_unlock_with_password(std::move(secret), settle_ms);
  });
}

bool send_video_info(SessionShared& s, const DxgiCapturer& cap, const MfEncoder& enc, bool discrete_res) {
  const CursorRefMetrics cur_ref = query_host_cursor_ref_metrics(cap.desktop_rect());
  uint8_t payload[14]{};
  write_u16be(payload + 0, static_cast<uint16_t>(cap.capture_width()));
  write_u16be(payload + 2, static_cast<uint16_t>(cap.capture_height()));
  write_u16be(payload + 4, static_cast<uint16_t>(cap.stream_width()));
  write_u16be(payload + 6, static_cast<uint16_t>(cap.stream_height()));
  payload[8] = static_cast<uint8_t>(enc.fps());
  payload[9] = static_cast<uint8_t>((enc.is_hevc() ? 0x01 : 0) | (discrete_res ? 0x02 : 0));
  write_u16be(payload + 10, cur_ref.arrow_vis_height_px);
  write_u16be(payload + 12, cur_ref.scale_percent);
  std::lock_guard<std::mutex> lk(s.send_mu);
  s.last_cursor_ref_height_px = cur_ref.arrow_vis_height_px;
  s.last_host_scale_percent = cur_ref.scale_percent;
  return send_packet(s.sock, MSG_VIDEO_INFO, payload, sizeof(payload));
}

bool send_cursor_metrics(SessionShared& s, uint16_t ref_height_px, uint16_t scale_percent) {
  uint8_t payload[4]{};
  write_u16be(payload + 0, ref_height_px);
  write_u16be(payload + 2, scale_percent);
  std::lock_guard<std::mutex> lk(s.send_mu);
  s.last_cursor_ref_height_px = ref_height_px;
  s.last_host_scale_percent = scale_percent;
  return send_packet(s.sock, MSG_CURSOR_METRICS, payload, sizeof(payload));
}

std::string json_escape_str(const std::string& raw) {
  std::string out;
  out.reserve(raw.size() + 8);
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
          char esc[8]{};
          std::snprintf(esc, sizeof(esc), "\\u%04x", static_cast<unsigned>(ch));
          out += esc;
        } else {
          out.push_back(static_cast<char>(ch));
        }
        break;
    }
  }
  return out;
}

std::string build_display_list_json(
    const std::string& active_display_id,
    const std::vector<HostDisplayDescriptor>& displays) {
  std::string js;
  js.reserve(512 + displays.size() * 256);
  js += "{\"activeDisplayId\":\"";
  js += json_escape_str(active_display_id);
  js += "\",\"displays\":[";
  for (size_t i = 0; i < displays.size(); ++i) {
    const auto& d = displays[i];
    if (i > 0) js.push_back(',');
    js += "{\"id\":\"";
    js += json_escape_str(d.id);
    js += "\",\"name\":\"";
    js += json_escape_str(d.name);
    js += "\",\"isVirtual\":";
    js += d.is_virtual ? "true" : "false";
    js += ",\"isPrimary\":";
    js += d.is_primary ? "true" : "false";
    js += ",\"width\":" + std::to_string(d.width);
    js += ",\"height\":" + std::to_string(d.height);
    js += ",\"nativeWidth\":" + std::to_string(d.native_width > 0 ? d.native_width : d.width);
    js += ",\"nativeHeight\":" + std::to_string(d.native_height > 0 ? d.native_height : d.height);
    js += ",\"scalePercent\":" + std::to_string(d.scale_percent > 0 ? d.scale_percent : 100);
    js += ",\"nativeScalePercent\":" + std::to_string(d.native_scale_percent > 0 ? d.native_scale_percent : 100);
    js += ",\"refreshRate\":" + std::to_string(d.refresh_rate > 0 ? d.refresh_rate : 60);
    js += ",\"modes\":[";
    for (size_t m = 0; m < d.modes.size(); ++m) {
      if (m > 0) js.push_back(',');
      js += "{\"w\":" + std::to_string(d.modes[m].width) + ",\"h\":" + std::to_string(d.modes[m].height) + "}";
    }
    js += "]}";
  }
  js += "]}";
  return js;
}

bool send_display_list_if_changed(
    SessionShared& s,
    const std::string& active_display_id,
    const std::vector<HostDisplayDescriptor>& displays,
    bool force) {
  std::string js = build_display_list_json(active_display_id, displays);
  std::lock_guard<std::mutex> lk(s.send_mu);
  if (!force && js == s.last_display_list_json) {
    return true;
  }
  s.last_display_list_json = js;
  return send_packet(s.sock, MSG_DISPLAY_LIST, reinterpret_cast<const uint8_t*>(js.data()), js.size());
}

std::string build_encoder_list_json(
    const EncoderInventory& inv,
    const std::string& preferred_encoder,
    const std::string& active_encoder,
    const std::string& active_encoder_name,
    bool active_is_hevc,
    bool active_is_hardware) {
  std::string js;
  js.reserve(512 + inv.hardware_encoders.size() * 192);
  js += "{\"preferredEncoder\":\"";
  js += json_escape_str(normalize_encoder_preference(preferred_encoder));
  js += "\",\"activeEncoder\":\"";
  js += json_escape_str(active_encoder);
  js += "\",\"activeEncoderName\":\"";
  js += json_escape_str(active_encoder_name);
  js += "\",\"activeCodec\":\"";
  js += active_is_hevc ? "HEVC" : "H264";
  js += "\",\"activeIsHardware\":";
  js += active_is_hardware ? "true" : "false";
  js += ",\"cpuAvailable\":";
  js += inv.cpu_available ? "true" : "false";
  js += ",\"hardwareEncoders\":[";
  for (size_t i = 0; i < inv.hardware_encoders.size(); ++i) {
    const auto& h = inv.hardware_encoders[i];
    if (i > 0) js.push_back(',');
    js += "{\"id\":\"";
    js += json_escape_str(h.id);
    js += "\",\"vendor\":\"";
    js += json_escape_str(h.vendor);
    js += "\",\"adapterName\":\"";
    js += json_escape_str(h.adapter_name);
    js += "\",\"encoderName\":\"";
    js += json_escape_str(h.encoder_name);
    js += "\",\"supportsHevc\":";
    js += h.supports_hevc ? "true" : "false";
    js += ",\"supportsH264\":";
    js += h.supports_h264 ? "true" : "false";
    js.push_back('}');
  }
  js += "]}";
  return js;
}

bool send_encoder_list_if_changed(
    SessionShared& s,
    const EncoderInventory& inv,
    const std::string& preferred_encoder,
    const MfEncoder& enc,
    bool force) {
  std::string js = build_encoder_list_json(
      inv,
      preferred_encoder,
      enc.active_encoder_id(),
      enc.encoder_friendly_name(),
      enc.is_hevc(),
      enc.is_hardware());
  std::lock_guard<std::mutex> lk(s.send_mu);
  if (!force && js == s.last_encoder_list_json) {
    return true;
  }
  s.last_encoder_list_json = js;
  return send_packet(s.sock, MSG_ENCODER_LIST, reinterpret_cast<const uint8_t*>(js.data()), js.size());
}

bool parse_json_string_field(const std::string& json, const char* key, std::string& out) {
  std::string needle = std::string("\"") + key + "\"";
  size_t pos = json.find(needle);
  if (pos == std::string::npos) return false;
  pos = json.find(':', pos + needle.size());
  if (pos == std::string::npos) return false;
  ++pos;
  while (pos < json.size() && (json[pos] == ' ' || json[pos] == '\t' || json[pos] == '\r' || json[pos] == '\n')) ++pos;
  if (pos >= json.size() || json[pos] != '"') return false;
  ++pos;
  std::string val;
  while (pos < json.size()) {
    char ch = json[pos++];
    if (ch == '"') {
      out = std::move(val);
      return true;
    }
    if (ch == '\\' && pos < json.size()) {
      char esc = json[pos++];
      switch (esc) {
        case '"': val.push_back('"'); break;
        case '\\': val.push_back('\\'); break;
        case '/': val.push_back('/'); break;
        case 'b': val.push_back('\b'); break;
        case 'f': val.push_back('\f'); break;
        case 'n': val.push_back('\n'); break;
        case 'r': val.push_back('\r'); break;
        case 't': val.push_back('\t'); break;
        case 'u': {
          if (pos + 4 <= json.size()) {
            unsigned cp = 0;
            for (int k = 0; k < 4; ++k) {
              char h = json[pos++];
              cp <<= 4;
              if (h >= '0' && h <= '9') cp |= static_cast<unsigned>(h - '0');
              else if (h >= 'a' && h <= 'f') cp |= static_cast<unsigned>(h - 'a' + 10);
              else if (h >= 'A' && h <= 'F') cp |= static_cast<unsigned>(h - 'A' + 10);
            }
            if (cp < 0x80) {
              val.push_back(static_cast<char>(cp));
            } else if (cp < 0x800) {
              val.push_back(static_cast<char>(0xC0 | (cp >> 6)));
              val.push_back(static_cast<char>(0x80 | (cp & 0x3F)));
            } else {
              val.push_back(static_cast<char>(0xE0 | (cp >> 12)));
              val.push_back(static_cast<char>(0x80 | ((cp >> 6) & 0x3F)));
              val.push_back(static_cast<char>(0x80 | (cp & 0x3F)));
            }
          }
          break;
        }
        default: val.push_back(esc); break;
      }
    } else {
      val.push_back(ch);
    }
  }
  return false;
}

bool parse_json_uint_field(const std::string& json, const char* key, uint32_t& out) {
  std::string needle = std::string("\"") + key + "\"";
  size_t pos = json.find(needle);
  if (pos == std::string::npos) return false;
  pos = json.find(':', pos + needle.size());
  if (pos == std::string::npos) return false;
  ++pos;
  while (pos < json.size() && (json[pos] == ' ' || json[pos] == '\t' || json[pos] == '\r' || json[pos] == '\n')) ++pos;
  if (pos >= json.size() || json[pos] < '0' || json[pos] > '9') return false;
  uint64_t val = 0;
  while (pos < json.size() && json[pos] >= '0' && json[pos] <= '9') {
    val = val * 10 + static_cast<uint64_t>(json[pos] - '0');
    if (val > 0xFFFFFFFFULL) val = 0xFFFFFFFFULL;
    ++pos;
  }
  out = static_cast<uint32_t>(val);
  return true;
}

void normalize_requested_stream_dimensions(
    uint16_t raw_w,
    uint16_t raw_h,
    bool extend_display,
    uint32_t fallback_w,
    uint32_t fallback_h,
    uint32_t& out_w,
    uint32_t& out_h);

void apply_select_display_msg(SessionShared& s, const uint8_t* payload, size_t len) {
  if (!payload || len == 0 || len > 8192) return;
  std::string json(reinterpret_cast<const char*>(payload), len);
  std::string disp_id;
  (void)parse_json_string_field(json, "displayId", disp_id);
  uint32_t w = 0, h = 0, sc = 0;
  (void)parse_json_uint_field(json, "width", w);
  (void)parse_json_uint_field(json, "height", h);
  (void)parse_json_uint_field(json, "scalePercent", sc);
  const bool valid_dims = (w > 0 && h > 0) &&
                          ((w <= 7680 && h <= 4320) || (h > w && w <= 4320 && h <= 7680));
  if (valid_dims) {
    w &= ~1U;
    h &= ~1U;
  } else {
    w = 0;
    h = 0;
  }
  if (sc > 0) {
    sc = std::clamp<uint32_t>(sc, 100, 300);
  }
  std::lock_guard<std::mutex> lk(s.mu);
  const bool changed = !s.cfg.has_display_select ||
                       s.cfg.selected_display_id != disp_id ||
                       s.cfg.display_override_w != w ||
                       s.cfg.display_override_h != h ||
                       s.cfg.display_override_scale != sc;
  s.cfg.has_display_select = true;
  s.cfg.selected_display_id = disp_id;
  s.cfg.display_override_w = w;
  s.cfg.display_override_h = h;
  s.cfg.display_override_scale = sc;
  if (disp_id == "vdd" && w > 0 && h > 0) {
    uint32_t nw = 0, nh = 0;
    normalize_requested_stream_dimensions(static_cast<uint16_t>(std::min<uint32_t>(w, 65535)),
                                          static_cast<uint16_t>(std::min<uint32_t>(h, 65535)),
                                          s.cfg.extend_display, s.cfg.width, s.cfg.height, nw, nh);
    s.cfg.width = nw;
    s.cfg.height = nh;
  }
  if (disp_id == "vdd") {
    s.cfg.stream_scale_percent = sc;
  }
  if (changed) {
    s.display_select_dirty = true;
    s.config_dirty = true;
    s.force_idr = true;
  }
}

void apply_set_encoder_msg(SessionShared& s, const uint8_t* payload, size_t len) {
  if (!payload || len == 0 || len > 4096) return;
  std::string json(reinterpret_cast<const char*>(payload), len);
  std::string raw_enc;
  if (!parse_json_string_field(json, "encoder", raw_enc)) return;
  std::lock_guard<std::mutex> lk(s.mu);
  const std::string norm_enc = normalize_encoder_preference(raw_enc);
  const bool changed = !s.cfg.has_encoder_select || s.cfg.encoder_pref != norm_enc;
  s.cfg.has_encoder_select = true;
  s.cfg.encoder_pref = norm_enc;
  if (changed) {
    s.encoder_dirty = true;
    s.force_idr = true;
  }
}

inline uint32_t fold_cursor_shape_id(uint64_t h) {
  uint32_t id = static_cast<uint32_t>(h ^ (h >> 32));
  return id != 0 ? id : 1U;
}

bool send_cursor_update(SessionShared& s, const CursorUpdate& c) {
  std::lock_guard<std::mutex> lk(s.send_mu);
  const bool cache_enabled = s.enable_cursor_cache.load();
  if (!cache_enabled) {
    s.cursor_cache.clear();
  }

  const bool has_shape = c.shape_changed && !c.rgba.empty();
  const uint8_t base_flags = static_cast<uint8_t>(
      (c.visible ? CURSOR_FLAG_VISIBLE : 0) |
      (c.position_changed ? 0 : CURSOR_FLAG_NO_POS));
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
    const uint32_t shape_id = fold_cursor_shape_id(c.shape_hash);
    const uint8_t shape_seq = s.next_cursor_shape_seq++;
    const bool hit = s.cursor_cache.touch_or_insert(c.shape_hash, shape_id);
    if (hit) {
      // Cache hit: 18-byte SHAPE_REF without bit 0x02 travels over fast UDP cursor lane.
      uint8_t payload[18]{};
      payload[0] = static_cast<uint8_t>(base_flags | CURSOR_FLAG_SHAPE_REF);
      write_u16be(payload + 1, c.x);
      write_u16be(payload + 3, c.y);
      write_u16be(payload + 5, c.shape_w);
      write_u16be(payload + 7, c.shape_h);
      write_u16be(payload + 9, c.hot_x);
      write_u16be(payload + 11, c.hot_y);
      write_u32be(payload + 13, shape_id);
      payload[17] = shape_seq;
      s.perf_cursor_ref.fetch_add(1, std::memory_order_relaxed);
      return send_packet(s.sock, MSG_CURSOR_STATE, payload, sizeof(payload));
    }

    std::vector<uint8_t> payload(18 + c.rgba.size());
    payload[0] = static_cast<uint8_t>(base_flags | CURSOR_FLAG_HAS_SHAPE | CURSOR_FLAG_CACHE_STORE);
    write_u16be(payload.data() + 1, c.x);
    write_u16be(payload.data() + 3, c.y);
    write_u16be(payload.data() + 5, c.shape_w);
    write_u16be(payload.data() + 7, c.shape_h);
    write_u16be(payload.data() + 9, c.hot_x);
    write_u16be(payload.data() + 11, c.hot_y);
    write_u32be(payload.data() + 13, shape_id);
    payload[17] = shape_seq;
    std::memcpy(payload.data() + 18, c.rgba.data(), c.rgba.size());
    s.perf_cursor_full.fetch_add(1, std::memory_order_relaxed);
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
  s.perf_cursor_full.fetch_add(1, std::memory_order_relaxed);
  return send_packet(s.sock, MSG_CURSOR_STATE, payload.data(), payload.size());
}

bool send_video_frame(SessionShared& s, const EncodedPacket& pkt, bool is_hevc, uint32_t seq) {
  if (pkt.data.empty()) return true;
  std::vector<uint8_t> payload(13 + pkt.data.size());
  payload[0] = static_cast<uint8_t>((pkt.is_idr ? VIDEO_FLAG_IDR : 0) |
                                    (is_hevc ? VIDEO_FLAG_HEVC : 0));
  write_u64be(payload.data() + 1, static_cast<uint64_t>(pkt.pts_100ns / 10));
  write_u32be(payload.data() + 9, seq);
  std::memcpy(payload.data() + 13, pkt.data.data(), pkt.data.size());

  std::lock_guard<std::mutex> lk(s.send_mu);
  return send_packet(s.sock, MSG_VIDEO_FRAME, payload.data(), payload.size());
}

bool send_audio_packet(SessionShared& s, uint8_t msg_type, const uint8_t* payload, size_t len) {
  std::lock_guard<std::mutex> lk(s.send_mu);
  if (s.stop.load() || g_shutdown_requested.load() || s.sock == INVALID_SOCKET) {
    return false;
  }
  return send_packet(s.sock, msg_type, payload, len);
}

bool send_clipboard_text(SessionShared& s, const uint8_t* payload, size_t len) {
  if (!payload || len == 0 || len > kMaxClipboardUtf8Bytes) {
    return false;
  }
  std::lock_guard<std::mutex> lk(s.send_mu);
  if (s.stop.load() || g_shutdown_requested.load() || s.sock == INVALID_SOCKET) {
    return false;
  }
  return send_packet(s.sock, MSG_CLIPBOARD_TEXT, payload, len);
}

bool send_caret_pos(SessionShared& s, const CaretFocusSample& c) {
  uint8_t payload[7]{};
  payload[0] = c.valid ? CARET_FLAG_VALID : 0;
  write_u16be(payload + 1, c.x);
  write_u16be(payload + 3, c.y);
  write_u16be(payload + 5, c.height);
  std::lock_guard<std::mutex> lk(s.send_mu);
  if (s.stop.load() || g_shutdown_requested.load() || s.sock == INVALID_SOCKET) {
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
  if (s.stop.load() || g_shutdown_requested.load() || s.sock == INVALID_SOCKET) {
    return false;
  }
  return send_packet(s.sock, MSG_IME_STATE, payload, sizeof(payload));
}

void caret_probe_loop(SessionShared& s) {
  ::CoInitializeEx(nullptr, COINIT_MULTITHREADED);
  {
    CaretProbeSession probe_session;
    CaretValidityDebouncer debouncer(450);
    HostImeStateSample last_ime{};
    bool has_sent_ime = false;
    while (!s.stop.load() && !g_shutdown_requested.load()) {
      bool woken = false;
      bool do_ime_toggle = false;
      uint8_t ime_toggle_target = IME_MODE_UNKNOWN;
      {
        std::unique_lock<std::mutex> lk(s.caret_mu);
        s.caret_cv.wait_for(lk, std::chrono::milliseconds(160), [&]() {
          return s.caret_wake || s.ime_toggle_pending || s.stop.load() || g_shutdown_requested.load();
        });
        woken = s.caret_wake;
        s.caret_wake = false;
        if (s.ime_toggle_pending) {
          do_ime_toggle = true;
          ime_toggle_target = s.ime_toggle_target;
          s.ime_toggle_pending = false;
        }
      }
      if (s.stop.load() || g_shutdown_requested.load()) break;
      if (do_ime_toggle) {
        probe_session.toggle_ime_mode(ime_toggle_target);
        woken = false;
      } else if (woken) {
        // Brief settle lets target app finish scrolling/re-positioning caret after Key/Enter/Click.
        std::this_thread::sleep_for(std::chrono::milliseconds(20));
        if (s.stop.load() || g_shutdown_requested.load()) break;
      }

      DesktopRect rect{};
      uint32_t sw = 1920;
      uint32_t sh = 1080;
      {
        std::lock_guard<std::mutex> lk(s.mu);
        rect = s.desktop_rect;
        sw = s.stream_w;
        sh = s.stream_h;
      }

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

      HostImeStateSample cur_ime = probe_session.probe_ime_state();
      if (!has_sent_ime || cur_ime != last_ime) {
        if (send_ime_state(s, cur_ime)) {
          last_ime = cur_ime;
          has_sent_ime = true;
        }
      }
    }
  }
  ::CoUninitialize();
}

void normalize_requested_stream_dimensions(
    uint16_t raw_w,
    uint16_t raw_h,
    bool extend_display,
    uint32_t fallback_w,
    uint32_t fallback_h,
    uint32_t& out_w,
    uint32_t& out_h) {
  const uint32_t rw = (raw_w > 0) ? (static_cast<uint32_t>(raw_w) & ~1U) : fallback_w;
  const uint32_t rh = (raw_h > 0) ? (static_cast<uint32_t>(raw_h) & ~1U) : fallback_h;
  if (extend_display) {
    uint32_t ew = std::clamp<uint32_t>(rw & ~1U, 480U, 3840U);
    uint32_t eh = std::clamp<uint32_t>(rh & ~1U, 480U, 3840U);
    if (static_cast<uint64_t>(ew) * eh > 3840ULL * 2400ULL) {
      eh = static_cast<uint32_t>((3840ULL * 2400ULL) / std::max<uint32_t>(480U, ew)) & ~1U;
      eh = std::clamp<uint32_t>(eh, 480U, 3840U);
    }
    out_w = ew;
    out_h = eh;
    return;
  }
  const bool portrait = (rh > rw && rw <= 2400U);
  const uint32_t min_w = portrait ? 480U : 640U;
  const uint32_t max_w = portrait ? 2400U : 3840U;
  const uint32_t min_h = portrait ? 640U : 480U;
  const uint32_t max_h = portrait ? 3840U : 2400U;
  uint32_t nw = std::clamp<uint32_t>(rw & ~1U, min_w, max_w);
  uint32_t nh = std::clamp<uint32_t>(rh & ~1U, min_h, max_h);
  if (portrait && static_cast<uint64_t>(nw) * nh > 3840ULL * 2400ULL) {
    nh = static_cast<uint32_t>((3840ULL * 2400ULL) / std::max<uint32_t>(min_w, nw)) & ~1U;
    nh = std::clamp<uint32_t>(nh, min_h, max_h);
  }
  out_w = nw;
  out_h = nh;
}

bool has_effective_resolution_drift(
    uint32_t want_w,
    uint32_t want_h,
    uint32_t actual_cap_w,
    uint32_t actual_cap_h,
    uint32_t actual_stream_w,
    uint32_t actual_stream_h,
    uint32_t active_display_w,
    uint32_t active_display_h) {
  if (want_w == 0 || want_h == 0) return false;
  if (active_display_w > 0 && active_display_h > 0 &&
      (active_display_w != want_w || active_display_h != want_h)) {
    return true;
  }
  if (actual_cap_w > 0 && actual_cap_h > 0 &&
      (actual_cap_w != want_w || actual_cap_h != want_h)) {
    return true;
  }
  if (actual_stream_w > 0 && actual_stream_h > 0 &&
      (actual_stream_w != want_w || actual_stream_h != want_h)) {
    return true;
  }
  return false;
}

bool should_reinit_on_video_config_msg(
    const StreamConfig& cur,
    uint32_t nw,
    uint32_t nh,
    uint32_t nfps,
    bool nhevc,
    bool nvdd,
    bool nextend,
    uint8_t nplace,
    bool npriv,
    bool vdd_active,
    uint32_t cap_w,
    uint32_t cap_h,
    uint32_t stream_w,
    uint32_t stream_h,
    bool explicit_non_audio_scale_reapply) {
  if (nw != cur.width || nh != cur.height || nfps != cur.fps ||
      nhevc != cur.prefer_hevc || nvdd != cur.use_vdd ||
      nextend != cur.extend_display ||
      (nextend && nplace != cur.extend_placement) ||
      npriv != cur.privacy_screen) {
    return true;
  }
  if (!has_effective_resolution_drift(nw, nh, cap_w, cap_h, stream_w, stream_h, 0, 0)) {
    return false;
  }
  // If VDD is active or user explicitly re-applied Display settings without tweaking bitrate/scale/audio,
  // allow forcing reinit to recover from Windows topology/mode drift back to target dimensions.
  return (nvdd && vdd_active) || explicit_non_audio_scale_reapply;
}

bool should_use_fallback_vdd_for_cfg(const StreamConfig& cfg, bool has_fallback_virtual_display) {
  if (!cfg.use_vdd || cfg.extend_display) {
    return false;
  }
  if (!cfg.has_display_select) {
    return true;
  }
  return has_fallback_virtual_display &&
         (cfg.privacy_screen || cfg.selected_display_id.empty() || cfg.selected_display_id == "vdd");
}

void apply_video_config_msg(SessionShared& s, const uint8_t* payload, size_t len) {
  if (len < 7) return;
  uint16_t w = read_u16be(payload + 0);
  uint16_t h = read_u16be(payload + 2);
  uint8_t fps = payload[4];
  uint8_t bitrate_mbps = payload[5];
  uint8_t flags = payload[6];
  const bool nextend = (flags & CFG_FLAG_EXTEND_DISPLAY) != 0;

  std::lock_guard<std::mutex> lk(s.mu);
  uint32_t nw = 0;
  uint32_t nh = 0;
  normalize_requested_stream_dimensions(w, h, nextend, s.cfg.width, s.cfg.height, nw, nh);
  uint32_t nfps = fps > 0 ? std::clamp<uint32_t>(fps, 15, 120) : s.cfg.fps;
  uint32_t nbps = bitrate_mbps > 0 ? std::clamp<uint32_t>(bitrate_mbps, 1, 200) * 1000000U : s.cfg.bitrate_bps;
  uint32_t nscale = s.cfg.stream_scale_percent;
  if (len >= 9) {
    uint16_t raw_scale = read_u16be(payload + 7);
    nscale = (raw_scale == 0) ? 0U : std::clamp<uint32_t>(raw_scale, 100, 300);
  }
  uint8_t nplace = s.cfg.extend_placement;
  if (len >= 10) {
    nplace = std::min<uint8_t>(payload[9], EXTEND_PLACEMENT_BOTTOM);
  } else if (!nextend) {
    nplace = EXTEND_PLACEMENT_RIGHT;
  }
  bool nhevc = (flags & CFG_FLAG_HEVC) != 0;
  bool nvdd = nextend || ((flags & CFG_FLAG_VIRTUAL_DISPLAY) != 0);
  bool npriv = nvdd && !nextend && ((flags & CFG_FLAG_PRIVACY_SCREEN) != 0);
  bool ncache = (flags & CFG_FLAG_CURSOR_CACHE) != 0;
  bool naudio = (flags & CFG_FLAG_AUDIO_REDIRECT) != 0;
  bool nlock = !nextend && ((flags & CFG_FLAG_LOCK_ON_DISCONNECT) != 0);
  bool nblock_input = !nextend && ((flags & CFG_FLAG_BLOCK_HOST_INPUT) != 0);

  bool need_bitrate = (nbps != s.cfg.bitrate_bps);
  bool need_audio = (naudio != s.cfg.redirect_audio);
  bool need_scale = (nscale != s.cfg.stream_scale_percent);
  bool need_input_block = (nblock_input != s.cfg.block_host_input);

  if (npriv || nextend) {
    if (s.cfg.has_display_select && !s.cfg.selected_display_id.empty() && s.cfg.selected_display_id != "vdd") {
      s.cfg.selected_display_id = "vdd";
      s.display_select_dirty = true;
    }
  } else if (s.cfg.use_vdd && !nvdd && s.cfg.selected_display_id == "vdd") {
    s.cfg.selected_display_id.clear();
    s.cfg.display_override_w = 0;
    s.cfg.display_override_h = 0;
    s.cfg.display_override_scale = 0;
    s.display_select_dirty = true;
  }

  const bool targeting_physical =
      s.cfg.has_display_select && !nextend &&
      (!nvdd || (!npriv && !s.cfg.selected_display_id.empty() && s.cfg.selected_display_id != "vdd"));
  const bool explicit_non_audio_scale_reapply =
      (!need_bitrate && !need_audio && !need_scale && !need_input_block);
  bool need_reinit = false;
  if (targeting_physical) {
    need_reinit = (nfps != s.cfg.fps ||
                   nhevc != s.cfg.prefer_hevc ||
                   nvdd != s.cfg.use_vdd ||
                   nextend != s.cfg.extend_display ||
                   npriv != s.cfg.privacy_screen ||
                   s.display_select_dirty);
  } else {
    need_reinit = should_reinit_on_video_config_msg(
        s.cfg, nw, nh, nfps, nhevc, nvdd, nextend, nplace, npriv,
        s.vdd_active.load(), s.capture_w, s.capture_h, s.stream_w, s.stream_h,
        explicit_non_audio_scale_reapply);
  }
  s.cfg.width = nw;
  s.cfg.height = nh;
  s.cfg.fps = nfps;
  s.cfg.bitrate_bps = nbps;
  s.cfg.congestion_cap_bps = 0;
  s.cfg.stream_scale_percent = nscale;
  s.cfg.prefer_hevc = nhevc;
  s.cfg.use_vdd = nvdd;
  s.cfg.extend_display = nextend;
  s.cfg.extend_placement = nplace;
  s.cfg.privacy_screen = npriv;
  s.cfg.enable_cursor_cache = ncache;
  s.cfg.redirect_audio = naudio;
  s.cfg.lock_on_disconnect = nlock;
  s.cfg.block_host_input = nblock_input;
  s.enable_cursor_cache.store(ncache);
  if (need_audio) {
    s.audio_dirty = true;
  }
  if (need_scale && !targeting_physical) {
    s.scale_dirty = true;
  }
  if (need_input_block) {
    s.input_block_dirty = true;
  }
  if (need_reinit) {
    s.config_dirty = true;
    s.force_idr = true;
  } else if (need_bitrate) {
    s.bitrate_dirty = true;
  }
}

void apply_bitrate_cap_msg(SessionShared& s, const uint8_t* payload, size_t len) {
  if (len < 4) return;
  uint32_t cap = std::clamp<uint32_t>(read_u32be(payload), 500000, 200000000);
  uint32_t pace_ms = (len >= 6) ? std::clamp<uint32_t>(read_u16be(payload + 4), 0, 80) : 0U;
  s.pace_delay_ms.store(pace_ms);
  std::lock_guard<std::mutex> lk(s.mu);
  if (s.cfg.congestion_cap_bps != cap) {
    s.cfg.congestion_cap_bps = cap;
    s.bitrate_dirty = true;
  }
}

void recv_loop(SessionShared& s) {
  MicrophoneSink microphone;
  auto mic_reply = [&s](uint32_t request, mic::MicrophoneStatus status) {
    uint8_t packet[5]{};
    write_u32be(packet, request);
    packet[4] = status;
    std::lock_guard<std::mutex> lk(s.send_mu);
    if (!send_packet(s.sock, MSG_MIC_STATUS, packet, sizeof(packet))) s.stop = true;
  };
  uint8_t hdr[5]{};
  std::vector<uint8_t> body;
  while (!s.stop.load()) {
    microphone.expire(GetTickCount64());
    if (microphone.active() || has_active_touch_contacts() || has_active_pen_state()) {
      ::fd_set rfds;
      FD_ZERO(&rfds);
      FD_SET(s.sock, &rfds);
      timeval tv{0, 30000}; // 30ms keepalive interval to prevent Win32 pointer injection ERROR_TIMEOUT (1460)
      int sel = ::select(0, &rfds, nullptr, nullptr, &tv);
      if (sel == 0) {
        tick_touch_keepalive();
        tick_pen_keepalive();
        continue;
      }
      if (sel < 0) {
        s.stop = true;
        break;
      }
    }
    if (!recv_exact(s.sock, hdr, sizeof(hdr))) {
      s.stop = true;
      break;
    }
    uint32_t msg_len = read_u32be(hdr);
    uint8_t msg_type = hdr[4];
    if (msg_len == 0 || msg_len > 16 * 1024 * 1024) {
      s.stop = true;
      break;
    }
    size_t payload_len = msg_len - 1;
    body.resize(payload_len);
    if (payload_len > 0 && !recv_exact(s.sock, body.data(), payload_len)) {
      s.stop = true;
      break;
    }

    DesktopRect rect;
    bool extend = false;
    uint32_t sw = 1920, sh = 1080;
    {
      std::lock_guard<std::mutex> lk(s.mu);
      rect = s.desktop_rect;
      extend = s.cfg.extend_display;
      sw = s.stream_w;
      sh = s.stream_h;
    }

    switch (msg_type) {
      case MSG_MIC_CONTROL:
      case MSG_MIC_FRAME:
        if (!extend) microphone.receive(msg_type, body, mic_reply);
        break;
      case MSG_HELLO:
      case MSG_SET_VIDEO_CONFIG:
        apply_video_config_msg(s, body.data(), body.size());
        if (body.size() >= 7 && (body[6] & CFG_FLAG_EXTEND_DISPLAY)) microphone.close();
        break;
      case MSG_SELECT_DISPLAY:
        apply_select_display_msg(s, body.data(), body.size());
        break;
      case MSG_SET_VIDEO_ENCODER:
        apply_set_encoder_msg(s, body.data(), body.size());
        break;
      case MSG_REQUEST_IDR:
        s.force_idr = true;
        break;
      case MSG_SET_BITRATE_CAP:
        apply_bitrate_cap_msg(s, body.data(), body.size());
        break;
      case MSG_KEY_EVENT:
        if (body.size() >= 3) {
          uint16_t sc = read_u16be(body.data());
          uint8_t kf = body[2];
          const bool is_down = (kf & KEY_FLAG_DOWN) != 0;
          const bool extended = (kf & KEY_FLAG_EXTENDED) != 0;
          track_remote_key_scancode(sc, is_down, extended);
          inject_key_scancode(
              sc,
              is_down,
              extended,
              (kf & KEY_FLAG_HAS_NUMLOCK) != 0,
              (kf & KEY_FLAG_NUMLOCK_ON) != 0);
          s.notify_caret_probe();
        }
        break;
      case MSG_MOUSE_MOVE:
        if (body.size() >= 4) {
          inject_mouse_move(rect, read_u16be(body.data()), read_u16be(body.data() + 2), sw, sh);
        }
        break;
      case MSG_MOUSE_BUTTON:
        if (body.size() >= 6) {
          inject_mouse_button(rect,
                              body[0],
                              body[1] != 0,
                              read_u16be(body.data() + 2),
                              read_u16be(body.data() + 4),
                              sw,
                              sh);
          if (body[1] == 0) {
            s.notify_caret_probe();
          }
        }
        break;
      case MSG_MOUSE_SCROLL:
        if (body.size() >= 4) {
          inject_mouse_scroll(read_i16be(body.data()), read_i16be(body.data() + 2));
        }
        break;
      case MSG_TOUCH_INPUT:
        if (!body.empty()) {
          const size_t count = std::min<size_t>(body[0], 10);
          if (count > 0 && body.size() >= 1 + count * 6) {
            std::vector<TouchContactEvent> contacts(count);
            for (size_t i = 0; i < count; ++i) {
              const size_t off = 1 + i * 6;
              contacts[i].id = body[off];
              contacts[i].phase = body[off + 1];
              contacts[i].x = read_u16be(body.data() + off + 2);
              contacts[i].y = read_u16be(body.data() + off + 4);
            }
            inject_touch_frame(rect, contacts.data(), contacts.size(), sw, sh);
          }
        }
        break;
      case MSG_PEN_INPUT:
        if (body.size() >= 12) {
          PenInputEvent pen{};
          pen.phase = body[0];
          pen.flags = body[1];
          pen.x = read_u16be(body.data() + 2);
          pen.y = read_u16be(body.data() + 4);
          pen.pressure = read_u16be(body.data() + 6);
          pen.tilt_x = static_cast<int8_t>(body[8]);
          pen.tilt_y = static_cast<int8_t>(body[9]);
          pen.rotation = read_u16be(body.data() + 10);
          if (body.size() >= 16) {
            const uint32_t ts = read_u32be(body.data() + 12);
            if (ts != 0) {
              pen.event_time_ms = ts;
              pen.has_event_time = true;
            }
          }
          inject_pen_event(rect, pen, sw, sh);
          if (pen.phase == PEN_PHASE_UP) {
            s.notify_caret_probe();
          }
        }
        break;
      case MSG_SPECIAL_ACTION:
        if (!body.empty()) {
          if (body[0] == SPECIAL_DISCONNECT_LOCK) {
            std::printf("[session] received explicit disconnect+lock signal\n");
            std::fflush(stdout);
            s.explicit_disconnect_lock = true;
            s.stop = true;
          } else if (body[0] == SPECIAL_EXTEND_DISCONNECT) {
            std::printf("[session] received explicit extend-display disconnect signal\n");
            std::fflush(stdout);
            s.explicit_extend_disconnect = true;
            s.stop = true;
          } else {
            inject_special_action(body[0]);
            s.notify_caret_probe();
          }
        }
        break;
      case MSG_UNLOCK_SESSION:
        dispatch_unlock_once(s, body.data(), body.size());
        break;
      case MSG_CLIPBOARD_TEXT:
        if (!body.empty() && s.clipboard_sync) {
          s.clipboard_sync->enqueue_remote_text(
              std::string_view(reinterpret_cast<const char*>(body.data()), body.size()));
        }
        break;
      case MSG_TEXT_INPUT:
        if (!body.empty() && body.size() <= kMaxTextInputUtf8Bytes) {
          inject_text_utf8(std::string_view(reinterpret_cast<const char*>(body.data()), body.size()));
          s.notify_caret_probe();
        }
        break;
      case MSG_IME_TOGGLE: {
        const uint8_t target_mode = body.empty() ? IME_MODE_UNKNOWN : body[0];
        s.request_ime_toggle(target_mode);
        break;
      }
      default:
        break;
    }
  }
  release_remote_held_modifiers();
  reset_touch_injection();
}

bool is_socket_closed_nonblock(SOCKET sock) {
  if (sock == INVALID_SOCKET) return true;
  ::fd_set rfds;
  FD_ZERO(&rfds);
  FD_SET(sock, &rfds);
  timeval zero_tv{0, 0};
  int sel = ::select(0, &rfds, nullptr, nullptr, &zero_tv);
  if (sel < 0) return true;
  if (sel > 0 && FD_ISSET(sock, &rfds)) {
    char peek = 0;
    int r = ::recv(sock, &peek, 1, MSG_PEEK);
    if (r <= 0) return true;
  }
  return false;
}

DisconnectOutcome handle_client(SOCKET client_sock, VirtualDisplayManager& vdd_mgr) {
  {
    std::lock_guard<std::mutex> lk(g_sock_mu);
    g_client_sock = client_sock;
  }
  int nodelay = 1;
  ::setsockopt(client_sock, IPPROTO_TCP, TCP_NODELAY, reinterpret_cast<const char*>(&nodelay), sizeof(nodelay));
  int sock_buf = 262144;
  ::setsockopt(client_sock, SOL_SOCKET, SO_SNDBUF, reinterpret_cast<const char*>(&sock_buf), sizeof(sock_buf));
  ::setsockopt(client_sock, SOL_SOCKET, SO_RCVBUF, reinterpret_cast<const char*>(&sock_buf), sizeof(sock_buf));

  if (!verify_client_auth(client_sock)) {
    std::fprintf(stderr, "[auth] rejected unauthenticated local client\n");
    std::fflush(stderr);
    std::lock_guard<std::mutex> lk(g_sock_mu);
    if (g_client_sock == client_sock) g_client_sock = INVALID_SOCKET;
    ::closesocket(client_sock);
    return DisconnectOutcome{};
  }
  std::printf("[main] client connected\n");
  std::fflush(stdout);
  const auto t_start = std::chrono::steady_clock::now();
  auto ms_since = [](std::chrono::steady_clock::time_point a, std::chrono::steady_clock::time_point b) -> long long {
    return std::chrono::duration_cast<std::chrono::milliseconds>(b - a).count();
  };

  HostAudioMuteGuard::restore_backup_if_present();

  SessionShared shared;
  shared.sock = client_sock;
  shared.cfg.encoder_pref = g_encoder_preference;

  // Give peer up to 800ms for MSG_HELLO, then drain immediately queued packets (e.g. MSG_UNLOCK_SESSION)
  // so unlock credentials are captured even if VDD setup takes a second or the socket closes early.
  for (int pkt_idx = 0; pkt_idx < 12; ++pkt_idx) {
    ::fd_set rfds;
    FD_ZERO(&rfds);
    FD_SET(client_sock, &rfds);
    timeval tv{0, pkt_idx == 0 ? 800000L : 30000L};
    if (::select(0, &rfds, nullptr, nullptr, &tv) <= 0) {
      break;
    }
    uint8_t hdr[5]{};
    if (!recv_exact(client_sock, hdr, sizeof(hdr))) {
      std::lock_guard<std::mutex> lk(g_sock_mu);
      if (g_client_sock == client_sock) g_client_sock = INVALID_SOCKET;
      ::closesocket(client_sock);
      return DisconnectOutcome{false, false, true};
    }
    uint32_t msg_len = read_u32be(hdr);
    if (msg_len >= 1 && msg_len <= 4096) {
      std::vector<uint8_t> body(msg_len - 1);
      if (body.empty() || recv_exact(client_sock, body.data(), body.size())) {
        if (hdr[4] == MSG_HELLO || hdr[4] == MSG_SET_VIDEO_CONFIG) {
          apply_video_config_msg(shared, body.data(), body.size());
        } else if (hdr[4] == MSG_SELECT_DISPLAY && !body.empty()) {
          apply_select_display_msg(shared, body.data(), body.size());
        } else if (hdr[4] == MSG_SET_VIDEO_ENCODER && !body.empty()) {
          apply_set_encoder_msg(shared, body.data(), body.size());
        } else if (hdr[4] == MSG_UNLOCK_SESSION && !body.empty()) {
          shared.pending_unlock_pw = std::move(body);
        } else if (hdr[4] == MSG_SPECIAL_ACTION && !body.empty() && body[0] == SPECIAL_DISCONNECT_LOCK) {
          std::lock_guard<std::mutex> lk(g_sock_mu);
          if (g_client_sock == client_sock) g_client_sock = INVALID_SOCKET;
          ::closesocket(client_sock);
          return DisconnectOutcome{false, true, true, false};
        } else if (hdr[4] == MSG_SPECIAL_ACTION && !body.empty() && body[0] == SPECIAL_EXTEND_DISCONNECT) {
          std::lock_guard<std::mutex> lk(g_sock_mu);
          if (g_client_sock == client_sock) g_client_sock = INVALID_SOCKET;
          ::closesocket(client_sock);
          return DisconnectOutcome{false, false, true, true};
        }
      }
    } else {
      break;
    }
  }

  StreamConfig active_cfg;
  {
    std::lock_guard<std::mutex> lk(shared.mu);
    shared.config_dirty = false;
    shared.bitrate_dirty = false;
    shared.audio_dirty = false;
    shared.scale_dirty = false;
    shared.input_block_dirty = false;
    shared.display_select_dirty = false;
    shared.encoder_dirty = false;
    active_cfg = shared.cfg;
  }

  auto resolve_target_display = [&](const StreamConfig& cfg,
                                    std::string& out_id,
                                    std::wstring& out_gdi,
                                    bool& out_is_vdd) {
    out_id.clear();
    out_gdi.clear();
    out_is_vdd = false;
    const bool force_vdd = cfg.extend_display || (cfg.use_vdd && cfg.privacy_screen);
    if (force_vdd) {
      if (vdd_mgr.is_active()) {
        out_id = "vdd";
        out_gdi = vdd_mgr.gdi_device();
        out_is_vdd = true;
      } else if (!cfg.extend_display && vdd_mgr.is_fallback_active() && !vdd_mgr.active_gdi_device().empty()) {
        out_id = "vdd";
        out_gdi = vdd_mgr.active_gdi_device();
        out_is_vdd = true;
      } else if (!cfg.extend_display) {
        std::wstring gdi;
        bool is_v = false;
        if (vdd_mgr.resolve_display_gdi("vdd", gdi, &is_v)) {
          out_id = "vdd";
          out_gdi = gdi;
          out_is_vdd = true;
        }
      }
      return;
    }
    if (cfg.has_display_select && !cfg.selected_display_id.empty()) {
      if (cfg.selected_display_id == "vdd") {
        if (vdd_mgr.is_active()) {
          out_id = "vdd";
          out_gdi = vdd_mgr.gdi_device();
          out_is_vdd = true;
          return;
        }
        if (vdd_mgr.is_fallback_active() && !vdd_mgr.active_gdi_device().empty()) {
          out_id = "vdd";
          out_gdi = vdd_mgr.active_gdi_device();
          out_is_vdd = true;
          return;
        }
        std::wstring gdi;
        bool is_v = false;
        if (vdd_mgr.resolve_display_gdi("vdd", gdi, &is_v)) {
          out_id = "vdd";
          out_gdi = gdi;
          out_is_vdd = true;
          return;
        }
      } else {
        std::wstring gdi;
        bool is_v = false;
        if (vdd_mgr.resolve_display_gdi(cfg.selected_display_id, gdi, &is_v) &&
            (!is_v || vdd_mgr.is_active() || vdd_mgr.is_fallback_active() || vdd_mgr.has_fallback_virtual_display())) {
          out_id = cfg.selected_display_id;
          out_gdi = gdi;
          out_is_vdd = is_v;
          return;
        }
      }
    }
    if (vdd_mgr.is_active()) {
      out_id = "vdd";
      out_gdi = vdd_mgr.gdi_device();
      out_is_vdd = true;
      return;
    }
    if (cfg.use_vdd && vdd_mgr.is_fallback_active() && !vdd_mgr.active_gdi_device().empty()) {
      out_id = "vdd";
      out_gdi = vdd_mgr.active_gdi_device();
      out_is_vdd = true;
      return;
    }
    auto list = vdd_mgr.enumerate_displays(false);
    if (cfg.use_vdd) {
      for (const auto& d : list) {
        if (d.is_virtual) {
          out_id = d.id;
          out_gdi = d.gdi_device;
          out_is_vdd = true;
          return;
        }
      }
    }
    for (const auto& d : list) {
      if (!d.is_virtual && d.is_primary) {
        out_id = d.id;
        out_gdi = d.gdi_device;
        return;
      }
    }
    for (const auto& d : list) {
      if (!d.is_virtual) {
        out_id = d.id;
        out_gdi = d.gdi_device;
        return;
      }
    }
    if (!list.empty()) {
      out_id = list.front().id;
      out_gdi = list.front().gdi_device;
      out_is_vdd = list.front().is_virtual;
    }
  };

  const auto t_hello = std::chrono::steady_clock::now();
  // Defer physical display backup recovery until after MSG_HELLO so upgrade reconnects that
  // immediately re-enable VDD do not waste seconds restoring physical monitors and switching back.
  if (!active_cfg.use_vdd && !vdd_mgr.is_active() && !vdd_mgr.is_fallback_active()) {
    VirtualDisplayManager::restore_backup_if_present();
    vdd_mgr.release_stale_keeper_display_if_any();
  }

  std::wstring preferred_gdi;
  std::string active_display_id;
  bool active_target_is_vdd = false;
  bool vdd_pending_activate = false;
  bool fallback_pending_resize = false;
  bool dpi_pending_apply = false;
  bool topology_just_switched = false;
  if (active_cfg.use_vdd) {
    bool was_active = vdd_mgr.is_active();
    DesktopRect vdd_rect{};
    std::wstring vdd_gdi;
    if (was_active || VirtualDisplayManager::ensure_driver_ready_with_recovery()) {
      bool vdd_ok = was_active
                        ? vdd_mgr.reconfigure(active_cfg.width,
                                              active_cfg.height,
                                              active_cfg.fps,
                                              active_cfg.privacy_screen,
                                              vdd_gdi,
                                              vdd_rect,
                                              active_cfg.extend_display,
                                              active_cfg.extend_placement)
                        : vdd_mgr.activate(active_cfg.width,
                                           active_cfg.height,
                                           active_cfg.fps,
                                           active_cfg.privacy_screen,
                                           vdd_gdi,
                                           vdd_rect,
                                           active_cfg.extend_display,
                                           active_cfg.extend_placement);
      if (vdd_ok) {
        preferred_gdi = vdd_gdi;
        topology_just_switched = !was_active;
      } else {
        vdd_pending_activate = true;
        std::fprintf(stderr, "[vdd] initial virtual display activation deferred until desktop unlocks\n");
      }
    } else if (active_cfg.extend_display) {
      std::fprintf(stderr, "[extend] ParsecVDA unavailable; skipping fallback resize to preserve physical monitors\n");
    } else if (should_use_fallback_vdd_for_cfg(active_cfg, vdd_mgr.has_fallback_virtual_display())) {
      bool fb_changed = false;
      bool fb_ok = vdd_mgr.is_fallback_active()
                       ? vdd_mgr.reconfigure_fallback(active_cfg.width, active_cfg.height, active_cfg.fps, vdd_gdi, vdd_rect, &fb_changed)
                       : vdd_mgr.activate_fallback(active_cfg.width, active_cfg.height, active_cfg.fps, vdd_gdi, vdd_rect, &fb_changed);
      if (fb_ok) {
        preferred_gdi = vdd_gdi;
        topology_just_switched = fb_changed;
      } else if (!VirtualDisplayManager::is_default_desktop_active()) {
        fallback_pending_resize = true;
        std::fprintf(stderr, "[vdd] fallback display resize deferred until desktop unlocks\n");
      }
    }
  } else if (vdd_mgr.is_active() || vdd_mgr.is_fallback_active()) {
    vdd_mgr.deactivate();
  }

  const auto t_vdd = std::chrono::steady_clock::now();
  auto sync_privacy_cursor_confine = [&]() {
    if (active_cfg.use_vdd && active_cfg.privacy_screen && vdd_mgr.is_privacy_curtain_active() && vdd_mgr.is_active()) {
      const std::wstring& dev = vdd_mgr.gdi_device();
      DEVMODEW dm{};
      dm.dmSize = sizeof(dm);
      if (!dev.empty() && ::EnumDisplaySettingsW(dev.c_str(), ENUM_CURRENT_SETTINGS, &dm) &&
          dm.dmPelsWidth > 0 && dm.dmPelsHeight > 0) {
        RECT confine{
            dm.dmPosition.x,
            dm.dmPosition.y,
            dm.dmPosition.x + static_cast<LONG>(dm.dmPelsWidth),
            dm.dmPosition.y + static_cast<LONG>(dm.dmPelsHeight),
        };
        set_host_cursor_confine(true, confine);
        return;
      }
    }
    set_host_cursor_confine(false, RECT{});
  };
  vdd_mgr.sync_keeper_policy(
      active_cfg.privacy_screen,
      active_cfg.extend_display,
      active_cfg.lock_on_disconnect,
      ldq::vdd_keeper::kDefaultGraceMs,
      active_cfg.width,
      active_cfg.height,
      active_cfg.fps,
      active_cfg.lock_on_disconnect && !active_cfg.extend_display,
      vdd_mgr.is_privacy_curtain_active());
  sync_privacy_cursor_confine();
  resolve_target_display(active_cfg, active_display_id, preferred_gdi, active_target_is_vdd);
  uint32_t init_req_w = active_cfg.width;
  uint32_t init_req_h = active_cfg.height;
  if (active_cfg.has_display_select && !active_cfg.extend_display && !active_target_is_vdd && !active_display_id.empty()) {
    std::wstring phys_gdi;
    if (vdd_mgr.apply_physical_display_mode(
            active_display_id, active_cfg.display_override_w, active_cfg.display_override_h, active_cfg.fps, phys_gdi)) {
      if (!phys_gdi.empty()) preferred_gdi = phys_gdi;
    }
    (void)vdd_mgr.apply_physical_display_scale(active_display_id, active_cfg.display_override_scale);
    init_req_w = active_cfg.display_override_w;
    init_req_h = active_cfg.display_override_h;
  } else {
    dpi_pending_apply = (active_cfg.stream_scale_percent > 0);
    if (active_cfg.stream_scale_percent > 0 && !vdd_pending_activate && !fallback_pending_resize) {
      const std::wstring& active_dev = !preferred_gdi.empty() ? preferred_gdi : vdd_mgr.active_gdi_device();
      if (vdd_mgr.apply_display_scale_percent(
              active_dev.empty() ? nullptr : active_dev.c_str(),
              active_cfg.stream_scale_percent)) {
        dpi_pending_apply = false;
      }
    }
  }
  const auto t_scale = std::chrono::steady_clock::now();
  shared.vdd_active.store(vdd_mgr.is_active());
  shared.unlock_settle_ms.store(topology_just_switched ? 750U : 150U);

  if (is_socket_closed_nonblock(client_sock) || g_shutdown_requested.load()) {
    std::lock_guard<std::mutex> lk(g_sock_mu);
    if (g_client_sock == client_sock) g_client_sock = INVALID_SOCKET;
    ::closesocket(client_sock);
    return DisconnectOutcome{false, false, true};
  }

  const bool init_force_cpu_cap = (active_cfg.encoder_pref == "cpu");
  DxgiCapturer capturer;
  if (!capturer.init(init_req_w, init_req_h, false, preferred_gdi.empty() ? nullptr : preferred_gdi.c_str(), init_force_cpu_cap, active_cfg.encoder_pref)) {
    std::fprintf(stderr, "[session] DXGI capturer init failed\n");
    std::lock_guard<std::mutex> lk(g_sock_mu);
    if (g_client_sock == client_sock) g_client_sock = INVALID_SOCKET;
    ::closesocket(client_sock);
    return DisconnectOutcome{false, false, true};
  }
  {
    std::string live_id = vdd_mgr.resolve_display_id_for_gdi(capturer.active_gdi_device());
    if (!live_id.empty()) {
      active_display_id = live_id;
      active_target_is_vdd = (live_id == "vdd");
    }
  }

  const auto t_cap = std::chrono::steady_clock::now();
  ScopedThreadCaptureBoost capture_boost;
  struct ScopedPriorityReset {
    ~ScopedPriorityReset() { configure_streamer_power_and_priority(false); }
  } prio_reset;

  MfEncoder encoder;
  if (!encoder.init(capturer.nv12_texture() ? capturer.device() : nullptr,
                    capturer.stream_width(),
                    capturer.stream_height(),
                    active_cfg.fps,
                    active_cfg.effective_bitrate_bps(),
                    active_cfg.prefer_hevc,
                    active_cfg.encoder_pref)) {
    std::fprintf(stderr, "[session] MF encoder init failed\n");
    std::lock_guard<std::mutex> lk(g_sock_mu);
    if (g_client_sock == client_sock) g_client_sock = INVALID_SOCKET;
    ::closesocket(client_sock);
    return DisconnectOutcome{false, false, true};
  }
  configure_streamer_power_and_priority(encoder.is_hardware());

  const auto t_enc = std::chrono::steady_clock::now();
  {
    std::lock_guard<std::mutex> lk(shared.mu);
    shared.capture_w = capturer.capture_width();
    shared.capture_h = capturer.capture_height();
    shared.stream_w = capturer.stream_width();
    shared.stream_h = capturer.stream_height();
    shared.desktop_rect = capturer.desktop_rect();
  }

  auto push_display_list = [&](bool force) {
    if (active_cfg.extend_display) return true;
    const bool hide_phys = active_cfg.use_vdd && active_cfg.privacy_screen && vdd_mgr.is_active();
    auto displays = vdd_mgr.enumerate_displays(hide_phys);
    std::string live_id = vdd_mgr.resolve_display_id_for_gdi(capturer.active_gdi_device());
    if (!live_id.empty()) {
      active_display_id = live_id;
      active_target_is_vdd = (live_id == "vdd");
    }
    return send_display_list_if_changed(shared, active_display_id, displays, force);
  };

  // Enumerate available encoders off the critical startup path (takes ~600ms+ on dual-GPU hosts)
  // so the first video frame is never delayed by settings-UI metadata discovery.
  std::mutex enc_inv_mu;
  EncoderInventory encoder_inventory;
  std::atomic<bool> enc_inv_ready{false};
  struct ScopedEncEnumJoin {
    std::thread worker;
    ~ScopedEncEnumJoin() {
      if (worker.joinable()) worker.join();
    }
  } enc_enum_guard;
  enc_enum_guard.worker = std::thread([&enc_inv_mu, &encoder_inventory, &enc_inv_ready, t_start, ms_since]() {
    const HRESULT hr = ::CoInitializeEx(nullptr, COINIT_MULTITHREADED);
    const auto t_e0 = std::chrono::steady_clock::now();
    EncoderInventory inv = enumerate_available_encoders();
    const auto t_e1 = std::chrono::steady_clock::now();
    if (SUCCEEDED(hr)) ::CoUninitialize();
    {
      std::lock_guard<std::mutex> lk(enc_inv_mu);
      encoder_inventory = std::move(inv);
    }
    enc_inv_ready.store(true);
    std::printf("[startup-timing] enc_enum=%lldms (ready_at=%lldms)\n",
                ms_since(t_e0, t_e1), ms_since(t_start, t_e1));
    std::fflush(stdout);
  });
  bool enc_list_initial_pushed = false;
  auto push_encoder_list = [&](bool force) {
    if (!enc_inv_ready.load()) {
      return true;
    }
    EncoderInventory inv_copy;
    {
      std::lock_guard<std::mutex> lk(enc_inv_mu);
      inv_copy = encoder_inventory;
    }
    const bool do_force = force || !enc_list_initial_pushed;
    if (send_encoder_list_if_changed(shared, inv_copy, active_cfg.encoder_pref, encoder, do_force)) {
      enc_list_initial_pushed = true;
      return true;
    }
    return false;
  };

  auto is_discrete_target = [&]() -> bool {
    return !vdd_mgr.is_active() || (active_cfg.has_display_select && !active_target_is_vdd);
  };

  if (!send_video_info(shared, capturer, encoder, is_discrete_target())) {
    std::lock_guard<std::mutex> lk(g_sock_mu);
    if (g_client_sock == client_sock) g_client_sock = INVALID_SOCKET;
    ::closesocket(client_sock);
    return DisconnectOutcome{false, false, true};
  }
  const auto t_info = std::chrono::steady_clock::now();
  std::printf("[startup-timing] hello=%lldms vdd=%lldms scale=%lldms cap=%lldms enc=%lldms send_info=%lldms total=%lldms\n",
              ms_since(t_start, t_hello),
              ms_since(t_hello, t_vdd),
              ms_since(t_vdd, t_scale),
              ms_since(t_scale, t_cap),
              ms_since(t_cap, t_enc),
              ms_since(t_enc, t_info),
              ms_since(t_start, t_info));
  std::fflush(stdout);
  (void)push_display_list(true);
  (void)push_encoder_list(true);

  if (!shared.pending_unlock_pw.empty()) {
    dispatch_unlock_once(shared, shared.pending_unlock_pw.data(), shared.pending_unlock_pw.size());
    ::SecureZeroMemory(shared.pending_unlock_pw.data(), shared.pending_unlock_pw.size());
    shared.pending_unlock_pw.clear();
  }

  std::thread rx_thread([&]() {
    ::SetThreadPriority(::GetCurrentThread(), THREAD_PRIORITY_ABOVE_NORMAL);
    const HRESULT hr = ::CoInitializeEx(nullptr, COINIT_MULTITHREADED);
    recv_loop(shared);
    if (SUCCEEDED(hr)) ::CoUninitialize();
  });
  std::thread caret_thread([&]() { caret_probe_loop(shared); });

  ClipboardSyncSession clipboard_session;
  shared.clipboard_sync = &clipboard_session;
  clipboard_session.start([&shared](const uint8_t* data, size_t len) {
    return send_clipboard_text(shared, data, len);
  });

  AudioStreamSession audio_session;
  auto sync_audio_session = [&](bool enable_audio) {
    if (enable_audio && !audio_session.is_running()) {
      audio_session.start([&shared](uint8_t msg_type, const uint8_t* data, size_t len) {
        return send_audio_packet(shared, msg_type, data, len);
      });
    } else if (!enable_audio && audio_session.is_running()) {
      audio_session.stop();
    }
  };
  sync_audio_session(active_cfg.redirect_audio);

  struct ScopedHostInputReset {
    ~ScopedHostInputReset() {
      set_host_cursor_confine(false, RECT{});
      set_host_input_blocked(false);
    }
  } host_input_reset;
  auto last_input_block_retry = std::chrono::steady_clock::now();
  auto sync_host_input_blocker = [&](bool want_block) {
    const bool was_hooked = is_host_input_blocked();
    const bool now_hooked = set_host_input_blocked(want_block);
    if (want_block != was_hooked || now_hooked != was_hooked) {
      std::printf("[input] host physical input lock: desired=%d hooked=%d\n",
                  want_block ? 1 : 0, now_hooked ? 1 : 0);
      std::fflush(stdout);
    }
  };
  sync_host_input_blocker(active_cfg.block_host_input);

  uint32_t frame_seq = 0;
  int warmup_frames = 8;
  bool logged_first_frame = false;
  auto session_start = std::chrono::steady_clock::now();
  auto next_encode_at = session_start;
  auto last_encoded_at = session_start - std::chrono::seconds(1);
  auto last_real_dirty_at = session_start;
  auto last_prime_try = session_start - std::chrono::milliseconds(80);
  auto last_vdd_retry = session_start;
  auto last_vdd_heal_at = session_start - std::chrono::seconds(10);
  auto last_perf_log = session_start;
  auto last_cursor_metrics_check = session_start;
  auto last_display_list_check = session_start;
  auto last_encoder_list_check = session_start;
  int vdd_pending_fails = 0;
  int vdd_heal_attempts = 0;
  int vdd_drift_streak = 0;
  bool prev_default_desktop = VirtualDisplayManager::is_default_desktop_active();
  auto default_desktop_since = session_start;
  bool need_recovery_idr = false;
  int perf_enc_frames = 0, perf_empty_frames = 0, perf_cursor_pkts = 0;
  double perf_enc_ms_sum = 0.0, perf_enc_ms_max = 0.0;
  uint64_t bound_capture_gen = capturer.capture_generation();

  auto finalize_rebound_capture = [&](const StreamConfig& cfg) {
    if (encoder.reconfigure(capturer.nv12_texture() ? capturer.device() : nullptr,
                            capturer.stream_width(),
                            capturer.stream_height(),
                            cfg.fps,
                            cfg.effective_bitrate_bps(),
                            cfg.prefer_hevc,
                            cfg.encoder_pref)) {
      bound_capture_gen = capturer.capture_generation();
      configure_streamer_power_and_priority(encoder.is_hardware());
      active_cfg = cfg;
      shared.vdd_active.store(vdd_mgr.is_active());
      {
        std::lock_guard<std::mutex> lk(shared.mu);
        shared.capture_w = capturer.capture_width();
        shared.capture_h = capturer.capture_height();
        shared.stream_w = capturer.stream_width();
        shared.stream_h = capturer.stream_height();
        shared.desktop_rect = capturer.desktop_rect();
      }
      send_video_info(shared, capturer, encoder, !vdd_mgr.is_active() || (cfg.has_display_select && !active_target_is_vdd));
      (void)push_display_list(true);
      (void)push_encoder_list(false);
      warmup_frames = 8;
      logged_first_frame = false;
      next_encode_at = std::chrono::steady_clock::now();
      last_encoded_at = next_encode_at - std::chrono::seconds(1);
      last_real_dirty_at = next_encode_at;
      last_prime_try = next_encode_at - std::chrono::milliseconds(80);
    }
  };
  auto sync_capture_binding_if_changed = [&](const char* reason) {
    const uint64_t cur_gen = capturer.capture_generation();
    if (cur_gen != bound_capture_gen && capturer.is_ready()) {
      std::fprintf(stderr,
                   "[session] capture rebound internally (%s gen %llu -> %llu, %ux%u); reconfiguring encoder\n",
                   reason,
                   static_cast<unsigned long long>(bound_capture_gen),
                   static_cast<unsigned long long>(cur_gen),
                   capturer.stream_width(),
                   capturer.stream_height());
      finalize_rebound_capture(active_cfg);
      return true;
    }
    return false;
  };

  while (!shared.stop.load() && !g_shutdown_requested.load()) {
    bool do_reinit = false;
    bool do_bitrate = false;
    bool do_audio = false;
    bool do_scale = false;
    bool do_input_block = false;
    bool do_display_select = false;
    bool do_encoder = false;
    StreamConfig next_cfg;
    {
      std::lock_guard<std::mutex> lk(shared.mu);
      if (shared.audio_dirty) {
        do_audio = true;
        shared.audio_dirty = false;
        next_cfg = shared.cfg;
      }
      if (shared.scale_dirty) {
        do_scale = true;
        shared.scale_dirty = false;
        next_cfg = shared.cfg;
      }
      if (shared.input_block_dirty) {
        do_input_block = true;
        shared.input_block_dirty = false;
        next_cfg = shared.cfg;
      }
      if (shared.display_select_dirty) {
        do_display_select = true;
        shared.display_select_dirty = false;
        next_cfg = shared.cfg;
      }
      if (shared.encoder_dirty) {
        do_encoder = true;
        shared.encoder_dirty = false;
        next_cfg = shared.cfg;
      }
      if (shared.config_dirty) {
        do_reinit = true;
        shared.config_dirty = false;
        shared.bitrate_dirty = false;
        next_cfg = shared.cfg;
      } else if (shared.bitrate_dirty) {
        do_bitrate = true;
        shared.bitrate_dirty = false;
        next_cfg = shared.cfg;
      }
    }
    bool capture_pipeline_changed = false;
    if (do_encoder || do_reinit) {
      capture_pipeline_changed = !capturer.sync_encoder_preference_without_reinit(next_cfg.encoder_pref);
    }
    if (do_encoder && !do_reinit) {
      if (capture_pipeline_changed) {
        do_reinit = true;
      } else if (next_cfg.encoder_pref != active_cfg.encoder_pref) {
        finalize_rebound_capture(next_cfg);
        std::printf("[session] encoder hot-switched cleanly: pref=\"%s\" active=\"%s\" codec=%s hw=%d\n",
                    active_cfg.encoder_pref.c_str(),
                    encoder.encoder_friendly_name().c_str(),
                    encoder.is_hevc() ? "HEVC" : "H264",
                    encoder.is_hardware() ? 1 : 0);
        std::fflush(stdout);
      }
    }
    if (do_audio) {
      active_cfg.redirect_audio = next_cfg.redirect_audio;
      sync_audio_session(active_cfg.redirect_audio);
    }
    if (do_input_block) {
      active_cfg.block_host_input = next_cfg.block_host_input;
      sync_host_input_blocker(active_cfg.block_host_input);
    } else if (active_cfg.block_host_input && !is_host_input_blocked()) {
      auto now_blk = std::chrono::steady_clock::now();
      if (now_blk - last_input_block_retry >= std::chrono::milliseconds(1000)) {
        last_input_block_retry = now_blk;
        if (VirtualDisplayManager::is_default_desktop_active()) {
          sync_host_input_blocker(true);
        }
      }
    }
    if (do_scale && !do_reinit) {
      if (!active_cfg.has_display_select || active_target_is_vdd) {
        active_cfg.stream_scale_percent = next_cfg.stream_scale_percent;
        const std::wstring& active_dev = vdd_mgr.active_gdi_device();
        const wchar_t* dev_name = active_dev.empty() ? nullptr : active_dev.c_str();
        dpi_pending_apply = (active_cfg.stream_scale_percent > 0) &&
                            !vdd_mgr.apply_display_scale_percent(dev_name, active_cfg.stream_scale_percent);
        if (active_cfg.stream_scale_percent == 0) {
          vdd_mgr.apply_display_scale_percent(dev_name, 0);
          dpi_pending_apply = false;
        }
        (void)push_display_list(false);
      }
    }

    if (do_reinit) {
      auto t_reinit_start = std::chrono::steady_clock::now();
      vdd_pending_fails = 0;
      vdd_heal_attempts = 0;
      uint32_t cur_vdd_w = 0, cur_vdd_h = 0;
      (void)vdd_mgr.query_active_mode_size(cur_vdd_w, cur_vdd_h);
      const bool next_wants_physical =
          next_cfg.has_display_select && !next_cfg.extend_display &&
          (!next_cfg.use_vdd ||
           (!next_cfg.privacy_screen && !next_cfg.selected_display_id.empty() && next_cfg.selected_display_id != "vdd"));
      const bool active_res_drifted = !next_wants_physical && has_effective_resolution_drift(
          next_cfg.width, next_cfg.height,
          capturer.capture_width(), capturer.capture_height(),
          capturer.stream_width(), capturer.stream_height(),
          cur_vdd_w, cur_vdd_h);
      bool vdd_changed = (next_cfg.use_vdd != active_cfg.use_vdd) ||
                         (next_cfg.extend_display != active_cfg.extend_display) ||
                         (next_cfg.extend_display && next_cfg.extend_placement != active_cfg.extend_placement) ||
                         (next_cfg.privacy_screen != active_cfg.privacy_screen) ||
                         ((vdd_mgr.is_active() || vdd_mgr.is_fallback_active()) && !next_wants_physical &&
                          (next_cfg.width != active_cfg.width ||
                           next_cfg.height != active_cfg.height ||
                           next_cfg.fps != active_cfg.fps ||
                           active_res_drifted)) ||
                         (vdd_mgr.is_fallback_active() && next_wants_physical) ||
                         (next_cfg.use_vdd && !next_wants_physical && !vdd_mgr.is_active() && !vdd_mgr.is_fallback_active());
      bool cap_ok = false;
      const bool next_force_cpu_cap = (next_cfg.encoder_pref == "cpu");
      if (vdd_changed || do_display_select || capture_pipeline_changed) {
        std::wstring next_gdi;
        capturer.release_capture_resources();
        if (vdd_changed) {
          if (next_cfg.use_vdd) {
            DesktopRect vrect{};
            if (vdd_mgr.is_active() || VirtualDisplayManager::ensure_driver_ready_with_recovery()) {
              fallback_pending_resize = false;
              if (vdd_mgr.reconfigure(next_cfg.width,
                                      next_cfg.height,
                                      next_cfg.fps,
                                      next_cfg.privacy_screen,
                                      next_gdi,
                                      vrect,
                                      next_cfg.extend_display,
                                      next_cfg.extend_placement)) {
                vdd_pending_activate = false;
              } else {
                vdd_pending_activate = true;
              }
            } else if (next_cfg.extend_display) {
              vdd_pending_activate = false;
              fallback_pending_resize = false;
              std::fprintf(stderr, "[extend] ParsecVDA unavailable during reinit; keeping physical monitors intact\n");
            } else if (should_use_fallback_vdd_for_cfg(next_cfg, vdd_mgr.has_fallback_virtual_display())) {
              vdd_pending_activate = false;
              bool fb_changed = false;
              const bool persist_xml = next_cfg.has_display_select && next_cfg.display_override_w > 0 && next_cfg.display_override_h > 0;
              bool fb_ok = vdd_mgr.is_fallback_active()
                               ? vdd_mgr.reconfigure_fallback(next_cfg.width, next_cfg.height, next_cfg.fps, next_gdi, vrect, &fb_changed, persist_xml)
                               : vdd_mgr.activate_fallback(next_cfg.width, next_cfg.height, next_cfg.fps, next_gdi, vrect, &fb_changed, true);
              fallback_pending_resize = !fb_ok && !VirtualDisplayManager::is_default_desktop_active();
            } else if (vdd_mgr.is_fallback_active()) {
              fallback_pending_resize = false;
              vdd_mgr.deactivate();
            }
          } else {
            vdd_pending_activate = false;
            fallback_pending_resize = false;
            vdd_mgr.deactivate();
          }
        }

        std::string next_disp_id;
        bool next_is_vdd = false;
        resolve_target_display(next_cfg, next_disp_id, next_gdi, next_is_vdd);
        uint32_t cap_req_w = next_cfg.width;
        uint32_t cap_req_h = next_cfg.height;
        if (next_cfg.has_display_select && !next_cfg.extend_display && !next_is_vdd && !next_disp_id.empty()) {
          std::wstring phys_gdi;
          if (vdd_mgr.apply_physical_display_mode(
                  next_disp_id, next_cfg.display_override_w, next_cfg.display_override_h, next_cfg.fps, phys_gdi)) {
            if (!phys_gdi.empty()) next_gdi = phys_gdi;
          }
          (void)vdd_mgr.apply_physical_display_scale(next_disp_id, next_cfg.display_override_scale);
          cap_req_w = next_cfg.display_override_w;
          cap_req_h = next_cfg.display_override_h;
        }
        active_display_id = next_disp_id;
        active_target_is_vdd = next_is_vdd;
        cap_ok = capturer.init(cap_req_w, cap_req_h, false, next_gdi.empty() ? nullptr : next_gdi.c_str(), next_force_cpu_cap, next_cfg.encoder_pref);
      } else {
        uint32_t upd_w = (next_cfg.has_display_select && !active_target_is_vdd) ? next_cfg.display_override_w : next_cfg.width;
        uint32_t upd_h = (next_cfg.has_display_select && !active_target_is_vdd) ? next_cfg.display_override_h : next_cfg.height;
        cap_ok = capturer.update_output_size(upd_w, upd_h);
      }

      if (cap_ok) {
        finalize_rebound_capture(next_cfg);
        auto reinit_ms = std::chrono::duration_cast<std::chrono::milliseconds>(
                             std::chrono::steady_clock::now() - t_reinit_start)
                             .count();
        std::printf("[session] config reinit complete (disp=%s cap=%ux%u stream=%ux%u, took=%lldms)\n",
                    active_display_id.c_str(),
                    capturer.capture_width(), capturer.capture_height(),
                    capturer.stream_width(), capturer.stream_height(),
                    static_cast<long long>(reinit_ms));
        std::fflush(stdout);
        vdd_mgr.sync_keeper_policy(
            active_cfg.privacy_screen,
            active_cfg.extend_display,
            active_cfg.lock_on_disconnect,
            ldq::vdd_keeper::kDefaultGraceMs,
            active_cfg.width,
            active_cfg.height,
            active_cfg.fps,
            active_cfg.lock_on_disconnect && !active_cfg.extend_display,
            vdd_mgr.is_privacy_curtain_active());
        sync_privacy_cursor_confine();
        if (!active_cfg.has_display_select || active_target_is_vdd) {
          if (active_cfg.stream_scale_percent > 0 && !fallback_pending_resize) {
            const std::wstring& active_dev = vdd_mgr.active_gdi_device();
            const wchar_t* dev_name = active_dev.empty() ? nullptr : active_dev.c_str();
            dpi_pending_apply = !vdd_mgr.apply_display_scale_percent(dev_name, active_cfg.stream_scale_percent);
          } else if (do_scale || (do_display_select && active_target_is_vdd && active_cfg.stream_scale_percent == 0)) {
            vdd_mgr.apply_display_scale_percent(nullptr, 0);
            dpi_pending_apply = false;
          }
          (void)push_display_list(false);
        }
      }
    } else if (do_bitrate) {
      active_cfg.bitrate_bps = next_cfg.bitrate_bps;
      active_cfg.congestion_cap_bps = next_cfg.congestion_cap_bps;
      encoder.set_bitrate(active_cfg.effective_bitrate_bps());
    } else if (fallback_pending_resize && !vdd_mgr.is_active()) {
      auto now_vdd = std::chrono::steady_clock::now();
      auto retry_interval = (vdd_pending_fails > 0) ? std::chrono::milliseconds(1200) : std::chrono::milliseconds(300);
      if (now_vdd - last_vdd_retry >= retry_interval) {
        last_vdd_retry = now_vdd;
        if (VirtualDisplayManager::is_default_desktop_active()) {
          capturer.release_capture_resources();
          DesktopRect vrect{};
          std::wstring next_gdi;
          bool fb_changed = false;
          if (vdd_mgr.activate_fallback(active_cfg.width, active_cfg.height, active_cfg.fps, next_gdi, vrect, &fb_changed)) {
            fallback_pending_resize = false;
            vdd_pending_fails = 0;
            if (active_cfg.stream_scale_percent > 0) {
              dpi_pending_apply = !vdd_mgr.apply_display_scale_percent(
                  next_gdi.empty() ? nullptr : next_gdi.c_str(),
                  active_cfg.stream_scale_percent);
            }
            if (capturer.init(active_cfg.width, active_cfg.height, false, next_gdi.empty() ? nullptr : next_gdi.c_str(), active_cfg.encoder_pref == "cpu", active_cfg.encoder_pref)) {
              finalize_rebound_capture(active_cfg);
            }
          } else {
            if (capturer.init(active_cfg.width, active_cfg.height, false, nullptr, active_cfg.encoder_pref == "cpu", active_cfg.encoder_pref)) {
              finalize_rebound_capture(active_cfg);
            }
            if (++vdd_pending_fails >= 6) {
              fallback_pending_resize = false;
              std::fprintf(stderr, "[vdd] fallback display resize failed repeatedly on Default desktop; staying on active mode\n");
            }
          }
        }
      }
    } else if (vdd_pending_activate && !vdd_mgr.is_active()) {
      auto now_vdd = std::chrono::steady_clock::now();
      auto retry_interval = (vdd_pending_fails > 0) ? std::chrono::milliseconds(1200) : std::chrono::milliseconds(300);
      if (now_vdd - last_vdd_retry >= retry_interval) {
        last_vdd_retry = now_vdd;
        if (VirtualDisplayManager::is_open_cooldown_active()) {
          vdd_pending_activate = false;
          std::fprintf(stderr, "[vdd] virtual display driver open recently timed out; keeping physical/fallback capture without stall\n");
        } else if (VirtualDisplayManager::is_default_desktop_active()) {
          capturer.release_capture_resources();
          DesktopRect vrect{};
          std::wstring next_gdi;
          if (vdd_mgr.activate(active_cfg.width,
                               active_cfg.height,
                               active_cfg.fps,
                               active_cfg.privacy_screen,
                               next_gdi,
                               vrect,
                               active_cfg.extend_display,
                               active_cfg.extend_placement)) {
            vdd_pending_activate = false;
            vdd_pending_fails = 0;
            vdd_mgr.sync_keeper_policy(
                active_cfg.privacy_screen,
                active_cfg.extend_display,
                active_cfg.lock_on_disconnect,
                ldq::vdd_keeper::kDefaultGraceMs,
                active_cfg.width,
                active_cfg.height,
                active_cfg.fps,
                active_cfg.lock_on_disconnect && !active_cfg.extend_display,
                vdd_mgr.is_privacy_curtain_active());
            sync_privacy_cursor_confine();
            if (active_cfg.stream_scale_percent > 0) {
              dpi_pending_apply = !vdd_mgr.apply_display_scale_percent(
                  next_gdi.empty() ? nullptr : next_gdi.c_str(),
                  active_cfg.stream_scale_percent);
            }
            if (capturer.init(active_cfg.width, active_cfg.height, false, next_gdi.empty() ? nullptr : next_gdi.c_str(), active_cfg.encoder_pref == "cpu", active_cfg.encoder_pref)) {
              finalize_rebound_capture(active_cfg);
            }
          } else {
            if (capturer.init(active_cfg.width, active_cfg.height, false, nullptr, active_cfg.encoder_pref == "cpu", active_cfg.encoder_pref)) {
              finalize_rebound_capture(active_cfg);
            }
            if (VirtualDisplayManager::is_open_cooldown_active()) {
              vdd_pending_activate = false;
              std::fprintf(stderr, "[vdd] virtual display driver open timed out during retry; staying on physical monitor\n");
            } else if (++vdd_pending_fails >= 6) {
              vdd_pending_activate = false;
              std::fprintf(stderr, "[vdd] virtual display activation failed repeatedly on Default desktop; staying on physical primary monitor\n");
            }
          }
        }
      }
    } else if (active_cfg.use_vdd && vdd_mgr.is_active()) {
      auto now_vdd = std::chrono::steady_clock::now();
      auto poll_interval = (vdd_drift_streak > 0 || (now_vdd - default_desktop_since < std::chrono::milliseconds(3000)))
                               ? std::chrono::milliseconds(550)
                               : std::chrono::milliseconds(1200);
      if (now_vdd - last_vdd_retry >= poll_interval) {
        last_vdd_retry = now_vdd;
        const bool cur_default = VirtualDisplayManager::is_default_desktop_active();
        if (cur_default && !prev_default_desktop) {
          default_desktop_since = now_vdd;
          vdd_drift_streak = 0;
        }
        prev_default_desktop = cur_default;
        if (cur_default) {
          if (active_cfg.privacy_screen && vdd_mgr.is_privacy_active()) {
            vdd_mgr.clamp_offscreen_windows_if_privacy();
          }
          // Allow Windows DWM/GPU 1.0s after Winlogon->Default logon transition before checking
          // topology drift, and require 2 consecutive checks to avoid re-plugging ParsecVDA on transient ticks.
          const auto heal_backoff = std::chrono::seconds(vdd_heal_attempts >= 2 ? 6 : 2);
          if (vdd_heal_attempts < 3 &&
              (now_vdd - default_desktop_since >= std::chrono::milliseconds(1000)) &&
              (now_vdd - last_vdd_heal_at >= heal_backoff)) {
            size_t ap = 0, av = 0;
            VirtualDisplayManager::query_active_display_counts(ap, av);
            uint32_t cur_vdd_w = 0, cur_vdd_h = 0;
            (void)vdd_mgr.query_active_mode_size(cur_vdd_w, cur_vdd_h);
            const bool want_curtain_now =
                active_cfg.privacy_screen && !active_cfg.extend_display &&
                vdd_mgr.is_keeper_backed() && VirtualDisplayManager::is_privacy_screensaver_configured();
            bool privacy_broken =
                (active_cfg.privacy_screen && !want_curtain_now && (ap > 0 || vdd_mgr.is_privacy_curtain_active())) ||
                (active_cfg.privacy_screen && want_curtain_now && !vdd_mgr.is_privacy_curtain_active());
            bool primary_broken = !active_cfg.extend_display && !vdd_mgr.is_primary_active();
            bool extend_broken = active_cfg.extend_display && !vdd_mgr.is_extend_active();
            bool res_broken = active_target_is_vdd && has_effective_resolution_drift(
                active_cfg.width, active_cfg.height,
                capturer.capture_width(), capturer.capture_height(),
                capturer.stream_width(), capturer.stream_height(),
                cur_vdd_w, cur_vdd_h);
            if (privacy_broken || primary_broken || extend_broken || res_broken) {
              ++vdd_drift_streak;
              if (vdd_drift_streak >= 2) {
                vdd_drift_streak = 0;
                if (shared.stop.load() || g_shutdown_requested.load()) break;
                ++vdd_heal_attempts;
                last_vdd_heal_at = std::chrono::steady_clock::now();
                std::fprintf(stderr,
                             "[vdd] topology/resolution drift detected (phys=%zu primary=%d extend=%d res=%d cur=%ux%u want=%ux%u attempt=%d), re-applying virtual display\n",
                             ap, primary_broken ? 0 : 1, extend_broken ? 0 : 1, res_broken ? 1 : 0,
                             cur_vdd_w > 0 ? cur_vdd_w : capturer.capture_width(),
                             cur_vdd_h > 0 ? cur_vdd_h : capturer.capture_height(),
                             active_cfg.width, active_cfg.height,
                             vdd_heal_attempts);
                capturer.release_capture_resources();
                DesktopRect vrect{};
                std::wstring next_gdi;
                if (!vdd_mgr.reconfigure(active_cfg.width,
                                         active_cfg.height,
                                         active_cfg.fps,
                                         active_cfg.privacy_screen,
                                         next_gdi,
                                         vrect,
                                         active_cfg.extend_display,
                                         active_cfg.extend_placement)) {
                  vdd_mgr.deactivate();
                  vdd_pending_fails = 0;
                  vdd_pending_activate = (vdd_heal_attempts < 3) && VirtualDisplayManager::ensure_driver_ready_with_recovery();
                  next_gdi.clear();
                }
                if (shared.stop.load() || g_shutdown_requested.load()) break;
                std::string heal_disp_id;
                bool heal_is_vdd = false;
                resolve_target_display(active_cfg, heal_disp_id, next_gdi, heal_is_vdd);
                uint32_t heal_w = (active_cfg.has_display_select && !heal_is_vdd) ? active_cfg.display_override_w : active_cfg.width;
                uint32_t heal_h = (active_cfg.has_display_select && !heal_is_vdd) ? active_cfg.display_override_h : active_cfg.height;
                active_display_id = heal_disp_id;
                active_target_is_vdd = heal_is_vdd;
                if (capturer.init(heal_w, heal_h, false, next_gdi.empty() ? nullptr : next_gdi.c_str(), active_cfg.encoder_pref == "cpu", active_cfg.encoder_pref)) {
                  finalize_rebound_capture(active_cfg);
                }
                if (active_cfg.stream_scale_percent > 0 && !shared.stop.load()) {
                  dpi_pending_apply = !vdd_mgr.apply_display_scale_percent(
                      next_gdi.empty() ? nullptr : next_gdi.c_str(),
                      active_cfg.stream_scale_percent);
                }
                vdd_mgr.sync_keeper_policy(
                    active_cfg.privacy_screen,
                    active_cfg.extend_display,
                    active_cfg.lock_on_disconnect,
                    ldq::vdd_keeper::kDefaultGraceMs,
                    active_cfg.width,
                    active_cfg.height,
                    active_cfg.fps,
                    active_cfg.lock_on_disconnect && !active_cfg.extend_display,
                    vdd_mgr.is_privacy_curtain_active());
                sync_privacy_cursor_confine();
              }
            } else {
              vdd_drift_streak = 0;
            }
          }
          if (vdd_heal_attempts > 0 &&
              vdd_drift_streak == 0 &&
              (now_vdd - last_vdd_heal_at >= std::chrono::seconds(10))) {
            size_t hp = 0, hv = 0;
            VirtualDisplayManager::query_active_display_counts(hp, hv);
            uint32_t hw = 0, hh = 0;
            (void)vdd_mgr.query_active_mode_size(hw, hh);
            const bool healthy_curtain =
                active_cfg.privacy_screen && !active_cfg.extend_display &&
                vdd_mgr.is_keeper_backed() && VirtualDisplayManager::is_privacy_screensaver_configured();
            const bool healthy =
                !(active_cfg.privacy_screen && !healthy_curtain && hp > 0) &&
                !(active_cfg.privacy_screen && healthy_curtain && !vdd_mgr.is_privacy_curtain_active()) &&
                !(!active_cfg.extend_display && !vdd_mgr.is_primary_active()) &&
                !(active_cfg.extend_display && !vdd_mgr.is_extend_active()) &&
                !has_effective_resolution_drift(
                    active_cfg.width, active_cfg.height,
                    capturer.capture_width(), capturer.capture_height(),
                    capturer.stream_width(), capturer.stream_height(),
                    hw, hh);
            if (healthy) {
              vdd_heal_attempts = 0;
            }
          }
          if (dpi_pending_apply && active_cfg.stream_scale_percent > 0 && !shared.stop.load()) {
            dpi_pending_apply = !vdd_mgr.apply_display_scale_percent(
                vdd_mgr.gdi_device().empty() ? nullptr : vdd_mgr.gdi_device().c_str(),
                active_cfg.stream_scale_percent);
          }
        }
      }
    } else if (dpi_pending_apply && active_cfg.stream_scale_percent > 0) {
      if (VirtualDisplayManager::is_default_desktop_active()) {
        const std::wstring& active_dev = vdd_mgr.active_gdi_device();
        dpi_pending_apply = !vdd_mgr.apply_display_scale_percent(
            active_dev.empty() ? nullptr : active_dev.c_str(),
            active_cfg.stream_scale_percent);
      }
    }

    if (shared.stop.load() || g_shutdown_requested.load()) {
      break;
    }

    auto emit_video_packet = [&](const EncodedPacket& pkt) -> bool {
      if (pkt.data.empty()) return true;
      last_encoded_at = std::chrono::steady_clock::now();
      ++perf_enc_frames;
      ++frame_seq;
      if (!logged_first_frame) {
        logged_first_frame = true;
        std::printf("[session] first video packet sent (%zu bytes, idr=%d)\n",
                    pkt.data.size(), pkt.is_idr ? 1 : 0);
      }
      if (!send_video_frame(shared, pkt, encoder.is_hevc(), frame_seq)) {
        shared.stop = true;
        return false;
      }
      return true;
    };

    auto flush_pending_video_packets = [&]() -> bool {
      EncodedPacket ready_pkt;
      while (encoder.poll_encoded_packet(ready_pkt)) {
        if (!emit_video_packet(ready_pkt)) {
          return false;
        }
      }
      return true;
    };

    if (!flush_pending_video_packets()) {
      break;
    }

    auto loop_now = std::chrono::steady_clock::now();
    if (!capturer.has_cached_frame() && !capturer.is_gdi_fallback()) {
      if (loop_now - last_prime_try >= std::chrono::milliseconds(80)) {
        last_prime_try = loop_now;
        capturer.prime_initial_frame_from_gdi();
      }
    }

    bool congested_before = encoder.is_congested();
    bool have_frame = capturer.has_cached_frame();
    bool want_idr = shared.force_idr.load();
    bool has_dirty = capturer.has_pending_dirty_frame();
    if (has_dirty || want_idr || warmup_frames > 0) {
      last_real_dirty_at = loop_now;
    }
    const bool recently_dirty = (loop_now - last_real_dirty_at) < std::chrono::milliseconds(1500);
    auto keepalive_interval = encoder.is_hardware()
                                  ? (recently_dirty ? std::chrono::milliseconds(200)
                                                    : std::chrono::milliseconds(1000))
                                  : (recently_dirty ? std::chrono::milliseconds(500)
                                                    : std::chrono::milliseconds(1000));
    bool idle_keepalive = have_frame && (loop_now - last_encoded_at >= keepalive_interval);
    bool want_encode_slot = !congested_before && have_frame &&
                            (want_idr || warmup_frames > 0 || idle_keepalive ||
                             (loop_now + std::chrono::milliseconds(2) >= next_encode_at));
    bool force_reuse = !congested_before && have_frame &&
                       (want_idr || warmup_frames > 0 || idle_keepalive || (want_encode_slot && has_dirty));

    // Decouple cursor polling from video encode FPS: short DXGI waits return immediately
    // on either a pointer move or a DWM frame present so mouse updates stream at 120-240Hz.
    // Skip GPU BGRA->NV12 scaling on intermediate cursor-only polls when not encoding yet.
    uint32_t cap_timeout_ms = (want_encode_slot && has_dirty)
                                  ? 0U
                                  : std::clamp<uint32_t>(1000 / std::max<uint32_t>(active_cfg.fps * 2, 120), 2, 8);
    if (encoder.in_flight_outputs() > 0 && cap_timeout_ms > 1U) {
      cap_timeout_ms = 1U;
    }
    CursorUpdate cursor{};
    int cap_res = capturer.acquire_nv12_frame(cap_timeout_ms, force_reuse, &cursor, want_encode_slot || !have_frame);
    if (cap_res == 1 && !force_reuse) {
      last_real_dirty_at = std::chrono::steady_clock::now();
    }
    if (sync_capture_binding_if_changed("acquire")) {
      have_frame = capturer.has_cached_frame();
      want_idr = true;
    }
    if (cap_res < 0) {
      need_recovery_idr = true;
      std::this_thread::sleep_for(std::chrono::milliseconds(16));
      continue;
    }
    if (need_recovery_idr) {
      need_recovery_idr = false;
      shared.force_idr = true;
    }

    if (cursor.position_changed || cursor.shape_changed) {
      ++perf_cursor_pkts;
      if (!send_cursor_update(shared, cursor)) {
        shared.stop = true;
        break;
      }
    }

    {
      auto now_cur_ref = std::chrono::steady_clock::now();
      if (now_cur_ref - last_cursor_metrics_check >= std::chrono::milliseconds(1000)) {
        last_cursor_metrics_check = now_cur_ref;
        const CursorRefMetrics cur_ref = query_host_cursor_ref_metrics(capturer.desktop_rect());
        if (cur_ref.arrow_vis_height_px != shared.last_cursor_ref_height_px ||
            cur_ref.scale_percent != shared.last_host_scale_percent) {
          if (!send_cursor_metrics(shared, cur_ref.arrow_vis_height_px, cur_ref.scale_percent)) {
            shared.stop = true;
            break;
          }
        }
      }
      if (!active_cfg.extend_display &&
          now_cur_ref - last_display_list_check >= std::chrono::milliseconds(1500)) {
        last_display_list_check = now_cur_ref;
        if (!push_display_list(false)) {
          shared.stop = true;
          break;
        }
      }
      if (now_cur_ref - last_encoder_list_check >= std::chrono::milliseconds(500)) {
        last_encoder_list_check = now_cur_ref;
        if (!push_encoder_list(false)) {
          shared.stop = true;
          break;
        }
      }
    }

    if (!flush_pending_video_packets()) {
      break;
    }

    auto now = std::chrono::steady_clock::now();
    auto frame_interval = std::chrono::microseconds(1000000 / active_cfg.fps);
    bool has_valid = capturer.has_cached_frame();
    bool congested_after = encoder.is_congested();
    bool due_to_encode = !congested_after && has_valid &&
                         (want_idr || warmup_frames > 0 || idle_keepalive ||
                          (now + std::chrono::milliseconds(2) >= next_encode_at));

    bool have_pending_source = (cap_res == 1 || capturer.has_pending_dirty_frame() ||
                                want_idr || warmup_frames > 0 || idle_keepalive);
    if (!want_encode_slot && due_to_encode && have_pending_source) {
      // Frame arrived or MFT congestion cleared with a pending dirty desktop frame; convert cached BGRA to NV12 right away.
      cap_res = capturer.acquire_nv12_frame(0, true, nullptr, true);
      if (sync_capture_binding_if_changed("convert")) {
        due_to_encode = false;
      }
    }

    if (cap_res == 1 && due_to_encode && !sync_capture_binding_if_changed("pre-encode")) {
      if (shared.force_idr.exchange(false)) {
        encoder.request_idr();
      }
      if (warmup_frames > 0) --warmup_frames;
      int64_t pts_100ns = std::chrono::duration_cast<std::chrono::nanoseconds>(
                              now - session_start)
                              .count() /
                          100;
      EncodedPacket pkt;
      auto enc_t0 = std::chrono::steady_clock::now();
      if (encoder.encode_frame(capturer.nv12_texture(), &capturer, pts_100ns, pkt)) {
        double enc_ms = std::chrono::duration<double, std::milli>(std::chrono::steady_clock::now() - enc_t0).count();
        perf_enc_ms_sum += enc_ms;
        if (enc_ms > perf_enc_ms_max) perf_enc_ms_max = enc_ms;
        if (!pkt.data.empty()) {
          if (!emit_video_packet(pkt)) {
            break;
          }
        } else if (encoder.in_flight_outputs() > 0) {
          last_encoded_at = std::chrono::steady_clock::now();
          ++perf_empty_frames;
        }
        if (!flush_pending_video_packets()) {
          break;
        }
      }
      auto paced_interval = frame_interval + std::chrono::milliseconds(shared.pace_delay_ms.load());
      next_encode_at += paced_interval;
      if (next_encode_at < enc_t0) {
        next_encode_at = enc_t0 + paced_interval;
      }
    } else if (congested_after && cap_res == 1) {
      // Encoder has pending in-flight output without an input credit yet; yield 1ms before polling again.
      std::this_thread::sleep_for(std::chrono::milliseconds(1));
    } else if (cap_res == 1 && !due_to_encode) {
      // Yield briefly while awaiting the next encode slot; pending dirty BGRA stays cached.
      auto wait_us = std::chrono::duration_cast<std::chrono::microseconds>(next_encode_at - now);
      if (wait_us > std::chrono::milliseconds(1)) {
        std::this_thread::sleep_for(std::min<std::chrono::microseconds>(wait_us, std::chrono::milliseconds(4)));
      }
    }

    auto perf_now = std::chrono::steady_clock::now();
    if (perf_now - last_perf_log >= std::chrono::seconds(1)) {
      double avg_enc = perf_enc_frames > 0 ? perf_enc_ms_sum / perf_enc_frames : 0.0;
      uint32_t full_shapes = shared.perf_cursor_full.exchange(0, std::memory_order_relaxed);
      uint32_t ref_shapes = shared.perf_cursor_ref.exchange(0, std::memory_order_relaxed);
      std::printf("[streamer-perf] encFps=%d empty=%d inFlight=%d cursor=%d(full=%u,ref=%u) avgEnc=%.2fms maxEnc=%.2fms capKbps=%u paceMs=%u\n",
                  perf_enc_frames, perf_empty_frames, encoder.in_flight_outputs(), perf_cursor_pkts, full_shapes, ref_shapes,
                  avg_enc, perf_enc_ms_max,
                  active_cfg.effective_bitrate_bps() / 1000U, shared.pace_delay_ms.load());
      last_perf_log = perf_now;
      perf_enc_frames = 0;
      perf_empty_frames = 0;
      perf_cursor_pkts = 0;
      perf_enc_ms_sum = 0.0;
      perf_enc_ms_max = 0.0;
    }
  }

  shared.stop = true;
  shared.caret_cv.notify_all();
  {
    std::lock_guard<std::mutex> lk(g_sock_mu);
    if (g_client_sock == client_sock) g_client_sock = INVALID_SOCKET;
  }
  ::shutdown(client_sock, SD_BOTH);
  ::closesocket(client_sock);
  set_host_cursor_confine(false, RECT{});
  set_host_input_blocked(false);
  audio_session.stop();
  if (caret_thread.joinable()) caret_thread.join();
  if (rx_thread.joinable()) rx_thread.join();
  release_remote_held_modifiers();
  reset_touch_injection();
  reset_pen_injection();
  shared.clipboard_sync = nullptr;
  clipboard_session.stop();
  {
    std::thread ut;
    {
      std::lock_guard<std::mutex> lk(shared.unlock_mu);
      if (shared.unlock_thread.joinable()) {
        ut = std::move(shared.unlock_thread);
      }
    }
    if (ut.joinable()) ut.join();
  }
  if (!vdd_mgr.is_active() && !vdd_mgr.is_fallback_active() && !vdd_mgr.has_physical_overrides()) {
    vdd_mgr.restore_display_scale_if_needed();
  }
  DisconnectOutcome outcome;
  outcome.authenticated = true;
  outcome.explicit_extend_disconnect = shared.explicit_extend_disconnect.load();
  {
    std::lock_guard<std::mutex> lk(shared.mu);
    outcome.lock_on_disconnect = !shared.cfg.extend_display && !outcome.explicit_extend_disconnect && shared.cfg.lock_on_disconnect;
  }
  outcome.explicit_disconnect_lock = !outcome.explicit_extend_disconnect && shared.explicit_disconnect_lock.load();
  if (outcome.explicit_extend_disconnect) {
    std::printf("[session] client requested extend-display disconnect\n");
  } else if (outcome.explicit_disconnect_lock) {
    std::printf("[session] client requested disconnect+lock\n");
  } else {
    std::printf("[session] client disconnected (keeping virtual display warm for 2500ms grace, lock_on_disconnect=%d)\n",
                outcome.lock_on_disconnect ? 1 : 0);
  }
  std::fflush(stdout);
  return outcome;
}

int run_encoder_self_test() {
  if (!normalize_encoder_preference("").empty() ||
      !normalize_encoder_preference("  AUTO ").empty() ||
      !normalize_encoder_preference("HW").empty() ||
      !normalize_encoder_preference("hardware").empty() ||
      !normalize_encoder_preference("gpu").empty() ||
      normalize_encoder_preference("CPU") != "cpu" ||
      normalize_encoder_preference("sw") != "cpu" ||
      normalize_encoder_preference("software") != "cpu" ||
      normalize_encoder_preference("NVIDIA") != "gpu:nvidia" ||
      normalize_encoder_preference("nvenc") != "gpu:nvidia" ||
      normalize_encoder_preference("gpu:intel") != "gpu:intel" ||
      normalize_encoder_preference("qsv") != "gpu:intel" ||
      normalize_encoder_preference("AMD") != "gpu:amd" ||
      normalize_encoder_preference("adreno") != "gpu:qualcomm" ||
      normalize_encoder_preference("gpu:ven_1234") != "gpu:ven_1234" ||
      !normalize_encoder_preference("gpu:bad value!").empty() ||
      !normalize_encoder_preference("gpu:too_long_invalid_12345678901234567890").empty()) {
    std::fprintf(stderr, "[encoder-test] FAILED: normalize_encoder_preference\n");
    return 1;
  }

  if (classify_encoder_vendor("NVIDIA HEVC Encoder MFT") != "nvidia" ||
      classify_encoder_vendor("Generic HW Encoder", "VEN_10DE&DEV_1BA1") != "nvidia" ||
      classify_encoder_vendor("Intel(R) Quick Sync Video H.264 Encoder MFT") != "intel" ||
      classify_encoder_vendor("", "VEN_8086") != "intel" ||
      classify_encoder_vendor("AMD HEVC Encoder MFT") != "amd" ||
      classify_encoder_vendor("H.264 HW", "VEN_1002") != "amd" ||
      classify_encoder_vendor("Qualcomm Adreno Video Encoder") != "qualcomm" ||
      !classify_encoder_vendor("Unknown").empty()) {
    std::fprintf(stderr, "[encoder-test] FAILED: classify_encoder_vendor\n");
    return 1;
  }

  if (!mft_matches_encoder_preference("", "Intel(R) Quick Sync Video H.264 Encoder MFT") ||
      !mft_matches_encoder_preference("gpu:nvidia", "NVIDIA HEVC Encoder MFT") ||
      mft_matches_encoder_preference("gpu:nvidia", "Intel(R) Quick Sync Video H.264 Encoder MFT") ||
      !mft_matches_encoder_preference("gpu:intel", "Encoder", "VEN_8086")) {
    std::fprintf(stderr, "[encoder-test] FAILED: mft_matches_encoder_preference\n");
    return 1;
  }

  if (!should_skip_hardware_pass_mft("HEVCVideoExtensionEncoder", false, false) ||
      !should_skip_hardware_pass_mft("H264 Encoder MFT", false, false) ||
      should_skip_hardware_pass_mft("NVIDIA H.264 Encoder MFT", true, true) ||
      should_skip_hardware_pass_mft("AMD H264 Encoder MFT", true, true)) {
    std::fprintf(stderr, "[encoder-test] FAILED: should_skip_hardware_pass_mft\n");
    return 1;
  }

  EncoderInventory inv = enumerate_available_encoders();
  if (!inv.cpu_available) {
    std::fprintf(stderr, "[encoder-test] FAILED: expected Windows inbox H264 SW encoder available\n");
    return 1;
  }
  const std::string json = format_encoder_inventory_json(inv);
  if (json.rfind("{\"cpuAvailable\":true,\"hardwareEncoders\":[", 0) != 0 || json.back() != '}') {
    std::fprintf(stderr, "[encoder-test] FAILED: unexpected inventory JSON: %s\n", json.c_str());
    return 1;
  }

  const std::string list_js = build_encoder_list_json(
      inv, "gpu:intel", "gpu:intel", "Intel Quick Sync", true, true);
  if (list_js.find("\"preferredEncoder\":\"gpu:intel\"") == std::string::npos ||
      list_js.find("\"activeEncoder\":\"gpu:intel\"") == std::string::npos ||
      list_js.find("\"activeCodec\":\"HEVC\"") == std::string::npos) {
    std::fprintf(stderr, "[encoder-test] FAILED: unexpected encoder list JSON: %s\n", list_js.c_str());
    return 1;
  }

  {
    SessionShared test_shared;
    const char* msg_cpu = "{\"encoder\":\"SW\",\"captureMode\":\"GDI\"}";
    apply_set_encoder_msg(test_shared, reinterpret_cast<const uint8_t*>(msg_cpu), std::strlen(msg_cpu));
    if (!test_shared.encoder_dirty || !test_shared.cfg.has_encoder_select ||
        test_shared.cfg.encoder_pref != "cpu") {
      std::fprintf(stderr, "[encoder-test] FAILED: apply_set_encoder_msg cpu\n");
      return 1;
    }
    test_shared.encoder_dirty = false;
    const char* msg_auto = "{\"encoder\":\"\"}";
    apply_set_encoder_msg(test_shared, reinterpret_cast<const uint8_t*>(msg_auto), std::strlen(msg_auto));
    if (!test_shared.encoder_dirty || !test_shared.cfg.encoder_pref.empty()) {
      std::fprintf(stderr, "[encoder-test] FAILED: apply_set_encoder_msg auto empty string\n");
      return 1;
    }
  }

  std::printf("[encoder-test] PASS hw_count=%zu json=%s\n",
              inv.hardware_encoders.size(), json.c_str());
  return 0;
}

int run_vdd_test(bool prefer_hevc, const std::string& encoder_pref) {
  if (!VirtualDisplayManager::is_driver_ready()) {
    std::fprintf(stderr, "[vdd-test] FAILED: Parsec Virtual Display Adapter not installed\n");
    return 1;
  }
  VirtualDisplayManager vdd_mgr;
  std::wstring gdi;
  DesktopRect rect{};
  if (!vdd_mgr.activate(2800, 1752, 60, true, gdi, rect)) {
    std::fprintf(stderr, "[vdd-test] FAILED: activate privacy virtual display\n");
    return 1;
  }
  const bool force_cpu_cap = (encoder_pref == "cpu");
  DxgiCapturer capturer;
  bool cap_ok = capturer.init(2800, 1752, false, gdi.c_str(), force_cpu_cap, encoder_pref);

  MfEncoder encoder;
  bool enc_ok = cap_ok && encoder.init(capturer.nv12_texture() ? capturer.device() : nullptr,
                                       capturer.stream_width(), capturer.stream_height(), 60, 12000000, prefer_hevc, encoder_pref);
  size_t active_phys = 0, active_vdd = 0;
  size_t encoded = 0;
  size_t max_pkt_bytes = 0;
  bool got_real_frame = false;
  if (enc_ok) {
    auto start = std::chrono::steady_clock::now();
    for (int i = 0; i < 60; ++i) {
      if (!capturer.has_cached_frame() && i >= 3) {
        capturer.prime_initial_frame_from_gdi();
      }
      CursorUpdate cur{};
      int cr = capturer.acquire_nv12_frame(35, capturer.has_cached_frame(), &cur);
      if (cr >= 0 && capturer.has_cached_frame()) {
        got_real_frame = true;
        int64_t pts = std::chrono::duration_cast<std::chrono::nanoseconds>(std::chrono::steady_clock::now() - start).count() / 100;
        EncodedPacket pkt;
        if (encoder.encode_frame(capturer.nv12_texture(), &capturer, pts, pkt) && !pkt.data.empty()) {
          ++encoded;
          if (pkt.data.size() > max_pkt_bytes) max_pkt_bytes = pkt.data.size();
        }
      } else {
        std::this_thread::sleep_for(std::chrono::milliseconds(16));
      }
    }
  }
  VirtualDisplayManager::query_active_display_counts(active_phys, active_vdd);
  vdd_mgr.deactivate();
  if (!cap_ok || !enc_ok || !got_real_frame || encoded == 0 || active_phys != 0) {
    std::fprintf(stderr, "[vdd-test] FAILED: cap=%d enc=%d cached=%d encoded=%zu maxBytes=%zu active_phys=%zu dev=%ls\n",
                 cap_ok ? 1 : 0, enc_ok ? 1 : 0, got_real_frame ? 1 : 0, encoded, max_pkt_bytes, active_phys, gdi.c_str());
    return 1;
  }
  std::printf("[vdd-test] PASS dev=%ls capture=%ux%u stream=%ux%u encoder=\"%s\" encoded=%zu maxBytes=%zu active_phys=%zu privacy_restored=1\n",
              gdi.c_str(), capturer.capture_width(), capturer.capture_height(),
              capturer.stream_width(), capturer.stream_height(),
              encoder.encoder_friendly_name().c_str(), encoded, max_pkt_bytes, active_phys);
  return 0;
}

int run_self_test(bool prefer_hevc, bool force_gdi, bool native_size, const std::string& encoder_pref) {
  uint32_t aw = 0, ah = 0;
  fit_preserving_aspect(2560, 1440, 2800, 1752, aw, ah);
  if (aw != 2560 || ah != 1440) {
    std::fprintf(stderr, "[self-test] FAILED: aspect fit 2560x1440->2800x1752 got %ux%u\n", aw, ah);
    return 1;
  }
  fit_preserving_aspect(2560, 1440, 1920, 1200, aw, ah);
  if (aw != 1920 || ah != 1080) {
    std::fprintf(stderr, "[self-test] FAILED: aspect fit 2560x1440->1920x1200 got %ux%u\n", aw, ah);
    return 1;
  }
  {
    StreamConfig mtt_cfg{};
    mtt_cfg.use_vdd = true;
    mtt_cfg.has_display_select = true;
    mtt_cfg.selected_display_id = "vdd";
    StreamConfig phys_cfg = mtt_cfg;
    phys_cfg.selected_display_id = "win:DISPLAY#DELA1D2#5";
    StreamConfig empty_cfg = mtt_cfg;
    empty_cfg.selected_display_id.clear();
    if (!should_use_fallback_vdd_for_cfg(mtt_cfg, true) ||
        !should_use_fallback_vdd_for_cfg(empty_cfg, true) ||
        should_use_fallback_vdd_for_cfg(mtt_cfg, false) ||
        should_use_fallback_vdd_for_cfg(phys_cfg, true)) {
      std::fprintf(stderr, "[self-test] FAILED: fallback VDD selection decision mismatch\n");
      return 1;
    }
  }

  const uint32_t req_w = native_size ? 2800 : 1280;
  const uint32_t req_h = native_size ? 1752 : 720;
  const bool force_cpu_cap = (encoder_pref == "cpu");
  DxgiCapturer capturer;
  if (!capturer.init(req_w, req_h, force_gdi, nullptr, force_cpu_cap, encoder_pref)) {
    std::fprintf(stderr, "[self-test] FAILED: dxgi init\n");
    return 1;
  }

  {
    if (!should_skip_hardware_pass_mft("HEVCVideoExtensionEncoder", false, false) ||
        !should_skip_hardware_pass_mft("HEVCVideoExtensionEncoder", false, true) ||
        !should_skip_hardware_pass_mft("HEVC Video Extension", true, true) ||
        !should_skip_hardware_pass_mft("H264 Encoder MFT", false, false) ||
        !should_skip_hardware_pass_mft("Microsoft H264 Encoder", false, true) ||
        !should_skip_hardware_pass_mft("Unknown CPU Wrapper", false, false) ||
        should_skip_hardware_pass_mft("NVIDIA HEVC Encoder MFT", true, true) ||
        should_skip_hardware_pass_mft("Intel(R) Quick Sync Video H.265 Encoder MFT", true, true) ||
        should_skip_hardware_pass_mft("AMD HEVC Encoder MFT", false, true)) {
      std::fprintf(stderr, "[self-test] FAILED: hardware pass MFT filter check\n");
      return 1;
    }
    if (ldq::compute_hw_cbr_min_qp(2000000U) != 24U ||
        ldq::compute_hw_cbr_min_qp(5000000U) != 23U ||
        ldq::compute_hw_cbr_min_qp(15000000U) != 20U ||
        ldq::compute_hw_cbr_min_qp(60000000U) != 18U) {
      std::fprintf(stderr, "[self-test] FAILED: compute_hw_cbr_min_qp check\n");
      return 1;
    }
  }

  MfEncoder encoder;
  if (!encoder.init(capturer.nv12_texture() ? capturer.device() : nullptr,
                    capturer.stream_width(), capturer.stream_height(), 60, 12000000, prefer_hevc, encoder_pref)) {
    std::fprintf(stderr, "[self-test] FAILED: mf encoder init\n");
    return 1;
  }

  {
    const uint64_t gen0 = capturer.capture_generation();
    if (gen0 == 0) {
      std::fprintf(stderr, "[self-test] FAILED: expected capture_generation >= 1\n");
      return 1;
    }
    if (capturer.device()) {
      D3D11_TEXTURE2D_DESC bad_desc{};
      bad_desc.Width = 640;
      bad_desc.Height = 360;
      bad_desc.MipLevels = 1;
      bad_desc.ArraySize = 1;
      bad_desc.Format = DXGI_FORMAT_NV12;
      bad_desc.SampleDesc.Count = 1;
      bad_desc.Usage = D3D11_USAGE_DEFAULT;
      Microsoft::WRL::ComPtr<ID3D11Texture2D> bad_tex;
      if (SUCCEEDED(capturer.device()->CreateTexture2D(&bad_desc, nullptr, &bad_tex))) {
        EncodedPacket bad_pkt;
        if (encoder.encode_frame(bad_tex.Get(), nullptr, 0, bad_pkt)) {
          std::fprintf(stderr, "[self-test] FAILED: encoder accepted mismatched NV12 texture\n");
          return 1;
        }
      }
    }
    const uint32_t saved_w = capturer.stream_width();
    const uint32_t saved_h = capturer.stream_height();
    if (!capturer.update_output_size(640, 360) || capturer.capture_generation() == gen0) {
      std::fprintf(stderr, "[self-test] FAILED: capture_generation did not advance on resize\n");
      return 1;
    }
    if (!capturer.update_output_size(saved_w, saved_h)) {
      std::fprintf(stderr, "[self-test] FAILED: failed restoring capturer size\n");
      return 1;
    }
  }

  size_t encoded_count = 0;
  size_t idr_count = 0;
  size_t first_idr_bytes = 0;
  size_t total_bytes = 0;
  double total_enc_ms = 0.0;

  auto start = std::chrono::steady_clock::now();
  for (int i = 0; i < 20; ++i) {
    if (i == 10) {
      encoder.set_bitrate(8000000);
    }
    CursorUpdate cur{};
    int cap = capturer.acquire_nv12_frame(16, true, &cur);
    if (cap < 0) {
      std::fprintf(stderr, "[self-test] capture error at i=%d\n", i);
      continue;
    }
    int64_t pts = std::chrono::duration_cast<std::chrono::nanoseconds>(
                      std::chrono::steady_clock::now() - start)
                      .count() /
                  100;
    auto t0 = std::chrono::steady_clock::now();
    EncodedPacket pkt;
    if (encoder.encode_frame(capturer.nv12_texture(), &capturer, pts, pkt)) {
      while (pkt.data.empty() && encoder.in_flight_outputs() > 0 &&
             std::chrono::steady_clock::now() - t0 < std::chrono::milliseconds(40)) {
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
        if (encoder.poll_encoded_packet(pkt)) {
          break;
        }
      }
      if (!pkt.data.empty()) {
        double ms = std::chrono::duration<double, std::milli>(std::chrono::steady_clock::now() - t0).count();
        total_enc_ms += ms;
        ++encoded_count;
        total_bytes += pkt.data.size();
        if (pkt.is_idr) {
          ++idr_count;
          if (first_idr_bytes == 0) first_idr_bytes = pkt.data.size();
        }
      }
    }
  }

  if (encoded_count == 0 || idr_count == 0) {
    std::fprintf(stderr, "[self-test] FAILED: encoded=%zu idr=%zu\n", encoded_count, idr_count);
    return 1;
  }
  if (encoder.encoder_friendly_name().find("Intel") != std::string::npos && idr_count > 1) {
    std::fprintf(stderr, "[self-test] FAILED: unexpected spontaneous IDR on mid-stream bitrate change (idr=%zu)\n",
                 idr_count);
    return 1;
  }

  std::printf("[self-test] PASS encoder=\"%s\" codec=%s mode=%s capture=%ux%u stream=%ux%u encoded=%zu/20 idr=%zu first_idr=%zuB total=%zuB avg_enc=%.2fms\n",
              encoder.encoder_friendly_name().c_str(),
              encoder.codec_name().c_str(),
              encoder.uses_d3d11() ? "D3D11" : "CPU-NV12",
              capturer.capture_width(),
              capturer.capture_height(),
              capturer.stream_width(),
              capturer.stream_height(),
              encoded_count,
              idr_count,
              first_idr_bytes,
              total_bytes,
              total_enc_ms / static_cast<double>(encoded_count));
  return 0;
}

bool parse_host_port(const std::string& addr, std::string& host, uint16_t& port) {
  auto pos = addr.rfind(':');
  if (pos == std::string::npos) return false;
  host = addr.substr(0, pos);
  int p = std::atoi(addr.substr(pos + 1).c_str());
  if (p <= 0 || p > 65535) return false;
  port = static_cast<uint16_t>(p);
  return true;
}

}  // namespace

}  // namespace ldq

int main(int argc, char** argv) {
  std::setvbuf(stdout, nullptr, _IONBF, 0);
  std::setvbuf(stderr, nullptr, _IONBF, 0);

  bool self_test = false;
  bool audio_test = false;
  bool clipboard_test = false;
  bool window_clamp_test = false;
  bool vdd_restore_test = false;
  bool dpi_scale_test = false;
  bool cursor_test = false;
  bool cpu_test = false;
  bool text_test = false;
  bool caret_test = false;
  bool extend_test = false;
  bool input_block_test = false;
  bool mouse_move_test = false;
  bool numlock_sync_test = false;
  bool mod_cleanup_test = false;
  bool native_size = false;
  bool vdd_test = false;
  bool restore_displays = false;
  bool lock_workstation = false;
  bool watch_stdin = false;
  bool require_auth_stdin = false;
  bool prefer_hevc = true;
  bool force_gdi = false;
  bool list_encoders = false;
  bool encoder_test = false;
  std::string listen_addr = "127.0.0.1:34890";

  for (int i = 1; i < argc; ++i) {
    std::string arg = argv[i];
    if (arg == "--self-test") {
      self_test = true;
    } else if (arg == "--list-encoders") {
      list_encoders = true;
    } else if (arg == "--encoder-test") {
      encoder_test = true;
    } else if (arg == "--encoder" && i + 1 < argc) {
      ldq::g_encoder_preference = ldq::normalize_encoder_preference(argv[++i]);
    } else if (arg == "--audio-test") {
      audio_test = true;
    } else if (arg == "--clipboard-test") {
      clipboard_test = true;
    } else if (arg == "--window-clamp-test") {
      window_clamp_test = true;
    } else if (arg == "--vdd-restore-test") {
      vdd_restore_test = true;
    } else if (arg == "--dpi-scale-test") {
      dpi_scale_test = true;
    } else if (arg == "--cursor-test") {
      cursor_test = true;
    } else if (arg == "--cpu-test") {
      cpu_test = true;
    } else if (arg == "--text-test") {
      text_test = true;
    } else if (arg == "--caret-test") {
      caret_test = true;
    } else if (arg == "--self-test-extend" || arg == "--extend-test") {
      extend_test = true;
    } else if (arg == "--input-block-test") {
      input_block_test = true;
    } else if (arg == "--mouse-move-test") {
      mouse_move_test = true;
    } else if (arg == "--numlock-sync-test") {
      numlock_sync_test = true;
    } else if (arg == "--mod-cleanup-test") {
      mod_cleanup_test = true;
    } else if (arg == "--native-size") {
      native_size = true;
    } else if (arg == "--vdd-test") {
      vdd_test = true;
    } else if (arg == "--restore-displays") {
      restore_displays = true;
    } else if (arg == "--lock-workstation") {
      lock_workstation = true;
    } else if (arg == "--watch-stdin") {
      watch_stdin = true;
    } else if (arg == "--require-auth-stdin") {
      require_auth_stdin = true;
    } else if (arg == "--force-gdi") {
      force_gdi = true;
    } else if (arg == "--listen" && i + 1 < argc) {
      listen_addr = argv[++i];
    } else if (arg == "--codec" && i + 1 < argc) {
      std::string c = argv[++i];
      prefer_hevc = (c == "hevc" || c == "h265");
    }
  }

  // Per-Monitor V2 DPI awareness ensures DXGI desktop bounds match GetSystemMetrics/SendInput.
  // Request 1ms Windows scheduler resolution so MFT event waits and frame pacing do not hit 15.6ms ticks.
  ldq::ScopedTimerResolution timer_res_1ms(1);
  ldq::configure_streamer_power_and_priority(false);
  ::SetProcessDpiAwarenessContext(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2);
  ::CoInitializeEx(nullptr, COINIT_MULTITHREADED);
  ::SetConsoleCtrlHandler(ldq::console_ctrl_handler, TRUE);

  if (lock_workstation) {
    const BOOL locked = ::LockWorkStation();
    ::CoUninitialize();
    return locked ? 0 : 1;
  }

  if (restore_displays) {
    ldq::VirtualDisplayManager::restore_backup_if_present();
    ldq::HostAudioMuteGuard::restore_backup_if_present();
    ::CoUninitialize();
    return 0;
  }

  int rc = 0;
  if (list_encoders) {
    const std::string json = ldq::format_encoder_inventory_json(ldq::enumerate_available_encoders());
    std::printf("%s\n", json.c_str());
    ::CoUninitialize();
    return 0;
  }
  if (encoder_test) {
    rc = ldq::run_encoder_self_test();
    ::CoUninitialize();
    return rc;
  }
  if (clipboard_test) {
    rc = ldq::ClipboardSyncSession::run_codec_self_test();
    ::CoUninitialize();
    return rc;
  }
  if (window_clamp_test) {
    rc = ldq::VirtualDisplayManager::run_window_clamp_self_test();
    ::CoUninitialize();
    return rc;
  }
  if (vdd_restore_test) {
    rc = ldq::VirtualDisplayManager::run_vdd_restore_self_test();
    ::CoUninitialize();
    return rc;
  }
  if (dpi_scale_test) {
    rc = ldq::VirtualDisplayManager::run_dpi_scale_self_test();
    ::CoUninitialize();
    return rc;
  }
  if (cursor_test) {
    rc = ldq::DxgiCapturer::run_cursor_conversion_self_test();
    ::CoUninitialize();
    return rc;
  }
  if (cpu_test) {
    rc = ldq::DxgiCapturer::run_cpu_pipeline_self_test();
    ::CoUninitialize();
    return rc;
  }
  if (text_test) {
    rc = ldq::run_text_input_self_test();
    ::CoUninitialize();
    return rc;
  }
  if (caret_test) {
    rc = ldq::run_caret_probe_self_test();
    ::CoUninitialize();
    return rc;
  }
  if (extend_test) {
    rc = ldq::VirtualDisplayManager::run_extend_position_self_test();
    if (rc == 0) {
      rc = ldq::run_touch_mapping_self_test();
    }
    if (rc == 0) {
      rc = ldq::run_pen_mapping_self_test();
    }
    if (rc == 0) {
      uint32_t nw = 0, nh = 0;
      ldq::normalize_requested_stream_dimensions(1752, 2800, false, 1920, 1080, nw, nh);
      if (nw != 1752 || nh != 2800) {
        std::fprintf(stderr, "[stream-dim-test] FAILED 1752x2800: got %ux%u\n", nw, nh);
        rc = 1;
      }
      ldq::normalize_requested_stream_dimensions(2160, 3840, false, 1920, 1080, nw, nh);
      if (rc == 0 && (nw != 2160 || nh != 3840)) {
        std::fprintf(stderr, "[stream-dim-test] FAILED 2160x3840: got %ux%u\n", nw, nh);
        rc = 1;
      }
      ldq::normalize_requested_stream_dimensions(2560, 2800, false, 1920, 1080, nw, nh);
      if (rc == 0 && (nw != 2560 || nh != 2400)) {
        std::fprintf(stderr, "[stream-dim-test] FAILED 2560x2800: got %ux%u\n", nw, nh);
        rc = 1;
      }
      if (rc == 0) {
        ldq::StreamConfig base_cfg{};
        base_cfg.width = 2560;
        base_cfg.height = 1600;
        base_cfg.fps = 30;
        base_cfg.prefer_hevc = true;
        base_cfg.use_vdd = true;
        base_cfg.privacy_screen = true;
        ldq::StreamConfig phys_cfg = base_cfg;
        phys_cfg.use_vdd = false;
        phys_cfg.privacy_screen = false;
        // Same target 2560x1600 when capture/stream drifted to 1920x1200 must trigger reinit.
        if (!ldq::should_reinit_on_video_config_msg(
                base_cfg, 2560, 1600, 30, true, true, false, 0, true,
                true, 1920, 1200, 1920, 1200, false) ||
            !ldq::should_reinit_on_video_config_msg(
                base_cfg, 2560, 1600, 30, true, true, false, 0, true,
                false, 1920, 1200, 1920, 1200, true) ||
            // Bitrate-only tweak on physical monitor without VDD must NOT reinit unnecessarily.
            ldq::should_reinit_on_video_config_msg(
                phys_cfg, 2560, 1600, 30, true, false, false, 0, false,
                false, 2560, 1440, 2560, 1440, false) ||
            // Healthy matching 2560x1600 must NOT trigger redundant reinit.
            ldq::should_reinit_on_video_config_msg(
                base_cfg, 2560, 1600, 30, true, true, false, 0, true,
                true, 2560, 1600, 2560, 1600, true)) {
          std::fprintf(stderr, "[stream-dim-test] FAILED should_reinit_on_video_config_msg drift checks\n");
          rc = 1;
        }
        if (rc == 0) {
          ldq::SessionShared dummy_shared;
          const std::string port5k = R"({"displayId":"win:port5k","width":2880,"height":5120,"scalePercent":150})";
          ldq::apply_select_display_msg(dummy_shared, reinterpret_cast<const uint8_t*>(port5k.data()), port5k.size());
          if (dummy_shared.cfg.display_override_w != 2880 || dummy_shared.cfg.display_override_h != 5120) {
            std::fprintf(stderr, "[stream-dim-test] FAILED portrait 5K select display: got %ux%u\n",
                         dummy_shared.cfg.display_override_w, dummy_shared.cfg.display_override_h);
            rc = 1;
          }
          const std::string over = R"({"displayId":"win:over","width":5000,"height":8000,"scalePercent":100})";
          ldq::apply_select_display_msg(dummy_shared, reinterpret_cast<const uint8_t*>(over.data()), over.size());
          if (dummy_shared.cfg.display_override_w != 0 || dummy_shared.cfg.display_override_h != 0) {
            std::fprintf(stderr, "[stream-dim-test] FAILED oversized select display clamp: got %ux%u\n",
                         dummy_shared.cfg.display_override_w, dummy_shared.cfg.display_override_h);
            rc = 1;
          }
        }
      }
    }
    ::CoUninitialize();
    return rc;
  }
  if (audio_test) {
    rc = ldq::AudioStreamSession::run_self_test();
    ::CoUninitialize();
    return rc;
  }
  if (input_block_test) {
    rc = ldq::run_host_input_block_self_test();
    ::CoUninitialize();
    return rc;
  }
  if (mouse_move_test) {
    rc = ldq::run_mouse_move_coalesce_self_test();
    ::CoUninitialize();
    return rc;
  }
  if (numlock_sync_test) {
    rc = ldq::run_numlock_sync_self_test();
    ::CoUninitialize();
    return rc;
  }
  if (mod_cleanup_test) {
    rc = ldq::run_remote_modifier_cleanup_self_test();
    ::CoUninitialize();
    return rc;
  }
  if (vdd_test) {
    rc = ldq::run_vdd_test(prefer_hevc, ldq::g_encoder_preference);
    ::CoUninitialize();
    return rc;
  }
  if (self_test) {
    rc = ldq::run_self_test(prefer_hevc, force_gdi, native_size, ldq::g_encoder_preference);
    ::CoUninitialize();
    return rc;
  }
  if (!ldq::g_encoder_preference.empty()) {
    std::printf("[main] encoder preference: %s\n", ldq::g_encoder_preference.c_str());
    std::fflush(stdout);
  }

  if (require_auth_stdin) {
    if (!ldq::read_auth_token_from_stdin(ldq::g_auth_token)) {
      std::fprintf(stderr, "[main] missing or invalid stdin auth token\n");
      ::CoUninitialize();
      return 1;
    }
  }

  if (watch_stdin) {
    ldq::start_stdin_watchdog();
  }

  WSADATA wsa{};
  if (::WSAStartup(MAKEWORD(2, 2), &wsa) != 0) {
    std::fprintf(stderr, "[main] WSAStartup failed\n");
    ::CoUninitialize();
    return 1;
  }

  std::string host;
  uint16_t port = 34890;
  if (!ldq::parse_host_port(listen_addr, host, port)) {
    std::fprintf(stderr, "[main] invalid --listen address: %s\n", listen_addr.c_str());
    ::WSACleanup();
    ::CoUninitialize();
    return 1;
  }

  SOCKET lsock = ::socket(AF_INET, SOCK_STREAM, IPPROTO_TCP);
  if (lsock == INVALID_SOCKET) {
    std::fprintf(stderr, "[main] socket() failed\n");
    ::WSACleanup();
    ::CoUninitialize();
    return 1;
  }
  {
    std::lock_guard<std::mutex> lk(ldq::g_sock_mu);
    ldq::g_listen_sock = lsock;
  }

  int reuse = 1;
  ::setsockopt(lsock, SOL_SOCKET, SO_REUSEADDR, reinterpret_cast<const char*>(&reuse), sizeof(reuse));

  sockaddr_in sin{};
  sin.sin_family = AF_INET;
  sin.sin_port = htons(port);
  if (::inet_pton(AF_INET, host.c_str(), &sin.sin_addr) != 1) {
    std::fprintf(stderr, "[main] invalid IPv4 address: %s\n", host.c_str());
    ::closesocket(lsock);
    ::WSACleanup();
    ::CoUninitialize();
    return 1;
  }

  if (::bind(lsock, reinterpret_cast<sockaddr*>(&sin), sizeof(sin)) != 0 || ::listen(lsock, 4) != 0) {
    std::fprintf(stderr, "[main] bind/listen failed on %s:%u (err=%d)\n", host.c_str(), port, ::WSAGetLastError());
    ::closesocket(lsock);
    ::WSACleanup();
    ::CoUninitialize();
    return 1;
  }

  // Expose the listening socket and enter accept() immediately so host.go does not burn startup
  // budget waiting on SetDisplayConfig crash-backup recovery before auth handshake; handle_client
  // (and --restore-displays) perform backup restoration cleanly once authenticated.
  std::printf("[main] ldq-streamer listening on %s:%u\n", host.c_str(), port);
  std::fflush(stdout);

  ldq::VirtualDisplayManager persistent_vdd;
  bool pending_disconnect_lock = false;
  while (!ldq::g_shutdown_requested.load()) {
    auto grace_deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(2500);
    bool grace_pending = persistent_vdd.is_active() || persistent_vdd.is_fallback_active() ||
                         persistent_vdd.has_physical_overrides() || pending_disconnect_lock;
    SOCKET csock = INVALID_SOCKET;
    while (!ldq::g_shutdown_requested.load()) {
      ::fd_set rfds;
      FD_ZERO(&rfds);
      FD_SET(lsock, &rfds);
      timeval tv{0, 100000};
      int sel = ::select(0, &rfds, nullptr, nullptr, &tv);
      if (sel < 0) {
        break;
      }
      if (sel > 0 && FD_ISSET(lsock, &rfds)) {
        sockaddr_in peer{};
        int peer_len = sizeof(peer);
        csock = ::accept(lsock, reinterpret_cast<sockaddr*>(&peer), &peer_len);
        break;
      }
      if (grace_pending && std::chrono::steady_clock::now() >= grace_deadline) {
        grace_pending = false;
        if (pending_disconnect_lock) {
          pending_disconnect_lock = false;
          std::printf("[lock] reconnect grace expired (2500ms), locking workstation and restoring displays\n");
          std::fflush(stdout);
          persistent_vdd.deactivate_and_lock();
        } else if (persistent_vdd.is_active() || persistent_vdd.is_fallback_active() || persistent_vdd.has_physical_overrides()) {
          std::printf("[vdd] reconnect grace expired (2500ms), restoring physical displays\n");
          persistent_vdd.deactivate();
        }
      }
    }
    if (ldq::g_shutdown_requested.load()) break;
    if (csock == INVALID_SOCKET) continue;
    const bool prev_pending_disconnect_lock = pending_disconnect_lock;
    pending_disconnect_lock = false;
    auto outcome = ldq::handle_client(csock, persistent_vdd);
    if (!outcome.authenticated) {
      pending_disconnect_lock = prev_pending_disconnect_lock;
      continue;
    }
    if (outcome.explicit_extend_disconnect) {
      if (persistent_vdd.is_active() || persistent_vdd.is_fallback_active() || persistent_vdd.has_physical_overrides()) {
        std::printf("[vdd] explicit extend disconnect, unplugging virtual display immediately\n");
        persistent_vdd.deactivate();
      }
      pending_disconnect_lock = false;
    } else if (outcome.explicit_disconnect_lock) {
      std::printf("[lock] explicit disconnect requested workstation lock (lock before display restore)\n");
      std::fflush(stdout);
      persistent_vdd.deactivate_and_lock();
      pending_disconnect_lock = false;
    } else {
      pending_disconnect_lock = outcome.lock_on_disconnect;
    }
  }
  if (persistent_vdd.is_keeper_backed() || persistent_vdd.has_keeper_connection()) {
    persistent_vdd.detach_for_keeper_hold();
  } else {
    persistent_vdd.deactivate();
  }
  ldq::clear_auth_token();

  {
    std::lock_guard<std::mutex> lk(ldq::g_sock_mu);
    if (ldq::g_listen_sock != INVALID_SOCKET) {
      ::closesocket(ldq::g_listen_sock);
      ldq::g_listen_sock = INVALID_SOCKET;
    }
  }
  ::WSACleanup();
  ::CoUninitialize();
  return 0;
}
