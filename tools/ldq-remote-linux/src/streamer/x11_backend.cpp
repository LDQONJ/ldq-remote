#include "x11_backend.hpp"

#include "keymap_win_to_x11.hpp"
#include "x11_window_guard.hpp"

#include <X11/XKBlib.h>
#include <X11/Xatom.h>
#include <X11/Xresource.h>
#include <X11/Xutil.h>
#include <X11/extensions/XTest.h>
#include <X11/extensions/Xfixes.h>
#include <X11/extensions/dpms.h>
#include <X11/keysym.h>
#include <algorithm>
#include <atomic>
#include <cctype>
#include <cerrno>
#include <chrono>
#include <cmath>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <fcntl.h>
#include <map>
#include <poll.h>
#include <sstream>
#include <sys/wait.h>
#include <thread>
#include <unistd.h>

namespace ldq::linux_streamer {

namespace {

std::atomic<int> g_last_x11_err{0};
std::atomic<bool> g_suppress_x11_err_log{false};

int x11_error_handler(Display* dpy, XErrorEvent* ev) {
  if (ev) {
    g_last_x11_err.store(ev->error_code);
    if (!g_suppress_x11_err_log.load() &&
        ev->error_code != BadMatch && ev->error_code != BadWindow && ev->error_code != BadDrawable) {
      char buf[160]{};
      XGetErrorText(dpy, ev->error_code, buf, sizeof(buf));
      std::fprintf(stderr, "[x11] error code=%d req=%d minor=%d: %s\n",
                   ev->error_code, ev->request_code, ev->minor_code, buf);
    }
  }
  return 0;
}

uint64_t steady_now_ms() {
  using namespace std::chrono;
  return static_cast<uint64_t>(duration_cast<milliseconds>(steady_clock::now().time_since_epoch()).count());
}

uint32_t fnv1a_hash(const uint8_t* data, size_t len) {
  uint32_t h = 2166136261U;
  for (size_t i = 0; i < len; ++i) {
    h ^= data[i];
    h *= 16777619U;
  }
  return h == 0 ? 1U : h;
}

unsigned int wire_button_to_x11(uint8_t button) {
  switch (button) {
    case 1: return 1; // Left
    case 2: return 3; // Right
    case 3: return 2; // Middle
    case 4: return 8; // Back / X1
    case 5: return 9; // Forward / X2
    default: return 0;
  }
}

int mode_refresh_hz(const XRRModeInfo& m) {
  if (m.hTotal == 0 || m.vTotal == 0 || m.dotClock == 0) return 60;
  double hz = static_cast<double>(m.dotClock) /
              (static_cast<double>(m.hTotal) * static_cast<double>(m.vTotal));
  if (hz < 15.0 || hz > 480.0) return 60;
  return static_cast<int>(std::llround(hz));
}

const XRRModeInfo* find_mode_info(XRRScreenResources* res, RRMode mode_id) {
  if (!res || mode_id == 0) return nullptr;
  for (int i = 0; i < res->nmode; ++i) {
    if (res->modes[i].id == mode_id) return &res->modes[i];
  }
  return nullptr;
}

const XRRModeInfo* find_mode_by_name(XRRScreenResources* res, const std::string& name) {
  if (!res || name.empty()) return nullptr;
  for (int i = 0; i < res->nmode; ++i) {
    if (res->modes[i].name && name == res->modes[i].name) return &res->modes[i];
  }
  return nullptr;
}

// Compute a VESA CVT Reduced Blanking v1 modeline for arbitrary WxH@hz.
XRRModeInfo build_cvt_rb_mode_info(uint32_t width, uint32_t height, int hz, char* name_buf, size_t name_cap) {
  int refresh = std::clamp(hz, 30, 120);
  int v_sync = 10;
  if (width * 3 == height * 4) v_sync = 4;
  else if (width * 9 == height * 16) v_sync = 5;
  else if (width * 10 == height * 16) v_sync = 6;
  else if (width * 4 == height * 5 || width * 9 == height * 15) v_sync = 7;

  constexpr uint32_t kHFront = 48;
  constexpr uint32_t kHSync = 32;
  constexpr uint32_t kHBlank = 160;
  constexpr uint32_t kVFront = 3;
  constexpr uint32_t kVBackMin = 6;
  constexpr double kMinVBlankUs = 460.0;

  double h_period_est = (1000000.0 / static_cast<double>(refresh) - kMinVBlankUs) / static_cast<double>(height);
  uint32_t vbi_lines = static_cast<uint32_t>(std::floor(kMinVBlankUs / std::max(1.0, h_period_est))) + 1;
  vbi_lines = std::max(vbi_lines, static_cast<uint32_t>(v_sync) + kVFront + kVBackMin);

  uint32_t h_total = width + kHBlank;
  uint32_t v_total = height + vbi_lines;
  unsigned long dot_clock = static_cast<unsigned long>(
      std::llround(static_cast<double>(h_total) * static_cast<double>(v_total) * static_cast<double>(refresh)));
  dot_clock = (dot_clock / 250000UL) * 250000UL;
  if (dot_clock == 0) dot_clock = 60000000UL;

  if (name_buf[0] == '\0') {
    std::snprintf(name_buf, name_cap, "ldq_%ux%u_%d", width, height, refresh);
  }
  XRRModeInfo mi{};
  mi.width = width;
  mi.height = height;
  mi.dotClock = dot_clock;
  mi.hSyncStart = width + kHFront;
  mi.hSyncEnd = width + kHFront + kHSync;
  mi.hTotal = h_total;
  mi.hSkew = 0;
  mi.vSyncStart = height + kVFront;
  mi.vSyncEnd = height + kVFront + static_cast<uint32_t>(v_sync);
  mi.vTotal = v_total;
  mi.name = name_buf;
  mi.nameLength = static_cast<unsigned int>(std::strlen(name_buf));
  mi.modeFlags = RR_HSyncPositive | RR_VSyncNegative;
  return mi;
}

int mm_for_pixels_96dpi(int px) {
  return std::max(1, static_cast<int>(std::llround(static_cast<double>(px) * 25.4 / 96.0)));
}

struct PackRect {
  int x = 0;
  int y = 0;
  int w = 0;
  int h = 0;
};

// Computes a minimal-bounding-box, strictly non-overlapping, edge-adjacent 2D layout for
// physical monitors alongside a virtual monitor fixed at (0, 0, vw, vh). Used in privacy
// screensaver curtain mode so tall portrait + wide monitors do not inflate the X11 root
// framebuffer with huge wasted empty regions.
bool pack_curtain_rects_compact(
    int vw,
    int vh,
    const std::vector<std::pair<int, int>>& phys_sizes,
    std::vector<std::pair<int, int>>& out_positions) {
  out_positions.clear();
  if (vw <= 0 || vh <= 0 || phys_sizes.empty()) return false;
  const size_t n = phys_sizes.size();

  auto overlaps = [](const PackRect& a, const PackRect& b) {
    return a.x < b.x + b.w && a.x + a.w > b.x && a.y < b.y + b.h && a.y + a.h > b.y;
  };
  auto shares_edge = [](const PackRect& a, const PackRect& b) {
    const bool h_touch = (a.x + a.w == b.x || a.x == b.x + b.w) &&
                         (std::min(a.y + a.h, b.y + b.h) > std::max(a.y, b.y));
    const bool v_touch = (a.y + a.h == b.y || a.y == b.y + b.h) &&
                         (std::min(a.x + a.w, b.x + b.w) > std::max(a.x, b.x));
    return h_touch || v_touch;
  };

  uint64_t best_area = UINT64_MAX;
  int best_max_dim = INT32_MAX;
  std::vector<std::pair<int, int>> best_pos(n, {0, 0});
  bool found = false;

  auto evaluate_order = [&](const std::vector<size_t>& order) {
    std::vector<PackRect> placed;
    placed.reserve(n + 1);
    placed.push_back(PackRect{0, 0, vw, vh});
    int cur_w = vw;
    int cur_h = vh;
    std::vector<std::pair<int, int>> cur_pos(n, {0, 0});

    for (size_t idx : order) {
      const int pw = phys_sizes[idx].first;
      const int ph = phys_sizes[idx].second;
      if (pw <= 0 || ph <= 0) return;

      uint64_t step_area = UINT64_MAX;
      int step_max_dim = INT32_MAX;
      int pick_x = -1;
      int pick_y = -1;

      for (const auto& r : placed) {
        const std::pair<int, int> cands[4] = {
            {r.x + r.w, r.y},
            {r.x + r.w, 0},
            {r.x, r.y + r.h},
            {0, r.y + r.h},
        };
        for (const auto& c : cands) {
          if (c.first < 0 || c.second < 0) continue;
          const PackRect pr{c.first, c.second, pw, ph};
          bool bad = false;
          bool adj = false;
          for (const auto& ex : placed) {
            if (overlaps(pr, ex)) {
              bad = true;
              break;
            }
            if (shares_edge(pr, ex)) adj = true;
          }
          if (bad || !adj) continue;
          const int nw = std::max(cur_w, pr.x + pr.w);
          const int nh = std::max(cur_h, pr.y + pr.h);
          const uint64_t area = static_cast<uint64_t>(nw) * static_cast<uint64_t>(nh);
          const int mdim = std::max(nw, nh);
          if (area < step_area || (area == step_area && mdim < step_max_dim)) {
            step_area = area;
            step_max_dim = mdim;
            pick_x = pr.x;
            pick_y = pr.y;
          }
        }
      }
      if (pick_x < 0) return;
      placed.push_back(PackRect{pick_x, pick_y, pw, ph});
      cur_w = std::max(cur_w, pick_x + pw);
      cur_h = std::max(cur_h, pick_y + ph);
      cur_pos[idx] = {pick_x, pick_y};
    }

    const uint64_t total_area = static_cast<uint64_t>(cur_w) * static_cast<uint64_t>(cur_h);
    const int total_max_dim = std::max(cur_w, cur_h);
    if (!found || total_area < best_area ||
        (total_area == best_area && total_max_dim < best_max_dim)) {
      found = true;
      best_area = total_area;
      best_max_dim = total_max_dim;
      best_pos = std::move(cur_pos);
    }
  };

  std::vector<size_t> order(n);
  for (size_t i = 0; i < n; ++i) order[i] = i;
  if (n <= 4) {
    do {
      evaluate_order(order);
    } while (std::next_permutation(order.begin(), order.end()));
  } else {
    evaluate_order(order);
    std::sort(order.begin(), order.end(), [&](size_t a, size_t b) {
      return phys_sizes[a].second < phys_sizes[b].second;
    });
    evaluate_order(order);
    std::reverse(order.begin(), order.end());
    evaluate_order(order);
  }

  if (!found) return false;
  out_positions = std::move(best_pos);
  return true;
}

std::string format_scale_factor(int pct) {
  char buf[32]{};
  int clamped = std::clamp(pct, 50, 350);
  std::snprintf(buf, sizeof(buf), "%d.%02d", clamped / 100, clamped % 100);
  return std::string(buf);
}

std::string read_root_xrm_string(Display* dpy, Window root) {
  if (!dpy) return {};
  Atom res_atom = XInternAtom(dpy, "RESOURCE_MANAGER", True);
  if (res_atom != None) {
    Atom actual_type = None;
    int actual_fmt = 0;
    unsigned long nitems = 0;
    unsigned long bytes_after = 0;
    unsigned char* prop_data = nullptr;
    if (XGetWindowProperty(
            dpy, root, res_atom, 0, 65536, False, XA_STRING,
            &actual_type, &actual_fmt, &nitems, &bytes_after, &prop_data) == Success &&
        prop_data && nitems > 0) {
      std::string out(reinterpret_cast<const char*>(prop_data), nitems);
      XFree(prop_data);
      return out;
    }
    if (prop_data) XFree(prop_data);
  }
  const char* cached = XResourceManagerString(dpy);
  return (cached && cached[0] != '\0') ? std::string(cached) : std::string();
}

bool run_exec_with_stdin(const std::vector<std::string>& args, const std::string& stdin_data) {
  if (args.empty()) return false;
  int in_pipe[2]{-1, -1};
  if (pipe(in_pipe) != 0) return false;

  pid_t pid = fork();
  if (pid < 0) {
    ::close(in_pipe[0]);
    ::close(in_pipe[1]);
    return false;
  }
  if (pid == 0) {
    ::close(in_pipe[1]);
    dup2(in_pipe[0], STDIN_FILENO);
    ::close(in_pipe[0]);
    int devnull = ::open("/dev/null", O_WRONLY);
    if (devnull >= 0) {
      dup2(devnull, STDOUT_FILENO);
      dup2(devnull, STDERR_FILENO);
      ::close(devnull);
    }
    std::vector<char*> argv;
    argv.reserve(args.size() + 1);
    for (const auto& a : args) {
      argv.push_back(const_cast<char*>(a.c_str()));
    }
    argv.push_back(nullptr);
    execvp(argv[0], argv.data());
    _exit(127);
  }

  ::close(in_pipe[0]);
  size_t off = 0;
  while (off < stdin_data.size()) {
    ssize_t n = ::write(in_pipe[1], stdin_data.data() + off, stdin_data.size() - off);
    if (n < 0) {
      if (errno == EINTR) continue;
      break;
    }
    off += static_cast<size_t>(n);
  }
  ::close(in_pipe[1]);

  int status = 0;
  while (waitpid(pid, &status, 0) < 0 && errno == EINTR) {
  }
  return WIFEXITED(status) && WEXITSTATUS(status) == 0;
}

bool run_exec_capture_stdout(const std::vector<std::string>& args, std::string& out) {
  out.clear();
  if (args.empty()) return false;
  int out_pipe[2]{-1, -1};
  if (pipe(out_pipe) != 0) return false;

  pid_t pid = fork();
  if (pid < 0) {
    ::close(out_pipe[0]);
    ::close(out_pipe[1]);
    return false;
  }
  if (pid == 0) {
    ::close(out_pipe[0]);
    dup2(out_pipe[1], STDOUT_FILENO);
    ::close(out_pipe[1]);
    int devnull = ::open("/dev/null", O_RDWR);
    if (devnull >= 0) {
      dup2(devnull, STDIN_FILENO);
      dup2(devnull, STDERR_FILENO);
      ::close(devnull);
    }
    std::vector<char*> argv;
    argv.reserve(args.size() + 1);
    for (const auto& a : args) {
      argv.push_back(const_cast<char*>(a.c_str()));
    }
    argv.push_back(nullptr);
    execvp(argv[0], argv.data());
    _exit(127);
  }

  ::close(out_pipe[1]);
  char buf[256];
  while (out.size() < 256) {
    ssize_t n = ::read(out_pipe[0], buf, sizeof(buf));
    if (n < 0) {
      if (errno == EINTR) continue;
      break;
    }
    if (n == 0) break;
    out.append(buf, static_cast<size_t>(n));
  }
  ::close(out_pipe[0]);

  int status = 0;
  while (waitpid(pid, &status, 0) < 0 && errno == EINTR) {
  }
  return WIFEXITED(status) && WEXITSTATUS(status) == 0;
}

bool class_name_is_terminal(const std::string& raw) {
  if (raw.empty()) return false;
  std::string s = raw;
  std::transform(s.begin(), s.end(), s.begin(), [](unsigned char c) {
    return static_cast<char>(std::tolower(c));
  });
  static const char* kTerms[] = {
      "gnome-terminal", "konsole", "xfce4-terminal", "mate-terminal",
      "tilix", "terminator", "kitty", "alacritty", "wezterm",
      "xterm", "urxvt", "rxvt", "foot", "ghostty", "tabby", "hyper",
      "st-256color", "kgx", "guake", "yakuake", "sakura",
  };
  for (const char* t : kTerms) {
    if (s.find(t) != std::string::npos) return true;
  }
  return s == "st";
}

}  // namespace

X11Backend::~X11Backend() {
  close();
}

bool X11Backend::open(const std::string& display_name) {
  close();
  XInitThreads();
  XSetErrorHandler(x11_error_handler);

  const char* req = display_name.empty() ? std::getenv("DISPLAY") : display_name.c_str();
  if (!req || req[0] == '\0') {
    req = ":0";
  }
  display_name_ = req;

  cap_dpy_ = XOpenDisplay(display_name_.c_str());
  if (!cap_dpy_) {
    std::fprintf(stderr, "[x11] failed to open capture display %s\n", display_name_.c_str());
    return false;
  }
  inp_dpy_ = XOpenDisplay(display_name_.c_str());
  if (!inp_dpy_) {
    std::fprintf(stderr, "[x11] failed to open input display %s\n", display_name_.c_str());
    XCloseDisplay(cap_dpy_);
    cap_dpy_ = nullptr;
    return false;
  }

  screen_ = DefaultScreen(cap_dpy_);
  root_ = RootWindow(cap_dpy_, screen_);

  int dummy_ev = 0, dummy_err = 0;
  use_xfixes_ = XFixesQueryExtension(cap_dpy_, &xfixes_event_base_, &dummy_err) != 0;
  use_xtest_ = XTestQueryExtension(inp_dpy_, &dummy_ev, &dummy_err, &dummy_ev, &dummy_ev) != 0;
  use_xdamage_ = XDamageQueryExtension(cap_dpy_, &damage_event_base_, &dummy_err) != 0;
  use_xrandr_ = XRRQueryExtension(cap_dpy_, &xrandr_event_base_, &dummy_err) != 0;

  if (use_xrandr_) {
    XRRSelectInput(cap_dpy_, root_,
                   RRScreenChangeNotifyMask | RROutputChangeNotifyMask | RRCrtcChangeNotifyMask);
  }
  topology_dirty_ = false;
  last_topology_poll_ms_ = 0;

  if (use_xtest_) {
    XTestGrabControl(inp_dpy_, True);
  }

  auto displays = enumerate_displays();
  if (displays.empty() && !is_greeter_session()) {
    // Recover if an earlier abnormal crash left all physical outputs turned off.
    if (X11MutterDisplayClient::restore_from_backup_file(X11MutterDisplayClient::default_backup_path())) {
      std::this_thread::sleep_for(std::chrono::milliseconds(300));
      displays = enumerate_displays();
    }
  }
  if (displays.empty()) {
    std::fprintf(stderr, "[x11] no displays enumerated on %s\n", display_name_.c_str());
    close();
    return false;
  }
  active_disp_ = displays.front();
  for (const auto& d : displays) {
    if (d.is_primary) {
      active_disp_ = d;
      break;
    }
  }

  if (!init_capture_resources()) {
    close();
    return false;
  }

  const CursorMetrics cm = query_cursor_metrics();
  std::printf("[x11] opened %s display=%s %ux%u@%dHz+%d+%d scale=%d%% cursor=%upx modes=%zu shm=%d damage=%d xfixes=%d xtest=%d\n",
              display_name_.c_str(), active_disp_.id.c_str(),
              active_disp_.width, active_disp_.height, active_disp_.refresh_hz,
              active_disp_.x, active_disp_.y, cm.scale_percent, cm.ref_height_px,
              active_disp_.modes.size(),
              shm_attached_ ? 1 : 0, damage_ ? 1 : 0, use_xfixes_ ? 1 : 0, use_xtest_ ? 1 : 0);
  std::fflush(stdout);
  return true;
}

void X11Backend::close() {
  teardown_virtual_display();
  privacy_curtain_.stop();
  restore_server_cursor_if_hidden();
  restore_dpms_if_needed();
  release_all_held_inputs();
  restore_original_scale();
  restore_original_mode();
  destroy_created_modes();
  destroy_capture_resources();
  if (inp_dpy_) {
    XCloseDisplay(inp_dpy_);
    inp_dpy_ = nullptr;
  }
  if (cap_dpy_) {
    XCloseDisplay(cap_dpy_);
    cap_dpy_ = nullptr;
  }
  root_ = 0;
  evac_atoms_ = EvacuateAtoms{};
  evacuate_cooldowns_.clear();
  gnome_evacuate_unsupported_ = false;
  shm_disabled_ = false;
  resize_supported_ = true;
  resize_fail_logged_ = false;
}

bool X11Backend::lock_and_release_on_disconnect() {
  if (!vdd_acquired_) {
    close();
    return false;
  }
  int lock_rc = std::system("loginctl lock-session 2>/dev/null || true");
  std::printf("[x11-vdd] locked session before releasing virtual display (rc=%d)\n", lock_rc);
  std::fflush(stdout);
  std::this_thread::sleep_for(std::chrono::milliseconds(350));
  close();
  return true;
}

bool X11Backend::is_greeter_session() const {
  const char* sess_class = std::getenv("XDG_SESSION_CLASS");
  return sess_class && std::strcmp(sess_class, "greeter") == 0;
}

bool X11Backend::send_vdd_ctl_cmd(const std::string& cmd, std::string& reply) {
  reply.clear();
  if (vdd_ctl_fd_ < 0) return false;
  std::string line = cmd;
  if (line.empty() || line.back() != '\n') line.push_back('\n');

  const char* p = line.data();
  size_t left = line.size();
  while (left > 0) {
    ssize_t n = ::write(vdd_ctl_fd_, p, left);
    if (n > 0) {
      p += n;
      left -= static_cast<size_t>(n);
    } else if (n < 0 && errno == EINTR) {
      continue;
    } else {
      return false;
    }
  }

  const auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(5000);
  char ch = 0;
  while (reply.size() < 1024) {
    const auto now = std::chrono::steady_clock::now();
    if (now >= deadline) return false;
    int rem = static_cast<int>(std::chrono::duration_cast<std::chrono::milliseconds>(deadline - now).count());
    struct pollfd pfd{};
    pfd.fd = vdd_ctl_fd_;
    pfd.events = POLLIN;
    int pr = ::poll(&pfd, 1, std::clamp(rem, 1, 250));
    if (pr < 0) {
      if (errno == EINTR) continue;
      return false;
    }
    if (pr == 0) continue;
    ssize_t n = ::read(vdd_ctl_fd_, &ch, 1);
    if (n < 0) {
      if (errno == EINTR) continue;
      return false;
    }
    if (n == 0) return false;
    if (ch == '\n') break;
    if (ch != '\r') reply.push_back(ch);
  }
  return !reply.empty();
}

void X11Backend::ensure_sink_providers_bound() {
  if (!cap_dpy_ || !use_xrandr_) return;
  XRRScreenResources* res = XRRGetScreenResourcesCurrent(cap_dpy_, root_);
  if (!res) return;
  XRRProviderResources* pres = XRRGetProviderResources(cap_dpy_, root_);
  if (!pres) {
    XRRFreeScreenResources(res);
    return;
  }

  RRProvider source_prov = None;
  struct ProvEntry {
    RRProvider id = None;
    unsigned int caps = 0;
    std::vector<RRProvider> assoc;
  };
  std::vector<ProvEntry> entries;
  entries.reserve(static_cast<size_t>(std::max(0, pres->nproviders)));

  for (int i = 0; i < pres->nproviders; ++i) {
    XRRProviderInfo* pi = XRRGetProviderInfo(cap_dpy_, res, pres->providers[i]);
    if (!pi) continue;
    ProvEntry e;
    e.id = pres->providers[i];
    e.caps = pi->capabilities;
    if (pi->nassociatedproviders > 0 && pi->associated_providers) {
      e.assoc.assign(pi->associated_providers, pi->associated_providers + pi->nassociatedproviders);
    }
    if (source_prov == None && (pi->capabilities & RR_Capability_SourceOutput) != 0) {
      source_prov = e.id;
    }
    entries.push_back(std::move(e));
    XRRFreeProviderInfo(pi);
  }

  if (source_prov != None) {
    for (const auto& e : entries) {
      if (e.id == source_prov) continue;
      if ((e.caps & RR_Capability_SinkOutput) == 0) continue;
      const bool already_bound =
          std::find(e.assoc.begin(), e.assoc.end(), source_prov) != e.assoc.end();
      if (!already_bound) {
        g_last_x11_err.store(0);
        XRRSetProviderOutputSource(cap_dpy_, e.id, source_prov);
        XSync(cap_dpy_, False);
        std::printf("[x11-vdd] bound PRIME sink provider 0x%lx -> source 0x%lx (err=%d)\n",
                    static_cast<unsigned long>(e.id),
                    static_cast<unsigned long>(source_prov),
                    g_last_x11_err.load());
        std::fflush(stdout);
      }
    }
  }

  XRRFreeProviderResources(pres);
  XRRFreeScreenResources(res);
}

std::set<RROutput> X11Backend::snapshot_connected_outputs() {
  std::set<RROutput> out;
  if (!cap_dpy_ || !use_xrandr_) return out;
  XRRScreenResources* res = XRRGetScreenResourcesCurrent(cap_dpy_, root_);
  if (!res) return out;
  for (int i = 0; i < res->noutput; ++i) {
    XRROutputInfo* oi = XRRGetOutputInfo(cap_dpy_, res, res->outputs[i]);
    if (oi) {
      if (oi->connection == RR_Connected) {
        out.insert(res->outputs[i]);
      }
      XRRFreeOutputInfo(oi);
    }
  }
  XRRFreeScreenResources(res);
  return out;
}

RROutput X11Backend::find_virtual_xrandr_output(
    const std::string& kind,
    const std::string& drm_conn,
    const std::set<RROutput>& prev_connected,
    std::string& out_name) {
  out_name.clear();
  if (!cap_dpy_ || !use_xrandr_) return None;

  std::string drm_prefix;
  {
    std::string low = ldq::linux_privacy::to_lower_ascii(drm_conn);
    if (low.rfind("hdmi", 0) == 0) drm_prefix = "hdmi";
    else if (low.rfind("dp-", 0) == 0) drm_prefix = "dp-";
    else if (low.rfind("dvi", 0) == 0) drm_prefix = "dvi";
    else if (low.rfind("vga", 0) == 0) drm_prefix = "vga";
    else if (low.rfind("virtual", 0) == 0) drm_prefix = "virtual";
  }

  for (int attempt = 0; attempt < 20; ++attempt) {
    if (attempt > 0) {
      std::this_thread::sleep_for(std::chrono::milliseconds(80));
    }
    if (attempt == 0 || attempt == 5) {
      ensure_sink_providers_bound();
    }
    // Full probe (not Current) forces Xorg modesetting DDX to re-query DRM status & EDID.
    XRRScreenResources* res = XRRGetScreenResources(cap_dpy_, root_);
    if (!res) continue;

    RROutput best = None;
    std::string best_name;
    int best_score = 0;
    for (int i = 0; i < res->noutput; ++i) {
      RROutput oid = res->outputs[i];
      XRROutputInfo* oi = XRRGetOutputInfo(cap_dpy_, res, oid);
      if (!oi) continue;
      if (oi->connection == RR_Connected && oi->name && oi->name[0] != '\0') {
        std::string name(oi->name);
        std::string low = ldq::linux_privacy::to_lower_ascii(name);
        const bool is_new = (prev_connected.find(oid) == prev_connected.end());
        int score = 0;
        if (kind == "vkms") {
          if (low.rfind("virtual", 0) == 0) {
            score = is_new ? 200 : 150;
          }
        } else {
          if (is_new) {
            score = 100;
            if (!drm_prefix.empty() && low.rfind(drm_prefix, 0) == 0) {
              score = 200;
            }
          }
        }
        if (score > best_score) {
          best_score = score;
          best = oid;
          best_name = name;
        }
      }
      XRRFreeOutputInfo(oi);
    }
    XRRFreeScreenResources(res);
    if (best != None) {
      out_name = best_name;
      return best;
    }
  }
  return None;
}

RRMode X11Backend::ensure_vdd_mode_on_output(RROutput output, uint32_t w, uint32_t h, int target_hz) {
  if (!cap_dpy_ || !use_xrandr_ || output == None || w == 0 || h == 0) return None;
  const int want_hz = std::clamp(target_hz, 30, 120);
  XRRScreenResources* res = XRRGetScreenResourcesCurrent(cap_dpy_, root_);
  if (!res) return None;

  RRMode matched = None;
  int best_diff = 10000;
  XRROutputInfo* oi = XRRGetOutputInfo(cap_dpy_, res, output);
  if (oi) {
    for (int i = 0; i < oi->nmode; ++i) {
      if (const XRRModeInfo* mi = find_mode_info(res, oi->modes[i])) {
        if (mi->width == w && mi->height == h) {
          int diff = std::abs(mode_refresh_hz(*mi) - want_hz);
          if (diff <= 2 && (matched == None || diff < best_diff)) {
            matched = mi->id;
            best_diff = diff;
          }
        }
      }
    }
    XRRFreeOutputInfo(oi);
  }
  if (matched != None) {
    XRRFreeScreenResources(res);
    return matched;
  }

  char mode_name[64]{};
  std::snprintf(mode_name, sizeof(mode_name), "ldq_vdd_%ux%u_%d", w, h, want_hz);
  if (const XRRModeInfo* existing = find_mode_by_name(res, mode_name)) {
    matched = existing->id;
    g_last_x11_err.store(0);
    XRRAddOutputMode(cap_dpy_, output, matched);
    XSync(cap_dpy_, False);
    created_output_modes_.push_back({output, matched});
  } else {
    XRRModeInfo new_mi = build_cvt_rb_mode_info(w, h, want_hz, mode_name, sizeof(mode_name));
    g_last_x11_err.store(0);
    RRMode created = XRRCreateMode(cap_dpy_, root_, &new_mi);
    XSync(cap_dpy_, False);
    if (created != None && g_last_x11_err.load() == 0) {
      g_last_x11_err.store(0);
      XRRAddOutputMode(cap_dpy_, output, created);
      XSync(cap_dpy_, False);
      if (g_last_x11_err.load() == 0) {
        matched = created;
        created_output_modes_.push_back({output, created});
        std::printf("[x11-vdd] created mode %s (%dHz, id=0x%lx) on output 0x%lx\n",
                    mode_name, want_hz, static_cast<unsigned long>(created), static_cast<unsigned long>(output));
        std::fflush(stdout);
      } else {
        XRRDestroyMode(cap_dpy_, created);
        XSync(cap_dpy_, False);
      }
    }
  }
  XRRFreeScreenResources(res);
  return matched;
}

void X11Backend::snapshot_physical_topology_once() {
  if (has_saved_vdd_topology_ || !cap_dpy_) return;

  saved_physical_displays_.clear();
  auto live = enumerate_live_xrandr_displays();
  for (const auto& d : live) {
    if (ldq::linux_privacy::is_virtual_monitor_fields(d.name, "", d.name)) continue;
    if (d.id == "x11-root") continue;
    saved_physical_displays_.push_back(d);
  }

  saved_mutter_state_ = X11MutterState{};
  if (mutter_disp_.is_available()) {
    X11MutterState st;
    if (mutter_disp_.get_current_state(st) && !st.logical_monitors.empty()) {
      saved_mutter_state_ = st;
      (void)X11MutterDisplayClient::save_backup_file(
          X11MutterDisplayClient::default_backup_path(), st);
    }
  }

  saved_xrr_outputs_.clear();
  saved_xrr_fb_w_ = DisplayWidth(cap_dpy_, screen_);
  saved_xrr_fb_h_ = DisplayHeight(cap_dpy_, screen_);
  {
    Window gw_root = 0;
    int gx = 0, gy = 0;
    unsigned int gw = 0, gh = 0, gbw = 0, gd = 0;
    if (XGetGeometry(cap_dpy_, root_, &gw_root, &gx, &gy, &gw, &gh, &gbw, &gd) && gw > 0 && gh > 0) {
      saved_xrr_fb_w_ = static_cast<int>(gw);
      saved_xrr_fb_h_ = static_cast<int>(gh);
    }
  }
  saved_xrr_mm_w_ = DisplayWidthMM(cap_dpy_, screen_);
  saved_xrr_mm_h_ = DisplayHeightMM(cap_dpy_, screen_);
  if (use_xrandr_) {
    XRRScreenResources* res = XRRGetScreenResourcesCurrent(cap_dpy_, root_);
    if (res) {
      RROutput primary_out = XRRGetOutputPrimary(cap_dpy_, root_);
      for (int i = 0; i < res->noutput; ++i) {
        RROutput oid = res->outputs[i];
        XRROutputInfo* oi = XRRGetOutputInfo(cap_dpy_, res, oid);
        if (!oi) continue;
        std::string oname = oi->name ? oi->name : "";
        if (oi->connection == RR_Connected && oi->crtc != None &&
            !ldq::linux_privacy::is_virtual_monitor_fields(oname, "", oname)) {
          XRRCrtcInfo* ci = XRRGetCrtcInfo(cap_dpy_, res, oi->crtc);
          if (ci) {
            if (ci->mode != None && ci->width > 0 && ci->height > 0) {
              SavedXrrOutputState st;
              st.output = oid;
              st.crtc = oi->crtc;
              st.mode = ci->mode;
              st.rotation = ci->rotation;
              st.x = ci->x;
              st.y = ci->y;
              st.width = static_cast<uint32_t>(ci->width);
              st.height = static_cast<uint32_t>(ci->height);
              st.primary = (oid == primary_out);
              saved_xrr_outputs_.push_back(st);
            }
            XRRFreeCrtcInfo(ci);
          }
        }
        XRRFreeOutputInfo(oi);
      }
      XRRFreeScreenResources(res);
    }
  }
  has_saved_vdd_topology_ = true;
}

bool X11Backend::apply_vdd_layout_xrandr(
    uint32_t vw,
    uint32_t vh,
    RRMode vmode,
    bool want_blackout,
    bool want_curtain,
    std::vector<ldq::linux_privacy::PhysicalMonitorSpec>& out_phys_specs) {
  out_phys_specs.clear();
  if (!cap_dpy_ || !use_xrandr_ || vdd_xrandr_output_ == None || vmode == None) return false;
  XRRScreenResources* res = XRRGetScreenResourcesCurrent(cap_dpy_, root_);
  if (!res) return false;

  XRROutputInfo* voi = XRRGetOutputInfo(cap_dpy_, res, vdd_xrandr_output_);
  if (!voi) {
    XRRFreeScreenResources(res);
    return false;
  }

  std::set<RRCrtc> reserved_phys_crtcs;
  if (!want_blackout) {
    for (const auto& s : saved_xrr_outputs_) {
      if (s.crtc != None) reserved_phys_crtcs.insert(s.crtc);
    }
  }

  RRCrtc vcrtc = voi->crtc;
  if (vcrtc == None || reserved_phys_crtcs.count(vcrtc) > 0) {
    vcrtc = None;
    for (int i = 0; i < voi->ncrtc; ++i) {
      RRCrtc cand = voi->crtcs[i];
      if (reserved_phys_crtcs.count(cand) == 0) {
        vcrtc = cand;
        break;
      }
    }
    if (vcrtc == None && voi->ncrtc > 0) {
      vcrtc = voi->crtcs[0];
    }
  }
  XRRFreeOutputInfo(voi);
  if (vcrtc == None) {
    XRRFreeScreenResources(res);
    return false;
  }

  struct PhysPlan {
    size_t saved_idx = 0;
    RRMode mode = None;
    int x = 0;
    int y = 0;
  };
  std::vector<PhysPlan> phys_plans;
  int fb_w = static_cast<int>(vw);
  int fb_h = static_cast<int>(vh);

  if (!want_blackout) {
    int min_px = 0, min_py = 0;
    bool have_min = false;
    for (const auto& s : saved_xrr_outputs_) {
      if (!have_min) {
        min_px = s.x;
        min_py = s.y;
        have_min = true;
      } else {
        min_px = std::min(min_px, s.x);
        min_py = std::min(min_py, s.y);
      }
    }
    for (size_t idx = 0; idx < saved_xrr_outputs_.size(); ++idx) {
      const auto& s = saved_xrr_outputs_[idx];
      if (s.crtc == None || s.crtc == vcrtc || s.mode == None) continue;
      RRMode chosen_mode = s.mode;
      if (want_curtain) {
        if (const XRRModeInfo* orig_mi = find_mode_info(res, s.mode)) {
          const int orig_hz = mode_refresh_hz(*orig_mi);
          if (orig_hz > 62) {
            XRROutputInfo* poi = XRRGetOutputInfo(cap_dpy_, res, s.output);
            if (poi) {
              RRMode best_60 = None;
              int best_60_diff = 10000;
              RRMode best_lower = None;
              int best_lower_hz = orig_hz;
              for (int mi = 0; mi < poi->nmode; ++mi) {
                const XRRModeInfo* cand = find_mode_info(res, poi->modes[mi]);
                if (!cand || cand->width != orig_mi->width || cand->height != orig_mi->height) continue;
                const int hz = mode_refresh_hz(*cand);
                if (hz >= 48 && hz <= 62) {
                  const int diff = std::abs(hz - 60);
                  if (best_60 == None || diff < best_60_diff) {
                    best_60 = cand->id;
                    best_60_diff = diff;
                  }
                } else if (hz >= 48 && hz < best_lower_hz) {
                  best_lower = cand->id;
                  best_lower_hz = hz;
                }
              }
              if (best_60 != None) chosen_mode = best_60;
              else if (best_lower != None) chosen_mode = best_lower;
              XRRFreeOutputInfo(poi);
            }
          }
        }
      }
      phys_plans.push_back(PhysPlan{
          idx, chosen_mode, static_cast<int>(vw) + (s.x - min_px), s.y - min_py});
    }

    if (want_curtain && !phys_plans.empty()) {
      std::vector<std::pair<int, int>> sizes;
      sizes.reserve(phys_plans.size());
      for (const auto& pp : phys_plans) {
        const auto& s = saved_xrr_outputs_[pp.saved_idx];
        sizes.emplace_back(static_cast<int>(s.width), static_cast<int>(s.height));
      }
      std::vector<std::pair<int, int>> packed;
      if (pack_curtain_rects_compact(static_cast<int>(vw), static_cast<int>(vh), sizes, packed) &&
          packed.size() == phys_plans.size()) {
        for (size_t i = 0; i < phys_plans.size(); ++i) {
          phys_plans[i].x = packed[i].first;
          phys_plans[i].y = packed[i].second;
        }
      }
    }

    for (const auto& pp : phys_plans) {
      const auto& s = saved_xrr_outputs_[pp.saved_idx];
      fb_w = std::max(fb_w, pp.x + static_cast<int>(s.width));
      fb_h = std::max(fb_h, pp.y + static_cast<int>(s.height));
    }
  }

  XGrabServer(cap_dpy_);
  for (int ci = 0; ci < res->ncrtc; ++ci) {
    g_last_x11_err.store(0);
    XRRSetCrtcConfig(cap_dpy_, res, res->crtcs[ci], CurrentTime, 0, 0, None, RR_Rotate_0, nullptr, 0);
  }
  XSync(cap_dpy_, False);

  g_last_x11_err.store(0);
  XRRSetScreenSize(cap_dpy_, root_, fb_w, fb_h, mm_for_pixels_96dpi(fb_w), mm_for_pixels_96dpi(fb_h));
  XSync(cap_dpy_, False);
  bool ok = (g_last_x11_err.load() == 0);

  if (ok) {
    RROutput vout_arr[1] = {vdd_xrandr_output_};
    g_last_x11_err.store(0);
    Status st = XRRSetCrtcConfig(cap_dpy_, res, vcrtc, CurrentTime, 0, 0, vmode, RR_Rotate_0, vout_arr, 1);
    XSync(cap_dpy_, False);
    ok = (st == RRSetConfigSuccess && g_last_x11_err.load() == 0);
  }

  if (ok && !want_blackout) {
    for (const auto& pp : phys_plans) {
      const auto& s = saved_xrr_outputs_[pp.saved_idx];
      RROutput oarr[1] = {s.output};
      g_last_x11_err.store(0);
      Status st = XRRSetCrtcConfig(cap_dpy_, res, s.crtc, CurrentTime, pp.x, pp.y, pp.mode, s.rotation, oarr, 1);
      XSync(cap_dpy_, False);
      if (st == RRSetConfigSuccess && g_last_x11_err.load() == 0) {
        ldq::linux_privacy::PhysicalMonitorSpec sp;
        sp.connector = (pp.saved_idx < saved_physical_displays_.size())
                           ? saved_physical_displays_[pp.saved_idx].name
                           : ("phys-" + std::to_string(pp.saved_idx));
        sp.x = pp.x;
        sp.y = pp.y;
        sp.phys_w = s.width;
        sp.phys_h = s.height;
        sp.scale_percent = 100;
        out_phys_specs.push_back(std::move(sp));
      }
    }
  }

  if (ok) {
    XRRSetOutputPrimary(cap_dpy_, root_, vdd_xrandr_output_);
  }
  XUngrabServer(cap_dpy_);
  XSync(cap_dpy_, False);
  XRRFreeScreenResources(res);
  return ok;
}

bool X11Backend::restore_saved_xrandr_topology() {
  if (!cap_dpy_ || !use_xrandr_ || saved_xrr_outputs_.empty()) return false;
  XRRScreenResources* res = XRRGetScreenResourcesCurrent(cap_dpy_, root_);
  if (!res) return false;

  int fb_w = saved_xrr_fb_w_;
  int fb_h = saved_xrr_fb_h_;
  for (const auto& s : saved_xrr_outputs_) {
    fb_w = std::max(fb_w, s.x + static_cast<int>(s.width));
    fb_h = std::max(fb_h, s.y + static_cast<int>(s.height));
  }
  int mm_w = saved_xrr_mm_w_ > 0 ? saved_xrr_mm_w_ : mm_for_pixels_96dpi(fb_w);
  int mm_h = saved_xrr_mm_h_ > 0 ? saved_xrr_mm_h_ : mm_for_pixels_96dpi(fb_h);

  XGrabServer(cap_dpy_);
  for (int ci = 0; ci < res->ncrtc; ++ci) {
    g_last_x11_err.store(0);
    XRRSetCrtcConfig(cap_dpy_, res, res->crtcs[ci], CurrentTime, 0, 0, None, RR_Rotate_0, nullptr, 0);
  }
  XSync(cap_dpy_, False);

  g_last_x11_err.store(0);
  XRRSetScreenSize(cap_dpy_, root_, fb_w, fb_h, mm_w, mm_h);
  XSync(cap_dpy_, False);

  RROutput primary_out = None;
  for (const auto& s : saved_xrr_outputs_) {
    if (s.crtc == None || s.mode == None) continue;
    RROutput oarr[1] = {s.output};
    g_last_x11_err.store(0);
    XRRSetCrtcConfig(cap_dpy_, res, s.crtc, CurrentTime, s.x, s.y, s.mode, s.rotation, oarr, 1);
    XSync(cap_dpy_, False);
    if (s.primary) primary_out = s.output;
  }
  if (primary_out == None && !saved_xrr_outputs_.empty()) {
    primary_out = saved_xrr_outputs_[0].output;
  }
  if (primary_out != None) {
    XRRSetOutputPrimary(cap_dpy_, root_, primary_out);
  }
  XUngrabServer(cap_dpy_);
  XSync(cap_dpy_, False);
  XRRFreeScreenResources(res);
  return true;
}

bool X11Backend::apply_vdd_layout(
    uint32_t vw,
    uint32_t vh,
    int target_hz,
    int target_ui_scale,
    bool want_blackout,
    bool want_curtain,
    int& out_vx,
    int& out_vy,
    uint32_t& out_vw,
    uint32_t& out_vh,
    int& out_applied_ui_scale,
    std::vector<ldq::linux_privacy::PhysicalMonitorSpec>& out_phys_specs) {
  out_phys_specs.clear();
  out_vx = 0;
  out_vy = 0;
  out_vw = vw;
  out_vh = vh;
  out_applied_ui_scale = 1;
  if (!cap_dpy_ || vdd_xrandr_output_ == None) return false;

  const int want_hz = std::clamp(target_hz, 30, 120);
  RRMode vmode = ensure_vdd_mode_on_output(vdd_xrandr_output_, vw, vh, want_hz);
  if (vmode == None) {
    std::fprintf(stderr, "[x11-vdd] failed to create/attach %ux%u@%dHz mode on %s\n",
                 vw, vh, want_hz, vdd_xrandr_name_.c_str());
    std::fflush(stderr);
    return false;
  }

  bool applied = false;
  if (mutter_disp_.is_available()) {
    X11MutterState cur;
    std::string vmode_id;
    const X11MutterMode* vmode_ptr = nullptr;
    for (int attempt = 0; attempt < 20; ++attempt) {
      if (attempt > 0) {
        std::this_thread::sleep_for(std::chrono::milliseconds(60));
      }
      if (!mutter_disp_.get_current_state(cur)) continue;
      for (const auto& m : cur.monitors) {
        if (m.connector == vdd_xrandr_name_) {
          if (X11MutterDisplayClient::find_mode_for_size(
                  m, vw, vh, vmode_id, &vmode_ptr, static_cast<double>(want_hz))) {
            break;
          }
        }
      }
      if (!vmode_id.empty()) break;
    }

    if (!vmode_id.empty() && vmode_ptr) {
      int eff_ui_scale = std::clamp(target_ui_scale, 1, 3);
      while (eff_ui_scale > 1 &&
             !X11MutterDisplayClient::mode_supports_scale(*vmode_ptr, static_cast<double>(eff_ui_scale))) {
        --eff_ui_scale;
      }

      auto find_mon = [](const X11MutterState& s, const std::string& conn) -> const X11MutterMonitor* {
        for (const auto& m : s.monitors) {
          if (m.connector == conn) return &m;
        }
        return nullptr;
      };

      auto find_phys_mode = [&](const X11MutterState& st, const std::string& conn, bool lower_refresh_for_curtain) -> const X11MutterMode* {
        const X11MutterMonitor* cur_m = find_mon(st, conn);
        if (!cur_m || cur_m->modes.empty()) return nullptr;
        const X11MutterMode* orig_mode = nullptr;
        if (const X11MutterMonitor* sav_m = find_mon(saved_mutter_state_, conn)) {
          const std::string want_id = X11MutterDisplayClient::current_or_preferred_mode_id(*sav_m);
          for (const auto& cm : cur_m->modes) {
            if (cm.id == want_id) {
              orig_mode = &cm;
              break;
            }
          }
        }
        if (!orig_mode) {
          const std::string fallback_id = X11MutterDisplayClient::current_or_preferred_mode_id(*cur_m);
          for (const auto& cm : cur_m->modes) {
            if (cm.id == fallback_id) {
              orig_mode = &cm;
              break;
            }
          }
        }
        if (!orig_mode) orig_mode = &cur_m->modes[0];

        // During privacy screensaver curtain mode, high-refresh physical monitors (e.g. 144Hz)
        // only show a static curtain image. Temporarily drop to a same-resolution ~60Hz mode
        // (restored automatically on disconnect or privacy exit) to cut scanout & compositor load.
        if (lower_refresh_for_curtain && orig_mode->refresh > 62.5) {
          const X11MutterMode* best_60 = nullptr;
          double best_60_diff = 1e9;
          const X11MutterMode* best_lower = nullptr;
          double best_lower_hz = orig_mode->refresh;
          for (const auto& cm : cur_m->modes) {
            if (cm.width != orig_mode->width || cm.height != orig_mode->height) continue;
            if (!X11MutterDisplayClient::mode_supports_scale(cm, static_cast<double>(eff_ui_scale))) continue;
            if (cm.refresh >= 48.0 && cm.refresh <= 62.5) {
              const double diff = std::fabs(cm.refresh - 60.0);
              if (!best_60 || diff < best_60_diff) {
                best_60 = &cm;
                best_60_diff = diff;
              }
            } else if (cm.refresh >= 48.0 && cm.refresh < best_lower_hz) {
              best_lower = &cm;
              best_lower_hz = cm.refresh;
            }
          }
          if (best_60) return best_60;
          if (best_lower) return best_lower;
        }
        return orig_mode;
      };

      if (eff_ui_scale > 1 && !want_blackout && cur.global_scale_required &&
          !saved_mutter_state_.logical_monitors.empty()) {
        while (eff_ui_scale > 1) {
          bool all_phys_ok = true;
          for (const auto& slm : saved_mutter_state_.logical_monitors) {
            for (const auto& conn : slm.connectors) {
              if (ldq::linux_privacy::is_virtual_monitor_fields(conn, "", "")) continue;
              const X11MutterMode* pm = find_phys_mode(cur, conn, false);
              if (pm && !X11MutterDisplayClient::mode_supports_scale(*pm, static_cast<double>(eff_ui_scale))) {
                all_phys_ok = false;
                break;
              }
            }
            if (!all_phys_ok) break;
          }
          if (all_phys_ok) break;
          --eff_ui_scale;
        }
      }

      // If the caller specifically asked for supersampled HiDPI (target_ui_scale > 1)
      // and Mutter cannot apply that exact integer scale to this oversized mode, bail out
      // so the caller can re-plan with a matching resolution instead of applying 1x to a huge canvas.
      if (target_ui_scale > 1 && eff_ui_scale != target_ui_scale) {
        std::fprintf(stderr,
                     "[x11-vdd] Mutter mode %ux%u / active outputs cannot apply scale=%d (max=%d); re-planning\n",
                     vw, vh, target_ui_scale, eff_ui_scale);
        std::fflush(stderr);
        out_applied_ui_scale = eff_ui_scale;
        return false;
      }

      auto build_layout = [&](const X11MutterState& st,
                              bool optimize_curtain,
                              std::vector<ldq::linux_privacy::PhysicalMonitorSpec>& specs) {
        specs.clear();
        std::vector<X11MutterApplyLogical> layout;
        const bool is_logical_layout = (st.layout_mode == 1);
        const int v_coord_w = is_logical_layout
                                  ? static_cast<int>(vw / static_cast<uint32_t>(std::max(1, eff_ui_scale)))
                                  : static_cast<int>(vw);
        const int v_coord_h = is_logical_layout
                                  ? static_cast<int>(vh / static_cast<uint32_t>(std::max(1, eff_ui_scale)))
                                  : static_cast<int>(vh);

        X11MutterApplyLogical v_entry;
        v_entry.x = 0;
        v_entry.y = 0;
        v_entry.scale = static_cast<double>(eff_ui_scale);
        v_entry.transform = 0;
        v_entry.primary = true;
        v_entry.connector_modes.emplace_back(vdd_xrandr_name_, vmode_id);
        layout.push_back(std::move(v_entry));

        if (!want_blackout && !saved_mutter_state_.logical_monitors.empty()) {
          int min_x = 0, min_y = 0;
          bool have_min = false;
          for (const auto& slm : saved_mutter_state_.logical_monitors) {
            bool has_phys = false;
            for (const auto& c : slm.connectors) {
              if (!ldq::linux_privacy::is_virtual_monitor_fields(c, "", "")) {
                has_phys = true;
                break;
              }
            }
            if (!has_phys) continue;
            if (!have_min) {
              min_x = slm.x;
              min_y = slm.y;
              have_min = true;
            } else {
              min_x = std::min(min_x, slm.x);
              min_y = std::min(min_y, slm.y);
            }
          }

          struct PhysEntry {
            X11MutterApplyLogical logical;
            std::vector<ldq::linux_privacy::PhysicalMonitorSpec> entry_specs;
            int coord_w = 0;
            int coord_h = 0;
          };
          std::vector<PhysEntry> phys_entries;

          for (const auto& slm : saved_mutter_state_.logical_monitors) {
            PhysEntry item;
            item.logical.x = v_coord_w + (slm.x - min_x);
            item.logical.y = slm.y - min_y;
            item.logical.scale = st.global_scale_required
                                     ? static_cast<double>(eff_ui_scale)
                                     : (slm.scale > 0.0 ? slm.scale : 1.0);
            item.logical.transform = slm.transform;
            item.logical.primary = false;

            for (const auto& conn : slm.connectors) {
              if (ldq::linux_privacy::is_virtual_monitor_fields(conn, "", "")) continue;
              const X11MutterMonitor* cur_m = find_mon(st, conn);
              const X11MutterMode* pm = find_phys_mode(st, conn, optimize_curtain);
              if (!cur_m || !pm || pm->id.empty()) continue;

              item.logical.connector_modes.emplace_back(conn, pm->id);
              const bool swap_axes = (item.logical.transform & 1U) == 1U;
              const uint32_t rot_w = swap_axes ? pm->height : pm->width;
              const uint32_t rot_h = swap_axes ? pm->width : pm->height;
              const int cw = is_logical_layout
                                 ? static_cast<int>(std::llround(static_cast<double>(rot_w) / std::max(1.0, item.logical.scale)))
                                 : static_cast<int>(rot_w);
              const int ch = is_logical_layout
                                 ? static_cast<int>(std::llround(static_cast<double>(rot_h) / std::max(1.0, item.logical.scale)))
                                 : static_cast<int>(rot_h);
              item.coord_w = std::max(item.coord_w, cw);
              item.coord_h = std::max(item.coord_h, ch);

              ldq::linux_privacy::PhysicalMonitorSpec sp;
              sp.connector = conn;
              sp.vendor = cur_m->vendor;
              sp.product = cur_m->product;
              sp.phys_w = rot_w;
              sp.phys_h = rot_h;
              sp.scale_percent = std::clamp<int>(static_cast<int>(std::llround(item.logical.scale * 100.0)), 100, 300);
              item.entry_specs.push_back(std::move(sp));
            }
            if (!item.logical.connector_modes.empty()) {
              phys_entries.push_back(std::move(item));
            }
          }

          if (optimize_curtain && !phys_entries.empty()) {
            std::vector<std::pair<int, int>> sizes;
            sizes.reserve(phys_entries.size());
            for (const auto& pe : phys_entries) {
              sizes.emplace_back(pe.coord_w, pe.coord_h);
            }
            std::vector<std::pair<int, int>> packed;
            if (pack_curtain_rects_compact(v_coord_w, v_coord_h, sizes, packed) &&
                packed.size() == phys_entries.size()) {
              for (size_t i = 0; i < phys_entries.size(); ++i) {
                phys_entries[i].logical.x = packed[i].first;
                phys_entries[i].logical.y = packed[i].second;
              }
            }
          }

          for (auto& pe : phys_entries) {
            for (auto& sp : pe.entry_specs) {
              // GDK X11 monitor geometry reports logical coordinates (physical / scale).
              sp.x = is_logical_layout
                         ? pe.logical.x
                         : static_cast<int>(std::llround(static_cast<double>(pe.logical.x) / std::max(1.0, pe.logical.scale)));
              sp.y = is_logical_layout
                         ? pe.logical.y
                         : static_cast<int>(std::llround(static_cast<double>(pe.logical.y) / std::max(1.0, pe.logical.scale)));
              specs.push_back(std::move(sp));
            }
            layout.push_back(std::move(pe.logical));
          }
        }
        return layout;
      };

      for (int round = 0; round < 3; ++round) {
        if (round > 0 && !mutter_disp_.get_current_state(cur)) break;
        // On the final retry, fall back to plain unoptimized layout in case Mutter rejected compact packing or 60Hz.
        const bool opt_curtain = want_curtain && (round < 2);
        auto layout = build_layout(cur, opt_curtain, out_phys_specs);
        if (mutter_disp_.apply_monitors_config(cur.serial, layout)) {
          applied = true;
          vdd_used_mutter_ = true;
          out_applied_ui_scale = eff_ui_scale;
          break;
        }
        std::this_thread::sleep_for(std::chrono::milliseconds(100));
      }
    }
  }

  if (!applied && target_ui_scale <= 1) {
    applied = apply_vdd_layout_xrandr(vw, vh, vmode, want_blackout, want_curtain, out_phys_specs);
    if (applied) {
      vdd_used_mutter_ = false;
      out_applied_ui_scale = 1;
    }
  }

  if (!applied) return false;

  bool confirmed = false;
  for (int i = 0; i < 12; ++i) {
    if (i > 0) std::this_thread::sleep_for(std::chrono::milliseconds(50));
    drain_damage_events();
    auto live = enumerate_live_xrandr_displays();
    const std::string want_id = "x11-" + vdd_xrandr_name_;
    for (const auto& d : live) {
      if (d.id == want_id && d.width == vw && d.height == vh) {
        out_vx = d.x;
        out_vy = d.y;
        out_vw = d.width;
        out_vh = d.height;
        confirmed = true;
        break;
      }
    }
    if (confirmed) break;
  }
  return confirmed;
}

bool X11Backend::activate_or_update_virtual_display(
    uint32_t req_w,
    uint32_t req_h,
    uint32_t fps,
    int target_scale_percent) {
  if (!cap_dpy_ || !use_xrandr_ || vdd_ctl_fd_ < 0 || is_greeter_session()) return false;

  uint32_t clean_req_w = (req_w > 0) ? (std::clamp<uint32_t>(req_w, 640, 4096) & ~1U) : 1920U;
  uint32_t clean_req_h = (req_h > 0) ? (std::clamp<uint32_t>(req_h, 480, 4096) & ~1U) : 1080U;
  int min_w = 0, min_h = 0, max_w = 0, max_h = 0;
  uint32_t xrr_max_w = 7680U;
  uint32_t xrr_max_h = 4320U;
  if (XRRGetScreenSizeRange(cap_dpy_, root_, &min_w, &min_h, &max_w, &max_h)) {
    if (max_w > 0) xrr_max_w = std::min<uint32_t>(xrr_max_w, static_cast<uint32_t>(max_w));
    if (max_h > 0) xrr_max_h = std::min<uint32_t>(xrr_max_h, static_cast<uint32_t>(max_h));
    if (max_w > 0 && static_cast<int>(clean_req_w) > max_w) clean_req_w = static_cast<uint32_t>(max_w) & ~1U;
    if (max_h > 0 && static_cast<int>(clean_req_h) > max_h) clean_req_h = static_cast<uint32_t>(max_h) & ~1U;
    if (min_w > 0 && static_cast<int>(clean_req_w) < min_w) clean_req_w = static_cast<uint32_t>(min_w);
    if (min_h > 0 && static_cast<int>(clean_req_h) < min_h) clean_req_h = static_cast<uint32_t>(min_h);
  }
  const uint32_t eff_fps = (fps > 0) ? std::clamp<uint32_t>(fps, 15, 120) : 60U;

  snapshot_physical_topology_once();

  int native_ui_scale = 1;
  if (mutter_disp_.is_available() && !saved_mutter_state_.logical_monitors.empty()) {
    double base_sc = 1.0;
    bool found_primary = false;
    for (const auto& lm : saved_mutter_state_.logical_monitors) {
      if (lm.scale > 0.0 && (lm.primary || !found_primary)) {
        base_sc = lm.scale;
        if (lm.primary) found_primary = true;
      }
    }
    native_ui_scale = std::clamp(static_cast<int>(std::llround(base_sc)), 1, 3);
  }
  const int clean_scale_pct =
      (target_scale_percent > 0) ? std::clamp(target_scale_percent, 100, 300) : (native_ui_scale * 100);

  const std::string conf_path = ldq::linux_privacy::default_privacy_conf_path();
  const std::string json_path = ldq::linux_privacy::sibling_settings_json_path(conf_path);
  privacy_conf_stamp_ = ldq::linux_privacy::stat_privacy_file(conf_path);
  privacy_json_stamp_ = ldq::linux_privacy::stat_privacy_file(json_path);
  const auto pcfg = ldq::linux_privacy::load_privacy_active_config(conf_path);
  privacy_last_screensaver_ = pcfg.screensaver_mode;

  const bool has_phys = !saved_physical_displays_.empty();
  const bool want_curtain = privacy_screen_enabled_ && pcfg.screensaver_mode && has_phys;
  const bool want_blackout = privacy_screen_enabled_ && !want_curtain && has_phys;
  const int target_mode_hz = std::clamp<int>(static_cast<int>(eff_fps), 30, 120);

  if (vdd_acquired_ && vdd_req_w_ == clean_req_w && vdd_req_h_ == clean_req_h &&
      vdd_req_scale_pct_ == clean_scale_pct &&
      vdd_req_fractional_scale_ == prefer_fractional_scale_ &&
      vdd_req_mode_hz_ == target_mode_hz &&
      vdd_blackout_active_ == want_blackout && vdd_curtain_active_ == want_curtain) {
    vdd_active_fps_ = eff_fps;
    active_disp_.refresh_hz = vdd_applied_mode_hz_;
    return true;
  }

  const bool initial_activation = !vdd_acquired_;
  if (!vdd_acquired_) {
    auto prev_connected = snapshot_connected_outputs();
    char cmd_buf[96]{};
    std::snprintf(cmd_buf, sizeof(cmd_buf), "ACQUIRE %u %u %u", clean_req_w, clean_req_h, eff_fps);
    std::string reply;
    if (!send_vdd_ctl_cmd(cmd_buf, reply) || reply.rfind("OK ", 0) != 0) {
      std::fprintf(stderr, "[x11-vdd] ACQUIRE failed: %s\n", reply.empty() ? "(no reply)" : reply.c_str());
      std::fflush(stderr);
      return false;
    }
    std::string kind, drm_conn;
    std::istringstream iss(reply.substr(3));
    std::string tok;
    while (iss >> tok) {
      if (tok.rfind("kind=", 0) == 0) kind = tok.substr(5);
      else if (tok.rfind("drm_conn=", 0) == 0) drm_conn = tok.substr(9);
    }
    std::string xrandr_name;
    RROutput vout = find_virtual_xrandr_output(kind, drm_conn, prev_connected, xrandr_name);
    if (vout == None || xrandr_name.empty()) {
      std::fprintf(stderr, "[x11-vdd] virtual output (kind=%s drm=%s) did not appear in XRandR; releasing\n",
                   kind.c_str(), drm_conn.c_str());
      std::fflush(stderr);
      std::string dummy;
      (void)send_vdd_ctl_cmd("RELEASE", dummy);
      return false;
    }
    vdd_acquired_ = true;
    vdd_kind_ = kind;
    vdd_drm_conn_ = drm_conn;
    vdd_xrandr_name_ = xrandr_name;
    vdd_xrandr_output_ = vout;
    std::printf("[x11-vdd] virtual output online: %s (kind=%s drm=%s)\n",
                vdd_xrandr_name_.c_str(), vdd_kind_.c_str(), vdd_drm_conn_.c_str());
    std::fflush(stdout);
  }

  restore_dpms_if_needed();

  // Universal X11 1:1 logical-resolution scaling:
  // Keep the host's native X11 global UI scale untouched (almost always 1x) instead of
  // forcing global 2x/3x supersampling or mutating Xft.dpi / gsettings. This avoids:
  //   1) Cross-toolkit scale splits (already-running Qt/WeChat/Electron/Wine apps shrinking
  //      to 0.75x or mismatching font vs widget sizes on live 1x->2x transitions),
  //   2) Blowing up the X11 root framebuffer, VKMS PRIME SinkOutput DMA bandwidth, and
  //      XShmGetImage readback by 1.78x~2.56x, plus heavy CPU bilinear downscaling,
  //   3) GNOME-only dependencies (works identically on GNOME, KDE X11, XFCE, MATE, Cinnamon).
  auto calc_logical_dims = [&](int ui_scale, uint32_t& out_w, uint32_t& out_h) {
    const double factor = static_cast<double>(ui_scale * 100) / static_cast<double>(clean_scale_pct);
    const uint32_t min_vw = (min_w > 0) ? std::max<uint32_t>(640U, static_cast<uint32_t>(min_w)) : 640U;
    const uint32_t min_vh = (min_h > 0) ? std::max<uint32_t>(480U, static_cast<uint32_t>(min_h)) : 480U;
    const uint32_t max_vw = std::min<uint32_t>(4096U, xrr_max_w);
    const uint32_t max_vh = std::min<uint32_t>(4096U, xrr_max_h);
    const uint32_t raw_w = static_cast<uint32_t>(std::llround(static_cast<double>(clean_req_w) * factor / 2.0)) * 2U;
    const uint32_t raw_h = static_cast<uint32_t>(std::llround(static_cast<double>(clean_req_h) * factor / 2.0)) * 2U;
    out_w = std::clamp<uint32_t>(raw_w, min_vw, max_vw) & ~1U;
    out_h = std::clamp<uint32_t>(raw_h, min_vh, max_vh) & ~1U;
  };

  int desired_ui_scale = native_ui_scale;
  uint32_t vw = clean_req_w;
  uint32_t vh = clean_req_h;
  if (prefer_fractional_scale_) {
    // Fractional / HiDPI mode (user-selected): keep target stream resolution sharp using
    // Mutter integer HiDPI supersampling (200% = native 1:1 2x; 125%/150%/175% = 2x/3x
    // supersampled then SSE2-downscaled to clean_req_w x clean_req_h). Falls back to
    // 1:1 + Xft.dpi/text-scaling on non-Mutter desktops.
    desired_ui_scale = 1;
    if (mutter_disp_.is_available() && clean_scale_pct > 100) {
      int max_ui_scale = 3;
      X11MutterState cur_st;
      if (mutter_disp_.get_current_state(cur_st) && !want_blackout && cur_st.global_scale_required &&
          !saved_mutter_state_.logical_monitors.empty()) {
        auto find_mon = [](const X11MutterState& s, const std::string& conn) -> const X11MutterMonitor* {
          for (const auto& m : s.monitors) {
            if (m.connector == conn) return &m;
          }
          return nullptr;
        };
        while (max_ui_scale > 1) {
          bool ok_all = true;
          for (const auto& slm : saved_mutter_state_.logical_monitors) {
            for (const auto& conn : slm.connectors) {
              if (ldq::linux_privacy::is_virtual_monitor_fields(conn, "", "")) continue;
              const X11MutterMonitor* cur_m = find_mon(cur_st, conn);
              if (!cur_m || cur_m->modes.empty()) continue;
              const X11MutterMode* pm = nullptr;
              if (const X11MutterMonitor* sav_m = find_mon(saved_mutter_state_, conn)) {
                const std::string want_id = X11MutterDisplayClient::current_or_preferred_mode_id(*sav_m);
                for (const auto& cm : cur_m->modes) {
                  if (cm.id == want_id) {
                    pm = &cm;
                    break;
                  }
                }
              }
              if (!pm) {
                const std::string fb_id = X11MutterDisplayClient::current_or_preferred_mode_id(*cur_m);
                for (const auto& cm : cur_m->modes) {
                  if (cm.id == fb_id) {
                    pm = &cm;
                    break;
                  }
                }
              }
              if (pm && !X11MutterDisplayClient::mode_supports_scale(*pm, static_cast<double>(max_ui_scale))) {
                ok_all = false;
                break;
              }
            }
            if (!ok_all) break;
          }
          if (ok_all) break;
          --max_ui_scale;
        }
      }

      int cand_ui = std::min(max_ui_scale, (clean_scale_pct + 99) / 100);
      while (cand_ui > 1) {
        const uint32_t align = 2U * static_cast<uint32_t>(cand_ui);
        const double raw_w = static_cast<double>(clean_req_w) * static_cast<double>(cand_ui) * 100.0 /
                             static_cast<double>(clean_scale_pct);
        const double raw_h = static_cast<double>(clean_req_h) * static_cast<double>(cand_ui) * 100.0 /
                             static_cast<double>(clean_scale_pct);
        const uint32_t cw = static_cast<uint32_t>(std::llround(raw_w / static_cast<double>(align))) * align;
        const uint32_t ch = static_cast<uint32_t>(std::llround(raw_h / static_cast<double>(align))) * align;
        const uint32_t lw = cw / static_cast<uint32_t>(cand_ui);
        const uint32_t lh = ch / static_cast<uint32_t>(cand_ui);
        if (cw <= xrr_max_w && ch <= xrr_max_h && lw >= 800 && lh >= 480) {
          desired_ui_scale = cand_ui;
          vw = cw;
          vh = ch;
          break;
        }
        --cand_ui;
      }
    }
  } else if (clean_scale_pct != desired_ui_scale * 100) {
    const double factor = static_cast<double>(desired_ui_scale * 100) / static_cast<double>(clean_scale_pct);
    const double raw_w = static_cast<double>(clean_req_w) * factor;
    const double raw_h = static_cast<double>(clean_req_h) * factor;
    // If a HiDPI host (native_ui_scale > 1) receives a lower requested scale that would require
    // an oversized virtual canvas (> 4096x2560), fall back to 1x logical resolution instead.
    if (desired_ui_scale > 1 &&
        (raw_w > static_cast<double>(std::min<uint32_t>(4096U, xrr_max_w)) ||
         raw_h > static_cast<double>(std::min<uint32_t>(2560U, xrr_max_h)))) {
      desired_ui_scale = 1;
    }
    calc_logical_dims(desired_ui_scale, vw, vh);
  }

  // Restore any legacy Xft.dpi / text-scaling-factor override BEFORE applying Mutter HiDPI,
  // 100% scale, or proportional logical-resolution mode so gsd-xsettings cleanly controls DPI.
  if (has_saved_scale() && (!prefer_fractional_scale_ || desired_ui_scale > 1 || clean_scale_pct <= 100)) {
    restore_original_scale();
  }

  int vx = 0, vy = 0;
  uint32_t actual_vw = vw, actual_vh = vh;
  int applied_ui_scale = 1;
  int applied_mode_hz = target_mode_hz;
  std::vector<ldq::linux_privacy::PhysicalMonitorSpec> phys_specs;
  if (!want_curtain && !want_blackout && vdd_curtain_active_) {
    privacy_curtain_.hide();
    vdd_curtain_active_ = false;
  }

  auto try_apply_with_hz_fallback = [&](uint32_t try_w, uint32_t try_h, int try_ui_scale) -> bool {
    applied_mode_hz = target_mode_hz;
    if (apply_vdd_layout(
            try_w, try_h, target_mode_hz, try_ui_scale, want_blackout, want_curtain,
            vx, vy, actual_vw, actual_vh, applied_ui_scale, phys_specs)) {
      return true;
    }
    if (target_mode_hz != 60) {
      applied_mode_hz = 60;
      if (apply_vdd_layout(
              try_w, try_h, 60, try_ui_scale, want_blackout, want_curtain,
              vx, vy, actual_vw, actual_vh, applied_ui_scale, phys_specs)) {
        return true;
      }
    }
    return false;
  };

  bool layout_ok = try_apply_with_hz_fallback(vw, vh, desired_ui_scale);
  if (!layout_ok && desired_ui_scale > 1) {
    desired_ui_scale = 1;
    if (prefer_fractional_scale_) {
      vw = clean_req_w;
      vh = clean_req_h;
    } else {
      calc_logical_dims(1, vw, vh);
    }
    layout_ok = try_apply_with_hz_fallback(vw, vh, 1);
  }
  if (!layout_ok) {
    std::fprintf(stderr, "[x11-vdd] failed to apply virtual display layout %ux%u@%dHz on %s\n",
                 vw, vh, target_mode_hz, vdd_xrandr_name_.c_str());
    std::fflush(stderr);
    if (initial_activation) {
      teardown_virtual_display();
    }
    return false;
  }

  if (want_curtain && !phys_specs.empty()) {
    const uint64_t tok = privacy_curtain_.next_ready_token();
    if (privacy_curtain_.show("screensaver", vdd_xrandr_name_, phys_specs, conf_path, tok)) {
      (void)privacy_curtain_.wait_ready(tok, 1200);
      vdd_curtain_active_ = true;
    }
  } else {
    privacy_curtain_.hide();
    vdd_curtain_active_ = false;
  }

  vdd_active_w_ = actual_vw;
  vdd_active_h_ = actual_vh;
  vdd_req_w_ = clean_req_w;
  vdd_req_h_ = clean_req_h;
  vdd_req_scale_pct_ = clean_scale_pct;
  vdd_req_fractional_scale_ = prefer_fractional_scale_;
  vdd_mutter_ui_scale_ = applied_ui_scale;
  vdd_active_fps_ = eff_fps;
  vdd_req_mode_hz_ = target_mode_hz;
  vdd_applied_mode_hz_ = applied_mode_hz;
  vdd_blackout_active_ = want_blackout;

  if (!prefer_fractional_scale_) {
    vdd_effective_scale_pct_ = clean_scale_pct;
  } else if (applied_ui_scale > 1) {
    vdd_effective_scale_pct_ = clean_scale_pct;
  } else if (clean_scale_pct > 100) {
    (void)try_set_display_scale(clean_scale_pct);
    vdd_effective_scale_pct_ = (applied_scale_percent_ > 0) ? applied_scale_percent_ : 100;
  } else {
    if (has_saved_scale()) {
      restore_original_scale();
    }
    vdd_effective_scale_pct_ = 100;
  }

  active_disp_ = DisplayDescriptor{};
  active_disp_.id = "vdd";
  active_disp_.name = "虚拟显示器 (" + vdd_xrandr_name_ + ")";
  active_disp_.is_primary = true;
  active_disp_.x = vx;
  active_disp_.y = vy;
  active_disp_.width = actual_vw;
  active_disp_.height = actual_vh;
  active_disp_.native_width = clean_req_w;
  active_disp_.native_height = clean_req_h;
  active_disp_.refresh_hz = applied_mode_hz;
  active_disp_.scale_percent = vdd_effective_scale_pct_;
  active_disp_.native_scale_percent = 100;
  active_disp_.modes = {
      {clean_req_w, clean_req_h, static_cast<int>(eff_fps)},
      {3840, 2160, 60},
      {2560, 1600, 60},
      {2560, 1440, 60},
      {1920, 1200, 60},
      {1920, 1080, 60},
      {1600, 900, 60},
      {1280, 800, 60},
      {1280, 720, 60},
  };

  if (!init_capture_resources()) {
    if (initial_activation) {
      teardown_virtual_display();
    }
    return false;
  }
  reset_cursor_tracking();

  if (initial_activation && inp_dpy_) {
    Window rr = 0, rc = 0;
    int rx = 0, ry = 0, wx = 0, wy = 0;
    unsigned int mask = 0;
    bool outside = true;
    if (XQueryPointer(cap_dpy_, root_, &rr, &rc, &rx, &ry, &wx, &wy, &mask)) {
      outside = rx < vx || ry < vy ||
                rx >= vx + static_cast<int>(actual_vw) ||
                ry >= vy + static_cast<int>(actual_vh);
    }
    if (outside) {
      std::lock_guard<std::mutex> lk(inp_mu_);
      XWarpPointer(inp_dpy_, None, root_, 0, 0, 0, 0,
                   vx + static_cast<int>(actual_vw / 2),
                   vy + static_cast<int>(actual_vh / 2));
      XFlush(inp_dpy_);
    }
  }

  std::printf("[x11-vdd] active %s cap=%ux%u+%d+%d@%dHz req=%ux%u@%uHz scale=%d%% mode=%s (mutter_ui=%dx) privacy=%d (blackout=%d curtain=%d mutter=%d)\n",
              vdd_xrandr_name_.c_str(), actual_vw, actual_vh, vx, vy, applied_mode_hz,
              clean_req_w, clean_req_h, eff_fps, vdd_effective_scale_pct_,
              prefer_fractional_scale_ ? "fractional" : "proportional",
              vdd_mutter_ui_scale_, privacy_screen_enabled_ ? 1 : 0, want_blackout ? 1 : 0,
              vdd_curtain_active_ ? 1 : 0, vdd_used_mutter_ ? 1 : 0);
  std::fflush(stdout);
  sync_server_cursor_visibility();
  if (privacy_screen_enabled_) {
    evacuate_cooldowns_.clear();
    evacuate_windows_from_physical_monitors(true);
  }
  return true;
}

void X11Backend::refresh_vdd_privacy_mode(bool force) {
  if (!vdd_acquired_ || !privacy_screen_enabled_) return;
  const std::string conf_path = ldq::linux_privacy::default_privacy_conf_path();
  const std::string json_path = ldq::linux_privacy::sibling_settings_json_path(conf_path);
  const auto st = ldq::linux_privacy::stat_privacy_file(conf_path);
  const auto jst = ldq::linux_privacy::stat_privacy_file(json_path);
  if (!force && st == privacy_conf_stamp_ && jst == privacy_json_stamp_) {
    return;
  }
  const uint32_t prev_w = active_disp_.width;
  const uint32_t prev_h = active_disp_.height;
  const int prev_ui = vdd_mutter_ui_scale_;
  const uint32_t rw = vdd_req_w_ > 0 ? vdd_req_w_ : vdd_active_w_;
  const uint32_t rh = vdd_req_h_ > 0 ? vdd_req_h_ : vdd_active_h_;
  const int rscale = vdd_req_scale_pct_ > 0 ? vdd_req_scale_pct_ : applied_scale_percent_;
  if (activate_or_update_virtual_display(rw, rh, vdd_active_fps_, rscale)) {
    if (active_disp_.width != prev_w || active_disp_.height != prev_h || vdd_mutter_ui_scale_ != prev_ui) {
      vdd_pipeline_dirty_ = true;
    }
  }
}

void X11Backend::teardown_virtual_display() {
  if (!vdd_acquired_) return;

  std::printf("[x11-vdd] tearing down virtual display %s...\n", vdd_xrandr_name_.c_str());
  std::fflush(stdout);

  restore_original_scale();
  privacy_curtain_.hide();
  vdd_curtain_active_ = false;

  bool restored = false;
  if (vdd_used_mutter_ && !saved_mutter_state_.logical_monitors.empty()) {
    restored = mutter_disp_.restore_saved_state(saved_mutter_state_);
  }
  if (!restored && !saved_xrr_outputs_.empty()) {
    restored = restore_saved_xrandr_topology();
  }
  if (!restored && cap_dpy_ && use_xrandr_ && vdd_xrandr_output_ != None) {
    XRRScreenResources* res = XRRGetScreenResourcesCurrent(cap_dpy_, root_);
    if (res) {
      XRROutputInfo* oi = XRRGetOutputInfo(cap_dpy_, res, vdd_xrandr_output_);
      if (oi && oi->crtc != None) {
        XRRSetCrtcConfig(cap_dpy_, res, oi->crtc, CurrentTime, 0, 0, None, RR_Rotate_0, nullptr, 0);
        XSync(cap_dpy_, False);
      }
      if (oi) XRRFreeOutputInfo(oi);
      XRRFreeScreenResources(res);
    }
  }

  std::this_thread::sleep_for(std::chrono::milliseconds(120));
  destroy_created_modes();

  std::string reply;
  (void)send_vdd_ctl_cmd("RELEASE", reply);
  (void)X11MutterDisplayClient::remove_backup_file(X11MutterDisplayClient::default_backup_path());

  if (cap_dpy_ && use_xrandr_) {
    if (XRRScreenResources* res = XRRGetScreenResources(cap_dpy_, root_)) {
      XRRFreeScreenResources(res);
    }
    XSync(cap_dpy_, False);
  }

  vdd_acquired_ = false;
  vdd_kind_.clear();
  vdd_drm_conn_.clear();
  vdd_xrandr_name_.clear();
  vdd_xrandr_output_ = None;
  vdd_active_w_ = 0;
  vdd_active_h_ = 0;
  vdd_req_w_ = 0;
  vdd_req_h_ = 0;
  vdd_req_scale_pct_ = 0;
  vdd_req_fractional_scale_ = false;
  vdd_mutter_ui_scale_ = 1;
  vdd_effective_scale_pct_ = 100;
  vdd_req_mode_hz_ = 60;
  vdd_applied_mode_hz_ = 60;
  vdd_blackout_active_ = false;
  vdd_used_mutter_ = false;
  vdd_pipeline_dirty_ = false;
  has_saved_vdd_topology_ = false;
  saved_mutter_state_ = X11MutterState{};
  saved_xrr_outputs_.clear();
  saved_physical_displays_.clear();
  evacuate_cooldowns_.clear();
  gnome_evacuate_unsupported_ = false;

  std::printf("[x11-vdd] virtual display released and physical layout restored (restored=%d)\n",
              restored ? 1 : 0);
  std::fflush(stdout);
  sync_server_cursor_visibility();
}

void X11Backend::set_privacy_screen(bool enabled) {
  privacy_screen_enabled_ = enabled;
  if (!enabled) {
    privacy_screensaver_warned_ = false;
    privacy_greeter_warned_ = false;
    privacy_curtain_.hide();
    vdd_curtain_active_ = false;
    restore_dpms_if_needed();
    sync_server_cursor_visibility();
    return;
  }
  sync_server_cursor_visibility();
  if (vdd_acquired_ || (vdd_ctl_fd_ >= 0 && !is_greeter_session())) {
    // configure_stream() runs right after set_privacy_screen() and applies resolution,
    // privacy layout (blackout vs screensaver curtain), and scale in one atomic step.
    return;
  }
  apply_privacy_state(true);
}

void X11Backend::tick_privacy() {
  if (!privacy_screen_enabled_) return;
  if (vdd_acquired_) {
    refresh_vdd_privacy_mode(false);
    if (vdd_curtain_active_ && !privacy_curtain_.is_running()) {
      refresh_vdd_privacy_mode(true);
    }
    evacuate_windows_from_physical_monitors(false);
    return;
  }
  apply_privacy_state(false);
}

void X11Backend::evacuate_windows_from_physical_monitors(bool force_now) {
  if (!cap_dpy_ || !vdd_acquired_ || !privacy_screen_enabled_ ||
      active_disp_.width == 0 || active_disp_.height == 0) {
    return;
  }

  if (!force_now) {
    Window rr = 0, rc = 0;
    int rx = 0, ry = 0, wx = 0, wy = 0;
    unsigned int mask = 0;
    if (XQueryPointer(cap_dpy_, root_, &rr, &rc, &rx, &ry, &wx, &wy, &mask) &&
        (mask & (Button1Mask | Button2Mask | Button3Mask)) != 0) {
      return;
    }
  }

  // Fast native path when the updated GNOME Shell privacy overlay extension is loaded:
  // Meta.Window.move_to_monitor() relocates windows atomically without unmaximizing.
  if (vdd_used_mutter_ && !gnome_evacuate_unsupported_ && !vdd_xrandr_name_.empty()) {
    uint32_t moved = 0;
    bool unsupported = false;
    if (mutter_disp_.evacuate_windows_via_gnome_overlay(vdd_xrandr_name_, moved, unsupported)) {
      if (moved > 0) {
        std::printf("[x11-vdd] evacuated %u window(s) onto %s via gnome-overlay\n",
                    moved, vdd_xrandr_name_.c_str());
        std::fflush(stdout);
      }
    } else if (unsupported) {
      gnome_evacuate_unsupported_ = true;
    }
  }

  if (!evac_atoms_.initialized) {
    evac_atoms_.net_client_list = XInternAtom(cap_dpy_, "_NET_CLIENT_LIST", False);
    evac_atoms_.net_current_desktop = XInternAtom(cap_dpy_, "_NET_CURRENT_DESKTOP", False);
    evac_atoms_.net_workarea = XInternAtom(cap_dpy_, "_NET_WORKAREA", False);
    evac_atoms_.net_wm_pid = XInternAtom(cap_dpy_, "_NET_WM_PID", False);
    evac_atoms_.net_wm_window_type = XInternAtom(cap_dpy_, "_NET_WM_WINDOW_TYPE", False);
    evac_atoms_.net_wm_state = XInternAtom(cap_dpy_, "_NET_WM_STATE", False);
    evac_atoms_.net_moveresize_window = XInternAtom(cap_dpy_, "_NET_MOVERESIZE_WINDOW", False);
    evac_atoms_.gtk_frame_extents = XInternAtom(cap_dpy_, "_GTK_FRAME_EXTENTS", False);
    evac_atoms_.net_frame_extents = XInternAtom(cap_dpy_, "_NET_FRAME_EXTENTS", False);
    evac_atoms_.type_desktop = XInternAtom(cap_dpy_, "_NET_WM_WINDOW_TYPE_DESKTOP", False);
    evac_atoms_.type_dock = XInternAtom(cap_dpy_, "_NET_WM_WINDOW_TYPE_DOCK", False);
    evac_atoms_.type_splash = XInternAtom(cap_dpy_, "_NET_WM_WINDOW_TYPE_SPLASH", False);
    evac_atoms_.type_notification = XInternAtom(cap_dpy_, "_NET_WM_WINDOW_TYPE_NOTIFICATION", False);
    evac_atoms_.type_tooltip = XInternAtom(cap_dpy_, "_NET_WM_WINDOW_TYPE_TOOLTIP", False);
    evac_atoms_.type_combo = XInternAtom(cap_dpy_, "_NET_WM_WINDOW_TYPE_COMBO", False);
    evac_atoms_.type_dnd = XInternAtom(cap_dpy_, "_NET_WM_WINDOW_TYPE_DND", False);
    evac_atoms_.type_popup_menu = XInternAtom(cap_dpy_, "_NET_WM_WINDOW_TYPE_POPUP_MENU", False);
    evac_atoms_.type_dropdown_menu = XInternAtom(cap_dpy_, "_NET_WM_WINDOW_TYPE_DROPDOWN_MENU", False);
    evac_atoms_.type_menu = XInternAtom(cap_dpy_, "_NET_WM_WINDOW_TYPE_MENU", False);
    evac_atoms_.state_hidden = XInternAtom(cap_dpy_, "_NET_WM_STATE_HIDDEN", False);
    evac_atoms_.state_skip_taskbar = XInternAtom(cap_dpy_, "_NET_WM_STATE_SKIP_TASKBAR", False);
    evac_atoms_.state_skip_pager = XInternAtom(cap_dpy_, "_NET_WM_STATE_SKIP_PAGER", False);
    evac_atoms_.state_max_horz = XInternAtom(cap_dpy_, "_NET_WM_STATE_MAXIMIZED_HORZ", False);
    evac_atoms_.state_max_vert = XInternAtom(cap_dpy_, "_NET_WM_STATE_MAXIMIZED_VERT", False);
    evac_atoms_.state_fullscreen = XInternAtom(cap_dpy_, "_NET_WM_STATE_FULLSCREEN", False);
    evac_atoms_.initialized = true;
  }

  if (evac_atoms_.net_client_list == None || evac_atoms_.net_moveresize_window == None) {
    return;
  }

  struct SuppressGuard {
    SuppressGuard() { g_suppress_x11_err_log.store(true); }
    ~SuppressGuard() { g_suppress_x11_err_log.store(false); }
  } suppress_guard;

  auto get_ulong_prop = [&](Window w, Atom prop, Atom req_type, std::vector<unsigned long>& out) -> bool {
    out.clear();
    if (prop == None) return false;
    Atom actual_type = None;
    int actual_fmt = 0;
    unsigned long nitems = 0;
    unsigned long bytes_after = 0;
    unsigned char* data = nullptr;
    g_last_x11_err.store(0);
    const int rc = XGetWindowProperty(
        cap_dpy_, w, prop, 0, 1024, False, req_type,
        &actual_type, &actual_fmt, &nitems, &bytes_after, &data);
    if (rc == Success && g_last_x11_err.load() == 0 && actual_fmt == 32 && data && nitems > 0) {
      const auto* vals = reinterpret_cast<const unsigned long*>(data);
      out.assign(vals, vals + nitems);
      XFree(data);
      return true;
    }
    if (data) XFree(data);
    return false;
  };

  auto read_extents = [&](Window w, Atom prop) -> FrameExtents {
    FrameExtents ext{};
    std::vector<unsigned long> vals;
    if (get_ulong_prop(w, prop, XA_CARDINAL, vals) && vals.size() >= 4) {
      ext.left = static_cast<int>(std::min<unsigned long>(vals[0], 1024UL));
      ext.right = static_cast<int>(std::min<unsigned long>(vals[1], 1024UL));
      ext.top = static_cast<int>(std::min<unsigned long>(vals[2], 1024UL));
      ext.bottom = static_cast<int>(std::min<unsigned long>(vals[3], 1024UL));
    }
    return ext;
  };

  auto send_wm_state = [&](Window w, long action, Atom a1, Atom a2) {
    if (evac_atoms_.net_wm_state == None || (a1 == None && a2 == None)) return;
    XEvent ev{};
    ev.xclient.type = ClientMessage;
    ev.xclient.window = w;
    ev.xclient.message_type = evac_atoms_.net_wm_state;
    ev.xclient.format = 32;
    ev.xclient.data.l[0] = action;
    ev.xclient.data.l[1] = static_cast<long>(a1);
    ev.xclient.data.l[2] = static_cast<long>(a2);
    ev.xclient.data.l[3] = 2L;  // source indication: pager / WM utility
    ev.xclient.data.l[4] = 0L;
    XSendEvent(cap_dpy_, root_, False, SubstructureRedirectMask | SubstructureNotifyMask, &ev);
  };

  std::vector<unsigned long> client_ids;
  if (!get_ulong_prop(root_, evac_atoms_.net_client_list, XA_WINDOW, client_ids) || client_ids.empty()) {
    return;
  }

  const WindowRect virtual_rect{
      active_disp_.x,
      active_disp_.y,
      static_cast<int>(active_disp_.width),
      static_cast<int>(active_disp_.height),
  };

  unsigned long cur_desk = 0;
  {
    std::vector<unsigned long> desk_vals;
    if (get_ulong_prop(root_, evac_atoms_.net_current_desktop, XA_CARDINAL, desk_vals) && !desk_vals.empty()) {
      cur_desk = desk_vals[0];
    }
  }
  WindowRect root_workarea{};
  bool has_root_workarea = false;
  {
    std::vector<unsigned long> wa_vals;
    if (get_ulong_prop(root_, evac_atoms_.net_workarea, XA_CARDINAL, wa_vals) && wa_vals.size() >= 4) {
      size_t off = static_cast<size_t>(cur_desk) * 4U;
      if (off + 4U > wa_vals.size()) off = 0;
      root_workarea.x = static_cast<int>(static_cast<long>(wa_vals[off + 0]));
      root_workarea.y = static_cast<int>(static_cast<long>(wa_vals[off + 1]));
      root_workarea.w = static_cast<int>(wa_vals[off + 2]);
      root_workarea.h = static_cast<int>(wa_vals[off + 3]);
      has_root_workarea = root_workarea.valid();
    }
  }
  const WindowRect work_area = compute_virtual_work_area(virtual_rect, root_workarea, has_root_workarea);

  const int64_t now_ms = static_cast<int64_t>(steady_now_ms());
  const pid_t curtain_pid = privacy_curtain_.pid();
  const pid_t self_pid = ::getpid();

  struct Candidate {
    Window win = None;
    std::string label;
    WindowRect raw_rect{};
    WindowRect vis_rect{};
    FrameExtents gtk_ext{};
    FrameExtents net_ext{};
    bool was_max_h = false;
    bool was_max_v = false;
    bool was_fullscreen = false;
  };
  std::vector<Candidate> candidates;
  std::set<Window> live_set;

  for (unsigned long raw_id : client_ids) {
    Window win = static_cast<Window>(raw_id);
    if (win == None || win == root_) continue;
    live_set.insert(win);

    if (!force_now) {
      auto cd_it = evacuate_cooldowns_.find(win);
      if (cd_it != evacuate_cooldowns_.end() && now_ms < cd_it->second.until_ms) {
        continue;
      }
    }

    XWindowAttributes attr{};
    g_last_x11_err.store(0);
    if (!XGetWindowAttributes(cap_dpy_, win, &attr) || g_last_x11_err.load() != 0) continue;
    if (attr.map_state != IsViewable || attr.override_redirect != False) continue;
    if (attr.width <= 1 || attr.height <= 1) continue;

    // Skip our own processes and privacy curtain windows.
    {
      std::vector<unsigned long> pid_vals;
      if (get_ulong_prop(win, evac_atoms_.net_wm_pid, XA_CARDINAL, pid_vals) && !pid_vals.empty()) {
        const pid_t wpid = static_cast<pid_t>(pid_vals[0]);
        if (wpid == self_pid || (curtain_pid > 0 && wpid == curtain_pid)) {
          continue;
        }
      }
    }

    std::string res_name;
    std::string res_class;
    {
      XClassHint ch{};
      g_last_x11_err.store(0);
      if (XGetClassHint(cap_dpy_, win, &ch) && g_last_x11_err.load() == 0) {
        if (ch.res_name) {
          res_name = ch.res_name;
          XFree(ch.res_name);
        }
        if (ch.res_class) {
          res_class = ch.res_class;
          XFree(ch.res_class);
        }
      }
    }
    if (is_privacy_curtain_wm_class(res_name, res_class)) {
      continue;
    }

    // Skip desktop/dock/panel/splash/popup/menu chrome.
    {
      std::vector<unsigned long> types;
      if (get_ulong_prop(win, evac_atoms_.net_wm_window_type, XA_ATOM, types)) {
        bool skip_type = false;
        for (unsigned long t_raw : types) {
          const Atom t = static_cast<Atom>(t_raw);
          if (t == evac_atoms_.type_desktop || t == evac_atoms_.type_dock ||
              t == evac_atoms_.type_splash || t == evac_atoms_.type_notification ||
              t == evac_atoms_.type_tooltip || t == evac_atoms_.type_combo ||
              t == evac_atoms_.type_dnd || t == evac_atoms_.type_popup_menu ||
              t == evac_atoms_.type_dropdown_menu || t == evac_atoms_.type_menu) {
            skip_type = true;
            break;
          }
        }
        if (skip_type) continue;
      }
    }

    bool is_hidden = false;
    bool skip_taskbar = false;
    bool skip_pager = false;
    bool max_h = false;
    bool max_v = false;
    bool is_fs = false;
    {
      std::vector<unsigned long> states;
      if (get_ulong_prop(win, evac_atoms_.net_wm_state, XA_ATOM, states)) {
        for (unsigned long s_raw : states) {
          const Atom s = static_cast<Atom>(s_raw);
          if (s == evac_atoms_.state_hidden) is_hidden = true;
          else if (s == evac_atoms_.state_skip_taskbar) skip_taskbar = true;
          else if (s == evac_atoms_.state_skip_pager) skip_pager = true;
          else if (s == evac_atoms_.state_max_horz) max_h = true;
          else if (s == evac_atoms_.state_max_vert) max_v = true;
          else if (s == evac_atoms_.state_fullscreen) is_fs = true;
        }
      }
    }
    if (is_hidden || (skip_taskbar && skip_pager)) {
      continue;
    }

    int abs_x = 0, abs_y = 0;
    Window child = None;
    g_last_x11_err.store(0);
    if (!XTranslateCoordinates(cap_dpy_, win, root_, 0, 0, &abs_x, &abs_y, &child) ||
        g_last_x11_err.load() != 0) {
      continue;
    }

    const FrameExtents gtk_ext = read_extents(win, evac_atoms_.gtk_frame_extents);
    const FrameExtents net_ext = read_extents(win, evac_atoms_.net_frame_extents);
    const WindowRect raw_rect{abs_x, abs_y, attr.width, attr.height};
    const WindowRect vis_rect = compute_visible_window_rect(raw_rect, gtk_ext);

    if (!window_needs_evacuation(vis_rect, virtual_rect)) {
      evacuate_cooldowns_.erase(win);
      continue;
    }

    Candidate cand;
    cand.win = win;
    cand.label = !res_class.empty() ? res_class : (!res_name.empty() ? res_name : "unknown");
    cand.raw_rect = raw_rect;
    cand.vis_rect = vis_rect;
    cand.gtk_ext = gtk_ext;
    cand.net_ext = net_ext;
    cand.was_max_h = max_h;
    cand.was_max_v = max_v;
    cand.was_fullscreen = is_fs;
    candidates.push_back(std::move(cand));
  }

  for (auto it = evacuate_cooldowns_.begin(); it != evacuate_cooldowns_.end();) {
    if (live_set.find(it->first) == live_set.end()) {
      it = evacuate_cooldowns_.erase(it);
    } else {
      ++it;
    }
  }

  if (candidates.empty()) {
    return;
  }

  // Snapshot physical monitor rects only when we actually have off-virtual windows to relocate.
  std::vector<WindowRect> phys_rects;
  for (const auto& d : enumerate_live_xrandr_displays()) {
    WindowRect r{d.x, d.y, static_cast<int>(d.width), static_cast<int>(d.height)};
    if (r.x == virtual_rect.x && r.y == virtual_rect.y &&
        r.w == virtual_rect.w && r.h == virtual_rect.h) {
      continue;
    }
    if (r.valid()) phys_rects.push_back(r);
  }

  // Phase 1: Temporarily remove maximized/fullscreen state so EWMH WMs (especially Mutter)
  // allow moving the window to another monitor instead of snapping it back to its old output.
  bool any_constrained = false;
  for (const auto& c : candidates) {
    if (c.was_fullscreen) {
      send_wm_state(c.win, 0L, evac_atoms_.state_fullscreen, None);
      any_constrained = true;
    }
    if (c.was_max_h || c.was_max_v) {
      Atom a1 = c.was_max_h ? evac_atoms_.state_max_horz : evac_atoms_.state_max_vert;
      Atom a2 = (c.was_max_h && c.was_max_v) ? evac_atoms_.state_max_vert : None;
      send_wm_state(c.win, 0L, a1, a2);
      any_constrained = true;
    }
  }
  if (any_constrained) {
    XSync(cap_dpy_, False);
    const auto wait_deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(150);
    while (std::chrono::steady_clock::now() < wait_deadline) {
      std::this_thread::sleep_for(std::chrono::milliseconds(15));
      bool all_unconstrained = true;
      for (const auto& c : candidates) {
        if (!c.was_max_h && !c.was_max_v && !c.was_fullscreen) continue;
        std::vector<unsigned long> states;
        if (get_ulong_prop(c.win, evac_atoms_.net_wm_state, XA_ATOM, states)) {
          for (unsigned long s_raw : states) {
            const Atom s = static_cast<Atom>(s_raw);
            if ((c.was_max_h && s == evac_atoms_.state_max_horz) ||
                (c.was_max_v && s == evac_atoms_.state_max_vert) ||
                (c.was_fullscreen && s == evac_atoms_.state_fullscreen)) {
              all_unconstrained = false;
              break;
            }
          }
        }
        if (!all_unconstrained) break;
      }
      if (all_unconstrained) break;
    }
    for (auto& c : candidates) {
      if (!c.was_max_h && !c.was_max_v && !c.was_fullscreen) continue;
      XWindowAttributes attr{};
      int abs_x = 0, abs_y = 0;
      Window child = None;
      g_last_x11_err.store(0);
      if (XGetWindowAttributes(cap_dpy_, c.win, &attr) && g_last_x11_err.load() == 0 &&
          XTranslateCoordinates(cap_dpy_, c.win, root_, 0, 0, &abs_x, &abs_y, &child) &&
          g_last_x11_err.load() == 0 && attr.width > 1 && attr.height > 1) {
        c.gtk_ext = read_extents(c.win, evac_atoms_.gtk_frame_extents);
        c.net_ext = read_extents(c.win, evac_atoms_.net_frame_extents);
        c.raw_rect = {abs_x, abs_y, attr.width, attr.height};
        c.vis_rect = compute_visible_window_rect(c.raw_rect, c.gtk_ext);
      }
    }
  }

  // Phase 2: Relocate each still-off-virtual window onto Virtual-2-1's work area.
  for (const auto& c : candidates) {
    if (!window_needs_evacuation(c.vis_rect, virtual_rect)) {
      continue;
    }
    const WindowRect* src_mon = nullptr;
    for (const auto& pr : phys_rects) {
      if (pr.contains_point(c.vis_rect.center_x(), c.vis_rect.center_y())) {
        src_mon = &pr;
        break;
      }
    }
    const bool constrained = c.was_max_h || c.was_max_v || c.was_fullscreen;
    const EvacuatedMovePlan plan = compute_evacuated_window_rect(
        c.raw_rect, c.gtk_ext, c.net_ext, virtual_rect, work_area, src_mon, constrained);

    long flags = 1L /* NorthWestGravity */ | (1L << 8) | (1L << 9) | (2L << 12);
    if (plan.needs_resize) {
      flags |= (1L << 10) | (1L << 11);
    }
    XEvent ev{};
    ev.xclient.type = ClientMessage;
    ev.xclient.window = c.win;
    ev.xclient.message_type = evac_atoms_.net_moveresize_window;
    ev.xclient.format = 32;
    ev.xclient.data.l[0] = flags;
    ev.xclient.data.l[1] = static_cast<long>(plan.move_x);
    ev.xclient.data.l[2] = static_cast<long>(plan.move_y);
    ev.xclient.data.l[3] = static_cast<long>(plan.resize_w);
    ev.xclient.data.l[4] = static_cast<long>(plan.resize_h);
    XSendEvent(cap_dpy_, root_, False, SubstructureRedirectMask | SubstructureNotifyMask, &ev);

    auto& cd = evacuate_cooldowns_[c.win];
    cd.attempts += 1;
    cd.until_ms = now_ms + (cd.attempts <= 2 ? 700 : 5000);

    std::printf("[x11-vdd] evacuated window 0x%lx (%s) from (%d,%d %dx%d) -> (%d,%d%s) onto %s (max=%d/%d fs=%d)\n",
                static_cast<unsigned long>(c.win), c.label.c_str(),
                c.vis_rect.x, c.vis_rect.y, c.vis_rect.w, c.vis_rect.h,
                plan.move_x, plan.move_y,
                plan.needs_resize ? " resized" : "",
                vdd_xrandr_name_.c_str(),
                c.was_max_h ? 1 : 0, c.was_max_v ? 1 : 0, c.was_fullscreen ? 1 : 0);
    std::fflush(stdout);
  }
  XSync(cap_dpy_, False);

  // Phase 3: Restore maximized/fullscreen state once the WM has registered the move onto Virtual-2-1.
  if (any_constrained) {
    const auto move_deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(150);
    while (std::chrono::steady_clock::now() < move_deadline) {
      std::this_thread::sleep_for(std::chrono::milliseconds(15));
      bool all_inside = true;
      for (const auto& c : candidates) {
        if (!c.was_max_h && !c.was_max_v && !c.was_fullscreen) continue;
        XWindowAttributes attr{};
        int abs_x = 0, abs_y = 0;
        Window child = None;
        g_last_x11_err.store(0);
        if (XGetWindowAttributes(cap_dpy_, c.win, &attr) && g_last_x11_err.load() == 0 &&
            XTranslateCoordinates(cap_dpy_, c.win, root_, 0, 0, &abs_x, &abs_y, &child) &&
            g_last_x11_err.load() == 0) {
          const WindowRect cur_vis = compute_visible_window_rect(
              {abs_x, abs_y, attr.width, attr.height}, read_extents(c.win, evac_atoms_.gtk_frame_extents));
          if (window_needs_evacuation(cur_vis, virtual_rect)) {
            all_inside = false;
            break;
          }
        }
      }
      if (all_inside) break;
    }
    for (const auto& c : candidates) {
      if (c.was_max_h || c.was_max_v) {
        Atom a1 = c.was_max_h ? evac_atoms_.state_max_horz : evac_atoms_.state_max_vert;
        Atom a2 = (c.was_max_h && c.was_max_v) ? evac_atoms_.state_max_vert : None;
        send_wm_state(c.win, 1L, a1, a2);
      }
      if (c.was_fullscreen) {
        send_wm_state(c.win, 1L, evac_atoms_.state_fullscreen, None);
      }
    }
    XSync(cap_dpy_, False);
  }
}

void X11Backend::apply_privacy_state(bool force) {
  if (!inp_dpy_) return;
  const char* sess_class = std::getenv("XDG_SESSION_CLASS");
  if (sess_class && std::strcmp(sess_class, "greeter") == 0) {
    restore_dpms_if_needed();
    if (!privacy_greeter_warned_) {
      privacy_greeter_warned_ = true;
      std::printf("[x11] privacy screen skipped on greeter session\n");
      std::fflush(stdout);
    }
    return;
  }
  privacy_greeter_warned_ = false;
  const std::string conf_path = ldq::linux_privacy::default_privacy_conf_path();
  const std::string json_path = ldq::linux_privacy::sibling_settings_json_path(conf_path);
  const auto st = ldq::linux_privacy::stat_privacy_file(conf_path);
  const auto jst = ldq::linux_privacy::stat_privacy_file(json_path);
  if (!force && st == privacy_conf_stamp_ && jst == privacy_json_stamp_) {
    return;
  }
  privacy_conf_stamp_ = st;
  privacy_json_stamp_ = jst;
  const auto pcfg = ldq::linux_privacy::load_privacy_active_config(conf_path);
  privacy_last_screensaver_ = pcfg.screensaver_mode;

  if (pcfg.screensaver_mode) {
    restore_dpms_if_needed();
    if (!privacy_screensaver_warned_) {
      privacy_screensaver_warned_ = true;
      std::fprintf(stderr, "[x11] privacy mode=screensaver is unavailable without a separate virtual monitor; leaving capture visible\n");
      std::fflush(stderr);
    }
    return;
  }

  privacy_screensaver_warned_ = false;
  if (!DPMSCapable(inp_dpy_)) {
    std::fprintf(stderr, "[x11] privacy mode=off: DPMS is not supported on this display\n");
    std::fflush(stderr);
    return;
  }
  if (!dpms_forced_off_) {
    CARD16 level = DPMSModeOn;
    BOOL state = False;
    if (DPMSInfo(inp_dpy_, &level, &state) != 0) {
      dpms_was_enabled_ = (state != False);
    }
  }
  (void)DPMSEnable(inp_dpy_);
  if (DPMSForceLevel(inp_dpy_, DPMSModeOff) != 0) {
    XFlush(inp_dpy_);
    dpms_forced_off_ = true;
    std::printf("[x11] privacy mode=off: forced DPMS off\n");
    std::fflush(stdout);
  }
}

void X11Backend::restore_dpms_if_needed() {
  if (!dpms_forced_off_) return;
  dpms_forced_off_ = false;
  if (!inp_dpy_) return;
  (void)DPMSForceLevel(inp_dpy_, DPMSModeOn);
  if (!dpms_was_enabled_) {
    (void)DPMSDisable(inp_dpy_);
  }
  XFlush(inp_dpy_);
  std::printf("[x11] privacy mode: restored DPMS on\n");
  std::fflush(stdout);
}

CursorMetrics X11Backend::query_cursor_metrics() const {
  CursorMetrics out{};
  if (!cap_dpy_) return out;

  const std::string res_str = read_root_xrm_string(cap_dpy_, root_);
  if (!res_str.empty()) {
    XrmDatabase db = XrmGetStringDatabase(res_str.c_str());
    if (db) {
      char* type = nullptr;
      XrmValue val{};
      if (XrmGetResource(db, "Xft.dpi", "Xft.Dpi", &type, &val) && val.addr) {
        double dpi = std::atof(val.addr);
        if (dpi >= 72.0 && dpi <= 384.0) {
          out.scale_percent = static_cast<uint16_t>(std::clamp<int>(static_cast<int>(std::llround(dpi * 100.0 / 96.0)), 100, 300));
        }
      }
      if (XrmGetResource(db, "Xcursor.size", "Xcursor.Size", &type, &val) && val.addr) {
        int sz = std::atoi(val.addr);
        if (sz >= 12 && sz <= 128) {
          out.ref_height_px = static_cast<uint16_t>(sz);
        }
      }
      XrmDestroyDatabase(db);
    }
  }
  if (vdd_acquired_ && vdd_mutter_ui_scale_ > 1) {
    // CursorMetrics is expressed in capture-pixel coordinates (e.g. 3732x2336 at 2x HiDPI),
    // which the viewer scales by viewWidth/captureWidth to match exact 150% cursor size.
    out.scale_percent = static_cast<uint16_t>(std::clamp(vdd_mutter_ui_scale_ * 100, 100, 300));
    const uint16_t min_scaled_cur = static_cast<uint16_t>(std::clamp(24 * vdd_mutter_ui_scale_, 24, 128));
    if (out.ref_height_px < min_scaled_cur) {
      out.ref_height_px = min_scaled_cur;
    }
  }
  return out;
}

bool X11Backend::is_single_virtual_output() const {
  auto displays = enumerate_live_xrandr_displays();
  if (displays.size() != 1) return false;
  const auto& d = displays.front();
  if (d.id == "x11-root") return true;
  std::string lower = d.name;
  for (char& ch : lower) {
    ch = static_cast<char>(std::tolower(static_cast<unsigned char>(ch)));
  }
  return lower.rfind("dummy", 0) == 0 ||
         lower.rfind("virtual", 0) == 0 ||
         lower.rfind("vnc", 0) == 0 ||
         lower.rfind("rdp", 0) == 0 ||
         lower == "default";
}

bool X11Backend::can_resize_display() const {
  if (vdd_acquired_) return true;
  return resize_supported_ && is_single_virtual_output();
}

bool X11Backend::configure_stream(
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
  out_target_w = 0;
  out_target_h = 0;
  out_virtual_active = false;

  const bool explicit_physical =
      !display_id.empty() && display_id != "vdd" &&
      (vdd_xrandr_name_.empty() || display_id != ("x11-" + vdd_xrandr_name_)) &&
      !privacy_screen_enabled_;
  const bool want_dynamic_vdd =
      !is_greeter_session() && use_vdd && !explicit_physical &&
      (vdd_ctl_fd_ >= 0) && (vdd_acquired_ || !is_single_virtual_output());

  if (want_dynamic_vdd) {
    if (activate_or_update_virtual_display(req_w, req_h, fps, target_scale_percent)) {
      // Stream 1:1 when virtual monitor is at or below requested size (logical-resolution mode);
      // only cap to req_w x req_h if a HiDPI host rendered a larger canvas.
      const uint32_t cap_w = active_disp_.width;
      const uint32_t cap_h = active_disp_.height;
      out_target_w = (vdd_req_w_ > 0 && cap_w > vdd_req_w_) ? vdd_req_w_ : cap_w;
      out_target_h = (vdd_req_h_ > 0 && cap_h > vdd_req_h_) ? vdd_req_h_ : cap_h;
      out_virtual_active = true;
      return true;
    }
    if (privacy_screen_enabled_) {
      apply_privacy_state(true);
    }
  } else if (vdd_acquired_) {
    teardown_virtual_display();
  }

  const std::string phys_display_id = (display_id == "vdd") ? "" : display_id;
  if (!select_display(phys_display_id)) {
    return false;
  }
  const std::string active_id = active_display().id;
  const bool virtual_out = is_single_virtual_output();
  bool logical_res_scaled = false;

  if (virtual_out && use_vdd) {
    uint32_t want_w = req_w;
    uint32_t want_h = req_h;
    const int scale_pct = (target_scale_percent > 100) ? std::clamp(target_scale_percent, 100, 300) : 100;
    if (!prefer_fractional_scale_ && want_w > 0 && want_h > 0 && scale_pct > 100 && resize_supported_) {
      want_w = std::clamp<uint32_t>(
                   static_cast<uint32_t>(std::llround(static_cast<double>(req_w) * 100.0 /
                                                      static_cast<double>(scale_pct) / 2.0)) *
                       2U,
                   640U, 4096U) &
               ~1U;
      want_h = std::clamp<uint32_t>(
                   static_cast<uint32_t>(std::llround(static_cast<double>(req_h) * 100.0 /
                                                      static_cast<double>(scale_pct) / 2.0)) *
                       2U,
                   480U, 4096U) &
               ~1U;
    }
    out_target_w = want_w;
    out_target_h = want_h;
    if (out_target_w > 0 && out_target_h > 0) {
      const bool mode_ok = try_set_display_mode(active_id, out_target_w, out_target_h);
      if (!prefer_fractional_scale_ && mode_ok && scale_pct > 100 && resize_supported_) {
        logical_res_scaled = true;
      } else if (!resize_supported_) {
        out_target_w = req_w;
        out_target_h = req_h;
      }
    }
    out_virtual_active = resize_supported_;
  } else if (has_display_override && override_w > 0 && override_h > 0 &&
             (virtual_out || display_id == active_id)) {
    bool allow_mode_switch = virtual_out;
    if (!allow_mode_switch) {
      for (const auto& m : active_display().modes) {
        if (m.width == override_w && m.height == override_h) {
          allow_mode_switch = true;
          break;
        }
      }
    }
    out_target_w = override_w;
    out_target_h = override_h;
    if (allow_mode_switch) {
      (void)try_set_display_mode(active_id, out_target_w, out_target_h);
    }
  } else {
    if (has_saved_mode()) {
      restore_original_mode();
      (void)select_display(active_id);
    }
    out_target_w = req_w;
    out_target_h = req_h;
  }

  if (virtual_out) {
    if (logical_res_scaled) {
      if (has_saved_scale()) {
        restore_original_scale();
      }
    } else if (target_scale_percent > 0) {
      (void)try_set_display_scale(target_scale_percent);
    } else if (has_saved_scale()) {
      restore_original_scale();
    }
  } else {
    if (has_saved_scale()) {
      restore_original_scale();
    }
    if (target_scale_percent > 0 && !scale_physical_warned_) {
      scale_physical_warned_ = true;
      std::printf("[x11] skipping global DPI/gsettings scaling (%d%%) on physical display %s\n",
                  target_scale_percent, active_id.c_str());
      std::fflush(stdout);
    }
  }
  return true;
}

bool X11Backend::try_set_display_scale(int scale_percent) {
  if (!cap_dpy_) return false;
  if (scale_percent <= 0) {
    restore_original_scale();
    return true;
  }
  if (!vdd_acquired_ && !is_single_virtual_output()) {
    return false;
  }
  const int pct = std::clamp(scale_percent, 100, 300);
  if (has_saved_scale_ && applied_scale_percent_ == pct) {
    return true;
  }

  if (!has_saved_scale_) {
    const std::string res_str = read_root_xrm_string(cap_dpy_, root_);
    if (!res_str.empty()) {
      XrmDatabase db = XrmGetStringDatabase(res_str.c_str());
      if (db) {
        char* type = nullptr;
        XrmValue val{};
        if (XrmGetResource(db, "Xft.dpi", "Xft.Dpi", &type, &val) && val.addr) {
          double dpi = std::atof(val.addr);
          if (dpi >= 72.0 && dpi <= 384.0) {
            saved_xft_dpi_ = dpi;
            has_saved_xft_dpi_ = true;
          }
        }
        XrmDestroyDatabase(db);
      }
    }
    std::string gs_out;
    if (run_exec_capture_stdout(
            {"gsettings", "get", "org.gnome.desktop.interface", "text-scaling-factor"}, gs_out)) {
      char* end_ptr = nullptr;
      double val = std::strtod(gs_out.c_str(), &end_ptr);
      if (end_ptr != gs_out.c_str() && val >= 0.5 && val <= 3.5) {
        saved_gsettings_scale_ = val;
        has_saved_gsettings_scale_ = true;
      }
    }
    has_saved_scale_ = true;
  }

  const int target_dpi = static_cast<int>(std::llround(96.0 * static_cast<double>(pct) / 100.0));
  char dpi_line[64]{};
  std::snprintf(dpi_line, sizeof(dpi_line), "Xft.dpi: %d\n", target_dpi);
  bool xrdb_ok = run_exec_with_stdin({"xrdb", "-merge"}, std::string(dpi_line));
  XSync(cap_dpy_, False);

  bool gs_ok = false;
  if (has_saved_gsettings_scale_) {
    gs_ok = run_exec_with_stdin(
        {"gsettings", "set", "org.gnome.desktop.interface", "text-scaling-factor", format_scale_factor(pct)},
        "");
  }

  if (xrdb_ok || gs_ok) {
    applied_scale_percent_ = pct;
    std::printf("[x11] display scale applied: %d%% (Xft.dpi=%d xrdb=%d gsettings=%d)\n",
                pct, target_dpi, xrdb_ok ? 1 : 0, gs_ok ? 1 : 0);
    std::fflush(stdout);
    return true;
  }
  return false;
}

void X11Backend::restore_original_scale() {
  if (!has_saved_scale_) return;
  const int restore_dpi = has_saved_xft_dpi_
                              ? static_cast<int>(std::llround(saved_xft_dpi_))
                              : 96;
  char dpi_line[64]{};
  std::snprintf(dpi_line, sizeof(dpi_line), "Xft.dpi: %d\n", restore_dpi);
  (void)run_exec_with_stdin({"xrdb", "-merge"}, std::string(dpi_line));
  if (cap_dpy_) {
    XSync(cap_dpy_, False);
  }
  if (has_saved_gsettings_scale_) {
    const int orig_pct = static_cast<int>(std::llround(saved_gsettings_scale_ * 100.0));
    (void)run_exec_with_stdin(
        {"gsettings", "set", "org.gnome.desktop.interface", "text-scaling-factor", format_scale_factor(orig_pct)},
        "");
  }
  std::printf("[x11] display scale restored: dpi=%d gsettings=%.2f\n",
              restore_dpi, saved_gsettings_scale_);
  std::fflush(stdout);
  has_saved_scale_ = false;
  has_saved_xft_dpi_ = false;
  has_saved_gsettings_scale_ = false;
  applied_scale_percent_ = 0;
}

std::vector<DisplayDescriptor> X11Backend::enumerate_displays() const {
  if (vdd_acquired_) {
    std::vector<DisplayDescriptor> out;
    DisplayDescriptor vd = active_disp_;
    if (vdd_req_w_ > 0 && vdd_req_h_ > 0) {
      vd.width = vdd_req_w_;
      vd.height = vdd_req_h_;
      vd.native_width = vdd_req_w_;
      vd.native_height = vdd_req_h_;
    }
    vd.scale_percent = vdd_effective_scale_pct_;
    out.push_back(std::move(vd));
    for (const auto& phys : saved_physical_displays_) {
      DisplayDescriptor d = phys;
      d.is_primary = false;
      out.push_back(std::move(d));
    }
    return out;
  }
  return enumerate_live_xrandr_displays();
}

std::vector<DisplayDescriptor> X11Backend::enumerate_live_xrandr_displays() const {
  std::vector<DisplayDescriptor> out;
  if (!cap_dpy_) return out;

  const CursorMetrics cm = query_cursor_metrics();
  int rr_ev = 0, rr_err = 0;
  if (XRRQueryExtension(cap_dpy_, &rr_ev, &rr_err)) {
    XRRScreenResources* res = XRRGetScreenResourcesCurrent(cap_dpy_, root_);
    int nmon = 0;
    XRRMonitorInfo* mons = XRRGetMonitors(cap_dpy_, root_, True, &nmon);
    if (mons && nmon > 0) {
      for (int i = 0; i < nmon; ++i) {
        if (mons[i].width <= 0 || mons[i].height <= 0) continue;
        DisplayDescriptor d;
        char* atom_name = XGetAtomName(cap_dpy_, mons[i].name);
        if (atom_name && atom_name[0] != '\0') {
          d.name = atom_name;
          d.id = std::string("x11-") + atom_name;
          XFree(atom_name);
        } else {
          d.id = "x11-" + std::to_string(i);
          d.name = "Display " + std::to_string(i + 1);
        }
        d.is_primary = mons[i].primary != 0;
        d.x = mons[i].x;
        d.y = mons[i].y;
        d.width = static_cast<uint32_t>(mons[i].width);
        d.height = static_cast<uint32_t>(mons[i].height);
        d.native_width = d.width;
        d.native_height = d.height;
        d.scale_percent = cm.scale_percent;
        d.native_scale_percent = has_saved_scale_
                                     ? std::clamp<int>(static_cast<int>(std::llround(saved_xft_dpi_ * 100.0 / 96.0)), 100, 300)
                                     : cm.scale_percent;
        d.refresh_hz = 60;

        std::map<std::pair<uint32_t, uint32_t>, int> unique_modes;
        unique_modes[{d.width, d.height}] = 60;

        if (res && mons[i].noutput > 0 && mons[i].outputs) {
          XRROutputInfo* oinfo = XRRGetOutputInfo(cap_dpy_, res, mons[i].outputs[0]);
          if (oinfo) {
            if (oinfo->crtc) {
              XRRCrtcInfo* cinfo = XRRGetCrtcInfo(cap_dpy_, res, oinfo->crtc);
              if (cinfo) {
                if (const XRRModeInfo* cur_m = find_mode_info(res, cinfo->mode)) {
                  d.refresh_hz = mode_refresh_hz(*cur_m);
                  unique_modes[{d.width, d.height}] = d.refresh_hz;
                }
                XRRFreeCrtcInfo(cinfo);
              }
            }
            for (int m_idx = 0; m_idx < oinfo->nmode; ++m_idx) {
              if (const XRRModeInfo* mi = find_mode_info(res, oinfo->modes[m_idx])) {
                if (mi->width >= 640 && mi->height >= 480) {
                  auto key = std::make_pair(static_cast<uint32_t>(mi->width), static_cast<uint32_t>(mi->height));
                  int hz = mode_refresh_hz(*mi);
                  auto it = unique_modes.find(key);
                  if (it == unique_modes.end() || hz > it->second) {
                    unique_modes[key] = hz;
                  }
                  if (m_idx < oinfo->npreferred) {
                    d.native_width = key.first;
                    d.native_height = key.second;
                  }
                }
              }
            }
            XRRFreeOutputInfo(oinfo);
          }
        }

        d.modes.reserve(unique_modes.size());
        for (const auto& [wh, hz] : unique_modes) {
          d.modes.push_back(DisplayModeOption{wh.first, wh.second, hz});
        }
        std::sort(d.modes.begin(), d.modes.end(), [](const DisplayModeOption& a, const DisplayModeOption& b) {
          uint64_t area_a = static_cast<uint64_t>(a.width) * a.height;
          uint64_t area_b = static_cast<uint64_t>(b.width) * b.height;
          if (area_a != area_b) return area_a > area_b;
          return a.width > b.width;
        });
        out.push_back(std::move(d));
      }
      XRRFreeMonitors(mons);
    }
    if (res) XRRFreeScreenResources(res);
  }

  if (out.empty()) {
    DisplayDescriptor d;
    d.id = "x11-root";
    d.name = "X11 Desktop";
    d.is_primary = true;
    d.width = static_cast<uint32_t>(DisplayWidth(cap_dpy_, screen_));
    d.height = static_cast<uint32_t>(DisplayHeight(cap_dpy_, screen_));
    d.native_width = d.width;
    d.native_height = d.height;
    d.scale_percent = cm.scale_percent;
    d.native_scale_percent = has_saved_scale_
                                 ? std::clamp<int>(static_cast<int>(std::llround(saved_xft_dpi_ * 100.0 / 96.0)), 100, 300)
                                 : cm.scale_percent;
    d.refresh_hz = 60;
    d.modes.push_back(DisplayModeOption{d.width, d.height, 60});
    out.push_back(std::move(d));
  }
  return out;
}

bool X11Backend::apply_screen_and_crtc(
    XRRScreenResources* res,
    RRCrtc crtc,
    RRMode mode,
    Rotation rotation,
    int crtc_x,
    int crtc_y,
    uint32_t mode_w,
    uint32_t mode_h,
    const std::vector<RROutput>& outputs,
    int fb_w,
    int fb_h,
    int mm_w,
    int mm_h,
    bool allow_disable_fallback) {
  if (!cap_dpy_ || !res || !crtc || mode == 0 || outputs.empty()) return false;
  if (fb_w <= 0 || fb_h <= 0) {
    fb_w = static_cast<int>(mode_w);
    fb_h = static_cast<int>(mode_h);
  }
  if (mm_w <= 0) mm_w = mm_for_pixels_96dpi(fb_w);
  if (mm_h <= 0) mm_h = mm_for_pixels_96dpi(fb_h);

  int cur_sw = DisplayWidth(cap_dpy_, screen_);
  int cur_sh = DisplayHeight(cap_dpy_, screen_);
  {
    Window gw_root = 0;
    int gx = 0, gy = 0;
    unsigned int gw = 0, gh = 0, gbw = 0, gd = 0;
    if (XGetGeometry(cap_dpy_, root_, &gw_root, &gx, &gy, &gw, &gh, &gbw, &gd) && gw > 0 && gh > 0) {
      cur_sw = static_cast<int>(gw);
      cur_sh = static_cast<int>(gh);
    }
  }
  const bool need_resize = (fb_w != cur_sw || fb_h != cur_sh);
  const bool expand_both = (fb_w >= cur_sw && fb_h >= cur_sh);
  const bool shrink_both = (fb_w <= cur_sw && fb_h <= cur_sh);

  std::vector<RROutput> out_copy = outputs;
  XRRCrtcInfo* old_cinfo = XRRGetCrtcInfo(cap_dpy_, res, crtc);
  RRMode old_mode = old_cinfo ? old_cinfo->mode : 0;
  Rotation old_rot = old_cinfo ? old_cinfo->rotation : rotation;
  int old_x = old_cinfo ? old_cinfo->x : crtc_x;
  int old_y = old_cinfo ? old_cinfo->y : crtc_y;
  std::vector<RROutput> old_outs;
  if (old_cinfo && old_cinfo->noutput > 0 && old_cinfo->outputs) {
    old_outs.assign(old_cinfo->outputs, old_cinfo->outputs + old_cinfo->noutput);
  }
  if (old_cinfo) XRRFreeCrtcInfo(old_cinfo);

  bool ok = false;
  bool resize_failed = false;
  XGrabServer(cap_dpy_);
  g_last_x11_err.store(0);

  if (!need_resize) {
    Status st = XRRSetCrtcConfig(
        cap_dpy_, res, crtc, CurrentTime, crtc_x, crtc_y, mode, rotation,
        out_copy.data(), static_cast<int>(out_copy.size()));
    XSync(cap_dpy_, False);
    ok = (st == RRSetConfigSuccess && g_last_x11_err.load() == 0);
  } else if (expand_both) {
    XRRSetScreenSize(cap_dpy_, root_, fb_w, fb_h, mm_w, mm_h);
    XSync(cap_dpy_, False);
    if (g_last_x11_err.load() == 0) {
      Status st = XRRSetCrtcConfig(
          cap_dpy_, res, crtc, CurrentTime, crtc_x, crtc_y, mode, rotation,
          out_copy.data(), static_cast<int>(out_copy.size()));
      XSync(cap_dpy_, False);
      ok = (st == RRSetConfigSuccess && g_last_x11_err.load() == 0);
    } else {
      resize_failed = true;
    }
  } else if (shrink_both) {
    Status st = XRRSetCrtcConfig(
        cap_dpy_, res, crtc, CurrentTime, crtc_x, crtc_y, mode, rotation,
        out_copy.data(), static_cast<int>(out_copy.size()));
    XSync(cap_dpy_, False);
    if (st == RRSetConfigSuccess && g_last_x11_err.load() == 0) {
      g_last_x11_err.store(0);
      XRRSetScreenSize(cap_dpy_, root_, fb_w, fb_h, mm_w, mm_h);
      XSync(cap_dpy_, False);
      if (g_last_x11_err.load() == 0) {
        ok = true;
      } else {
        resize_failed = true;
        // CRTC mode already switched successfully; restore original CRTC on resize failure.
        if (old_mode != 0 && !old_outs.empty()) {
          g_last_x11_err.store(0);
          XRRSetCrtcConfig(
              cap_dpy_, res, crtc, CurrentTime, old_x, old_y, old_mode, old_rot,
              old_outs.data(), static_cast<int>(old_outs.size()));
          XSync(cap_dpy_, False);
        }
      }
    }
  } else if (allow_disable_fallback) {
    // Mixed expand/shrink across axes: momentarily unbind CRTC, resize screen, rebind new mode.
    g_last_x11_err.store(0);
    XRRSetCrtcConfig(cap_dpy_, res, crtc, CurrentTime, 0, 0, None, RR_Rotate_0, nullptr, 0);
    XSync(cap_dpy_, False);
    g_last_x11_err.store(0);
    XRRSetScreenSize(cap_dpy_, root_, fb_w, fb_h, mm_w, mm_h);
    XSync(cap_dpy_, False);
    if (g_last_x11_err.load() == 0) {
      Status st = XRRSetCrtcConfig(
          cap_dpy_, res, crtc, CurrentTime, crtc_x, crtc_y, mode, rotation,
          out_copy.data(), static_cast<int>(out_copy.size()));
      XSync(cap_dpy_, False);
      ok = (st == RRSetConfigSuccess && g_last_x11_err.load() == 0);
    } else {
      resize_failed = true;
    }
    if (!ok && old_mode != 0 && !old_outs.empty()) {
      g_last_x11_err.store(0);
      XRRSetCrtcConfig(
          cap_dpy_, res, crtc, CurrentTime, old_x, old_y, old_mode, old_rot,
          old_outs.data(), static_cast<int>(old_outs.size()));
      XSync(cap_dpy_, False);
    }
  }

  XUngrabServer(cap_dpy_);
  XSync(cap_dpy_, False);

  if (resize_failed) {
    resize_supported_ = false;
    if (!resize_fail_logged_) {
      resize_fail_logged_ = true;
      std::fprintf(stderr, "[x11] XRandR screen resize to %dx%d rejected by X server (e.g. xorgxrdp); dynamic resolution disabled\n",
                   fb_w, fb_h);
      std::fflush(stderr);
    }
  }
  return ok;
}

bool X11Backend::try_set_display_mode(const std::string& display_id, uint32_t width, uint32_t height) {
  if (!cap_dpy_ || width == 0 || height == 0) return false;
  int rr_ev = 0, rr_err = 0;
  if (!XRRQueryExtension(cap_dpy_, &rr_ev, &rr_err)) return false;

  uint32_t req_w = std::clamp<uint32_t>(width, 640, 7680) & ~1U;
  uint32_t req_h = std::clamp<uint32_t>(height, 480, 4320) & ~1U;

  int min_w = 0, min_h = 0, max_w = 0, max_h = 0;
  if (XRRGetScreenSizeRange(cap_dpy_, root_, &min_w, &min_h, &max_w, &max_h)) {
    if (max_w > 0 && static_cast<int>(req_w) > max_w) req_w = static_cast<uint32_t>(max_w) & ~1U;
    if (max_h > 0 && static_cast<int>(req_h) > max_h) req_h = static_cast<uint32_t>(max_h) & ~1U;
    if (min_w > 0 && static_cast<int>(req_w) < min_w) req_w = static_cast<uint32_t>(min_w);
    if (min_h > 0 && static_cast<int>(req_h) < min_h) req_h = static_cast<uint32_t>(min_h);
  }

  XRRScreenResources* res = XRRGetScreenResourcesCurrent(cap_dpy_, root_);
  if (!res) return false;

  int nmon = 0;
  XRRMonitorInfo* mons = XRRGetMonitors(cap_dpy_, root_, True, &nmon);
  bool matched = false;
  bool already_at_size = false;
  bool switched = false;
  if (mons && nmon > 0) {
    for (int i = 0; i < nmon; ++i) {
      std::string id;
      char* atom_name = XGetAtomName(cap_dpy_, mons[i].name);
      if (atom_name && atom_name[0] != '\0') {
        id = std::string("x11-") + atom_name;
        XFree(atom_name);
      } else {
        id = "x11-" + std::to_string(i);
      }
      if (!display_id.empty() && id != display_id) continue;
      if (mons[i].noutput <= 0 || !mons[i].outputs) continue;
      matched = true;
      if (static_cast<uint32_t>(mons[i].width) == req_w && static_cast<uint32_t>(mons[i].height) == req_h) {
        already_at_size = true;
        break;
      }
      if (!resize_supported_) {
        break;
      }

      RROutput target_output = mons[i].outputs[0];
      XRROutputInfo* oinfo = XRRGetOutputInfo(cap_dpy_, res, target_output);
      if (!oinfo || !oinfo->crtc) {
        if (oinfo) XRRFreeOutputInfo(oinfo);
        continue;
      }
      RRCrtc target_crtc = oinfo->crtc;
      RRMode best_mode = 0;
      int best_hz = 0;
      for (int m = 0; m < oinfo->nmode; ++m) {
        if (const XRRModeInfo* mi = find_mode_info(res, oinfo->modes[m])) {
          if (mi->width == req_w && mi->height == req_h) {
            int hz = mode_refresh_hz(*mi);
            if (best_mode == 0 || hz > best_hz) {
              best_mode = mi->id;
              best_hz = hz;
            }
          }
        }
      }

      // Capture original mode/screen into local candidates first, and ONLY commit
      // has_saved_mode_ = true AFTER apply_screen_and_crtc() actually succeeds.
      // Never pollute has_saved_mode_ on a rejected/failed mode switch (otherwise
      // restore_original_mode() on disconnect would overwrite GNOME's real topology).
      const bool allow_synthetic_mode = is_single_virtual_output();
      if (best_mode == 0 && !allow_synthetic_mode) {
        XRRFreeOutputInfo(oinfo);
        break;
      }

      bool have_cand_saved = false;
      RRCrtc cand_crtc = 0;
      RRMode cand_mode = 0;
      Rotation cand_rot = RR_Rotate_0;
      int cand_x = 0, cand_y = 0;
      int cand_sw = 0, cand_sh = 0, cand_mmw = 0, cand_mmh = 0;
      std::vector<RROutput> cand_outputs;
      if (!has_saved_mode_) {
        XRRCrtcInfo* orig_cinfo = XRRGetCrtcInfo(cap_dpy_, res, target_crtc);
        if (orig_cinfo) {
          cand_crtc = target_crtc;
          cand_mode = orig_cinfo->mode;
          cand_rot = orig_cinfo->rotation;
          cand_x = orig_cinfo->x;
          cand_y = orig_cinfo->y;
          cand_sw = DisplayWidth(cap_dpy_, screen_);
          cand_sh = DisplayHeight(cap_dpy_, screen_);
          {
            Window gw_root = 0;
            int gx = 0, gy = 0;
            unsigned int gw = 0, gh = 0, gbw = 0, gd = 0;
            if (XGetGeometry(cap_dpy_, root_, &gw_root, &gx, &gy, &gw, &gh, &gbw, &gd) && gw > 0 && gh > 0) {
              cand_sw = static_cast<int>(gw);
              cand_sh = static_cast<int>(gh);
            }
          }
          cand_mmw = DisplayWidthMM(cap_dpy_, screen_);
          cand_mmh = DisplayHeightMM(cap_dpy_, screen_);
          cand_outputs.assign(orig_cinfo->outputs, orig_cinfo->outputs + orig_cinfo->noutput);
          have_cand_saved = !cand_outputs.empty() && cand_mode != 0;
          XRRFreeCrtcInfo(orig_cinfo);
        }
      }

      if (best_mode == 0 && allow_synthetic_mode) {
        char mode_name[64]{};
        std::snprintf(mode_name, sizeof(mode_name), "ldq_%ux%u", req_w, req_h);
        if (const XRRModeInfo* existing = find_mode_by_name(res, mode_name)) {
          best_mode = existing->id;
          best_hz = mode_refresh_hz(*existing);
          g_last_x11_err.store(0);
          XRRAddOutputMode(cap_dpy_, target_output, best_mode);
          XSync(cap_dpy_, False);
          created_output_modes_.push_back({target_output, best_mode});
        } else {
          XRRModeInfo new_mi = build_cvt_rb_mode_info(req_w, req_h, 60, mode_name, sizeof(mode_name));
          g_last_x11_err.store(0);
          RRMode created = XRRCreateMode(cap_dpy_, root_, &new_mi);
          XSync(cap_dpy_, False);
          if (created != 0 && g_last_x11_err.load() == 0) {
            g_last_x11_err.store(0);
            XRRAddOutputMode(cap_dpy_, target_output, created);
            XSync(cap_dpy_, False);
            if (g_last_x11_err.load() == 0) {
              best_mode = created;
              best_hz = 60;
              created_output_modes_.push_back({target_output, created});
              std::printf("[x11] created dynamic mode %s (id=0x%lx)\n",
                          mode_name, static_cast<unsigned long>(created));
              std::fflush(stdout);
            } else {
              XRRDestroyMode(cap_dpy_, created);
              XSync(cap_dpy_, False);
            }
          }
        }
        if (best_mode != 0) {
          // Let compositors such as mutter finish handling RRNotify_OutputChange from
          // XRRAddOutputMode before switching the CRTC; otherwise mutter can clobber our
          // newly selected mode back to modes[0].
          std::this_thread::sleep_for(std::chrono::milliseconds(100));
          XRRFreeOutputInfo(oinfo);
          XRRFreeScreenResources(res);
          res = XRRGetScreenResourcesCurrent(cap_dpy_, root_);
          oinfo = res ? XRRGetOutputInfo(cap_dpy_, res, target_output) : nullptr;
        }
      }

      if (best_mode != 0 && res && oinfo && oinfo->crtc) {
        XRRCrtcInfo* cinfo = XRRGetCrtcInfo(cap_dpy_, res, target_crtc);
        if (cinfo) {
          const bool rotated = (cinfo->rotation & (RR_Rotate_90 | RR_Rotate_270)) != 0;
          const int eff_w = static_cast<int>(rotated ? req_h : req_w);
          const int eff_h = static_cast<int>(rotated ? req_w : req_h);
          int fb_w = cinfo->x + eff_w;
          int fb_h = cinfo->y + eff_h;
          for (int ci = 0; ci < res->ncrtc; ++ci) {
            if (res->crtcs[ci] == target_crtc) continue;
            XRRCrtcInfo* other = XRRGetCrtcInfo(cap_dpy_, res, res->crtcs[ci]);
            if (other) {
              if (other->mode != None && other->width > 0 && other->height > 0) {
                fb_w = std::max(fb_w, other->x + static_cast<int>(other->width));
                fb_h = std::max(fb_h, other->y + static_cast<int>(other->height));
              }
              XRRFreeCrtcInfo(other);
            }
          }
          std::vector<RROutput> outs(cinfo->outputs, cinfo->outputs + cinfo->noutput);
          if (apply_screen_and_crtc(
                  res, target_crtc, best_mode, cinfo->rotation, cinfo->x, cinfo->y,
                  req_w, req_h, outs, fb_w, fb_h, mm_for_pixels_96dpi(fb_w), mm_for_pixels_96dpi(fb_h),
                  allow_synthetic_mode)) {
            switched = true;
            if (!has_saved_mode_ && have_cand_saved) {
              saved_crtc_ = cand_crtc;
              saved_mode_ = cand_mode;
              saved_rotation_ = cand_rot;
              saved_x_ = cand_x;
              saved_y_ = cand_y;
              saved_screen_w_ = cand_sw;
              saved_screen_h_ = cand_sh;
              saved_mm_w_ = cand_mmw;
              saved_mm_h_ = cand_mmh;
              saved_outputs_ = std::move(cand_outputs);
              has_saved_mode_ = true;
            }
            std::printf("[x11] switched display %s mode -> %ux%u@%dHz\n", id.c_str(), req_w, req_h, best_hz);
            std::fflush(stdout);
          }
          XRRFreeCrtcInfo(cinfo);
        }
      }
      if (oinfo) XRRFreeOutputInfo(oinfo);
      break;
    }
    XRRFreeMonitors(mons);
  }
  if (res) XRRFreeScreenResources(res);
  if (switched) {
    reset_cursor_tracking();
    (void)select_display(display_id);
    return true;
  }
  return matched && already_at_size;
}

void X11Backend::restore_original_mode() {
  if (!has_saved_mode_ || !cap_dpy_ || saved_outputs_.empty()) return;
  XRRScreenResources* res = XRRGetScreenResourcesCurrent(cap_dpy_, root_);
  if (res) {
    uint32_t mw = saved_screen_w_ > 0 ? static_cast<uint32_t>(saved_screen_w_) : active_disp_.native_width;
    uint32_t mh = saved_screen_h_ > 0 ? static_cast<uint32_t>(saved_screen_h_) : active_disp_.native_height;
    if (const XRRModeInfo* mi = find_mode_info(res, saved_mode_)) {
      mw = mi->width;
      mh = mi->height;
    }
    int restore_x = saved_x_;
    int restore_y = saved_y_;
    Rotation restore_rot = saved_rotation_;
    bool already_at_saved_mode = false;
    if (XRRCrtcInfo* cur_ci = XRRGetCrtcInfo(cap_dpy_, res, saved_crtc_)) {
      if (cur_ci->mode == saved_mode_) {
        already_at_saved_mode = true;
      } else if (cur_ci->mode != None) {
        // Preserve any compositor-updated position/rotation rather than clobbering multi-monitor layout.
        restore_x = cur_ci->x;
        restore_y = cur_ci->y;
        restore_rot = cur_ci->rotation;
      }
      XRRFreeCrtcInfo(cur_ci);
    }
    if (!already_at_saved_mode) {
      const bool rotated = (restore_rot & (RR_Rotate_90 | RR_Rotate_270)) != 0;
      int fb_w = restore_x + static_cast<int>(rotated ? mh : mw);
      int fb_h = restore_y + static_cast<int>(rotated ? mw : mh);
      for (int ci = 0; ci < res->ncrtc; ++ci) {
        if (res->crtcs[ci] == saved_crtc_) continue;
        XRRCrtcInfo* other = XRRGetCrtcInfo(cap_dpy_, res, res->crtcs[ci]);
        if (other) {
          if (other->mode != None && other->width > 0 && other->height > 0) {
            fb_w = std::max(fb_w, other->x + static_cast<int>(other->width));
            fb_h = std::max(fb_h, other->y + static_cast<int>(other->height));
          }
          XRRFreeCrtcInfo(other);
        }
      }
      const bool allow_disable = is_single_virtual_output();
      std::printf("[x11] restoring original CRTC mode %ux%u+%d+%d (fb=%dx%d)\n",
                  mw, mh, restore_x, restore_y, fb_w, fb_h);
      std::fflush(stdout);
      (void)apply_screen_and_crtc(
          res, saved_crtc_, saved_mode_, restore_rot, restore_x, restore_y,
          mw, mh, saved_outputs_, fb_w, fb_h,
          mm_for_pixels_96dpi(fb_w), mm_for_pixels_96dpi(fb_h), allow_disable);
    }
    XRRFreeScreenResources(res);
  }
  has_saved_mode_ = false;
  saved_outputs_.clear();
}

void X11Backend::destroy_created_modes() {
  if (!cap_dpy_ || created_output_modes_.empty()) return;
  for (auto it = created_output_modes_.rbegin(); it != created_output_modes_.rend(); ++it) {
    g_last_x11_err.store(0);
    XRRDeleteOutputMode(cap_dpy_, it->first, it->second);
    XSync(cap_dpy_, False);
    g_last_x11_err.store(0);
    XRRDestroyMode(cap_dpy_, it->second);
    XSync(cap_dpy_, False);
  }
  created_output_modes_.clear();
}

bool X11Backend::select_display(const std::string& display_id) {
  auto displays = enumerate_displays();
  if (displays.empty()) return false;

  const DisplayDescriptor* chosen = nullptr;
  if (!display_id.empty()) {
    for (const auto& d : displays) {
      if (d.id == display_id) {
        chosen = &d;
        break;
      }
    }
  }
  if (!chosen) {
    for (const auto& d : displays) {
      if (d.is_primary) {
        chosen = &d;
        break;
      }
    }
  }
  if (!chosen) {
    chosen = &displays.front();
  }

  bool changed = chosen->id != active_disp_.id ||
                 chosen->x != active_disp_.x ||
                 chosen->y != active_disp_.y ||
                 chosen->width != active_disp_.width ||
                 chosen->height != active_disp_.height;
  active_disp_ = *chosen;
  if (changed || (!shm_attached_ && !fallback_img_)) {
    reset_cursor_tracking();
    return init_capture_resources();
  }
  return true;
}

void X11Backend::destroy_capture_resources() {
  if (cap_dpy_ && damage_) {
    XDamageDestroy(cap_dpy_, damage_);
    damage_ = 0;
  }
  if (shm_attached_) {
    if (cap_dpy_) {
      XShmDetach(cap_dpy_, &shm_info_);
      XSync(cap_dpy_, False);
    }
    if (shm_info_.shmaddr && shm_info_.shmaddr != reinterpret_cast<char*>(-1)) {
      shmdt(shm_info_.shmaddr);
    }
    if (shm_info_.shmid >= 0) {
      shmctl(shm_info_.shmid, IPC_RMID, nullptr);
    }
    shm_info_ = {};
    shm_attached_ = false;
  }
  if (shm_img_) {
    shm_img_->data = nullptr;
    XDestroyImage(shm_img_);
    shm_img_ = nullptr;
  }
  if (fallback_img_) {
    XDestroyImage(fallback_img_);
    fallback_img_ = nullptr;
  }
  prev_frame_buf_.clear();
  prev_frame_w_ = 0;
  prev_frame_h_ = 0;
  has_prev_frame_ = false;
  last_shm_capture_ms_ = 0;
}

bool X11Backend::init_capture_resources() {
  destroy_capture_resources();
  if (!cap_dpy_ || active_disp_.width == 0 || active_disp_.height == 0) {
    return false;
  }

  int depth = DefaultDepth(cap_dpy_, screen_);
  Visual* visual = DefaultVisual(cap_dpy_, screen_);
  if (!shm_disabled_ && XShmQueryExtension(cap_dpy_)) {
    g_last_x11_err.store(0);
    g_suppress_x11_err_log.store(true);
    // XShmCreateImage stores the pointer to shm_info_ inside img->obdata, so it MUST be the
    // persistent member rather than a stack local.
    shm_info_ = {};
    shm_info_.shmid = -1;
    XImage* img = XShmCreateImage(cap_dpy_, visual, static_cast<unsigned int>(depth), ZPixmap, nullptr,
                                  &shm_info_, active_disp_.width, active_disp_.height);
    if (img) {
      size_t bytes = static_cast<size_t>(img->bytes_per_line) * static_cast<size_t>(img->height);
      shm_info_.shmid = shmget(IPC_PRIVATE, bytes, IPC_CREAT | 0600);
      if (shm_info_.shmid >= 0) {
        shm_info_.shmaddr = static_cast<char*>(shmat(shm_info_.shmid, nullptr, 0));
        if (shm_info_.shmaddr != reinterpret_cast<char*>(-1)) {
          img->data = shm_info_.shmaddr;
          shm_info_.readOnly = False;
          XSync(cap_dpy_, False);
          if (XShmAttach(cap_dpy_, &shm_info_)) {
            XSync(cap_dpy_, False);
            if (g_last_x11_err.load() == 0) {
              // Probe once silently so servers like xorgxrdp fall back cleanly without noisy stderr.
              if (XShmGetImage(cap_dpy_, root_, img, active_disp_.x, active_disp_.y, AllPlanes) &&
                  g_last_x11_err.load() == 0 && img->bits_per_pixel == 32) {
                shm_img_ = img;
                shm_attached_ = true;
              } else {
                shm_disabled_ = true;
                XShmDetach(cap_dpy_, &shm_info_);
                XSync(cap_dpy_, False);
              }
            } else {
              shm_disabled_ = true;
              XShmDetach(cap_dpy_, &shm_info_);
              XSync(cap_dpy_, False);
            }
          }
          if (!shm_attached_) {
            shmdt(shm_info_.shmaddr);
            shm_info_.shmaddr = nullptr;
          }
        }
        if (!shm_attached_) {
          shmctl(shm_info_.shmid, IPC_RMID, nullptr);
          shm_info_.shmid = -1;
        }
      }
      if (!shm_attached_) {
        shm_info_ = {};
        img->data = nullptr;
        XDestroyImage(img);
      }
    }
    XSync(cap_dpy_, False);
    g_suppress_x11_err_log.store(false);
  }

  if (use_xdamage_) {
    g_last_x11_err.store(0);
    // Use XDamageReportBoundingBox so damage events carry dirty rectangle coordinates,
    // allowing updates strictly on physical monitors/curtains to be ignored without XShmGetImage.
    damage_ = XDamageCreate(cap_dpy_, root_, XDamageReportBoundingBox);
    XSync(cap_dpy_, False);
    if (g_last_x11_err.load() != 0) {
      damage_ = 0;
    }
  }
  sync_server_cursor_visibility();
  damage_dirty_ = true;
  last_shm_capture_ms_ = 0;
  return true;
}

bool X11Backend::has_active_prime_sink_output() const {
  if (!cap_dpy_ || !use_xrandr_ || root_ == 0) return false;
  XRRScreenResources* res = XRRGetScreenResourcesCurrent(cap_dpy_, root_);
  if (!res) return false;
  XRRProviderResources* pres = XRRGetProviderResources(cap_dpy_, root_);
  if (!pres) {
    XRRFreeScreenResources(res);
    return false;
  }
  bool active_sink = false;
  for (int i = 0; i < pres->nproviders && !active_sink; ++i) {
    XRRProviderInfo* pi = XRRGetProviderInfo(cap_dpy_, res, pres->providers[i]);
    if (!pi) continue;
    if ((pi->capabilities & RR_Capability_SinkOutput) != 0 && pi->nassociatedproviders > 0) {
      for (int j = 0; j < pi->noutputs; ++j) {
        XRROutputInfo* oi = XRRGetOutputInfo(cap_dpy_, res, pi->outputs[j]);
        if (oi) {
          if (oi->connection == RR_Connected && oi->crtc != None) {
            active_sink = true;
          }
          XRRFreeOutputInfo(oi);
          if (active_sink) break;
        }
      }
    }
    XRRFreeProviderInfo(pi);
  }
  XRRFreeProviderResources(pres);
  XRRFreeScreenResources(res);
  return active_sink;
}

void X11Backend::sync_server_cursor_visibility() {
  if (!cap_dpy_ || !use_xfixes_ || root_ == 0) return;
  // When a virtual display (vkms/i915 PRIME SinkOutput) or any PRIME SinkOutput is active,
  // Xorg has no hardware cursor plane on the sink and falls back to miSprite/miDC software
  // cursor. Under GLX compositors (e.g. Mutter on NVIDIA), GLX repaints bypass miSprite's
  // 2D damage hooks so miSpriteGetImage() restores a stale 64x64 save-under square onto the
  // framebuffer during XShmGetImage(). Hiding the Xorg server cursor via XFixes disables
  // miSprite save-under completely while XFixesGetCursorImage() continues reporting live
  // cursor shapes for client-side overlay rendering.
  const bool want_hide = vdd_acquired_ || privacy_screen_enabled_ || has_active_prime_sink_output();
  if (want_hide == server_cursor_hidden_) return;
  g_last_x11_err.store(0);
  if (want_hide) {
    XFixesHideCursor(cap_dpy_, root_);
  } else {
    XFixesShowCursor(cap_dpy_, root_);
  }
  XSync(cap_dpy_, False);
  if (g_last_x11_err.load() == 0) {
    server_cursor_hidden_ = want_hide;
    damage_dirty_ = true;
    std::printf("[x11] server cursor %s (vdd=%d privacy=%d)\n",
                server_cursor_hidden_ ? "hidden via XFixes" : "restored via XFixes",
                vdd_acquired_ ? 1 : 0, privacy_screen_enabled_ ? 1 : 0);
    std::fflush(stdout);
  }
}

void X11Backend::restore_server_cursor_if_hidden() {
  if (!server_cursor_hidden_) return;
  if (cap_dpy_ && use_xfixes_ && root_ != 0) {
    g_last_x11_err.store(0);
    XFixesShowCursor(cap_dpy_, root_);
    XSync(cap_dpy_, False);
  }
  server_cursor_hidden_ = false;
}

void X11Backend::drain_damage_events() {
  if (!cap_dpy_) return;
  bool saw_damage = false;
  while (XPending(cap_dpy_) > 0) {
    XEvent ev{};
    XNextEvent(cap_dpy_, &ev);
    if (damage_ && ev.type == damage_event_base_ + XDamageNotify) {
      saw_damage = true;
      const auto* dev = reinterpret_cast<const XDamageNotifyEvent*>(&ev);
      if (active_disp_.width == 0 || active_disp_.height == 0 ||
          dev->area.width == 0 || dev->area.height == 0) {
        damage_dirty_ = true;
      } else {
        const int ax1 = dev->area.x;
        const int ay1 = dev->area.y;
        const int ax2 = ax1 + static_cast<int>(dev->area.width);
        const int ay2 = ay1 + static_cast<int>(dev->area.height);
        const int dx1 = active_disp_.x;
        const int dy1 = active_disp_.y;
        const int dx2 = dx1 + static_cast<int>(active_disp_.width);
        const int dy2 = dy1 + static_cast<int>(active_disp_.height);
        if (ax1 < dx2 && ax2 > dx1 && ay1 < dy2 && ay2 > dy1) {
          damage_dirty_ = true;
        }
      }
    } else if (use_xrandr_ && (ev.type == xrandr_event_base_ + RRScreenChangeNotify ||
                               ev.type == xrandr_event_base_ + RRNotify)) {
      XRRUpdateConfiguration(&ev);
      topology_dirty_ = true;
    }
  }
  if (saw_damage && damage_) {
    XDamageSubtract(cap_dpy_, damage_, None, None);
  }
}

bool X11Backend::poll_topology_changed(const std::string& preferred_display_id) {
  if (!cap_dpy_) return false;
  drain_damage_events();
  const int64_t now_ms = std::chrono::duration_cast<std::chrono::milliseconds>(
                             std::chrono::steady_clock::now().time_since_epoch())
                             .count();
  const bool periodic_due = (last_topology_poll_ms_ == 0) || ((now_ms - last_topology_poll_ms_) >= 1500);
  if (!topology_dirty_ && !periodic_due) return false;
  topology_dirty_ = false;
  last_topology_poll_ms_ = now_ms;

  if (vdd_acquired_) {
    if (vdd_pipeline_dirty_) {
      vdd_pipeline_dirty_ = false;
      return true;
    }
    auto live = enumerate_live_xrandr_displays();
    const std::string want_id = "x11-" + vdd_xrandr_name_;
    for (const auto& d : live) {
      if (d.id == want_id) {
        const bool changed = d.x != active_disp_.x || d.y != active_disp_.y ||
                             d.width != active_disp_.width || d.height != active_disp_.height;
        if (changed) {
          std::printf("[x11-vdd] virtual monitor geometry drifted: %ux%u+%d+%d -> %ux%u+%d+%d\n",
                      active_disp_.width, active_disp_.height, active_disp_.x, active_disp_.y,
                      d.width, d.height, d.x, d.y);
          std::fflush(stdout);
        }
        return changed;
      }
    }
    std::printf("[x11-vdd] virtual monitor %s vanished from XRandR; triggering resync\n",
                vdd_xrandr_name_.c_str());
    std::fflush(stdout);
    return true;
  }

  auto displays = enumerate_displays();
  if (displays.empty()) return false;

  const DisplayDescriptor* chosen = nullptr;
  if (!preferred_display_id.empty()) {
    for (const auto& d : displays) {
      if (d.id == preferred_display_id) {
        chosen = &d;
        break;
      }
    }
  }
  if (!chosen) {
    for (const auto& d : displays) {
      if (d.is_primary) {
        chosen = &d;
        break;
      }
    }
  }
  if (!chosen) {
    chosen = &displays.front();
  }

  const bool changed = chosen->id != active_disp_.id ||
                       chosen->x != active_disp_.x ||
                       chosen->y != active_disp_.y ||
                       chosen->width != active_disp_.width ||
                       chosen->height != active_disp_.height;
  if (changed) {
    std::printf("[x11] display topology changed: %s %ux%u+%d+%d -> %s %ux%u+%d+%d\n",
                active_disp_.id.c_str(), active_disp_.width, active_disp_.height, active_disp_.x, active_disp_.y,
                chosen->id.c_str(), chosen->width, chosen->height, chosen->x, chosen->y);
    std::fflush(stdout);
  }
  return changed;
}

bool X11Backend::capture_frame(CapturedFrame& out) {
  if (!cap_dpy_) return false;
  drain_damage_events();

  const bool xdamage_dirty = damage_dirty_ || !damage_;
  damage_dirty_ = false;

  // Skip expensive XShmGetImage GPU->CPU readback and full-frame memcmp when XDamage reports
  // zero dirty rectangles overlapping active_disp_. Keep a low-frequency 500ms safety poll so
  // drivers that occasionally drop XDamage notifications never freeze the stream.
  const int64_t now_ms = static_cast<int64_t>(steady_now_ms());
  const bool need_periodic_verify =
      !has_prev_frame_ ||
      prev_frame_w_ != active_disp_.width ||
      prev_frame_h_ != active_disp_.height ||
      (now_ms - last_shm_capture_ms_) >= 500;
  if (damage_ && !xdamage_dirty && !need_periodic_verify) {
    out.data = prev_frame_buf_.data();
    out.stride = static_cast<int>(prev_frame_w_ * 4U);
    out.width = prev_frame_w_;
    out.height = prev_frame_h_;
    out.dirty = false;
    return true;
  }

  const uint8_t* src_data = nullptr;
  int src_stride = 0;
  uint32_t src_w = 0;
  uint32_t src_h = 0;

  if (shm_attached_ && shm_img_) {
    g_last_x11_err.store(0);
    if (XShmGetImage(cap_dpy_, root_, shm_img_, active_disp_.x, active_disp_.y, AllPlanes) &&
        g_last_x11_err.load() == 0 && shm_img_->bits_per_pixel == 32) {
      src_data = reinterpret_cast<const uint8_t*>(shm_img_->data);
      src_stride = shm_img_->bytes_per_line;
      src_w = static_cast<uint32_t>(shm_img_->width);
      src_h = static_cast<uint32_t>(shm_img_->height);
    } else if (g_last_x11_err.load() == BadMatch) {
      // Transient BadMatch when root framebuffer resizes/rearranges mid-capture;
      // trigger topology re-sync instead of permanently disabling MIT-SHM.
      topology_dirty_ = true;
      return false;
    } else {
      shm_disabled_ = true;
      XShmDetach(cap_dpy_, &shm_info_);
      XSync(cap_dpy_, False);
      if (shm_info_.shmaddr && shm_info_.shmaddr != reinterpret_cast<char*>(-1)) {
        shmdt(shm_info_.shmaddr);
      }
      if (shm_info_.shmid >= 0) {
        shmctl(shm_info_.shmid, IPC_RMID, nullptr);
      }
      shm_info_ = {};
      shm_attached_ = false;
      shm_img_->data = nullptr;
      XDestroyImage(shm_img_);
      shm_img_ = nullptr;
    }
  }

  if (!src_data) {
    if (fallback_img_) {
      XDestroyImage(fallback_img_);
      fallback_img_ = nullptr;
    }
    g_last_x11_err.store(0);
    fallback_img_ = XGetImage(cap_dpy_, root_, active_disp_.x, active_disp_.y,
                              active_disp_.width, active_disp_.height, AllPlanes, ZPixmap);
    if (!fallback_img_ || g_last_x11_err.load() != 0 || fallback_img_->bits_per_pixel != 32) {
      return false;
    }
    src_data = reinterpret_cast<const uint8_t*>(fallback_img_->data);
    src_stride = fallback_img_->bytes_per_line;
    src_w = static_cast<uint32_t>(fallback_img_->width);
    src_h = static_cast<uint32_t>(fallback_img_->height);
  }
  last_shm_capture_ms_ = now_ms;

  // Some compositors (e.g. mutter on dummy Xorg) emit continuous full-screen XDamage events
  // even when zero pixels changed. Compare row-by-row against the previous frame so idle
  // desktops truly drop to keepalive fps/bitrate instead of burning 30fps / ~2Mbps.
  bool content_dirty = xdamage_dirty;
  if (src_w > 0 && src_h > 0 && src_stride > 0) {
    const size_t row_bytes = std::min<size_t>(static_cast<size_t>(src_w) * 4U, static_cast<size_t>(src_stride));
    const size_t total_bytes = row_bytes * static_cast<size_t>(src_h);
    const bool need_alloc = !has_prev_frame_ || prev_frame_w_ != src_w || prev_frame_h_ != src_h ||
                            prev_frame_buf_.size() != total_bytes;
    if (need_alloc) {
      prev_frame_buf_.resize(total_bytes);
      for (uint32_t y = 0; y < src_h; ++y) {
        std::memcpy(prev_frame_buf_.data() + static_cast<size_t>(y) * row_bytes,
                    src_data + static_cast<size_t>(y) * static_cast<size_t>(src_stride),
                    row_bytes);
      }
      prev_frame_w_ = src_w;
      prev_frame_h_ = src_h;
      has_prev_frame_ = true;
      content_dirty = true;
    } else {
      bool changed = false;
      for (uint32_t y = 0; y < src_h; ++y) {
        const uint8_t* src_row = src_data + static_cast<size_t>(y) * static_cast<size_t>(src_stride);
        uint8_t* dst_row = prev_frame_buf_.data() + static_cast<size_t>(y) * row_bytes;
        if (!changed) {
          if (std::memcmp(src_row, dst_row, row_bytes) != 0) {
            changed = true;
            std::memcpy(dst_row, src_row, row_bytes);
          }
        } else {
          std::memcpy(dst_row, src_row, row_bytes);
        }
      }
      content_dirty = changed;
    }
  }

  out.data = src_data;
  out.stride = src_stride;
  out.width = src_w;
  out.height = src_h;
  out.dirty = content_dirty;
  return true;
}

void X11Backend::reset_cursor_tracking() {
  last_cur_x_ = -1;
  last_cur_y_ = -1;
  last_cur_hash_ = 0;
  last_cur_serial_ = 0;
  last_shape_check_ms_ = 0;
}

bool X11Backend::poll_cursor(uint32_t stream_w, uint32_t stream_h, CursorUpdate& out) {
  out = CursorUpdate{};
  if (!cap_dpy_ || active_disp_.width == 0 || active_disp_.height == 0 || stream_w == 0 || stream_h == 0) {
    return false;
  }

  Window ret_root = 0, ret_child = 0;
  int root_x = 0, root_y = 0, win_x = 0, win_y = 0;
  unsigned int mask = 0;
  if (!XQueryPointer(cap_dpy_, root_, &ret_root, &ret_child, &root_x, &root_y, &win_x, &win_y, &mask)) {
    return false;
  }

  int rel_x = root_x - active_disp_.x;
  int rel_y = root_y - active_disp_.y;
  bool inside = rel_x >= 0 && rel_y >= 0 &&
                rel_x < static_cast<int>(active_disp_.width) &&
                rel_y < static_cast<int>(active_disp_.height);

  int sx = std::clamp(static_cast<int>(std::llround(
                          static_cast<double>(rel_x) * static_cast<double>(stream_w) /
                          static_cast<double>(active_disp_.width))),
                      0, static_cast<int>(stream_w > 0 ? stream_w - 1 : 0));
  int sy = std::clamp(static_cast<int>(std::llround(
                          static_cast<double>(rel_y) * static_cast<double>(stream_h) /
                          static_cast<double>(active_disp_.height))),
                      0, static_cast<int>(stream_h > 0 ? stream_h - 1 : 0));

  bool pos_changed = (sx != last_cur_x_ || sy != last_cur_y_);
  bool shape_changed = false;
  uint64_t now_ms = steady_now_ms();

  if (use_xfixes_ && (last_cur_hash_ == 0 || now_ms - last_shape_check_ms_ >= 16)) {
    last_shape_check_ms_ = now_ms;
    XFixesCursorImage* img = XFixesGetCursorImage(cap_dpy_);
    if (img) {
      if (img->cursor_serial != last_cur_serial_ || last_cur_hash_ == 0) {
        last_cur_serial_ = img->cursor_serial;
        if (img->width > 0 && img->height > 0 && img->width <= 256 && img->height <= 256 && img->pixels) {
          size_t count = static_cast<size_t>(img->width) * static_cast<size_t>(img->height);
          std::vector<uint8_t> rgba(count * 4);
          for (size_t i = 0; i < count; ++i) {
            uint32_t argb = static_cast<uint32_t>(img->pixels[i]);
            uint8_t a = static_cast<uint8_t>((argb >> 24) & 0xFF);
            uint8_t r = static_cast<uint8_t>((argb >> 16) & 0xFF);
            uint8_t g = static_cast<uint8_t>((argb >> 8) & 0xFF);
            uint8_t b = static_cast<uint8_t>(argb & 0xFF);
            if (a > 0 && a < 255) {
              r = static_cast<uint8_t>(std::min<unsigned>(255, (static_cast<unsigned>(r) * 255U) / a));
              g = static_cast<uint8_t>(std::min<unsigned>(255, (static_cast<unsigned>(g) * 255U) / a));
              b = static_cast<uint8_t>(std::min<unsigned>(255, (static_cast<unsigned>(b) * 255U) / a));
            }
            rgba[i * 4 + 0] = r;
            rgba[i * 4 + 1] = g;
            rgba[i * 4 + 2] = b;
            rgba[i * 4 + 3] = a;
          }
          uint32_t h = fnv1a_hash(rgba.data(), rgba.size());
          if (h != last_cur_hash_) {
            last_cur_hash_ = h;
            last_cur_w_ = static_cast<uint16_t>(img->width);
            last_cur_h_ = static_cast<uint16_t>(img->height);
            last_cur_hot_x_ = static_cast<uint16_t>(std::min<unsigned>(img->xhot, img->width - 1));
            last_cur_hot_y_ = static_cast<uint16_t>(std::min<unsigned>(img->yhot, img->height - 1));
            out.rgba = std::move(rgba);
            shape_changed = true;
          }
        }
      }
      XFree(img);
    }
  }

  if (!pos_changed && !shape_changed) {
    return false;
  }

  last_cur_x_ = sx;
  last_cur_y_ = sy;
  out.visible = inside;
  out.position_changed = pos_changed;
  out.shape_changed = shape_changed;
  out.x = static_cast<uint16_t>(sx);
  out.y = static_cast<uint16_t>(sy);
  out.shape_w = last_cur_w_;
  out.shape_h = last_cur_h_;
  out.hot_x = last_cur_hot_x_;
  out.hot_y = last_cur_hot_y_;
  out.shape_hash = last_cur_hash_;
  return true;
}

bool X11Backend::map_stream_to_root(
    uint16_t sx, uint16_t sy, uint32_t sw, uint32_t sh, int& rx, int& ry) const {
  if (sw == 0 || sh == 0 || active_disp_.width == 0 || active_disp_.height == 0) {
    return false;
  }
  double nx = std::clamp(static_cast<double>(sx) / static_cast<double>(sw), 0.0, 1.0);
  double ny = std::clamp(static_cast<double>(sy) / static_cast<double>(sh), 0.0, 1.0);
  rx = active_disp_.x + static_cast<int>(std::llround(nx * static_cast<double>(active_disp_.width - 1)));
  ry = active_disp_.y + static_cast<int>(std::llround(ny * static_cast<double>(active_disp_.height - 1)));
  return true;
}

unsigned int X11Backend::resolve_x11_keycode_locked(uint16_t scancode, bool extended) const {
  if (inp_dpy_) {
    unsigned long sym = keymap::win_scancode_to_x11_keysym(scancode, extended);
    if (sym != 0UL) {
      KeyCode kc = XKeysymToKeycode(inp_dpy_, static_cast<KeySym>(sym));
      if (kc != 0) return static_cast<unsigned int>(kc);
    }
  }
  return keymap::win_scancode_to_x11_keycode(scancode, extended);
}

uint32_t X11Backend::keyboard_repeat_delay_ms() const {
  const int64_t now_ms = static_cast<int64_t>(steady_now_ms());
  std::lock_guard<std::mutex> lk(inp_mu_);
  if (last_repeat_delay_query_ms_ != 0 && (now_ms - last_repeat_delay_query_ms_) < 5000) {
    return cached_repeat_delay_ms_;
  }
  last_repeat_delay_query_ms_ = now_ms;
  if (!inp_dpy_) return cached_repeat_delay_ms_;
  XkbDescPtr desc = XkbAllocKeyboard();
  if (desc) {
    if (XkbGetControls(inp_dpy_, XkbRepeatKeysMask, desc) == Success && desc->ctrls) {
      const unsigned int d = desc->ctrls->repeat_delay;
      if (d >= 100U && d <= 5000U) {
        cached_repeat_delay_ms_ = static_cast<uint32_t>(d);
      }
    }
    XkbFreeKeyboard(desc, 0, True);
  }
  return cached_repeat_delay_ms_;
}

void X11Backend::inject_key_scancode(
    uint16_t scancode,
    bool is_down,
    bool extended,
    bool has_numlock,
    bool desired_numlock_on) {
  if (!inp_dpy_ || !use_xtest_) return;

  std::lock_guard<std::mutex> lk(inp_mu_);
  unsigned int kc = resolve_x11_keycode_locked(scancode, extended);
  if (kc == 0) return;
  if (has_numlock && is_down) {
    unsigned int numlock_mod = XkbKeysymToModifiers(inp_dpy_, XK_Num_Lock);
    if (numlock_mod == 0) {
      numlock_mod = Mod2Mask;
    }
    XkbStateRec st{};
    if (XkbGetState(inp_dpy_, XkbUseCoreKbd, &st) == Success) {
      const bool host_on = (st.locked_mods & numlock_mod) != 0;
      if (host_on != desired_numlock_on) {
        XkbLockModifiers(inp_dpy_, XkbUseCoreKbd, numlock_mod, desired_numlock_on ? numlock_mod : 0);
        XSync(inp_dpy_, False);
      }
    }
  }
  XTestFakeKeyEvent(inp_dpy_, kc, is_down ? True : False, CurrentTime);
  XFlush(inp_dpy_);
  if (is_down) {
    held_keys_.insert(kc);
  } else {
    held_keys_.erase(kc);
  }
}

void X11Backend::inject_mouse_move(uint16_t stream_x, uint16_t stream_y, uint32_t stream_w, uint32_t stream_h) {
  if (!inp_dpy_ || !use_xtest_) return;
  int rx = 0, ry = 0;
  if (!map_stream_to_root(stream_x, stream_y, stream_w, stream_h, rx, ry)) return;

  std::lock_guard<std::mutex> lk(inp_mu_);
  XTestFakeMotionEvent(inp_dpy_, -1, rx, ry, CurrentTime);
  XFlush(inp_dpy_);
}

void X11Backend::inject_mouse_button(
    uint8_t button, bool is_down, uint16_t stream_x, uint16_t stream_y, uint32_t stream_w, uint32_t stream_h) {
  if (!inp_dpy_ || !use_xtest_) return;
  unsigned int xbtn = wire_button_to_x11(button);
  if (xbtn == 0) return;

  int rx = 0, ry = 0;
  std::lock_guard<std::mutex> lk(inp_mu_);
  if (map_stream_to_root(stream_x, stream_y, stream_w, stream_h, rx, ry)) {
    XTestFakeMotionEvent(inp_dpy_, -1, rx, ry, CurrentTime);
  }
  XTestFakeButtonEvent(inp_dpy_, xbtn, is_down ? True : False, CurrentTime);
  XFlush(inp_dpy_);
  if (is_down) {
    held_buttons_.insert(xbtn);
  } else {
    held_buttons_.erase(xbtn);
  }
}

void X11Backend::inject_mouse_scroll(int16_t dx, int16_t dy) {
  if (!inp_dpy_ || !use_xtest_) return;
  std::lock_guard<std::mutex> lk(inp_mu_);

  scroll_accum_y_ += dy;
  scroll_accum_x_ += dx;
  constexpr int kStep = 120;

  auto fire = [&](unsigned int btn) {
    XTestFakeButtonEvent(inp_dpy_, btn, True, CurrentTime);
    XTestFakeButtonEvent(inp_dpy_, btn, False, CurrentTime);
  };
  int emitted = 0;
  while (scroll_accum_y_ >= kStep && emitted < 16) {
    fire(4);
    scroll_accum_y_ -= kStep;
    ++emitted;
  }
  while (scroll_accum_y_ <= -kStep && emitted < 16) {
    fire(5);
    scroll_accum_y_ += kStep;
    ++emitted;
  }
  while (scroll_accum_x_ <= -kStep && emitted < 16) {
    fire(6);
    scroll_accum_x_ += kStep;
    ++emitted;
  }
  while (scroll_accum_x_ >= kStep && emitted < 16) {
    fire(7);
    scroll_accum_x_ -= kStep;
    ++emitted;
  }
  if (emitted > 0) {
    XFlush(inp_dpy_);
  }
}

void X11Backend::inject_ascii_text(const std::string& utf8) {
  if (!inp_dpy_ || !use_xtest_ || utf8.empty()) return;
  std::lock_guard<std::mutex> lk(inp_mu_);
  KeyCode shift_kc = XKeysymToKeycode(inp_dpy_, XK_Shift_L);
  for (unsigned char ch : utf8) {
    KeySym sym = NoSymbol;
    bool need_shift = false;
    if (ch == '\n' || ch == '\r') {
      sym = XK_Return;
    } else if (ch == '\t') {
      sym = XK_Tab;
    } else if (ch >= 0x20 && ch <= 0x7E) {
      sym = static_cast<KeySym>(ch);
      if (ch >= 'A' && ch <= 'Z') {
        need_shift = true;
      } else if (std::strchr("~!@#$%^&*()_+{}|:\"<>?", static_cast<int>(ch)) != nullptr) {
        need_shift = true;
      }
    } else {
      continue;
    }
    KeyCode kc = XKeysymToKeycode(inp_dpy_, sym);
    if (kc == 0) continue;
    if (need_shift && shift_kc != 0) {
      XTestFakeKeyEvent(inp_dpy_, shift_kc, True, CurrentTime);
    }
    XTestFakeKeyEvent(inp_dpy_, kc, True, CurrentTime);
    XTestFakeKeyEvent(inp_dpy_, kc, False, CurrentTime);
    if (need_shift && shift_kc != 0) {
      XTestFakeKeyEvent(inp_dpy_, shift_kc, False, CurrentTime);
    }
  }
  XFlush(inp_dpy_);
}

bool X11Backend::is_focused_window_terminal() {
  if (!inp_dpy_) return false;
  std::lock_guard<std::mutex> lk(inp_mu_);
  Window cur = None;
  int revert_to = 0;
  XGetInputFocus(inp_dpy_, &cur, &revert_to);
  for (int depth = 0; depth < 8 && cur != None && cur != PointerRoot && cur != root_; ++depth) {
    XClassHint ch{};
    if (XGetClassHint(inp_dpy_, cur, &ch)) {
      bool hit = false;
      if (ch.res_name) {
        if (class_name_is_terminal(ch.res_name)) hit = true;
        XFree(ch.res_name);
      }
      if (ch.res_class) {
        if (class_name_is_terminal(ch.res_class)) hit = true;
        XFree(ch.res_class);
      }
      if (hit) return true;
    }
    Window root_ret = None, parent = None;
    Window* children = nullptr;
    unsigned int nchildren = 0;
    if (!XQueryTree(inp_dpy_, cur, &root_ret, &parent, &children, &nchildren)) break;
    if (children) XFree(children);
    cur = parent;
  }
  return false;
}

void X11Backend::inject_paste_shortcut() {
  if (!inp_dpy_ || !use_xtest_) return;
  const bool is_term = is_focused_window_terminal();
  std::lock_guard<std::mutex> lk(inp_mu_);
  KeyCode ctrl = XKeysymToKeycode(inp_dpy_, XK_Control_L);
  KeyCode shift = XKeysymToKeycode(inp_dpy_, XK_Shift_L);
  KeyCode v_key = XKeysymToKeycode(inp_dpy_, XK_v);
  if (ctrl == 0 || v_key == 0) return;

  XTestFakeKeyEvent(inp_dpy_, ctrl, True, CurrentTime);
  if (is_term && shift != 0) {
    XTestFakeKeyEvent(inp_dpy_, shift, True, CurrentTime);
  }
  XTestFakeKeyEvent(inp_dpy_, v_key, True, CurrentTime);
  XTestFakeKeyEvent(inp_dpy_, v_key, False, CurrentTime);
  if (is_term && shift != 0) {
    XTestFakeKeyEvent(inp_dpy_, shift, False, CurrentTime);
  }
  XTestFakeKeyEvent(inp_dpy_, ctrl, False, CurrentTime);
  XFlush(inp_dpy_);
}

void X11Backend::inject_special_action(uint8_t action) {
  if (!inp_dpy_ || !use_xtest_) return;
  if (action == 1) {
    std::lock_guard<std::mutex> lk(inp_mu_);
    unsigned int kc = resolve_x11_keycode_locked(0x5B, true);
    if (kc) {
      XTestFakeKeyEvent(inp_dpy_, kc, True, CurrentTime);
      XTestFakeKeyEvent(inp_dpy_, kc, False, CurrentTime);
      XFlush(inp_dpy_);
    }
  } else if (action == 2) {
    std::lock_guard<std::mutex> lk(inp_mu_);
    unsigned int ctrl = resolve_x11_keycode_locked(0x1D, false);
    unsigned int alt = resolve_x11_keycode_locked(0x38, false);
    unsigned int del = resolve_x11_keycode_locked(0x53, true);
    if (ctrl && alt && del) {
      XTestFakeKeyEvent(inp_dpy_, ctrl, True, CurrentTime);
      XTestFakeKeyEvent(inp_dpy_, alt, True, CurrentTime);
      XTestFakeKeyEvent(inp_dpy_, del, True, CurrentTime);
      XTestFakeKeyEvent(inp_dpy_, del, False, CurrentTime);
      XTestFakeKeyEvent(inp_dpy_, alt, False, CurrentTime);
      XTestFakeKeyEvent(inp_dpy_, ctrl, False, CurrentTime);
      XFlush(inp_dpy_);
    }
  }
}

void X11Backend::release_all_held_inputs() {
  if (!inp_dpy_ || !use_xtest_) return;
  std::lock_guard<std::mutex> lk(inp_mu_);
  for (unsigned int btn : held_buttons_) {
    XTestFakeButtonEvent(inp_dpy_, btn, False, CurrentTime);
  }
  held_buttons_.clear();
  for (unsigned int kc : held_keys_) {
    XTestFakeKeyEvent(inp_dpy_, kc, False, CurrentTime);
  }
  held_keys_.clear();
  XFlush(inp_dpy_);
}

int X11Backend::x11_fd() const {
  return cap_dpy_ ? ConnectionNumber(cap_dpy_) : -1;
}

}  // namespace ldq::linux_streamer
