#include "wayland_portal_backend.hpp"

#include "keymap_win_to_x11.hpp"
#include "protocol.hpp"

#include <gio/gio.h>
#include <gio/gunixfdlist.h>
#include <glib.h>
#include <linux/input-event-codes.h>
#include <pipewire/pipewire.h>
#include <spa/buffer/meta.h>
#include <spa/param/props.h>
#include <spa/param/video/format-utils.h>

#include <algorithm>
#include <chrono>
#include <cmath>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <fcntl.h>
#include <fstream>
#include <poll.h>
#include <sstream>
#include <sys/stat.h>
#include <sys/wait.h>
#include <unistd.h>

namespace ldq::linux_streamer {

namespace {

constexpr const char* kPortalBus = "org.freedesktop.portal.Desktop";
constexpr const char* kPortalPath = "/org/freedesktop/portal/desktop";
constexpr const char* kPortalRequestIface = "org.freedesktop.portal.Request";
constexpr const char* kPortalSessionIface = "org.freedesktop.portal.Session";
constexpr const char* kPortalRemoteDesktopIface = "org.freedesktop.portal.RemoteDesktop";
constexpr const char* kPortalScreenCastIface = "org.freedesktop.portal.ScreenCast";
constexpr const char* kPortalClipboardIface = "org.freedesktop.portal.Clipboard";

constexpr uint32_t kPortalDeviceKeyboard = 1;
constexpr uint32_t kPortalDevicePointer = 2;
constexpr uint32_t kPortalSourceMonitor = 1;
constexpr uint32_t kPortalSourceVirtual = 4;
constexpr uint32_t kPortalCursorEmbedded = 2;
constexpr uint32_t kPortalCursorMetadata = 4;
constexpr uint32_t kPortalPersistRevoke = 2;

std::once_flag g_portal_pw_init_once;

uint64_t steady_now_ms() {
  using namespace std::chrono;
  return static_cast<uint64_t>(duration_cast<milliseconds>(steady_clock::now().time_since_epoch()).count());
}

uint32_t fnv1a_cursor_hash(
    uint16_t w, uint16_t h, uint16_t hx, uint16_t hy, const uint8_t* data, size_t len) {
  uint32_t hash = 2166136261U;
  const uint8_t meta[8] = {
      static_cast<uint8_t>(w >> 8), static_cast<uint8_t>(w & 0xFF),
      static_cast<uint8_t>(h >> 8), static_cast<uint8_t>(h & 0xFF),
      static_cast<uint8_t>(hx >> 8), static_cast<uint8_t>(hx & 0xFF),
      static_cast<uint8_t>(hy >> 8), static_cast<uint8_t>(hy & 0xFF),
  };
  for (uint8_t b : meta) {
    hash ^= b;
    hash *= 16777619U;
  }
  for (size_t i = 0; i < len; ++i) {
    hash ^= data[i];
    hash *= 16777619U;
  }
  return hash == 0 ? 1U : hash;
}

bool contains_ascii_case_insensitive(const std::string& haystack, const char* needle) {
  if (!needle || needle[0] == '\0') return false;
  const size_t nlen = std::strlen(needle);
  if (haystack.size() < nlen) return false;
  for (size_t i = 0; i + nlen <= haystack.size(); ++i) {
    bool match = true;
    for (size_t j = 0; j < nlen; ++j) {
      unsigned char a = static_cast<unsigned char>(haystack[i + j]);
      unsigned char b = static_cast<unsigned char>(needle[j]);
      if (std::tolower(a) != std::tolower(b)) {
        match = false;
        break;
      }
    }
    if (match) return true;
  }
  return false;
}

bool file_contains_ascii_marker(const char* path, const char* marker) {
  if (!path || !marker || marker[0] == '\0') return false;
  std::ifstream ifs(path, std::ios::binary);
  if (!ifs) return false;
  const size_t mlen = std::strlen(marker);
  constexpr size_t kChunk = 65536;
  constexpr size_t kMaxScan = 16U * 1024U * 1024U;
  std::string buf;
  buf.resize(kChunk + mlen);
  size_t carry = 0;
  size_t scanned = 0;
  while (ifs && scanned < kMaxScan) {
    ifs.read(&buf[carry], static_cast<std::streamsize>(kChunk));
    const std::streamsize got = ifs.gcount();
    if (got <= 0) break;
    const size_t total = carry + static_cast<size_t>(got);
    if (total >= mlen && buf.find(marker, 0, mlen) != std::string::npos &&
        buf.find(marker, 0, mlen) + mlen <= total) {
      return true;
    }
    scanned += static_cast<size_t>(got);
    if (total >= mlen - 1) {
      carry = mlen - 1;
      std::memmove(&buf[0], &buf[total - carry], carry);
    } else {
      carry = total;
    }
  }
  return false;
}

// xdg-desktop-portal-kde (FakeInput path, e.g. Plasma <= 6.5) passes NotifyPointerAxisDiscrete
// steps directly to org_kde_kwin_fake_input::axis() without scaling to Wayland wheel degrees (15.0).
// Newer builds using libei call ei_device_scroll_discrete(..., delta * 120) and must NOT be scaled.
bool detect_kde_fake_input_discrete_scroll_bug() {
  const char* desk = std::getenv("XDG_CURRENT_DESKTOP");
  const char* kdeFull = std::getenv("KDE_FULL_SESSION");
  const bool isKde =
      (desk && (contains_ascii_case_insensitive(desk, "kde") ||
                contains_ascii_case_insensitive(desk, "plasma"))) ||
      (kdeFull && kdeFull[0] != '\0' && std::strcmp(kdeFull, "false") != 0 && std::strcmp(kdeFull, "0") != 0);
  if (!isKde) return false;
  static const char* const kCandidates[] = {
      "/usr/libexec/xdg-desktop-portal-kde",
      "/usr/lib/xdg-desktop-portal-kde",
      "/usr/lib/x86_64-linux-gnu/libexec/xdg-desktop-portal-kde",
      "/usr/lib/aarch64-linux-gnu/libexec/xdg-desktop-portal-kde",
      "/usr/lib64/xdg-desktop-portal-kde",
  };
  for (const char* path : kCandidates) {
    if (::access(path, R_OK) != 0) continue;
    if (file_contains_ascii_marker(path, "ei_device_scroll_discrete")) {
      return false;
    }
    if (file_contains_ascii_marker(path, "org_kde_kwin_fake_input")) {
      return true;
    }
  }
  return false;
}

int32_t wire_button_to_evdev(uint8_t button) {
  switch (button) {
    case 1: return BTN_LEFT;
    case 2: return BTN_RIGHT;
    case 3: return BTN_MIDDLE;
    case 4: return BTN_SIDE;
    case 5: return BTN_EXTRA;
    default: return 0;
  }
}

bool decode_next_utf8(const std::string& s, size_t& pos, uint32_t& cp) {
  if (pos >= s.size()) return false;
  unsigned char c0 = static_cast<unsigned char>(s[pos]);
  if (c0 < 0x80) {
    cp = c0;
    pos += 1;
    return true;
  }
  if ((c0 & 0xE0) == 0xC0 && pos + 1 < s.size()) {
    unsigned char c1 = static_cast<unsigned char>(s[pos + 1]);
    if ((c1 & 0xC0) == 0x80) {
      cp = ((c0 & 0x1FU) << 6) | (c1 & 0x3FU);
      pos += 2;
      return true;
    }
  } else if ((c0 & 0xF0) == 0xE0 && pos + 2 < s.size()) {
    unsigned char c1 = static_cast<unsigned char>(s[pos + 1]);
    unsigned char c2 = static_cast<unsigned char>(s[pos + 2]);
    if ((c1 & 0xC0) == 0x80 && (c2 & 0xC0) == 0x80) {
      cp = ((c0 & 0x0FU) << 12) | ((c1 & 0x3FU) << 6) | (c2 & 0x3FU);
      pos += 3;
      return true;
    }
  } else if ((c0 & 0xF8) == 0xF0 && pos + 3 < s.size()) {
    unsigned char c1 = static_cast<unsigned char>(s[pos + 1]);
    unsigned char c2 = static_cast<unsigned char>(s[pos + 2]);
    unsigned char c3 = static_cast<unsigned char>(s[pos + 3]);
    if ((c1 & 0xC0) == 0x80 && (c2 & 0xC0) == 0x80 && (c3 & 0xC0) == 0x80) {
      cp = ((c0 & 0x07U) << 18) | ((c1 & 0x3FU) << 12) | ((c2 & 0x3FU) << 6) | (c3 & 0x3FU);
      pos += 4;
      return true;
    }
  }
  pos += 1;
  cp = 0;
  return true;
}

const spa_pod* build_portal_pw_enum_format(spa_pod_builder* b, uint32_t fps) {
  spa_fraction fzero = SPA_FRACTION(0, 1);
  spa_fraction fdef = SPA_FRACTION(std::clamp<uint32_t>(fps, 15, 120), 1);
  spa_fraction fmn = SPA_FRACTION(1, 1);
  spa_fraction fmx = SPA_FRACTION(120, 1);

  spa_rectangle def = SPA_RECTANGLE(1920, 1080);
  spa_rectangle mn = SPA_RECTANGLE(320, 240);
  spa_rectangle mx = SPA_RECTANGLE(7680, 4320);
  return reinterpret_cast<const spa_pod*>(spa_pod_builder_add_object(
      b,
      SPA_TYPE_OBJECT_Format, SPA_PARAM_EnumFormat,
      SPA_FORMAT_mediaType, SPA_POD_Id(SPA_MEDIA_TYPE_video),
      SPA_FORMAT_mediaSubtype, SPA_POD_Id(SPA_MEDIA_SUBTYPE_raw),
      SPA_FORMAT_VIDEO_format, SPA_POD_CHOICE_ENUM_Id(
          5,
          SPA_VIDEO_FORMAT_BGRx,
          SPA_VIDEO_FORMAT_BGRx,
          SPA_VIDEO_FORMAT_BGRA,
          SPA_VIDEO_FORMAT_RGBx,
          SPA_VIDEO_FORMAT_RGBA),
      SPA_FORMAT_VIDEO_size, SPA_POD_CHOICE_RANGE_Rectangle(&def, &mn, &mx),
      SPA_FORMAT_VIDEO_framerate, SPA_POD_Fraction(&fzero),
      SPA_FORMAT_VIDEO_maxFramerate, SPA_POD_CHOICE_RANGE_Fraction(&fdef, &fmn, &fmx)));
}

const pw_stream_events kPortalPwEvents = {
    PW_VERSION_STREAM_EVENTS,
    nullptr,  // destroy
    [](void* data, enum pw_stream_state old, enum pw_stream_state state, const char* err) {
      WaylandPortalBackend::on_pw_state_changed(data, static_cast<int>(old), static_cast<int>(state), err);
    },
    nullptr,  // control_info
    nullptr,  // io_changed
    [](void* data, uint32_t id, const struct spa_pod* param) {
      WaylandPortalBackend::on_pw_param_changed(data, id, param);
    },
    nullptr,  // add_buffer
    nullptr,  // remove_buffer
    [](void* data) { WaylandPortalBackend::on_pw_process(data); },
    nullptr,  // drained
    nullptr,  // command
    nullptr,  // trigger_done
};

bool run_command_capture(const std::vector<std::string>& args, std::string& out_stdout) {
  out_stdout.clear();
  if (args.empty()) return false;
  int pipefd[2]{-1, -1};
  if (::pipe(pipefd) != 0) return false;
  pid_t pid = ::fork();
  if (pid < 0) {
    ::close(pipefd[0]);
    ::close(pipefd[1]);
    return false;
  }
  if (pid == 0) {
    ::close(pipefd[0]);
    ::dup2(pipefd[1], STDOUT_FILENO);
    int devnull = ::open("/dev/null", O_WRONLY);
    if (devnull >= 0) {
      ::dup2(devnull, STDERR_FILENO);
      ::close(devnull);
    }
    ::close(pipefd[1]);
    std::vector<char*> argv;
    argv.reserve(args.size() + 1);
    for (const auto& s : args) argv.push_back(const_cast<char*>(s.c_str()));
    argv.push_back(nullptr);
    ::execvp(argv[0], argv.data());
    ::_exit(127);
  }
  ::close(pipefd[1]);
  char buf[4096];
  for (;;) {
    ssize_t n = ::read(pipefd[0], buf, sizeof(buf));
    if (n > 0) {
      out_stdout.append(buf, static_cast<size_t>(n));
      if (out_stdout.size() > 1024 * 1024) break;
    } else if (n < 0 && errno == EINTR) {
      continue;
    } else {
      break;
    }
  }
  ::close(pipefd[0]);
  int status = 0;
  while (::waitpid(pid, &status, 0) < 0 && errno == EINTR) {}
  return WIFEXITED(status) && WEXITSTATUS(status) == 0;
}

bool command_exists_in_path(const char* name) {
  if (!name || !name[0]) return false;
  const char* path_env = std::getenv("PATH");
  if (!path_env) path_env = "/usr/local/bin:/usr/bin:/bin";
  std::stringstream ss(path_env);
  std::string dir;
  while (std::getline(ss, dir, ':')) {
    if (dir.empty()) continue;
    std::string full = dir + "/" + name;
    if (::access(full.c_str(), X_OK) == 0) return true;
  }
  return false;
}

void mkdir_p(const std::string& dir) {
  if (dir.empty()) return;
  std::string cur;
  size_t i = 0;
  if (dir[0] == '/') {
    cur = "/";
    i = 1;
  }
  while (i <= dir.size()) {
    size_t slash = dir.find('/', i);
    std::string part = (slash == std::string::npos) ? dir.substr(i) : dir.substr(i, slash - i);
    if (!part.empty()) {
      if (!cur.empty() && cur.back() != '/') cur.push_back('/');
      cur += part;
      ::mkdir(cur.c_str(), 0700);
    }
    if (slash == std::string::npos) break;
    i = slash + 1;
  }
}

// Minimal recursive-descent JSON reader solely for parsing `kscreen-doctor --json`.
struct MiniJson {
  enum Type { Null, Bool, Number, String, Array, Object };
  Type type = Null;
  bool bval = false;
  double nval = 0.0;
  std::string sval;
  std::vector<MiniJson> arr;
  std::vector<std::pair<std::string, MiniJson>> obj;

  const MiniJson* field(const char* key) const {
    if (type != Object) return nullptr;
    for (const auto& kv : obj) {
      if (kv.first == key) return &kv.second;
    }
    return nullptr;
  }
};

class MiniJsonParser {
 public:
  explicit MiniJsonParser(const std::string& src) : s_(src) {}

  bool parse(MiniJson& out) {
    skip_ws();
    return parse_value(out);
  }

 private:
  void skip_ws() {
    while (pos_ < s_.size() && (s_[pos_] == ' ' || s_[pos_] == '\t' || s_[pos_] == '\r' || s_[pos_] == '\n')) {
      ++pos_;
    }
  }

  bool parse_string(std::string& out) {
    if (pos_ >= s_.size() || s_[pos_] != '"') return false;
    ++pos_;
    out.clear();
    while (pos_ < s_.size()) {
      char c = s_[pos_++];
      if (c == '"') return true;
      if (c == '\\' && pos_ < s_.size()) {
        char e = s_[pos_++];
        switch (e) {
          case '"': out.push_back('"'); break;
          case '\\': out.push_back('\\'); break;
          case '/': out.push_back('/'); break;
          case 'n': out.push_back('\n'); break;
          case 'r': out.push_back('\r'); break;
          case 't': out.push_back('\t'); break;
          case 'u':
            if (pos_ + 4 <= s_.size()) pos_ += 4;
            break;
          default: out.push_back(e); break;
        }
      } else {
        out.push_back(c);
      }
    }
    return false;
  }

  bool parse_value(MiniJson& out) {
    skip_ws();
    if (pos_ >= s_.size()) return false;
    char c = s_[pos_];
    if (c == '{') {
      out.type = MiniJson::Object;
      ++pos_;
      skip_ws();
      if (pos_ < s_.size() && s_[pos_] == '}') {
        ++pos_;
        return true;
      }
      for (;;) {
        skip_ws();
        std::string key;
        if (!parse_string(key)) return false;
        skip_ws();
        if (pos_ >= s_.size() || s_[pos_] != ':') return false;
        ++pos_;
        MiniJson val;
        if (!parse_value(val)) return false;
        out.obj.emplace_back(std::move(key), std::move(val));
        skip_ws();
        if (pos_ < s_.size() && s_[pos_] == ',') {
          ++pos_;
          continue;
        }
        if (pos_ < s_.size() && s_[pos_] == '}') {
          ++pos_;
          return true;
        }
        return false;
      }
    }
    if (c == '[') {
      out.type = MiniJson::Array;
      ++pos_;
      skip_ws();
      if (pos_ < s_.size() && s_[pos_] == ']') {
        ++pos_;
        return true;
      }
      for (;;) {
        MiniJson val;
        if (!parse_value(val)) return false;
        out.arr.push_back(std::move(val));
        skip_ws();
        if (pos_ < s_.size() && s_[pos_] == ',') {
          ++pos_;
          continue;
        }
        if (pos_ < s_.size() && s_[pos_] == ']') {
          ++pos_;
          return true;
        }
        return false;
      }
    }
    if (c == '"') {
      out.type = MiniJson::String;
      return parse_string(out.sval);
    }
    if (s_.compare(pos_, 4, "true") == 0) {
      out.type = MiniJson::Bool;
      out.bval = true;
      pos_ += 4;
      return true;
    }
    if (s_.compare(pos_, 5, "false") == 0) {
      out.type = MiniJson::Bool;
      out.bval = false;
      pos_ += 5;
      return true;
    }
    if (s_.compare(pos_, 4, "null") == 0) {
      out.type = MiniJson::Null;
      pos_ += 4;
      return true;
    }
    if (c == '-' || (c >= '0' && c <= '9')) {
      const char* start = s_.c_str() + pos_;
      char* end = nullptr;
      double v = std::strtod(start, &end);
      if (end == start) return false;
      out.type = MiniJson::Number;
      out.nval = v;
      pos_ = static_cast<size_t>(end - s_.c_str());
      return true;
    }
    return false;
  }

  const std::string& s_;
  size_t pos_ = 0;
};

bool get_portal_u32_prop(GDBusConnection* bus, const char* iface, const char* prop, uint32_t& out) {
  if (!bus) return false;
  GVariant* r = g_dbus_connection_call_sync(
      bus, kPortalBus, kPortalPath, "org.freedesktop.DBus.Properties", "Get",
      g_variant_new("(ss)", iface, prop),
      G_VARIANT_TYPE("(v)"), G_DBUS_CALL_FLAGS_NONE, 1500, nullptr, nullptr);
  if (!r) return false;
  bool ok = false;
  GVariant* inner = nullptr;
  g_variant_get(r, "(v)", &inner);
  if (inner && g_variant_is_of_type(inner, G_VARIANT_TYPE_UINT32)) {
    out = g_variant_get_uint32(inner);
    ok = true;
  }
  if (inner) g_variant_unref(inner);
  g_variant_unref(r);
  return ok;
}

GVariant* empty_options_dict() {
  GVariantBuilder b;
  g_variant_builder_init(&b, G_VARIANT_TYPE("a{sv}"));
  return g_variant_builder_end(&b);
}

bool is_kscreen_portrait_rotation(int rot) {
  return rot == 2 || rot == 8;
}

const char* kscreen_rotation_arg(int rot) {
  switch (rot) {
    case 2: return "left";
    case 4: return "inverted";
    case 8: return "right";
    default: return "none";
  }
}

bool is_common_modern_mode(uint32_t w, uint32_t h) {
  static constexpr std::pair<uint32_t, uint32_t> kCommon[] = {
      {3840, 2160}, {3440, 1440}, {3200, 1800}, {3000, 2000},
      {2880, 1800}, {2560, 1600}, {2560, 1440}, {2560, 1080},
      {2256, 1504}, {2048, 1152}, {1920, 1200}, {1920, 1080},
      {1680, 1050}, {1600, 900},  {1440, 900},  {1366, 768},
      {1280, 800},  {1280, 720},
  };
  for (const auto& kv : kCommon) {
    if (kv.first == w && kv.second == h) return true;
  }
  return false;
}

std::vector<DisplayModeOption> curate_display_modes(
    const std::vector<DisplayModeOption>& deduped,
    uint32_t cur_w,
    uint32_t cur_h,
    uint32_t nat_w,
    uint32_t nat_h) {
  auto sort_modes = [](std::vector<DisplayModeOption>& list) {
    std::sort(list.begin(), list.end(), [](const DisplayModeOption& a, const DisplayModeOption& b) {
      const uint64_t area_a = static_cast<uint64_t>(a.width) * a.height;
      const uint64_t area_b = static_cast<uint64_t>(b.width) * b.height;
      if (area_a != area_b) return area_a > area_b;
      return a.width > b.width;
    });
  };

  auto has_mode = [](const std::vector<DisplayModeOption>& list, uint32_t w, uint32_t h) {
    for (const auto& m : list) {
      if (m.width == w && m.height == h) return true;
    }
    return false;
  };

  const double nat_asp = (nat_w > 0 && nat_h > 0)
                             ? (static_cast<double>(nat_w) / static_cast<double>(nat_h))
                             : (16.0 / 9.0);
  bool has_modern_widescreen = false;
  for (const auto& m : deduped) {
    const double asp = static_cast<double>(m.width) / static_cast<double>(std::max<uint32_t>(1, m.height));
    if (m.width >= 1280 && m.height >= 720 && asp >= 1.45) {
      has_modern_widescreen = true;
      break;
    }
  }

  std::vector<DisplayModeOption> candidates;
  candidates.reserve(deduped.size());
  for (const auto& m : deduped) {
    const bool is_nat = (m.width == nat_w && m.height == nat_h);
    const bool is_cur = (m.width == cur_w && m.height == cur_h);
    if (is_nat || is_cur) {
      candidates.push_back(m);
      continue;
    }
    if (has_modern_widescreen) {
      if (m.width < 1280 || m.height < 720) continue;
      const double asp = static_cast<double>(m.width) / static_cast<double>(std::max<uint32_t>(1, m.height));
      // Keep custom HiDPI panel resolutions matching the monitor's native aspect ratio, while
      // avoiding redundant low-res near-duplicates such as 1360x768 alongside 1366x768.
      const bool same_nat_hidpi = (m.width >= 1920 && m.height >= 1080 && std::fabs(asp - nat_asp) <= 0.04);
      if (is_common_modern_mode(m.width, m.height) || same_nat_hidpi) {
        candidates.push_back(m);
      }
    } else {
      if (m.width >= 800 && m.height >= 600) {
        candidates.push_back(m);
      }
    }
  }

  if (candidates.empty()) {
    candidates = deduped;
  }
  sort_modes(candidates);

  constexpr size_t kMaxModes = 12;
  if (candidates.size() <= kMaxModes) {
    return candidates;
  }

  std::vector<DisplayModeOption> picked;
  picked.reserve(kMaxModes);
  for (const auto& m : candidates) {
    if ((m.width == nat_w && m.height == nat_h) || (m.width == cur_w && m.height == cur_h)) {
      if (!has_mode(picked, m.width, m.height)) picked.push_back(m);
    }
  }
  for (const auto& m : candidates) {
    if (picked.size() >= kMaxModes) break;
    if (has_mode(picked, m.width, m.height)) continue;
    const double asp = static_cast<double>(m.width) / static_cast<double>(std::max<uint32_t>(1, m.height));
    if (std::fabs(asp - nat_asp) <= 0.08) picked.push_back(m);
  }
  for (const auto& m : candidates) {
    if (picked.size() >= kMaxModes) break;
    if (!has_mode(picked, m.width, m.height)) picked.push_back(m);
  }
  sort_modes(picked);
  return picked;
}

}  // namespace

WaylandPortalBackend::~WaylandPortalBackend() {
  close();
}

void WaylandPortalBackend::on_pw_state_changed(void* userdata, int old_state, int state, const char* err) {
  auto* self = static_cast<WaylandPortalBackend*>(userdata);
  if (err && err[0] != '\0') {
    std::fprintf(stderr, "[portal] pipewire state %d -> %d error: %s\n", old_state, state, err);
    std::fflush(stderr);
  }
  if (self && !self->shutting_down_.load() && !self->pw_tearing_down_.load()) {
    if (state == PW_STREAM_STATE_ERROR ||
        (old_state == PW_STREAM_STATE_STREAMING && state == PW_STREAM_STATE_UNCONNECTED)) {
      std::fprintf(stderr, "[portal] PipeWire stream lost (%d -> %d); marking session dead\n", old_state, state);
      std::fflush(stderr);
      self->session_lost_.store(true);
    }
  }
}

void WaylandPortalBackend::on_pw_param_changed(void* userdata, uint32_t id, const spa_pod* param) {
  auto* self = static_cast<WaylandPortalBackend*>(userdata);
  if (self) self->handle_pw_param_changed(id, param);
}

void WaylandPortalBackend::on_pw_process(void* userdata) {
  auto* self = static_cast<WaylandPortalBackend*>(userdata);
  if (self) self->handle_pw_process();
}

std::string WaylandPortalBackend::restore_token_path() {
  const char* xdg = std::getenv("XDG_CONFIG_HOME");
  std::string base;
  if (xdg && xdg[0] != '\0') {
    base = xdg;
  } else if (const char* home = std::getenv("HOME"); home && home[0] != '\0') {
    base = std::string(home) + "/.config";
  } else {
    return "";
  }
  return base + "/ldq-remote/portal_restore_token";
}

std::string WaylandPortalBackend::load_restore_token() {
  if (const char* env_tok = std::getenv("LDQ_PORTAL_RESTORE_TOKEN"); env_tok && env_tok[0] != '\0') {
    return std::string(env_tok);
  }
  std::string path = restore_token_path();
  if (path.empty()) return "";
  std::ifstream ifs(path);
  if (!ifs.is_open()) return "";
  std::string tok;
  std::getline(ifs, tok);
  while (!tok.empty() && (tok.back() == '\r' || tok.back() == '\n' || tok.back() == ' ')) {
    tok.pop_back();
  }
  return tok;
}

void WaylandPortalBackend::save_restore_token(const std::string& token) {
  if (token.empty()) return;
  std::string path = restore_token_path();
  if (path.empty()) return;
  size_t slash = path.find_last_of('/');
  if (slash != std::string::npos) {
    mkdir_p(path.substr(0, slash));
  }
  std::string tmp = path + ".tmp";
  int fd = ::open(tmp.c_str(), O_WRONLY | O_CREAT | O_TRUNC, 0600);
  if (fd < 0) return;
  std::string content = token + "\n";
  ssize_t w = ::write(fd, content.data(), content.size());
  ::close(fd);
  if (w == static_cast<ssize_t>(content.size())) {
    ::rename(tmp.c_str(), path.c_str());
  } else {
    ::unlink(tmp.c_str());
  }
}

void WaylandPortalBackend::clear_restore_token() {
  std::string path = restore_token_path();
  if (!path.empty()) {
    ::unlink(path.c_str());
  }
}

std::string WaylandPortalBackend::normalize_utf8(const std::string& raw) {
  std::string out;
  out.reserve(raw.size());
  for (size_t i = 0; i < raw.size(); ++i) {
    if (raw[i] == '\r' && i + 1 < raw.size() && raw[i + 1] == '\n') continue;
    out.push_back(raw[i]);
  }
  return out;
}

void WaylandPortalBackend::dbus_thread_main() {
  gctx_ = g_main_context_new();
  g_main_context_push_thread_default(gctx_);
  gloop_ = g_main_loop_new(gctx_, FALSE);

  GError* err = nullptr;
  bus_ = g_bus_get_sync(G_BUS_TYPE_SESSION, nullptr, &err);
  if (err) {
    std::fprintf(stderr, "[portal] failed to connect session D-Bus: %s\n", err->message);
    std::fflush(stderr);
    g_error_free(err);
  }
  if (bus_) {
    const char* uniq = g_dbus_connection_get_unique_name(bus_);
    if (uniq) {
      std::string s = uniq;
      if (!s.empty() && s[0] == ':') s.erase(0, 1);
      std::replace(s.begin(), s.end(), '.', '_');
      bus_sender_sanitized_ = std::move(s);
    }
  }

  {
    std::lock_guard<std::mutex> lk(dbus_init_mu_);
    dbus_init_ok_ = (bus_ != nullptr && !bus_sender_sanitized_.empty());
    dbus_init_done_ = true;
  }
  dbus_init_cv_.notify_all();

  if (bus_) {
    g_main_loop_run(gloop_);
  }

  if (bus_) {
    if (sub_session_closed_ != 0) {
      g_dbus_connection_signal_unsubscribe(bus_, sub_session_closed_);
      sub_session_closed_ = 0;
    }
    if (sub_clip_owner_ != 0) {
      g_dbus_connection_signal_unsubscribe(bus_, sub_clip_owner_);
      sub_clip_owner_ = 0;
    }
    if (sub_clip_xfer_ != 0) {
      g_dbus_connection_signal_unsubscribe(bus_, sub_clip_xfer_);
      sub_clip_xfer_ = 0;
    }
    g_object_unref(bus_);
    bus_ = nullptr;
  }
  if (gloop_) {
    g_main_loop_unref(gloop_);
    gloop_ = nullptr;
  }
  if (gctx_) {
    g_main_context_pop_thread_default(gctx_);
    g_main_context_unref(gctx_);
    gctx_ = nullptr;
  }
}

bool WaylandPortalBackend::probe_portal_capabilities() {
  if (!bus_) return false;

  // Verify org.freedesktop.portal.Desktop owns its D-Bus name.
  GVariant* r = g_dbus_connection_call_sync(
      bus_, "org.freedesktop.DBus", "/org/freedesktop/DBus", "org.freedesktop.DBus", "NameHasOwner",
      g_variant_new("(s)", kPortalBus), G_VARIANT_TYPE("(b)"), G_DBUS_CALL_FLAGS_NONE, 1500, nullptr, nullptr);
  bool has_owner = false;
  if (r) {
    gboolean b = FALSE;
    g_variant_get(r, "(b)", &b);
    has_owner = (b != FALSE);
    g_variant_unref(r);
  }
  if (!has_owner) {
    // Attempt D-Bus activation via reading ScreenCast.version directly.
    if (!get_portal_u32_prop(bus_, kPortalScreenCastIface, "version", sc_version_) || sc_version_ == 0) {
      return false;
    }
  } else {
    if (!get_portal_u32_prop(bus_, kPortalScreenCastIface, "version", sc_version_) || sc_version_ == 0) {
      return false;
    }
  }

  (void)get_portal_u32_prop(bus_, kPortalScreenCastIface, "AvailableSourceTypes", sc_source_types_);
  (void)get_portal_u32_prop(bus_, kPortalScreenCastIface, "AvailableCursorModes", sc_cursor_modes_);
  if (!get_portal_u32_prop(bus_, kPortalRemoteDesktopIface, "version", rd_version_) || rd_version_ == 0) {
    std::fprintf(stderr, "[portal] ScreenCast v%u present, but RemoteDesktop portal is unavailable\n", sc_version_);
    std::fflush(stderr);
    return false;
  }
  (void)get_portal_u32_prop(bus_, kPortalRemoteDesktopIface, "AvailableDeviceTypes", rd_device_types_);

  uint32_t clip_ver = 0;
  portal_has_clipboard_ = get_portal_u32_prop(bus_, kPortalClipboardIface, "version", clip_ver) && clip_ver >= 1;
  return true;
}

bool WaylandPortalBackend::open(const std::string& display_name) {
  (void)display_name;
  close();
  shutting_down_.store(false);
  session_lost_.store(false);

  const char* sess_type = std::getenv("XDG_SESSION_TYPE");
  const char* wl_disp = std::getenv("WAYLAND_DISPLAY");
  const bool is_wayland =
      (sess_type && std::strcmp(sess_type, "wayland") == 0) || (wl_disp && wl_disp[0] != '\0');
  if (!is_wayland) {
    return false;
  }

  dbus_init_done_ = false;
  dbus_init_ok_ = false;
  dbus_thread_ = std::thread(&WaylandPortalBackend::dbus_thread_main, this);
  {
    std::unique_lock<std::mutex> lk(dbus_init_mu_);
    dbus_init_cv_.wait(lk, [this]() { return dbus_init_done_; });
  }
  if (!dbus_init_ok_ || !bus_) {
    close();
    return false;
  }

  if (!probe_portal_capabilities()) {
    close();
    return false;
  }

  has_kscreen_ = command_exists_in_path("kscreen-doctor");
  refresh_active_display_from_kscreen();
  if (active_disp_.id.empty()) {
    std::lock_guard<std::mutex> lk(disp_mu_);
    active_disp_.id = "portal-0";
    active_disp_.name = "Wayland Portal 显示器";
    active_disp_.is_primary = true;
    active_disp_.width = 1920;
    active_disp_.height = 1080;
    active_disp_.native_width = 1920;
    active_disp_.native_height = 1080;
    active_disp_.refresh_hz = 60;
    active_disp_.scale_percent = 100;
    active_disp_.native_scale_percent = 100;
  }

  wl_clip_available_ = wl_clip_.probe_available();

  std::printf("[portal] Wayland XDG Desktop Portal backend ready (ScreenCast v%u src=0x%x cur=0x%x, RemoteDesktop v%u dev=0x%x, Clipboard=%d, WlDataControl=%d, KScreen=%d)\n",
              sc_version_, sc_source_types_, sc_cursor_modes_,
              rd_version_, rd_device_types_,
              portal_has_clipboard_ ? 1 : 0,
              wl_clip_available_ ? 1 : 0,
              has_kscreen_ ? 1 : 0);
  std::fflush(stdout);
  return true;
}

void WaylandPortalBackend::close() {
  shutting_down_.store(true);
  privacy_curtain_.stop();
  stop_native_clipboard();

  // Abort any in-flight interactive Start request so no portal dialog lingers.
  {
    std::string req_path;
    {
      std::lock_guard<std::mutex> lk(active_req_mu_);
      req_path = active_req_path_;
    }
    if (bus_ && !req_path.empty()) {
      GVariant* r = g_dbus_connection_call_sync(
          bus_, kPortalBus, req_path.c_str(), kPortalRequestIface, "Close",
          nullptr, nullptr, G_DBUS_CALL_FLAGS_NONE, 500, nullptr, nullptr);
      if (r) g_variant_unref(r);
    }
  }

  release_all_held_inputs();
  disconnect_pipewire();
  close_portal_session();
  restore_original_scale();
  restore_original_mode();

  {
    std::unique_lock<std::mutex> wlk(clip_worker_mu_);
    clip_worker_cv_.wait_for(wlk, std::chrono::milliseconds(1500), [this]() {
      return active_clip_workers_ == 0;
    });
  }

  if (gloop_) {
    g_main_loop_quit(gloop_);
  }
  if (dbus_thread_.joinable()) {
    dbus_thread_.join();
  }
}

uint32_t WaylandPortalBackend::subscribe_on_dbus_thread(
    const char* sender,
    const char* iface,
    const char* member,
    const char* object_path,
    void* callback,
    void* user_data,
    void (*free_fn)(void*)) {
  if (!bus_ || !gctx_) {
    if (free_fn && user_data) free_fn(user_data);
    return 0;
  }
  struct SubReq {
    GDBusConnection* bus = nullptr;
    const char* sender = nullptr;
    const char* iface = nullptr;
    const char* member = nullptr;
    const char* object_path = nullptr;
    GDBusSignalCallback cb = nullptr;
    gpointer ud = nullptr;
    GDestroyNotify free_fn = nullptr;
    std::mutex mu;
    std::condition_variable cv;
    bool done = false;
    guint id = 0;
  };
  SubReq req;
  req.bus = bus_;
  req.sender = sender;
  req.iface = iface;
  req.member = member;
  req.object_path = object_path;
  req.cb = reinterpret_cast<GDBusSignalCallback>(callback);
  req.ud = user_data;
  req.free_fn = reinterpret_cast<GDestroyNotify>(free_fn);

  g_main_context_invoke(
      gctx_,
      +[](gpointer p) -> gboolean {
        auto* r = static_cast<SubReq*>(p);
        guint id = g_dbus_connection_signal_subscribe(
            r->bus, r->sender, r->iface, r->member, r->object_path,
            nullptr, G_DBUS_SIGNAL_FLAGS_NONE, r->cb, r->ud, r->free_fn);
        {
          std::lock_guard<std::mutex> lk(r->mu);
          r->id = id;
          r->done = true;
        }
        r->cv.notify_all();
        return G_SOURCE_REMOVE;
      },
      &req);

  std::unique_lock<std::mutex> lk(req.mu);
  req.cv.wait(lk, [&]() { return req.done; });
  return req.id;
}

bool WaylandPortalBackend::is_cancelled() const {
  return shutting_down_.load() || (cancel_checker_ && cancel_checker_());
}

bool WaylandPortalBackend::call_portal_request(
    const char* iface,
    const char* method,
    const std::string& session_handle,
    const char* parent_window,
    _GVariant* options_dict,
    int timeout_ms,
    uint32_t& out_response,
    _GVariant*& out_results) {
  out_response = 2;
  out_results = nullptr;
  if (!bus_ || is_cancelled()) {
    if (options_dict) g_variant_unref(options_dict);
    return false;
  }

  const uint64_t seq = ++token_seq_;
  const std::string handle_token = "ldq_" + std::to_string(static_cast<unsigned long>(::getpid())) + "_" + std::to_string(seq);
  const std::string expected_path = "/org/freedesktop/portal/desktop/request/" + bus_sender_sanitized_ + "/" + handle_token;

  // Rebuild options dictionary adding handle_token.
  GVariantBuilder ob;
  g_variant_builder_init(&ob, G_VARIANT_TYPE("a{sv}"));
  g_variant_builder_add(&ob, "{sv}", "handle_token", g_variant_new_string(handle_token.c_str()));
  if (options_dict) {
    GVariantIter it;
    g_variant_iter_init(&it, options_dict);
    const gchar* k = nullptr;
    GVariant* v = nullptr;
    while (g_variant_iter_next(&it, "{&sv}", &k, &v)) {
      if (k && std::strcmp(k, "handle_token") != 0 && v) {
        g_variant_builder_add(&ob, "{sv}", k, v);
      }
      if (v) g_variant_unref(v);
    }
    g_variant_unref(options_dict);
    options_dict = nullptr;
  }
  GVariant* final_opts = g_variant_builder_end(&ob);

  auto pending = std::make_shared<PendingRequest>();
  pending->request_path = expected_path;

  auto response_cb = +[](GDBusConnection*, const gchar*, const gchar*, const gchar*, const gchar*,
                         GVariant* params, gpointer user_data) {
    auto* holder = static_cast<std::shared_ptr<PendingRequest>*>(user_data);
    if (!holder || !(*holder) || !params) return;
    auto& pr = *holder;
    guint32 code = 2;
    GVariant* res = nullptr;
    g_variant_get(params, "(u@a{sv})", &code, &res);
    {
      std::lock_guard<std::mutex> lk(pr->mu);
      if (!pr->done) {
        pr->done = true;
        pr->response = code;
        pr->results = res;
        res = nullptr;
      }
    }
    if (res) g_variant_unref(res);
    pr->cv.notify_all();
  };
  auto destroy_holder = +[](gpointer p) {
    delete static_cast<std::shared_ptr<PendingRequest>*>(p);
  };

  guint sub1 = subscribe_on_dbus_thread(
      kPortalBus, kPortalRequestIface, "Response", expected_path.c_str(),
      reinterpret_cast<void*>(response_cb),
      new std::shared_ptr<PendingRequest>(pending), destroy_holder);

  GVariant* params = nullptr;
  if (session_handle.empty()) {
    params = g_variant_new("(@a{sv})", final_opts);
  } else if (parent_window == nullptr) {
    params = g_variant_new("(o@a{sv})", session_handle.c_str(), final_opts);
  } else {
    params = g_variant_new("(os@a{sv})", session_handle.c_str(), parent_window, final_opts);
  }

  GError* err = nullptr;
  GVariant* ret = g_dbus_connection_call_sync(
      bus_, kPortalBus, kPortalPath, iface, method,
      params, G_VARIANT_TYPE("(o)"), G_DBUS_CALL_FLAGS_NONE, 5000, nullptr, &err);
  if (err || !ret) {
    if (err) {
      std::fprintf(stderr, "[portal] %s.%s call failed: %s\n", iface, method, err->message);
      std::fflush(stderr);
      g_error_free(err);
    }
    g_dbus_connection_signal_unsubscribe(bus_, sub1);
    return false;
  }

  const gchar* actual_path_c = nullptr;
  g_variant_get(ret, "(&o)", &actual_path_c);
  std::string actual_path = actual_path_c ? actual_path_c : expected_path;
  g_variant_unref(ret);

  guint sub2 = 0;
  if (actual_path != expected_path) {
    sub2 = subscribe_on_dbus_thread(
        kPortalBus, kPortalRequestIface, "Response", actual_path.c_str(),
        reinterpret_cast<void*>(response_cb),
        new std::shared_ptr<PendingRequest>(pending), destroy_holder);
  }

  {
    std::lock_guard<std::mutex> lk(active_req_mu_);
    active_req_path_ = actual_path;
  }

  const auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(timeout_ms);
  {
    std::unique_lock<std::mutex> lk(pending->mu);
    while (!pending->done && !is_cancelled()) {
      auto now = std::chrono::steady_clock::now();
      if (now >= deadline) break;
      auto slice = std::min(deadline, now + std::chrono::milliseconds(200));
      pending->cv.wait_until(lk, slice);
    }
  }

  {
    std::lock_guard<std::mutex> lk(active_req_mu_);
    if (active_req_path_ == actual_path) active_req_path_.clear();
  }

  g_dbus_connection_signal_unsubscribe(bus_, sub1);
  if (sub2 != 0) g_dbus_connection_signal_unsubscribe(bus_, sub2);

  bool got_response = false;
  {
    std::lock_guard<std::mutex> lk(pending->mu);
    got_response = pending->done;
    out_response = pending->response;
    out_results = pending->results;
    pending->results = nullptr;
  }

  if (!got_response) {
    // Timed out or shutting down: close the request so any portal dialog dismisses cleanly.
    GVariant* rc = g_dbus_connection_call_sync(
        bus_, kPortalBus, actual_path.c_str(), kPortalRequestIface, "Close",
        nullptr, nullptr, G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, nullptr);
    if (rc) g_variant_unref(rc);
    std::fprintf(stderr, "[portal] %s.%s timed out waiting for portal response\n", iface, method);
    std::fflush(stderr);
    return false;
  }
  return true;
}

bool WaylandPortalBackend::open_pipewire_remote_fd(int& out_fd) {
  out_fd = -1;
  if (!bus_ || session_handle_.empty()) return false;
  GError* err = nullptr;
  GUnixFDList* fd_list = nullptr;
  GVariant* res = g_dbus_connection_call_with_unix_fd_list_sync(
      bus_, kPortalBus, kPortalPath, kPortalScreenCastIface, "OpenPipeWireRemote",
      g_variant_new("(o@a{sv})", session_handle_.c_str(), empty_options_dict()),
      G_VARIANT_TYPE("(h)"), G_DBUS_CALL_FLAGS_NONE, 5000,
      nullptr, &fd_list, nullptr, &err);
  if (err || !res) {
    if (err) {
      std::fprintf(stderr, "[portal] OpenPipeWireRemote failed: %s\n", err->message);
      std::fflush(stderr);
      g_error_free(err);
    }
    if (res) g_variant_unref(res);
    if (fd_list) g_object_unref(fd_list);
    return false;
  }
  if (fd_list) {
    gint32 idx = -1;
    g_variant_get(res, "(h)", &idx);
    if (idx >= 0) {
      out_fd = g_unix_fd_list_get(fd_list, idx, nullptr);
    }
    g_object_unref(fd_list);
  }
  g_variant_unref(res);
  return out_fd >= 0;
}

void WaylandPortalBackend::close_portal_session() {
  session_started_ = false;
  clipboard_enabled_ = false;
  approved_devices_ = 0;

  if (bus_) {
    if (sub_session_closed_ != 0) {
      g_dbus_connection_signal_unsubscribe(bus_, sub_session_closed_);
      sub_session_closed_ = 0;
    }
    if (sub_clip_owner_ != 0) {
      g_dbus_connection_signal_unsubscribe(bus_, sub_clip_owner_);
      sub_clip_owner_ = 0;
    }
    if (sub_clip_xfer_ != 0) {
      g_dbus_connection_signal_unsubscribe(bus_, sub_clip_xfer_);
      sub_clip_xfer_ = 0;
    }
    if (!session_handle_.empty()) {
      GVariant* r = g_dbus_connection_call_sync(
          bus_, kPortalBus, session_handle_.c_str(), kPortalSessionIface, "Close",
          nullptr, nullptr, G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, nullptr);
      if (r) g_variant_unref(r);
    }
  }
  session_handle_.clear();
  active_stream_ = PortalStreamInfo{};
  portal_stream_w_ = 0;
  portal_stream_h_ = 0;
}

bool WaylandPortalBackend::start_portal_session_once(
    bool allow_virtual, const std::string& restore_token, bool& out_token_rejected) {
  out_token_rejected = false;
  close_portal_session();

  // 1. RemoteDesktop.CreateSession
  const uint64_t sseq = ++token_seq_;
  const std::string sess_tok = "ldq_sess_" + std::to_string(static_cast<unsigned long>(::getpid())) + "_" + std::to_string(sseq);
  GVariantBuilder cb;
  g_variant_builder_init(&cb, G_VARIANT_TYPE("a{sv}"));
  g_variant_builder_add(&cb, "{sv}", "session_handle_token", g_variant_new_string(sess_tok.c_str()));

  uint32_t resp = 2;
  GVariant* res = nullptr;
  if (!call_portal_request(kPortalRemoteDesktopIface, "CreateSession", "", nullptr,
                           g_variant_builder_end(&cb), 10000, resp, res) ||
      resp != 0 || !res) {
    if (res) g_variant_unref(res);
    return false;
  }

  std::string sess_handle;
  if (GVariant* v = g_variant_lookup_value(res, "session_handle", nullptr)) {
    if (g_variant_is_of_type(v, G_VARIANT_TYPE_STRING) || g_variant_is_of_type(v, G_VARIANT_TYPE_OBJECT_PATH)) {
      sess_handle = g_variant_get_string(v, nullptr);
    }
    g_variant_unref(v);
  }
  g_variant_unref(res);
  res = nullptr;

  if (sess_handle.empty()) {
    std::fprintf(stderr, "[portal] CreateSession succeeded without session_handle\n");
    std::fflush(stderr);
    return false;
  }
  session_handle_ = sess_handle;

  // Subscribe to Session.Closed immediately on dbus_thread_'s GMainContext.
  auto session_closed_cb = +[](GDBusConnection*, const gchar*, const gchar*, const gchar*, const gchar*, GVariant*, gpointer ud) {
    auto* self = static_cast<WaylandPortalBackend*>(ud);
    if (self) self->on_session_closed();
  };
  sub_session_closed_ = subscribe_on_dbus_thread(
      kPortalBus, kPortalSessionIface, "Closed", session_handle_.c_str(),
      reinterpret_cast<void*>(session_closed_cb), this, nullptr);

  // 2. RemoteDesktop.SelectDevices (persist_mode & restore_token belong here for combined sessions).
  GVariantBuilder db;
  g_variant_builder_init(&db, G_VARIANT_TYPE("a{sv}"));
  uint32_t want_devs = kPortalDeviceKeyboard | kPortalDevicePointer;
  if (rd_device_types_ != 0) {
    want_devs &= rd_device_types_;
    if (want_devs == 0) want_devs = rd_device_types_;
  }
  g_variant_builder_add(&db, "{sv}", "types", g_variant_new_uint32(want_devs));
  if (rd_version_ >= 2) {
    g_variant_builder_add(&db, "{sv}", "persist_mode", g_variant_new_uint32(kPortalPersistRevoke));
    if (!restore_token.empty()) {
      g_variant_builder_add(&db, "{sv}", "restore_token", g_variant_new_string(restore_token.c_str()));
    }
  }
  if (!call_portal_request(kPortalRemoteDesktopIface, "SelectDevices", session_handle_, nullptr,
                           g_variant_builder_end(&db), 10000, resp, res) ||
      resp != 0) {
    if (res) g_variant_unref(res);
    if (!restore_token.empty()) out_token_rejected = true;
    close_portal_session();
    return false;
  }
  if (res) {
    g_variant_unref(res);
    res = nullptr;
  }

  // 3. ScreenCast.SelectSources (combined onto the same RemoteDesktop session).
  GVariantBuilder sb;
  g_variant_builder_init(&sb, G_VARIANT_TYPE("a{sv}"));
  uint32_t want_sources = kPortalSourceMonitor;
  if (allow_virtual && (sc_source_types_ & kPortalSourceVirtual) != 0) {
    want_sources |= kPortalSourceVirtual;
  }
  g_variant_builder_add(&sb, "{sv}", "types", g_variant_new_uint32(want_sources));
  g_variant_builder_add(&sb, "{sv}", "multiple", g_variant_new_boolean(FALSE));
  if ((sc_cursor_modes_ & kPortalCursorMetadata) != 0) {
    g_variant_builder_add(&sb, "{sv}", "cursor_mode", g_variant_new_uint32(kPortalCursorMetadata));
  } else if ((sc_cursor_modes_ & kPortalCursorEmbedded) != 0) {
    g_variant_builder_add(&sb, "{sv}", "cursor_mode", g_variant_new_uint32(kPortalCursorEmbedded));
  }
  if (!call_portal_request(kPortalScreenCastIface, "SelectSources", session_handle_, nullptr,
                           g_variant_builder_end(&sb), 10000, resp, res) ||
      resp != 0) {
    if (res) g_variant_unref(res);
    close_portal_session();
    return false;
  }
  if (res) {
    g_variant_unref(res);
    res = nullptr;
  }

  // 4. Optional Clipboard.RequestClipboard before Start.
  bool clip_requested = false;
  if (portal_has_clipboard_) {
    GError* cerr = nullptr;
    GVariant* cr = g_dbus_connection_call_sync(
        bus_, kPortalBus, kPortalPath, kPortalClipboardIface, "RequestClipboard",
        g_variant_new("(o@a{sv})", session_handle_.c_str(), empty_options_dict()),
        nullptr, G_DBUS_CALL_FLAGS_NONE, 3000, nullptr, &cerr);
    if (cerr) {
      std::fprintf(stderr, "[portal] RequestClipboard unavailable (%s); falling back to X11 clipboard\n", cerr->message);
      std::fflush(stderr);
      g_error_free(cerr);
    } else {
      clip_requested = true;
    }
    if (cr) g_variant_unref(cr);
  }

  // 5. RemoteDesktop.Start (may prompt user on first run when no restore_token exists).
  if (restore_token.empty()) {
    std::printf("[portal] awaiting desktop remote-control permission approval (first-time authorization)...\n");
    std::fflush(stdout);
    if (consent_wait_cb_) {
      consent_wait_cb_(120);
    }
  }
  if (!call_portal_request(kPortalRemoteDesktopIface, "Start", session_handle_, "",
                           empty_options_dict(), 120000, resp, res)) {
    if (res) g_variant_unref(res);
    close_portal_session();
    return false;
  }
  if (resp != 0 || !res) {
    std::fprintf(stderr, "[portal] RemoteDesktop.Start rejected (response=%u)\n", resp);
    std::fflush(stderr);
    if (res) g_variant_unref(res);
    if (!restore_token.empty()) out_token_rejected = true;
    close_portal_session();
    return false;
  }

  // Parse Start results: restore_token, devices, clipboard_enabled, streams.
  if (GVariant* v = g_variant_lookup_value(res, "restore_token", G_VARIANT_TYPE_STRING)) {
    const char* new_tok = g_variant_get_string(v, nullptr);
    if (new_tok && new_tok[0] != '\0') {
      save_restore_token(new_tok);
    }
    g_variant_unref(v);
  }
  if (GVariant* v = g_variant_lookup_value(res, "devices", G_VARIANT_TYPE_UINT32)) {
    approved_devices_ = g_variant_get_uint32(v);
    g_variant_unref(v);
  } else {
    approved_devices_ = want_devs;
  }

  bool clip_approved = clip_requested;
  if (GVariant* v = g_variant_lookup_value(res, "clipboard_enabled", G_VARIANT_TYPE_BOOLEAN)) {
    clip_approved = (g_variant_get_boolean(v) != FALSE);
    g_variant_unref(v);
  }

  PortalStreamInfo chosen{};
  if (GVariant* streams = g_variant_lookup_value(res, "streams", G_VARIANT_TYPE("a(ua{sv})"))) {
    GVariantIter sit;
    g_variant_iter_init(&sit, streams);
    guint32 node_id = 0;
    GVariant* props = nullptr;
    while (g_variant_iter_next(&sit, "(u@a{sv})", &node_id, &props)) {
      if (chosen.node_id == 0 && node_id != 0) {
        chosen.node_id = node_id;
        if (props) {
          if (GVariant* sz = g_variant_lookup_value(props, "size", G_VARIANT_TYPE("(ii)"))) {
            gint32 w = 0, h = 0;
            g_variant_get(sz, "(ii)", &w, &h);
            if (w > 0 && h > 0) {
              chosen.width = static_cast<uint32_t>(w);
              chosen.height = static_cast<uint32_t>(h);
            }
            g_variant_unref(sz);
          }
          if (GVariant* pos = g_variant_lookup_value(props, "position", G_VARIANT_TYPE("(ii)"))) {
            gint32 x = 0, y = 0;
            g_variant_get(pos, "(ii)", &x, &y);
            chosen.pos_x = x;
            chosen.pos_y = y;
            g_variant_unref(pos);
          }
          if (GVariant* st = g_variant_lookup_value(props, "source_type", G_VARIANT_TYPE_UINT32)) {
            chosen.source_type = g_variant_get_uint32(st);
            g_variant_unref(st);
          }
          if (GVariant* idv = g_variant_lookup_value(props, "id", G_VARIANT_TYPE_STRING)) {
            chosen.output_id = g_variant_get_string(idv, nullptr);
            g_variant_unref(idv);
          }
        }
      }
      if (props) g_variant_unref(props);
    }
    g_variant_unref(streams);
  }
  g_variant_unref(res);

  if (chosen.node_id == 0) {
    std::fprintf(stderr, "[portal] Start returned no PipeWire screen stream\n");
    std::fflush(stderr);
    if (!restore_token.empty()) out_token_rejected = true;
    close_portal_session();
    return false;
  }

  active_stream_ = chosen;
  portal_stream_w_ = chosen.width;
  portal_stream_h_ = chosen.height;
  if (chosen.width > 0 && chosen.height > 0) {
    coord_w_.store(static_cast<double>(chosen.width));
    coord_h_.store(static_cast<double>(chosen.height));
  }

  clipboard_enabled_ = clip_approved;
  if (clipboard_enabled_) {
    auto clip_cb = +[](GDBusConnection*, const gchar*, const gchar*, const gchar*, const gchar* sig,
                       GVariant* params, gpointer ud) {
      auto* self = static_cast<WaylandPortalBackend*>(ud);
      if (self && sig) self->on_clipboard_signal(sig, params);
    };
    sub_clip_owner_ = subscribe_on_dbus_thread(
        kPortalBus, kPortalClipboardIface, "SelectionOwnerChanged", kPortalPath,
        reinterpret_cast<void*>(clip_cb), this, nullptr);
    sub_clip_xfer_ = subscribe_on_dbus_thread(
        kPortalBus, kPortalClipboardIface, "SelectionTransfer", kPortalPath,
        reinterpret_cast<void*>(clip_cb), this, nullptr);
  }

  kde_fake_input_scroll_bug_ = detect_kde_fake_input_discrete_scroll_bug();
  session_started_ = true;
  std::printf("[portal] session started: node=%u stream=%ux%u@(%d,%d) devices=0x%x clipboard=%d kde_fake_input_scroll=%d\n",
              active_stream_.node_id, active_stream_.width, active_stream_.height,
              active_stream_.pos_x, active_stream_.pos_y, approved_devices_,
              clipboard_enabled_ ? 1 : 0, kde_fake_input_scroll_bug_ ? 1 : 0);
  std::fflush(stdout);
  return true;
}

bool WaylandPortalBackend::ensure_session_started(bool allow_virtual, uint32_t fps) {
  if (session_started_ && pw_stream_ && !session_lost_.load()) {
    return true;
  }
  disconnect_pipewire();

  const std::string saved_tok = load_restore_token();
  bool token_rejected = false;
  bool ok = start_portal_session_once(allow_virtual, saved_tok, token_rejected);
  if (!ok && !saved_tok.empty() && token_rejected && !is_cancelled()) {
    std::fprintf(stderr, "[portal] stored restore_token was rejected; retrying fresh authorization\n");
    std::fflush(stderr);
    clear_restore_token();
    bool dummy = false;
    ok = start_portal_session_once(allow_virtual, "", dummy);
  }
  if (!ok) {
    return false;
  }

  int pw_fd = -1;
  if (!open_pipewire_remote_fd(pw_fd)) {
    close_portal_session();
    return false;
  }
  if (!connect_pipewire_fd(pw_fd, active_stream_.node_id, fps)) {
    close_portal_session();
    return false;
  }

  // Wait up to 4s for initial PipeWire format negotiation.
  {
    std::unique_lock<std::mutex> lk(fmt_mu_);
    fmt_cv_.wait_for(lk, std::chrono::milliseconds(4000), [this]() {
      return (negotiated_w_ > 0 && negotiated_h_ > 0) || shutting_down_.load() || session_lost_.load();
    });
  }
  if (negotiated_w_ == 0 || negotiated_h_ == 0) {
    std::fprintf(stderr, "[portal] timed out waiting for PipeWire format on node=%u\n", active_stream_.node_id);
    std::fflush(stderr);
    disconnect_pipewire();
    close_portal_session();
    return false;
  }

  // Update active display metadata with real negotiated dimensions.
  refresh_active_display_from_kscreen();
  {
    std::lock_guard<std::mutex> lk(disp_mu_);
    if (active_disp_.width == 0 || active_disp_.height == 0) {
      active_disp_.width = negotiated_w_;
      active_disp_.height = negotiated_h_;
      active_disp_.native_width = negotiated_w_;
      active_disp_.native_height = negotiated_h_;
    }
    if (coord_w_.load() <= 0.0 || coord_h_.load() <= 0.0) {
      coord_w_.store(static_cast<double>(negotiated_w_));
      coord_h_.store(static_cast<double>(negotiated_h_));
    }
  }
  return true;
}

bool WaylandPortalBackend::connect_pipewire_fd(int pw_fd, uint32_t node_id, uint32_t fps) {
  disconnect_pipewire();
  pw_fps_ = std::clamp<uint32_t>(fps, 15, 120);

  std::call_once(g_portal_pw_init_once, []() { pw_init(nullptr, nullptr); });

  {
    std::lock_guard<std::mutex> lk(fmt_mu_);
    negotiated_w_ = 0;
    negotiated_h_ = 0;
    negotiated_fmt_ = 0;
  }

  pw_loop_ = pw_thread_loop_new("ldq-portal-pw", nullptr);
  if (!pw_loop_) {
    ::close(pw_fd);
    return false;
  }
  if (pw_thread_loop_start(pw_loop_) != 0) {
    pw_thread_loop_destroy(pw_loop_);
    pw_loop_ = nullptr;
    ::close(pw_fd);
    return false;
  }

  pw_thread_loop_lock(pw_loop_);
  pw_ctx_ = pw_context_new(pw_thread_loop_get_loop(pw_loop_), nullptr, 0);
  if (!pw_ctx_) {
    pw_thread_loop_unlock(pw_loop_);
    ::close(pw_fd);
    disconnect_pipewire();
    return false;
  }

  // pw_context_connect_fd takes ownership of pw_fd on success.
  pw_core_ = pw_context_connect_fd(pw_ctx_, pw_fd, nullptr, 0);
  if (!pw_core_) {
    pw_thread_loop_unlock(pw_loop_);
    ::close(pw_fd);
    disconnect_pipewire();
    return false;
  }

  pw_stream_ = pw_stream_new(
      pw_core_,
      "ldq-remote-streamer",
      pw_properties_new(
          PW_KEY_MEDIA_TYPE, "Video",
          PW_KEY_MEDIA_CATEGORY, "Capture",
          PW_KEY_MEDIA_ROLE, "Screen",
          nullptr));
  if (!pw_stream_) {
    pw_thread_loop_unlock(pw_loop_);
    disconnect_pipewire();
    return false;
  }

  pw_stream_listener_ = new spa_hook{};
  pw_stream_add_listener(pw_stream_, pw_stream_listener_, &kPortalPwEvents, this);

  uint8_t pod_buf[1024];
  spa_pod_builder b = SPA_POD_BUILDER_INIT(pod_buf, sizeof(pod_buf));
  const spa_pod* params[1] = {build_portal_pw_enum_format(&b, pw_fps_)};

  int rc = pw_stream_connect(
      pw_stream_,
      PW_DIRECTION_INPUT,
      node_id,
      static_cast<pw_stream_flags>(PW_STREAM_FLAG_AUTOCONNECT | PW_STREAM_FLAG_MAP_BUFFERS),
      params,
      1);
  pw_thread_loop_unlock(pw_loop_);

  if (rc != 0) {
    std::fprintf(stderr, "[portal] pw_stream_connect(node=%u) failed: %d\n", node_id, rc);
    std::fflush(stderr);
    disconnect_pipewire();
    return false;
  }
  return true;
}

void WaylandPortalBackend::disconnect_pipewire() {
  const bool prev = pw_tearing_down_.exchange(true);
  if (pw_loop_) {
    pw_thread_loop_lock(pw_loop_);
    if (pw_stream_) {
      pw_stream_destroy(pw_stream_);
      pw_stream_ = nullptr;
    }
    if (pw_stream_listener_) {
      delete pw_stream_listener_;
      pw_stream_listener_ = nullptr;
    }
    if (pw_core_) {
      pw_core_disconnect(pw_core_);
      pw_core_ = nullptr;
    }
    if (pw_ctx_) {
      pw_context_destroy(pw_ctx_);
      pw_ctx_ = nullptr;
    }
    pw_thread_loop_unlock(pw_loop_);
    pw_thread_loop_stop(pw_loop_);
    pw_thread_loop_destroy(pw_loop_);
    pw_loop_ = nullptr;
  }
  pw_tearing_down_.store(prev);
  {
    std::lock_guard<std::mutex> lk(frame_mu_);
    latest_frame_.clear();
    out_frame_.clear();
    frame_w_ = frame_h_ = 0;
    frame_stride_ = 0;
    frame_dirty_ = false;
  }
}

void WaylandPortalBackend::handle_pw_param_changed(uint32_t id, const spa_pod* param) {
  if (!param || id != SPA_PARAM_Format || !pw_stream_) return;
  spa_video_info_raw info{};
  if (spa_format_video_raw_parse(param, &info) < 0) return;
  if (info.size.width == 0 || info.size.height == 0) return;

  double synced_cw = 0.0;
  double synced_ch = 0.0;
  {
    std::lock_guard<std::mutex> lk(fmt_mu_);
    negotiated_w_ = info.size.width;
    negotiated_h_ = info.size.height;
    negotiated_fmt_ = info.format;
    ++format_gen_;
    const double sc = std::clamp(active_scale_.load(), 0.5, 4.0);
    synced_cw = std::max(1.0, static_cast<double>(info.size.width) / sc);
    synced_ch = std::max(1.0, static_cast<double>(info.size.height) / sc);
    coord_w_.store(synced_cw);
    coord_h_.store(synced_ch);
  }
  fmt_cv_.notify_all();

  std::printf("[portal] PipeWire negotiated format=%u size=%ux%u coord=%.1fx%.1f\n",
              info.format, info.size.width, info.size.height, synced_cw, synced_ch);
  std::fflush(stdout);

  uint8_t buf[1024];
  spa_pod_builder b = SPA_POD_BUILDER_INIT(buf, sizeof(buf));
  const spa_pod* params[2];
  params[0] = reinterpret_cast<const spa_pod*>(spa_pod_builder_add_object(
      &b,
      SPA_TYPE_OBJECT_ParamBuffers, SPA_PARAM_Buffers,
      SPA_PARAM_BUFFERS_buffers, SPA_POD_CHOICE_RANGE_Int(4, 2, 8),
      SPA_PARAM_BUFFERS_dataType, SPA_POD_CHOICE_FLAGS_Int((1 << SPA_DATA_MemPtr) | (1 << SPA_DATA_MemFd))));
  params[1] = reinterpret_cast<const spa_pod*>(spa_pod_builder_add_object(
      &b,
      SPA_TYPE_OBJECT_ParamMeta, SPA_PARAM_Meta,
      SPA_PARAM_META_type, SPA_POD_Id(SPA_META_Cursor),
      SPA_PARAM_META_size, SPA_POD_CHOICE_RANGE_Int(
          static_cast<int32_t>(sizeof(spa_meta_cursor) + sizeof(spa_meta_bitmap) + 128 * 128 * 4),
          static_cast<int32_t>(sizeof(spa_meta_cursor)),
          1024 * 1024)));
  pw_stream_update_params(pw_stream_, params, 2);
}

void WaylandPortalBackend::handle_pw_process() {
  if (!pw_stream_) return;
  pw_buffer* latest_vid_buf = nullptr;
  while (pw_buffer* b = pw_stream_dequeue_buffer(pw_stream_)) {
    spa_buffer* sb = b->buffer;
    if (sb) {
      auto* mc = static_cast<spa_meta_cursor*>(
          spa_buffer_find_meta_data(sb, SPA_META_Cursor, sizeof(spa_meta_cursor)));
      if (mc && spa_meta_cursor_is_valid(mc)) {
        std::lock_guard<std::mutex> clk(cur_mu_);
        cur_has_data_ = true;
        if (mc->position.x != cur_x_ || mc->position.y != cur_y_) {
          cur_x_ = mc->position.x;
          cur_y_ = mc->position.y;
          cur_pos_dirty_ = true;
        }
        if (mc->bitmap_offset != 0) {
          auto* mb = SPA_MEMBER(mc, mc->bitmap_offset, spa_meta_bitmap);
          if (mb->size.width > 0 && mb->size.height > 0 &&
              mb->size.width <= 256 && mb->size.height <= 256 && mb->stride > 0) {
            const uint8_t* src_base = SPA_MEMBER(mb, mb->offset, uint8_t);
            const uint32_t cw = mb->size.width;
            const uint32_t ch = mb->size.height;
            std::vector<uint8_t> rgba(static_cast<size_t>(cw) * ch * 4);
            const bool is_bgra = (mb->format == SPA_VIDEO_FORMAT_BGRA || mb->format == SPA_VIDEO_FORMAT_BGRx);
            for (uint32_t y = 0; y < ch; ++y) {
              const uint8_t* row = src_base + static_cast<size_t>(y) * static_cast<size_t>(mb->stride);
              uint8_t* dst = rgba.data() + static_cast<size_t>(y) * cw * 4;
              for (uint32_t x = 0; x < cw; ++x) {
                uint8_t c0 = row[x * 4 + 0];
                uint8_t c1 = row[x * 4 + 1];
                uint8_t c2 = row[x * 4 + 2];
                uint8_t a = row[x * 4 + 3];
                uint8_t r = is_bgra ? c2 : c0;
                uint8_t g = c1;
                uint8_t bl = is_bgra ? c0 : c2;
                if (a > 0 && a < 255) {
                  r = static_cast<uint8_t>(std::min<unsigned>(255, (static_cast<unsigned>(r) * 255U) / a));
                  g = static_cast<uint8_t>(std::min<unsigned>(255, (static_cast<unsigned>(g) * 255U) / a));
                  bl = static_cast<uint8_t>(std::min<unsigned>(255, (static_cast<unsigned>(bl) * 255U) / a));
                }
                dst[x * 4 + 0] = r;
                dst[x * 4 + 1] = g;
                dst[x * 4 + 2] = bl;
                dst[x * 4 + 3] = a;
              }
            }
            uint16_t hx = static_cast<uint16_t>(std::clamp<int>(mc->hotspot.x, 0, static_cast<int>(cw - 1)));
            uint16_t hy = static_cast<uint16_t>(std::clamp<int>(mc->hotspot.y, 0, static_cast<int>(ch - 1)));
            uint32_t h = fnv1a_cursor_hash(static_cast<uint16_t>(cw), static_cast<uint16_t>(ch), hx, hy, rgba.data(), rgba.size());
            cur_empty_since_ms_ = 0;
            if (!cur_visible_ || h != cur_hash_ || cw != cur_w_ || ch != cur_h_ || hx != cur_hot_x_ || hy != cur_hot_y_) {
              cur_rgba_ = std::move(rgba);
              cur_w_ = static_cast<uint16_t>(cw);
              cur_h_ = static_cast<uint16_t>(ch);
              cur_hot_x_ = hx;
              cur_hot_y_ = hy;
              cur_hash_ = h;
              cur_visible_ = true;
              cur_shape_dirty_ = true;
            }
          } else if (cur_visible_) {
            if (cur_empty_since_ms_ == 0) {
              cur_empty_since_ms_ = steady_now_ms();
            }
          }
        }
      }
    }

    const bool corrupted = sb && sb->n_datas > 0 && sb->datas[0].chunk != nullptr &&
                           (sb->datas[0].chunk->flags & SPA_CHUNK_FLAG_CORRUPTED) != 0;
    const bool has_video = !corrupted && sb && sb->n_datas > 0 && sb->datas[0].data != nullptr &&
                           sb->datas[0].chunk != nullptr && sb->datas[0].chunk->size > 0;
    if (has_video) {
      if (latest_vid_buf) {
        pw_stream_queue_buffer(pw_stream_, latest_vid_buf);
      }
      latest_vid_buf = b;
    } else {
      pw_stream_queue_buffer(pw_stream_, b);
    }
  }

  if (!latest_vid_buf) return;

  spa_buffer* sb = latest_vid_buf->buffer;
  uint32_t w = 0, h = 0, fmt = 0;
  {
    std::lock_guard<std::mutex> lk(fmt_mu_);
    w = negotiated_w_;
    h = negotiated_h_;
    fmt = negotiated_fmt_;
  }
  if (w > 0 && h > 0 && sb && sb->n_datas > 0 && sb->datas[0].data && sb->datas[0].chunk) {
    const uint32_t offset = sb->datas[0].chunk->offset;
    const uint32_t maxsz = sb->datas[0].maxsize;
    int32_t src_stride = sb->datas[0].chunk->stride;
    if (src_stride <= 0) src_stride = static_cast<int32_t>(w * 4);
    const size_t dst_stride = static_cast<size_t>(w) * 4;
    const size_t needed = static_cast<size_t>(offset) + static_cast<size_t>(src_stride) * h;
    if (static_cast<size_t>(src_stride) >= dst_stride && needed <= static_cast<size_t>(maxsz)) {
      const uint8_t* src = static_cast<const uint8_t*>(sb->datas[0].data) + offset;
      const bool swap_rb = (fmt == SPA_VIDEO_FORMAT_RGBA || fmt == SPA_VIDEO_FORMAT_RGBx);
      std::lock_guard<std::mutex> flk(frame_mu_);
      latest_frame_.resize(dst_stride * h);
      if (!swap_rb && static_cast<size_t>(src_stride) == dst_stride) {
        std::memcpy(latest_frame_.data(), src, dst_stride * h);
      } else if (!swap_rb) {
        for (uint32_t y = 0; y < h; ++y) {
          std::memcpy(latest_frame_.data() + y * dst_stride, src + static_cast<size_t>(y) * src_stride, dst_stride);
        }
      } else {
        for (uint32_t y = 0; y < h; ++y) {
          const uint8_t* srow = src + static_cast<size_t>(y) * src_stride;
          uint8_t* drow = latest_frame_.data() + y * dst_stride;
          for (uint32_t x = 0; x < w; ++x) {
            drow[x * 4 + 0] = srow[x * 4 + 2];
            drow[x * 4 + 1] = srow[x * 4 + 1];
            drow[x * 4 + 2] = srow[x * 4 + 0];
            drow[x * 4 + 3] = 255;
          }
        }
      }
      frame_w_ = w;
      frame_h_ = h;
      frame_stride_ = static_cast<int>(dst_stride);
      frame_dirty_ = true;
    }
  }
  pw_stream_queue_buffer(pw_stream_, latest_vid_buf);
}

bool WaylandPortalBackend::query_kscreen_outputs(std::vector<KScreenOutput>& out) const {
  out.clear();
  if (!has_kscreen_) return false;
  std::string json_str;
  if (!run_command_capture({"kscreen-doctor", "--json"}, json_str) || json_str.empty()) {
    return false;
  }
  MiniJson root;
  MiniJsonParser parser(json_str);
  if (!parser.parse(root)) return false;
  const MiniJson* outputs = root.field("outputs");
  if (!outputs || outputs->type != MiniJson::Array) return false;

  for (const auto& item : outputs->arr) {
    if (item.type != MiniJson::Object) continue;
    KScreenOutput ko{};
    if (auto* v = item.field("name"); v && v->type == MiniJson::String) ko.name = v->sval;
    if (auto* v = item.field("enabled"); v && v->type == MiniJson::Bool) ko.enabled = v->bval;
    if (auto* v = item.field("connected"); v && v->type == MiniJson::Bool) ko.connected = v->bval;
    if (auto* v = item.field("priority"); v && v->type == MiniJson::Number) ko.priority = static_cast<int>(v->nval);
    if (auto* v = item.field("scale"); v && v->type == MiniJson::Number && v->nval > 0.1) ko.scale = v->nval;
    if (auto* v = item.field("rotation"); v && v->type == MiniJson::Number && v->nval >= 1.0) {
      ko.rotation = static_cast<int>(v->nval);
    }
    if (auto* v = item.field("currentModeId"); v && v->type == MiniJson::String) ko.current_mode_id = v->sval;
    if (auto* pm = item.field("preferredModes"); pm && pm->type == MiniJson::Array && !pm->arr.empty()) {
      if (pm->arr[0].type == MiniJson::String) ko.preferred_mode_id = pm->arr[0].sval;
    }
    if (auto* pos = item.field("pos"); pos && pos->type == MiniJson::Object) {
      if (auto* x = pos->field("x"); x && x->type == MiniJson::Number) ko.x = static_cast<int>(x->nval);
      if (auto* y = pos->field("y"); y && y->type == MiniJson::Number) ko.y = static_cast<int>(y->nval);
    }
    if (auto* sz = item.field("size"); sz && sz->type == MiniJson::Object) {
      if (auto* w = sz->field("width"); w && w->type == MiniJson::Number && w->nval > 0) ko.width = static_cast<uint32_t>(w->nval);
      if (auto* h = sz->field("height"); h && h->type == MiniJson::Number && h->nval > 0) ko.height = static_cast<uint32_t>(h->nval);
    }
    if (auto* modes = item.field("modes"); modes && modes->type == MiniJson::Array) {
      for (const auto& m : modes->arr) {
        if (m.type != MiniJson::Object) continue;
        KScreenMode km{};
        if (auto* id = m.field("id"); id && id->type == MiniJson::String) km.id = id->sval;
        if (auto* rr = m.field("refreshRate"); rr && rr->type == MiniJson::Number && rr->nval > 0) {
          km.refresh_hz = static_cast<int>(std::llround(rr->nval));
        }
        if (auto* msz = m.field("size"); msz && msz->type == MiniJson::Object) {
          if (auto* w = msz->field("width"); w && w->type == MiniJson::Number && w->nval > 0) km.width = static_cast<uint32_t>(w->nval);
          if (auto* h = msz->field("height"); h && h->type == MiniJson::Number && h->nval > 0) km.height = static_cast<uint32_t>(h->nval);
        }
        if (!km.id.empty() && km.width > 0 && km.height > 0) {
          ko.modes.push_back(std::move(km));
        }
      }
    }
    if (!ko.name.empty() && ko.connected && ko.enabled) {
      out.push_back(std::move(ko));
    }
  }
  return !out.empty();
}

void WaylandPortalBackend::resolve_kscreen_native_info(
    const KScreenOutput& o,
    uint32_t cur_w,
    uint32_t cur_h,
    uint32_t& out_nat_w,
    uint32_t& out_nat_h,
    int& out_nat_scale_pct) const {
  out_nat_w = cur_w;
  out_nat_h = cur_h;

  // Prefer the monitor's advertised preferred mode when it is a modern resolution (>= 1280x720).
  // Headless kernel VKMS outputs report 1024x768 as preferred (no EDID), so prefer 1920x1080 there.
  uint32_t pref_w = 0, pref_h = 0;
  bool has_1080p = false;
  for (const auto& m : o.modes) {
    if (!o.preferred_mode_id.empty() && m.id == o.preferred_mode_id) {
      pref_w = m.width;
      pref_h = m.height;
    }
    if (m.width == 1920 && m.height == 1080) {
      has_1080p = true;
    }
  }
  const bool is_virtual_connector = (o.name.rfind("Virtual-", 0) == 0);
  if (pref_w >= 1280 && pref_h >= 720) {
    out_nat_w = pref_w;
    out_nat_h = pref_h;
  } else if (is_virtual_connector && has_1080p) {
    out_nat_w = 1920;
    out_nat_h = 1080;
  } else if (has_saved_mode_ && saved_mode_output_ == o.name && saved_mode_w_ > 0 && saved_mode_h_ > 0) {
    out_nat_w = saved_mode_w_;
    out_nat_h = saved_mode_h_;
  }

  const int cur_scale_pct = std::clamp<int>(static_cast<int>(std::llround(std::clamp(o.scale, 0.5, 4.0) * 100.0)), 100, 300);
  if (has_saved_scale_ && saved_scale_output_ == o.name) {
    out_nat_scale_pct = std::clamp<int>(static_cast<int>(std::llround(saved_scale_val_ * 100.0)), 100, 300);
  } else {
    auto it = baseline_scale_pct_.find(o.name);
    if (it == baseline_scale_pct_.end()) {
      baseline_scale_pct_[o.name] = cur_scale_pct;
      out_nat_scale_pct = cur_scale_pct;
    } else {
      out_nat_scale_pct = it->second;
    }
  }
}

void WaylandPortalBackend::refresh_active_display_from_kscreen() {
  std::vector<KScreenOutput> outs;
  if (!query_kscreen_outputs(outs)) return;

  const KScreenOutput* picked = &outs[0];
  for (const auto& o : outs) {
    if (!active_stream_.output_id.empty() && o.name == active_stream_.output_id) {
      picked = &o;
      break;
    }
    if (o.priority == 1) {
      picked = &o;
    }
  }

  uint32_t phys_w = picked->width;
  uint32_t phys_h = picked->height;
  int hz = 60;
  const bool rotated_90 = is_kscreen_portrait_rotation(picked->rotation);
  for (const auto& m : picked->modes) {
    if (m.id == picked->current_mode_id) {
      phys_w = rotated_90 ? m.height : m.width;
      phys_h = rotated_90 ? m.width : m.height;
      hz = m.refresh_hz;
      break;
    }
  }
  const double sc = std::clamp(picked->scale, 0.5, 4.0);
  const double logical_w = std::max(1.0, static_cast<double>(phys_w) / sc);
  const double logical_h = std::max(1.0, static_cast<double>(phys_h) / sc);

  active_scale_.store(sc);
  active_rotation_.store(picked->rotation);
  // KWin/xdg-desktop-portal-kde reports logical output geometry for pointer absolute coordinates.
  coord_w_.store(logical_w);
  coord_h_.store(logical_h);

  std::lock_guard<std::mutex> lk(disp_mu_);
  uint32_t nat_w = phys_w, nat_h = phys_h;
  int nat_scale_pct = static_cast<int>(std::llround(sc * 100.0));
  resolve_kscreen_native_info(*picked, phys_w, phys_h, nat_w, nat_h, nat_scale_pct);

  active_disp_.id = picked->name;
  active_disp_.name = "Wayland 显示器 (" + picked->name + ")";
  active_disp_.is_primary = (picked->priority == 1 || outs.size() == 1);
  active_disp_.x = picked->x;
  active_disp_.y = picked->y;
  active_disp_.width = phys_w;
  active_disp_.height = phys_h;
  active_disp_.native_width = nat_w;
  active_disp_.native_height = nat_h;
  active_disp_.refresh_hz = hz;
  active_disp_.scale_percent = static_cast<int>(std::llround(sc * 100.0));
  active_disp_.native_scale_percent = nat_scale_pct;
  std::vector<DisplayModeOption> deduped;
  for (const auto& m : picked->modes) {
    if (m.width < 640 || m.height < 480) continue;
    bool merged = false;
    for (auto& existing : deduped) {
      if (existing.width == m.width && existing.height == m.height) {
        if (m.refresh_hz > existing.refresh_hz) existing.refresh_hz = m.refresh_hz;
        merged = true;
        break;
      }
    }
    if (!merged) {
      deduped.push_back({m.width, m.height, m.refresh_hz});
    }
  }
  const uint32_t mode_cur_w = rotated_90 ? phys_h : phys_w;
  const uint32_t mode_cur_h = rotated_90 ? phys_w : phys_h;
  active_disp_.modes = curate_display_modes(deduped, mode_cur_w, mode_cur_h, nat_w, nat_h);
}

bool WaylandPortalBackend::apply_kscreen_scale(const std::string& output_name, double scale) const {
  if (!has_kscreen_ || output_name.empty()) return false;
  char sbuf[32];
  std::snprintf(sbuf, sizeof(sbuf), "%.2f", std::clamp(scale, 1.0, 3.0));
  std::string out;
  const bool ok = run_command_capture({"kscreen-doctor", "output." + output_name + ".scale." + sbuf}, out);
  if (!ok) {
    std::fprintf(stderr, "[portal] kscreen-doctor scale %s -> %s failed\n", output_name.c_str(), sbuf);
    std::fflush(stderr);
  }
  return ok;
}

bool WaylandPortalBackend::apply_kscreen_mode(const std::string& output_name, const std::string& mode_id, int rotation) const {
  if (!has_kscreen_ || output_name.empty() || (mode_id.empty() && rotation <= 0)) return false;
  std::vector<std::string> cmd = {"kscreen-doctor"};
  if (!mode_id.empty()) {
    cmd.push_back("output." + output_name + ".mode." + mode_id);
  }
  if (rotation > 0) {
    cmd.push_back("output." + output_name + ".rotation." + std::string(kscreen_rotation_arg(rotation)));
  }
  std::string out;
  const bool ok = run_command_capture(cmd, out);
  if (!ok) {
    std::fprintf(stderr, "[portal] kscreen-doctor mode/rotation %s -> mode=%s rot=%s failed\n",
                 output_name.c_str(), mode_id.c_str(), rotation > 0 ? kscreen_rotation_arg(rotation) : "keep");
    std::fflush(stderr);
  }
  return ok;
}

std::vector<DisplayDescriptor> WaylandPortalBackend::enumerate_displays() const {
  std::vector<KScreenOutput> outs;
  if (query_kscreen_outputs(outs)) {
    std::vector<DisplayDescriptor> res;
    res.reserve(outs.size());
    std::lock_guard<std::mutex> lk(disp_mu_);
    for (const auto& o : outs) {
      DisplayDescriptor d{};
      d.id = o.name;
      d.name = "Wayland 显示器 (" + o.name + ")";
      d.is_primary = (o.priority == 1 || outs.size() == 1);
      d.x = o.x;
      d.y = o.y;
      d.width = o.width;
      d.height = o.height;
      d.refresh_hz = 60;
      const bool rotated_90 = is_kscreen_portrait_rotation(o.rotation);
      std::vector<DisplayModeOption> deduped;
      for (const auto& m : o.modes) {
        if (m.id == o.current_mode_id) {
          d.width = rotated_90 ? m.height : m.width;
          d.height = rotated_90 ? m.width : m.height;
          d.refresh_hz = m.refresh_hz;
        }
        if (m.width < 640 || m.height < 480) continue;
        bool merged = false;
        for (auto& existing : deduped) {
          if (existing.width == m.width && existing.height == m.height) {
            if (m.refresh_hz > existing.refresh_hz) existing.refresh_hz = m.refresh_hz;
            merged = true;
            break;
          }
        }
        if (!merged) {
          deduped.push_back({m.width, m.height, m.refresh_hz});
        }
      }
      uint32_t nat_w = d.width, nat_h = d.height;
      int nat_scale_pct = static_cast<int>(std::llround(std::clamp(o.scale, 0.5, 4.0) * 100.0));
      resolve_kscreen_native_info(o, rotated_90 ? d.height : d.width, rotated_90 ? d.width : d.height, nat_w, nat_h, nat_scale_pct);
      d.native_width = nat_w;
      d.native_height = nat_h;
      d.modes = curate_display_modes(deduped, rotated_90 ? d.height : d.width, rotated_90 ? d.width : d.height, nat_w, nat_h);
      d.scale_percent = static_cast<int>(std::llround(std::clamp(o.scale, 0.5, 4.0) * 100.0));
      d.native_scale_percent = nat_scale_pct;
      res.push_back(std::move(d));
    }
    return res;
  }
  std::lock_guard<std::mutex> lk(disp_mu_);
  return {active_disp_};
}

bool WaylandPortalBackend::select_display(const std::string& display_id) {
  (void)display_id;
  refresh_active_display_from_kscreen();
  return true;
}

bool WaylandPortalBackend::try_set_display_mode(const std::string& display_id, uint32_t width, uint32_t height) {
  if (!has_kscreen_ || width == 0 || height == 0) return false;
  std::vector<KScreenOutput> outs;
  if (!query_kscreen_outputs(outs)) return false;

  const KScreenOutput* target = nullptr;
  for (const auto& o : outs) {
    if (!display_id.empty() && o.name == display_id) {
      target = &o;
      break;
    }
  }
  if (!target) target = &outs[0];

  const bool want_portrait = (height > width);
  const uint32_t match_w = want_portrait ? height : width;
  const uint32_t match_h = want_portrait ? width : height;
  const int want_rot = want_portrait ? 2 : 1;  // 2=left (90 deg portrait), 1=none (landscape)

  std::string best_mode;
  uint32_t best_w = 0;
  uint32_t best_h = 0;
  int best_hz = 0;
  bool exact_match = false;
  for (const auto& m : target->modes) {
    if (m.width == match_w && m.height == match_h && m.refresh_hz >= best_hz) {
      best_mode = m.id;
      best_w = m.width;
      best_h = m.height;
      best_hz = m.refresh_hz;
      exact_match = true;
    }
  }
  if (best_mode.empty()) {
    // Adaptive best-fit for discrete-mode Wayland displays (e.g. "跟随窗口", landscape or portrait):
    // match against normalized landscape DRM modes and apply rotation.left when portrait is requested.
    const double req_asp = static_cast<double>(match_w) / static_cast<double>(match_h);
    const double req_area = static_cast<double>(match_w) * static_cast<double>(match_h);
    double best_score = 1e9;
    for (const auto& m : target->modes) {
      if (m.width < 800 || m.height < 600) continue;
      // Avoid jumping to DCI 4096x2160 unless the client viewport is near 4K long edge.
      if (m.width >= 4096 && match_w < 3200) continue;
      const double m_asp = static_cast<double>(m.width) / static_cast<double>(m.height);
      const double m_area = static_cast<double>(m.width) * static_cast<double>(m.height);
      const double asp_err = std::fabs(std::log(m_asp / req_asp));
      const double area_err = std::fabs(std::log(m_area / req_area));
      double score = asp_err * 6.0 + area_err * 1.0;
      if (m.width > static_cast<uint32_t>(std::llround(match_w * 1.35)) ||
          m.height > static_cast<uint32_t>(std::llround(match_h * 1.35))) {
        score += 0.35;
      }
      if (score < best_score - 1e-6 ||
          (std::fabs(score - best_score) <= 1e-6 && m.refresh_hz > best_hz)) {
        best_score = score;
        best_mode = m.id;
        best_w = m.width;
        best_h = m.height;
        best_hz = m.refresh_hz;
      }
    }
    if (!best_mode.empty()) {
      const uint32_t eff_w = want_portrait ? best_h : best_w;
      const uint32_t eff_h = want_portrait ? best_w : best_h;
      std::printf("[portal] adaptive best-fit %s: requested=%ux%u -> picked=%ux%u@%dHz (mode=%s rot=%s)\n",
                  target->name.c_str(), width, height, eff_w, eff_h, best_hz,
                  best_mode.c_str(), kscreen_rotation_arg(want_rot));
      std::fflush(stdout);
    }
  }
  const bool cur_portrait = is_kscreen_portrait_rotation(target->rotation);
  if (best_mode.empty() || (best_mode == target->current_mode_id && cur_portrait == want_portrait)) {
    return !best_mode.empty() && best_mode == target->current_mode_id && cur_portrait == want_portrait;
  }
  if (!has_saved_mode_ && !target->current_mode_id.empty()) {
    has_saved_mode_ = true;
    saved_mode_output_ = target->name;
    saved_mode_id_ = target->current_mode_id;
    saved_mode_rotation_ = target->rotation;
    saved_mode_w_ = target->width;
    saved_mode_h_ = target->height;
    for (const auto& m : target->modes) {
      if (m.id == target->current_mode_id) {
        saved_mode_w_ = m.width;
        saved_mode_h_ = m.height;
        break;
      }
    }
  }
  uint64_t prev_gen = 0;
  {
    std::lock_guard<std::mutex> flk(fmt_mu_);
    prev_gen = format_gen_;
  }
  if (apply_kscreen_mode(target->name, best_mode, want_rot)) {
    const uint32_t eff_w = want_portrait ? best_h : best_w;
    const uint32_t eff_h = want_portrait ? best_w : best_h;
    std::printf("[portal] switched %s mode -> %ux%u@%dHz (id=%s rot=%s%s)\n",
                target->name.c_str(), eff_w, eff_h, best_hz, best_mode.c_str(),
                kscreen_rotation_arg(want_rot), exact_match ? "" : ", best-fit");
    std::fflush(stdout);
    if (pw_stream_) {
      std::unique_lock<std::mutex> flk(fmt_mu_);
      const bool resized = fmt_cv_.wait_for(flk, std::chrono::milliseconds(2000), [&]() {
        return (negotiated_w_ == eff_w && negotiated_h_ == eff_h) ||
               shutting_down_.load() || session_lost_.load();
      });
      if (!resized && !shutting_down_.load() && !session_lost_.load()) {
        std::fprintf(stderr, "[portal] timed out waiting for PipeWire resize to %ux%u (still %ux%u, gen=%llu->%llu)\n",
                     eff_w, eff_h, negotiated_w_, negotiated_h_,
                     static_cast<unsigned long long>(prev_gen),
                     static_cast<unsigned long long>(format_gen_));
        std::fflush(stderr);
      }
    } else {
      std::this_thread::sleep_for(std::chrono::milliseconds(150));
    }
    refresh_active_display_from_kscreen();
    return true;
  }
  return false;
}

void WaylandPortalBackend::restore_original_mode() {
  if (!has_saved_mode_) return;
  (void)apply_kscreen_mode(saved_mode_output_, saved_mode_id_, saved_mode_rotation_);
  has_saved_mode_ = false;
  saved_mode_output_.clear();
  saved_mode_id_.clear();
  saved_mode_rotation_ = 1;
  saved_mode_w_ = 0;
  saved_mode_h_ = 0;
}

bool WaylandPortalBackend::try_set_display_scale(int scale_percent) {
  if (!has_kscreen_ || scale_percent <= 0) return false;
  std::vector<KScreenOutput> outs;
  if (!query_kscreen_outputs(outs)) return false;

  std::string active_id;
  {
    std::lock_guard<std::mutex> lk(disp_mu_);
    active_id = active_disp_.id;
  }
  const KScreenOutput* target = &outs[0];
  for (const auto& o : outs) {
    if (!active_id.empty() && o.name == active_id) {
      target = &o;
      break;
    }
  }

  const double want = std::clamp(scale_percent, 100, 300) / 100.0;
  if (std::fabs(target->scale - want) < 0.015) {
    refresh_active_display_from_kscreen();
    return true;
  }
  if (!has_saved_scale_) {
    has_saved_scale_ = true;
    saved_scale_output_ = target->name;
    saved_scale_val_ = target->scale;
  }
  if (apply_kscreen_scale(target->name, want)) {
    std::this_thread::sleep_for(std::chrono::milliseconds(150));
    refresh_active_display_from_kscreen();
    std::printf("[portal] applied %s scale -> %.2f (logical=%.1fx%.1f)\n",
                target->name.c_str(), want, coord_w_.load(), coord_h_.load());
    std::fflush(stdout);
    return true;
  }
  return false;
}

void WaylandPortalBackend::restore_original_scale() {
  if (!has_saved_scale_) return;
  (void)apply_kscreen_scale(saved_scale_output_, saved_scale_val_);
  std::printf("[portal] restored %s scale -> %.2f\n",
              saved_scale_output_.c_str(), saved_scale_val_);
  std::fflush(stdout);
  has_saved_scale_ = false;
  saved_scale_output_.clear();
  saved_scale_val_ = 1.0;
  if (!shutting_down_.load()) {
    std::this_thread::sleep_for(std::chrono::milliseconds(150));
    refresh_active_display_from_kscreen();
  }
}

CursorMetrics WaylandPortalBackend::query_cursor_metrics() const {
  CursorMetrics m{};
  const double sc = std::clamp(active_scale_.load(), 1.0, 3.0);
  m.scale_percent = static_cast<uint16_t>(std::llround(sc * 100.0));
  m.ref_height_px = static_cast<uint16_t>(std::clamp<int>(static_cast<int>(std::llround(24.0 * sc)), 16, 96));
  return m;
}

bool WaylandPortalBackend::configure_stream(
    const std::string& display_id,
    bool use_vdd,
    bool has_display_override,
    uint32_t override_w,
    uint32_t override_h,
    uint32_t req_w,
    uint32_t req_h,
    int target_scale_percent,
    uint32_t fps,
    uint32_t& out_target_w,
    uint32_t& out_target_h,
    bool& out_virtual_active) {
  // Apply KScreen mode/scale adjustments in-place without tearing down the Portal session.
  if (has_kscreen_) {
    if (has_display_override && override_w > 0 && override_h > 0) {
      (void)try_set_display_mode(display_id, override_w, override_h);
    } else if (has_display_override && override_w == 0 && override_h == 0) {
      uint32_t nat_w = 0, nat_h = 0, cur_w = 0, cur_h = 0;
      {
        std::lock_guard<std::mutex> lk(disp_mu_);
        nat_w = active_disp_.native_width;
        nat_h = active_disp_.native_height;
        cur_w = active_disp_.width;
        cur_h = active_disp_.height;
      }
      if (nat_w > 0 && nat_h > 0 &&
          (nat_w != cur_w || nat_h != cur_h || is_kscreen_portrait_rotation(active_rotation_.load()))) {
        (void)try_set_display_mode(display_id, nat_w, nat_h);
        has_saved_mode_ = false;
        saved_mode_output_.clear();
        saved_mode_id_.clear();
        saved_mode_rotation_ = 1;
        saved_mode_w_ = 0;
        saved_mode_h_ = 0;
      }
    } else if (!use_vdd && has_saved_mode_) {
      uint64_t prev_gen = 0;
      {
        std::lock_guard<std::mutex> flk(fmt_mu_);
        prev_gen = format_gen_;
      }
      restore_original_mode();
      if (pw_stream_) {
        std::unique_lock<std::mutex> flk(fmt_mu_);
        fmt_cv_.wait_for(flk, std::chrono::milliseconds(1000), [&]() {
          return format_gen_ != prev_gen || shutting_down_.load() || session_lost_.load();
        });
      }
    }
    if (target_scale_percent > 0) {
      (void)try_set_display_scale(target_scale_percent);
    } else if (has_saved_scale_) {
      restore_original_scale();
    }
  }

  // xdg-desktop-portal (frontend) caches the stream size from RemoteDesktop.Start() and never
  // updates it after in-place rotation, resolution upsize, or scale decrease; coordinates past
  // the cached size are rejected with "Invalid position". Silently reopen using restore_token
  // when the new logical desktop exceeds the cached portal bounds.
  if (session_started_ && pw_stream_ && !session_lost_.load() &&
      portal_stream_w_ > 0 && portal_stream_h_ > 0) {
    if (has_kscreen_) {
      refresh_active_display_from_kscreen();
    }
    const double cw = coord_w_.load();
    const double ch = coord_h_.load();
    if (cw > static_cast<double>(portal_stream_w_) + 0.5 ||
        ch > static_cast<double>(portal_stream_h_) + 0.5) {
      if (!load_restore_token().empty()) {
        std::printf("[portal] reopening session to refresh portal bounds (%ux%u -> %.0fx%.0f)\n",
                    portal_stream_w_, portal_stream_h_, cw, ch);
        std::fflush(stdout);
        disconnect_pipewire();
        close_portal_session();
      } else {
        std::fprintf(stderr, "[portal] warning: logical bounds %.0fx%.0f exceed cached portal bounds %ux%u and no restore_token is available\n",
                     cw, ch, portal_stream_w_, portal_stream_h_);
        std::fflush(stderr);
      }
    }
  }

  if (!ensure_session_started(use_vdd, fps)) {
    return false;
  }

  refresh_active_display_from_kscreen();

  uint32_t cur_w = 0, cur_h = 0;
  {
    std::lock_guard<std::mutex> lk(fmt_mu_);
    cur_w = negotiated_w_;
    cur_h = negotiated_h_;
  }
  uint32_t disp_w = 0, disp_h = 0;
  {
    std::lock_guard<std::mutex> lk(disp_mu_);
    disp_w = active_disp_.width;
    disp_h = active_disp_.height;
    if (cur_w > 0 && cur_h > 0) {
      const bool kscreen_has_authoritative = (has_kscreen_ && disp_w > 0 && disp_h > 0);
      if (!kscreen_has_authoritative || (cur_w == disp_w && cur_h == disp_h) ||
          coord_w_.load() <= 0.0 || coord_h_.load() <= 0.0) {
        const double sc = std::clamp(active_scale_.load(), 0.5, 4.0);
        coord_w_.store(std::max(1.0, static_cast<double>(cur_w) / sc));
        coord_h_.store(std::max(1.0, static_cast<double>(cur_h) / sc));
      }
      active_disp_.width = cur_w;
      active_disp_.height = cur_h;
    } else {
      cur_w = active_disp_.width;
      cur_h = active_disp_.height;
    }
  }
  // Always encode at the actual captured monitor aspect ratio (1:1 native pixels) instead of
  // squashing a 16:9 monitor into an unrelated client window aspect ratio (e.g. 1728x1080).
  (void)req_w;
  (void)req_h;
  out_target_w = cur_w;
  out_target_h = cur_h;
  out_virtual_active = (active_stream_.source_type == kPortalSourceVirtual);
  if (privacy_screen_enabled_ && out_virtual_active) {
    const std::string conf_path = ldq::linux_privacy::default_privacy_conf_path();
    privacy_conf_stamp_ = ldq::linux_privacy::stat_privacy_file(conf_path);
    privacy_json_stamp_ = ldq::linux_privacy::stat_privacy_file(
        ldq::linux_privacy::sibling_settings_json_path(conf_path));
    const auto pcfg = ldq::linux_privacy::load_privacy_active_config(conf_path);
    privacy_last_screensaver_ = pcfg.screensaver_mode;
    (void)privacy_curtain_.show(pcfg.screensaver_mode ? "screensaver" : "black", "", {}, conf_path);
  } else {
    privacy_curtain_.hide();
  }
  std::printf("[portal] configure_stream: disp=%ux%u neg=%ux%u portal=%ux%u coord=%.1fx%.1f out=%ux%u rot=%d scale=%.2f node=%u\n",
              disp_w, disp_h, cur_w, cur_h, portal_stream_w_, portal_stream_h_,
              coord_w_.load(), coord_h_.load(),
              out_target_w, out_target_h, active_rotation_.load(), active_scale_.load(),
              active_stream_.node_id);
  std::fflush(stdout);
  reset_cursor_tracking();
  return true;
}

void WaylandPortalBackend::set_privacy_screen(bool enabled) {
  privacy_screen_enabled_ = enabled;
  if (!enabled) {
    privacy_curtain_.hide();
  }
}

void WaylandPortalBackend::tick_privacy() {
  if (shutting_down_.load() || !privacy_screen_enabled_ || active_stream_.source_type != kPortalSourceVirtual) {
    return;
  }
  const std::string conf_path = ldq::linux_privacy::default_privacy_conf_path();
  const auto st = ldq::linux_privacy::stat_privacy_file(conf_path);
  const auto jst = ldq::linux_privacy::stat_privacy_file(
      ldq::linux_privacy::sibling_settings_json_path(conf_path));
  const bool need_restart = privacy_curtain_.is_visible() && !privacy_curtain_.is_running();
  if (!need_restart && st == privacy_conf_stamp_ && jst == privacy_json_stamp_) {
    return;
  }
  privacy_conf_stamp_ = st;
  privacy_json_stamp_ = jst;
  const auto pcfg = ldq::linux_privacy::load_privacy_active_config(conf_path);
  if (!need_restart && pcfg.screensaver_mode == privacy_last_screensaver_) {
    return;
  }
  privacy_last_screensaver_ = pcfg.screensaver_mode;
  (void)privacy_curtain_.show(pcfg.screensaver_mode ? "screensaver" : "black", "", {}, conf_path);
}

bool WaylandPortalBackend::capture_frame(CapturedFrame& out) {
  std::lock_guard<std::mutex> lk(frame_mu_);
  if (latest_frame_.empty() || frame_w_ == 0 || frame_h_ == 0) {
    return false;
  }
  const bool dirty = frame_dirty_;
  if (dirty || out_frame_.size() != latest_frame_.size()) {
    out_frame_ = latest_frame_;
    frame_dirty_ = false;
  }
  out.data = out_frame_.data();
  out.stride = frame_stride_;
  out.width = frame_w_;
  out.height = frame_h_;
  out.dirty = dirty;
  return true;
}

bool WaylandPortalBackend::poll_cursor(uint32_t stream_w, uint32_t stream_h, CursorUpdate& out) {
  out = CursorUpdate{};
  if (stream_w == 0 || stream_h == 0) return false;

  uint32_t nw = 0, nh = 0;
  {
    std::lock_guard<std::mutex> flk(fmt_mu_);
    nw = negotiated_w_;
    nh = negotiated_h_;
  }
  if (nw == 0 || nh == 0) return false;

  std::lock_guard<std::mutex> clk(cur_mu_);
  if (!cur_has_data_) return false;

  bool effective_visible = cur_visible_;
  if (effective_visible && cur_empty_since_ms_ != 0 && steady_now_ms() - cur_empty_since_ms_ >= 300) {
    effective_visible = false;
    cur_visible_ = false;
    cur_shape_dirty_ = true;
  }

  int sx = static_cast<int>(std::llround((static_cast<double>(cur_x_) * stream_w) / nw));
  int sy = static_cast<int>(std::llround((static_cast<double>(cur_y_) * stream_h) / nh));
  sx = std::clamp<int>(sx, 0, static_cast<int>(stream_w - 1));
  sy = std::clamp<int>(sy, 0, static_cast<int>(stream_h - 1));

  const bool pos_changed = cur_pos_dirty_ || sx != last_sent_cur_x_ || sy != last_sent_cur_y_;
  const bool vis_changed = effective_visible != last_sent_cur_visible_;
  const bool shape_changed =
      effective_visible && (cur_shape_dirty_ || vis_changed || cur_hash_ != last_sent_cur_hash_);

  if (!pos_changed && !vis_changed && !shape_changed) {
    return false;
  }

  out.visible = effective_visible;
  out.position_changed = pos_changed || vis_changed;
  out.shape_changed = shape_changed;
  out.x = static_cast<uint16_t>(sx);
  out.y = static_cast<uint16_t>(sy);
  if (shape_changed) {
    out.shape_w = cur_w_;
    out.shape_h = cur_h_;
    out.hot_x = cur_hot_x_;
    out.hot_y = cur_hot_y_;
    out.shape_hash = cur_hash_;
    out.rgba = cur_rgba_;
  }

  cur_pos_dirty_ = false;
  cur_shape_dirty_ = false;
  last_sent_cur_x_ = sx;
  last_sent_cur_y_ = sy;
  last_sent_cur_visible_ = effective_visible;
  if (shape_changed) last_sent_cur_hash_ = cur_hash_;
  return true;
}

void WaylandPortalBackend::reset_cursor_tracking() {
  std::lock_guard<std::mutex> clk(cur_mu_);
  last_sent_cur_x_ = -1;
  last_sent_cur_y_ = -1;
  last_sent_cur_hash_ = 0;
  last_sent_cur_visible_ = false;
  cur_pos_dirty_ = true;
  cur_shape_dirty_ = true;
}

bool WaylandPortalBackend::is_alive() const {
  if (shutting_down_.load() || session_lost_.load()) return false;
  if (!bus_ || g_dbus_connection_is_closed(bus_)) return false;
  return true;
}

void WaylandPortalBackend::on_session_closed() {
  if (!shutting_down_.load()) {
    std::fprintf(stderr, "[portal] remote desktop session closed by desktop portal\n");
    std::fflush(stderr);
    session_lost_.store(true);
  }
}

bool WaylandPortalBackend::map_stream_to_pointer(
    uint16_t sx, uint16_t sy, uint32_t sw, uint32_t sh, double& px, double& py) const {
  if (sw == 0 || sh == 0) return false;
  double cw = coord_w_.load();
  double ch = coord_h_.load();
  if (cw <= 0.0 || ch <= 0.0) {
    cw = static_cast<double>(active_stream_.width);
    ch = static_cast<double>(active_stream_.height);
  }
  if (cw <= 0.0 || ch <= 0.0) {
    cw = static_cast<double>(negotiated_w_);
    ch = static_cast<double>(negotiated_h_);
  }
  if (cw <= 0.0 || ch <= 0.0) return false;

  const double nx = std::clamp(static_cast<double>(sx), 0.0, static_cast<double>(sw - 1)) / static_cast<double>(sw);
  const double ny = std::clamp(static_cast<double>(sy), 0.0, static_cast<double>(sh - 1)) / static_cast<double>(sh);
  px = std::clamp(nx * cw, 0.0, std::max(0.0, cw - 0.01));
  py = std::clamp(ny * ch, 0.0, std::max(0.0, ch - 0.01));
  return true;
}

void WaylandPortalBackend::inject_key_scancode(
    uint16_t scancode,
    bool is_down,
    bool extended,
    bool has_numlock,
    bool desired_numlock_on) {
  (void)has_numlock;
  (void)desired_numlock_on;
  if (!bus_ || !session_started_ || session_handle_.empty()) return;
  if ((approved_devices_ & kPortalDeviceKeyboard) == 0) return;

  uint16_t evdev = ldq::keymap::win_scancode_to_evdev(scancode, extended);
  if (evdev == 0) return;

  std::lock_guard<std::mutex> lk(inp_mu_);
  GVariant* r = g_dbus_connection_call_sync(
      bus_, kPortalBus, kPortalPath, kPortalRemoteDesktopIface, "NotifyKeyboardKeycode",
      g_variant_new("(o@a{sv}iu)", session_handle_.c_str(), empty_options_dict(),
                    static_cast<gint32>(evdev), static_cast<guint32>(is_down ? 1U : 0U)),
      nullptr, G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, nullptr);
  if (r) g_variant_unref(r);

  if (is_down) {
    held_keys_.insert(static_cast<int32_t>(evdev));
  } else {
    held_keys_.erase(static_cast<int32_t>(evdev));
  }
}

void WaylandPortalBackend::inject_mouse_move(
    uint16_t stream_x, uint16_t stream_y, uint32_t stream_w, uint32_t stream_h) {
  if (!bus_ || !session_started_ || session_handle_.empty() || active_stream_.node_id == 0) return;
  if ((approved_devices_ & kPortalDevicePointer) == 0) return;

  double px = 0.0, py = 0.0;
  if (!map_stream_to_pointer(stream_x, stream_y, stream_w, stream_h, px, py)) return;

  std::lock_guard<std::mutex> lk(inp_mu_);
  GVariant* r = g_dbus_connection_call_sync(
      bus_, kPortalBus, kPortalPath, kPortalRemoteDesktopIface, "NotifyPointerMotionAbsolute",
      g_variant_new("(o@a{sv}udd)", session_handle_.c_str(), empty_options_dict(),
                    static_cast<guint32>(active_stream_.node_id), px, py),
      nullptr, G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, nullptr);
  if (r) g_variant_unref(r);
}

void WaylandPortalBackend::inject_mouse_button(
    uint8_t button, bool is_down, uint16_t stream_x, uint16_t stream_y, uint32_t stream_w, uint32_t stream_h) {
  if (!bus_ || !session_started_ || session_handle_.empty()) return;
  if ((approved_devices_ & kPortalDevicePointer) == 0) return;

  int32_t evbtn = wire_button_to_evdev(button);
  if (evbtn == 0) return;

  std::lock_guard<std::mutex> lk(inp_mu_);
  double px = 0.0, py = 0.0;
  if (active_stream_.node_id != 0 && map_stream_to_pointer(stream_x, stream_y, stream_w, stream_h, px, py)) {
    GError* merr = nullptr;
    GVariant* rm = g_dbus_connection_call_sync(
        bus_, kPortalBus, kPortalPath, kPortalRemoteDesktopIface, "NotifyPointerMotionAbsolute",
        g_variant_new("(o@a{sv}udd)", session_handle_.c_str(), empty_options_dict(),
                      static_cast<guint32>(active_stream_.node_id), px, py),
        nullptr, G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, &merr);
    if (merr) {
      std::fprintf(stderr, "[portal] NotifyPointerMotionAbsolute failed (ptr=%.1f,%.1f portal=%ux%u): %s\n",
                   px, py, portal_stream_w_, portal_stream_h_, merr->message);
      std::fflush(stderr);
      g_error_free(merr);
    }
    if (rm) g_variant_unref(rm);
  }
  GVariant* rb = g_dbus_connection_call_sync(
      bus_, kPortalBus, kPortalPath, kPortalRemoteDesktopIface, "NotifyPointerButton",
      g_variant_new("(o@a{sv}iu)", session_handle_.c_str(), empty_options_dict(),
                    static_cast<gint32>(evbtn), static_cast<guint32>(is_down ? 1U : 0U)),
      nullptr, G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, nullptr);
  if (rb) g_variant_unref(rb);

  if (is_down) {
    held_buttons_.insert(evbtn);
  } else {
    held_buttons_.erase(evbtn);
  }
}

void WaylandPortalBackend::inject_mouse_scroll(int16_t dx, int16_t dy) {
  if (!bus_ || !session_started_ || session_handle_.empty()) return;
  if ((approved_devices_ & kPortalDevicePointer) == 0) return;

  std::lock_guard<std::mutex> lk(inp_mu_);
  scroll_accum_y_ += dy;
  scroll_accum_x_ += dx;
  // On affected xdg-desktop-portal-kde (FakeInput path), steps maps 1:1 to wl_fixed_from_double()
  // instead of wheel notches; 15 units per 120 WHEEL_DELTA (kStep=8) matches standard Wayland notch
  // speed while preserving smooth sub-notch touchpad swipes.
  const int kStep = kde_fake_input_scroll_bug_ ? 8 : 120;
  const int kMaxSteps = kde_fake_input_scroll_bug_ ? 240 : 16;

  auto emit_discrete = [&](uint32_t axis, int32_t steps) {
    GError* err = nullptr;
    GVariant* r = g_dbus_connection_call_sync(
        bus_, kPortalBus, kPortalPath, kPortalRemoteDesktopIface, "NotifyPointerAxisDiscrete",
        g_variant_new("(o@a{sv}ui)", session_handle_.c_str(), empty_options_dict(),
                      static_cast<guint32>(axis), static_cast<gint32>(steps)),
        nullptr, G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, &err);
    if (err) {
      std::fprintf(stderr, "[portal] NotifyPointerAxisDiscrete failed (axis=%u steps=%d): %s\n",
                   axis, steps, err->message);
      std::fflush(stderr);
      g_error_free(err);
    }
    if (r) g_variant_unref(r);
  };

  int steps_y = 0;
  while (scroll_accum_y_ >= kStep && steps_y > -kMaxSteps) {
    --steps_y;
    scroll_accum_y_ -= kStep;
  }
  while (scroll_accum_y_ <= -kStep && steps_y < kMaxSteps) {
    ++steps_y;
    scroll_accum_y_ += kStep;
  }
  if (steps_y != 0) emit_discrete(0, steps_y);

  int steps_x = 0;
  while (scroll_accum_x_ <= -kStep && steps_x > -kMaxSteps) {
    --steps_x;
    scroll_accum_x_ += kStep;
  }
  while (scroll_accum_x_ >= kStep && steps_x < kMaxSteps) {
    ++steps_x;
    scroll_accum_x_ -= kStep;
  }
  if (steps_x != 0) emit_discrete(1, steps_x);
}

void WaylandPortalBackend::inject_ascii_text(const std::string& utf8) {
  if (!bus_ || !session_started_ || session_handle_.empty() || utf8.empty()) return;
  if ((approved_devices_ & kPortalDeviceKeyboard) == 0) return;

  std::lock_guard<std::mutex> lk(inp_mu_);
  for (unsigned char ch : utf8) {
    int32_t sym = 0;
    if (ch == '\n' || ch == '\r') {
      sym = 0xFF0D;  // XK_Return
    } else if (ch == '\t') {
      sym = 0xFF09;  // XK_Tab
    } else if (ch >= 0x20 && ch <= 0x7E) {
      sym = ch;
    } else {
      continue;
    }
    GVariant* r1 = g_dbus_connection_call_sync(
        bus_, kPortalBus, kPortalPath, kPortalRemoteDesktopIface, "NotifyKeyboardKeysym",
        g_variant_new("(o@a{sv}iu)", session_handle_.c_str(), empty_options_dict(), sym, 1U),
        nullptr, G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, nullptr);
    if (r1) g_variant_unref(r1);
    GVariant* r2 = g_dbus_connection_call_sync(
        bus_, kPortalBus, kPortalPath, kPortalRemoteDesktopIface, "NotifyKeyboardKeysym",
        g_variant_new("(o@a{sv}iu)", session_handle_.c_str(), empty_options_dict(), sym, 0U),
        nullptr, G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, nullptr);
    if (r2) g_variant_unref(r2);
  }
}

bool WaylandPortalBackend::inject_unicode_text(const std::string& utf8) {
  if (!bus_ || !session_started_ || session_handle_.empty() || utf8.empty()) return false;
  if ((approved_devices_ & kPortalDeviceKeyboard) == 0) return false;

  std::lock_guard<std::mutex> lk(inp_mu_);
  size_t pos = 0;
  uint32_t cp = 0;
  while (decode_next_utf8(utf8, pos, cp)) {
    if (cp == 0) continue;
    int32_t sym = 0;
    if (cp == '\n' || cp == '\r') {
      sym = 0xFF0D;
    } else if (cp == '\t') {
      sym = 0xFF09;
    } else if (cp >= 0x20 && cp <= 0x7E) {
      sym = static_cast<int32_t>(cp);
    } else if (cp >= 0xA0 && cp <= 0x10FFFF) {
      sym = static_cast<int32_t>(0x01000000U | cp);
    } else {
      continue;
    }
    GVariant* r1 = g_dbus_connection_call_sync(
        bus_, kPortalBus, kPortalPath, kPortalRemoteDesktopIface, "NotifyKeyboardKeysym",
        g_variant_new("(o@a{sv}iu)", session_handle_.c_str(), empty_options_dict(), sym, 1U),
        nullptr, G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, nullptr);
    if (r1) g_variant_unref(r1);
    GVariant* r2 = g_dbus_connection_call_sync(
        bus_, kPortalBus, kPortalPath, kPortalRemoteDesktopIface, "NotifyKeyboardKeysym",
        g_variant_new("(o@a{sv}iu)", session_handle_.c_str(), empty_options_dict(), sym, 0U),
        nullptr, G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, nullptr);
    if (r2) g_variant_unref(r2);
  }
  return true;
}

void WaylandPortalBackend::inject_paste_shortcut() {
  if (!bus_ || !session_started_ || session_handle_.empty()) return;
  if ((approved_devices_ & kPortalDeviceKeyboard) == 0) return;

  std::lock_guard<std::mutex> lk(inp_mu_);
  auto key = [&](int32_t kc, bool down) {
    GVariant* r = g_dbus_connection_call_sync(
        bus_, kPortalBus, kPortalPath, kPortalRemoteDesktopIface, "NotifyKeyboardKeycode",
        g_variant_new("(o@a{sv}iu)", session_handle_.c_str(), empty_options_dict(),
                      kc, static_cast<guint32>(down ? 1U : 0U)),
        nullptr, G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, nullptr);
    if (r) g_variant_unref(r);
  };
  key(KEY_LEFTCTRL, true);
  key(KEY_V, true);
  key(KEY_V, false);
  key(KEY_LEFTCTRL, false);
}

void WaylandPortalBackend::inject_special_action(uint8_t action) {
  if (!bus_ || !session_started_ || session_handle_.empty()) return;
  if ((approved_devices_ & kPortalDeviceKeyboard) == 0) return;

  std::lock_guard<std::mutex> lk(inp_mu_);
  auto key = [&](int32_t kc, bool down) {
    GVariant* r = g_dbus_connection_call_sync(
        bus_, kPortalBus, kPortalPath, kPortalRemoteDesktopIface, "NotifyKeyboardKeycode",
        g_variant_new("(o@a{sv}iu)", session_handle_.c_str(), empty_options_dict(),
                      kc, static_cast<guint32>(down ? 1U : 0U)),
        nullptr, G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, nullptr);
    if (r) g_variant_unref(r);
  };
  if (action == ldq::SPECIAL_WIN_TAP) {
    key(KEY_LEFTMETA, true);
    key(KEY_LEFTMETA, false);
  } else if (action == ldq::SPECIAL_CTRL_ALT_DEL) {
    key(KEY_LEFTCTRL, true);
    key(KEY_LEFTALT, true);
    key(KEY_DELETE, true);
    key(KEY_DELETE, false);
    key(KEY_LEFTALT, false);
    key(KEY_LEFTCTRL, false);
  }
}

void WaylandPortalBackend::release_all_held_inputs() {
  std::lock_guard<std::mutex> lk(inp_mu_);
  if (bus_ && session_started_ && !session_handle_.empty()) {
    for (int32_t kc : held_keys_) {
      GVariant* r = g_dbus_connection_call_sync(
          bus_, kPortalBus, kPortalPath, kPortalRemoteDesktopIface, "NotifyKeyboardKeycode",
          g_variant_new("(o@a{sv}iu)", session_handle_.c_str(), empty_options_dict(), kc, 0U),
          nullptr, G_DBUS_CALL_FLAGS_NONE, 500, nullptr, nullptr);
      if (r) g_variant_unref(r);
    }
    for (int32_t btn : held_buttons_) {
      GVariant* r = g_dbus_connection_call_sync(
          bus_, kPortalBus, kPortalPath, kPortalRemoteDesktopIface, "NotifyPointerButton",
          g_variant_new("(o@a{sv}iu)", session_handle_.c_str(), empty_options_dict(), btn, 0U),
          nullptr, G_DBUS_CALL_FLAGS_NONE, 500, nullptr, nullptr);
      if (r) g_variant_unref(r);
    }
  }
  held_keys_.clear();
  held_buttons_.clear();
}

// ---------- Native XDG Portal Clipboard ----------

bool WaylandPortalBackend::start_native_clipboard(ClipboardChangeCallback on_local_change) {
  if (clipboard_enabled_) {
    std::lock_guard<std::mutex> lk(clip_mu_);
    clip_cb_ = std::move(on_local_change);
    return true;
  }
  if (wl_clip_available_) {
    return wl_clip_.start(std::move(on_local_change));
  }
  return false;
}

void WaylandPortalBackend::stop_native_clipboard() {
  {
    std::lock_guard<std::mutex> lk(clip_mu_);
    clip_cb_ = nullptr;
  }
  wl_clip_.stop();
}

void WaylandPortalBackend::on_clipboard_signal(const char* signal_name, _GVariant* params) {
  if (!params || !clipboard_enabled_ || shutting_down_.load()) return;
  if (std::strcmp(signal_name, "SelectionOwnerChanged") == 0) {
    handle_selection_owner_changed(params);
  } else if (std::strcmp(signal_name, "SelectionTransfer") == 0) {
    const gchar* sh = nullptr;
    const gchar* mime = nullptr;
    guint32 serial = 0;
    g_variant_get(params, "(&o&su)", &sh, &mime, &serial);
    if (sh && session_handle_ == sh && mime) {
      handle_selection_transfer(mime, serial);
    }
  }
}

void WaylandPortalBackend::handle_selection_owner_changed(_GVariant* params) {
  const gchar* sh = nullptr;
  GVariant* opts = nullptr;
  g_variant_get(params, "(&o@a{sv})", &sh, &opts);
  if (!opts) return;
  if (!sh || session_handle_ != sh) {
    g_variant_unref(opts);
    return;
  }

  gboolean is_owner = FALSE;
  if (GVariant* v = g_variant_lookup_value(opts, "session_is_owner", G_VARIANT_TYPE_BOOLEAN)) {
    is_owner = g_variant_get_boolean(v);
    g_variant_unref(v);
  }
  if (is_owner) {
    g_variant_unref(opts);
    return;
  }

  std::string chosen_mime;
  if (GVariant* mimes = g_variant_lookup_value(opts, "mime_types", G_VARIANT_TYPE_STRING_ARRAY)) {
    GVariantIter iter;
    g_variant_iter_init(&iter, mimes);
    const gchar* m = nullptr;
    while (g_variant_iter_next(&iter, "&s", &m)) {
      if (!m) continue;
      std::string ms(m);
      if (ms == "text/plain;charset=utf-8") {
        chosen_mime = ms;
        break;
      }
      if (ms == "UTF8_STRING" && chosen_mime.empty()) {
        chosen_mime = ms;
      } else if (ms == "text/plain" && chosen_mime.empty()) {
        chosen_mime = ms;
      }
    }
    g_variant_unref(mimes);
  }
  g_variant_unref(opts);

  if (!chosen_mime.empty()) {
    read_remote_selection_async(chosen_mime);
  }
}

void WaylandPortalBackend::read_remote_selection_async(const std::string& mime_type) {
  if (!bus_ || session_handle_.empty() || shutting_down_.load()) return;
  GError* err = nullptr;
  GUnixFDList* fd_list = nullptr;
  GVariant* res = g_dbus_connection_call_with_unix_fd_list_sync(
      bus_, kPortalBus, kPortalPath, kPortalClipboardIface, "SelectionRead",
      g_variant_new("(os)", session_handle_.c_str(), mime_type.c_str()),
      G_VARIANT_TYPE("(h)"), G_DBUS_CALL_FLAGS_NONE, 1500,
      nullptr, &fd_list, nullptr, &err);
  if (err) {
    g_error_free(err);
    if (res) g_variant_unref(res);
    if (fd_list) g_object_unref(fd_list);
    return;
  }
  int fd = -1;
  if (res && fd_list) {
    gint32 idx = -1;
    g_variant_get(res, "(h)", &idx);
    if (idx >= 0) fd = g_unix_fd_list_get(fd_list, idx, nullptr);
  }
  if (res) g_variant_unref(res);
  if (fd_list) g_object_unref(fd_list);
  if (fd < 0) return;

  {
    std::lock_guard<std::mutex> wlk(clip_worker_mu_);
    ++active_clip_workers_;
  }
  std::thread([this, fd]() {
    struct WorkerGuard {
      WaylandPortalBackend* self;
      ~WorkerGuard() {
        std::lock_guard<std::mutex> wlk(self->clip_worker_mu_);
        --self->active_clip_workers_;
        self->clip_worker_cv_.notify_all();
      }
    } guard{this};

    std::string raw;
    raw.reserve(4096);
    constexpr size_t kMaxClipBytes = 512 * 1024;
    int flags = ::fcntl(fd, F_GETFL, 0);
    if (flags >= 0) ::fcntl(fd, F_SETFL, flags | O_NONBLOCK);
    const uint64_t deadline = steady_now_ms() + 1500;
    char buf[4096];
    while (!shutting_down_.load() && raw.size() < kMaxClipBytes) {
      uint64_t now = steady_now_ms();
      if (now >= deadline) break;
      pollfd pfd{fd, POLLIN, 0};
      int pr = ::poll(&pfd, 1, static_cast<int>(std::min<uint64_t>(200, deadline - now)));
      if (pr < 0) {
        if (errno == EINTR) continue;
        break;
      }
      if (pr == 0) continue;
      ssize_t n = ::read(fd, buf, sizeof(buf));
      if (n > 0) {
        size_t take = std::min<size_t>(static_cast<size_t>(n), kMaxClipBytes - raw.size());
        raw.append(buf, take);
      } else if (n == 0) {
        break;
      } else if (errno != EAGAIN && errno != EWOULDBLOCK && errno != EINTR) {
        break;
      }
    }
    ::close(fd);

    if (shutting_down_.load() || raw.empty()) return;
    std::string clean = normalize_utf8(raw);
    if (clean.empty()) return;

    ClipboardChangeCallback cb;
    {
      std::lock_guard<std::mutex> lk(clip_mu_);
      const uint64_t now = steady_now_ms();
      if (now < clip_suppress_until_ms_ && clean == last_sent_clip_text_) {
        return;
      }
      if (clean == last_sent_clip_text_) {
        return;
      }
      last_sent_clip_text_ = clean;
      cb = clip_cb_;
    }
    if (cb) cb(clean);
  }).detach();
}

void WaylandPortalBackend::handle_selection_transfer(const std::string& mime_type, uint32_t serial) {
  (void)mime_type;
  if (!bus_ || session_handle_.empty() || shutting_down_.load()) return;
  std::string data;
  {
    std::lock_guard<std::mutex> lk(clip_mu_);
    data = owned_clip_text_;
  }
  write_selection_async(serial, std::move(data));
}

void WaylandPortalBackend::write_selection_async(uint32_t serial, std::string data) {
  if (!bus_ || session_handle_.empty() || shutting_down_.load()) return;
  GError* err = nullptr;
  GUnixFDList* fd_list = nullptr;
  GVariant* res = g_dbus_connection_call_with_unix_fd_list_sync(
      bus_, kPortalBus, kPortalPath, kPortalClipboardIface, "SelectionWrite",
      g_variant_new("(ou)", session_handle_.c_str(), static_cast<guint32>(serial)),
      G_VARIANT_TYPE("(h)"), G_DBUS_CALL_FLAGS_NONE, 1500,
      nullptr, &fd_list, nullptr, &err);
  if (err) {
    g_error_free(err);
    if (res) g_variant_unref(res);
    if (fd_list) g_object_unref(fd_list);
    return;
  }
  int fd = -1;
  if (res && fd_list) {
    gint32 idx = -1;
    g_variant_get(res, "(h)", &idx);
    if (idx >= 0) fd = g_unix_fd_list_get(fd_list, idx, nullptr);
  }
  if (res) g_variant_unref(res);
  if (fd_list) g_object_unref(fd_list);
  if (fd < 0) return;

  {
    std::lock_guard<std::mutex> wlk(clip_worker_mu_);
    ++active_clip_workers_;
  }
  std::thread([this, fd, serial, payload = std::move(data)]() {
    struct WorkerGuard {
      WaylandPortalBackend* self;
      ~WorkerGuard() {
        std::lock_guard<std::mutex> wlk(self->clip_worker_mu_);
        --self->active_clip_workers_;
        self->clip_worker_cv_.notify_all();
      }
    } guard{this};

    bool ok = true;
    size_t off = 0;
    while (off < payload.size() && !shutting_down_.load()) {
      ssize_t n = ::write(fd, payload.data() + off, payload.size() - off);
      if (n > 0) {
        off += static_cast<size_t>(n);
      } else if (n < 0 && errno == EINTR) {
        continue;
      } else {
        ok = false;
        break;
      }
    }
    ::close(fd);

    if (bus_ && !session_handle_.empty() && !shutting_down_.load()) {
      GVariant* r = g_dbus_connection_call_sync(
          bus_, kPortalBus, kPortalPath, kPortalClipboardIface, "SelectionWriteDone",
          g_variant_new("(oub)", session_handle_.c_str(), static_cast<guint32>(serial), ok ? TRUE : FALSE),
          nullptr, G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, nullptr);
      if (r) g_variant_unref(r);
    }
  }).detach();
}

void WaylandPortalBackend::set_clipboard_internal(const std::string& utf8, bool suppress_echo) {
  if (!bus_ || !session_started_ || !clipboard_enabled_ || session_handle_.empty()) return;
  {
    std::lock_guard<std::mutex> lk(clip_mu_);
    owned_clip_text_ = utf8;
    ++clip_gen_;
    if (suppress_echo) {
      last_sent_clip_text_ = utf8;
      clip_suppress_until_ms_ = steady_now_ms() + 800;
    }
  }
  GVariantBuilder mimes;
  g_variant_builder_init(&mimes, G_VARIANT_TYPE("as"));
  g_variant_builder_add(&mimes, "s", "text/plain;charset=utf-8");
  g_variant_builder_add(&mimes, "s", "text/plain");
  g_variant_builder_add(&mimes, "s", "UTF8_STRING");

  GVariantBuilder opts;
  g_variant_builder_init(&opts, G_VARIANT_TYPE("a{sv}"));
  g_variant_builder_add(&opts, "{sv}", "mime_types", g_variant_builder_end(&mimes));

  GError* err = nullptr;
  GVariant* r = g_dbus_connection_call_sync(
      bus_, kPortalBus, kPortalPath, kPortalClipboardIface, "SetSelection",
      g_variant_new("(o@a{sv})", session_handle_.c_str(), g_variant_builder_end(&opts)),
      nullptr, G_DBUS_CALL_FLAGS_NONE, 1500, nullptr, &err);
  if (err) {
    std::fprintf(stderr, "[portal] SetSelection failed: %s\n", err->message);
    std::fflush(stderr);
    g_error_free(err);
  }
  if (r) g_variant_unref(r);
}

void WaylandPortalBackend::apply_remote_clipboard(const std::string& utf8) {
  if (clipboard_enabled_) {
    std::string clean = normalize_utf8(utf8);
    if (clean.empty()) return;
    set_clipboard_internal(clean, true);
    return;
  }
  if (wl_clip_.is_running()) {
    wl_clip_.apply_remote_text(utf8);
  }
}

void WaylandPortalBackend::paste_unicode_via_native_clipboard(const std::string& utf8) {
  if (clipboard_enabled_) {
    std::string clean = normalize_utf8(utf8);
    if (clean.empty()) return;
    set_clipboard_internal(clean, true);
    std::this_thread::sleep_for(std::chrono::milliseconds(15));
    inject_paste_shortcut();
    return;
  }
  if (wl_clip_.is_running()) {
    wl_clip_.paste_unicode_text(utf8, [this]() { inject_paste_shortcut(); });
  }
}

}  // namespace ldq::linux_streamer
