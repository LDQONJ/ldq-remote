#include "privacy_config.hpp"
#include "vdd_keeper_protocol.hpp"
#include "wayland_mutter_backend.hpp"

#include <algorithm>
#include <atomic>
#include <cerrno>
#include <chrono>
#include <condition_variable>
#include <csignal>
#include <cstdarg>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <fcntl.h>
#include <functional>
#include <memory>
#include <mutex>
#include <poll.h>
#include <shared_mutex>
#include <sstream>
#include <string>
#include <sys/file.h>
#include <sys/mman.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/syscall.h>
#include <sys/un.h>
#include <thread>
#include <unistd.h>
#include <vector>

#ifndef MFD_CLOEXEC
#define MFD_CLOEXEC 0x0001U
#endif

namespace {

using Clock = std::chrono::steady_clock;
using namespace ldq::linux_streamer;
namespace proto = ldq::vdd_keeper;

std::mutex g_log_mu;
FILE* g_log_fp = nullptr;
std::atomic<bool> g_sig_stop{false};

void open_log_file() {
  const std::string path = proto::log_path();
  std::filesystem::path p(path);
  if (p.has_parent_path()) {
    (void)proto::ensure_private_dir(p.parent_path().string());
  }
  struct stat st{};
  int flags = O_WRONLY | O_CREAT | O_APPEND | O_CLOEXEC;
  if (::stat(path.c_str(), &st) == 0 && st.st_size > 2 * 1024 * 1024) {
    flags = O_WRONLY | O_CREAT | O_TRUNC | O_CLOEXEC;
  }
  int fd = ::open(path.c_str(), flags, 0600);
  if (fd >= 0) {
    (void)::chmod(path.c_str(), 0600);
    // Redirect stdout/stderr into vdd-keeper.log (dup2 clears CLOEXEC on fd 1/2) so
    // WaylandMutterBackend and child ldq-privacy-curtain diagnostics are preserved.
    (void)::dup2(fd, STDOUT_FILENO);
    (void)::dup2(fd, STDERR_FILENO);
    std::setvbuf(stdout, nullptr, _IONBF, 0);
    std::setvbuf(stderr, nullptr, _IONBF, 0);
    g_log_fp = ::fdopen(fd, "a");
    if (!g_log_fp) {
      ::close(fd);
    }
  }
}

void logf(const char* fmt, ...) {
  char msg[1024]{};
  va_list ap;
  va_start(ap, fmt);
  std::vsnprintf(msg, sizeof(msg), fmt, ap);
  va_end(ap);

  const auto now = std::chrono::system_clock::now();
  const std::time_t t = std::chrono::system_clock::to_time_t(now);
  struct tm tmb{};
  localtime_r(&t, &tmb);
  char ts[32]{};
  std::strftime(ts, sizeof(ts), "%Y-%m-%d %H:%M:%S", &tmb);

  std::lock_guard<std::mutex> lk(g_log_mu);
  if (g_log_fp) {
    std::fprintf(g_log_fp, "%s [vdd-keeper] %s\n", ts, msg);
    std::fflush(g_log_fp);
  }
}

void on_signal(int) {
  g_sig_stop.store(true);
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
      default:
        if (static_cast<unsigned char>(c) >= 0x20) out.push_back(c);
        break;
    }
  }
  return out;
}

std::string serialize_display_descriptor(const DisplayDescriptor& d) {
  std::ostringstream oss;
  oss << "{\"id\":\"" << json_escape(d.id)
      << "\",\"name\":\"" << json_escape(d.name)
      << "\",\"isPrimary\":" << (d.is_primary ? "true" : "false")
      << ",\"x\":" << d.x << ",\"y\":" << d.y
      << ",\"width\":" << d.width << ",\"height\":" << d.height
      << ",\"nativeWidth\":" << d.native_width << ",\"nativeHeight\":" << d.native_height
      << ",\"refreshRate\":" << d.refresh_hz
      << ",\"scalePercent\":" << d.scale_percent
      << ",\"nativeScalePercent\":" << d.native_scale_percent
      << ",\"modes\":[";
  for (size_t m = 0; m < d.modes.size(); ++m) {
    if (m > 0) oss << ',';
    oss << "{\"w\":" << d.modes[m].width << ",\"h\":" << d.modes[m].height
        << ",\"hz\":" << d.modes[m].refresh_hz << "}";
  }
  oss << "]}";
  return oss.str();
}

std::vector<std::string> split_ws(const std::string& line) {
  std::vector<std::string> out;
  size_t i = 0;
  while (i < line.size()) {
    while (i < line.size() && (line[i] == ' ' || line[i] == '\t')) ++i;
    if (i >= line.size()) break;
    size_t start = i;
    while (i < line.size() && line[i] != ' ' && line[i] != '\t') ++i;
    out.push_back(line.substr(start, i - start));
  }
  return out;
}

int create_memfd_compat(const char* name) {
#ifdef SYS_memfd_create
  return static_cast<int>(::syscall(SYS_memfd_create, name, MFD_CLOEXEC));
#else
  (void)name;
  errno = ENOSYS;
  return -1;
#endif
}

void lock_session_and_wait() {
  int rc = std::system("loginctl lock-session 2>/dev/null || true");
  logf("loginctl lock-session -> rc=%d", rc);
  std::this_thread::sleep_for(std::chrono::milliseconds(300));
}

struct SessionPolicy {
  bool privacy = false;
  bool curtain = false;
  bool extend = false;
  bool lock_on_disconnect = false;
  uint32_t grace_ms = proto::kDefaultGraceMs;
  uint32_t req_w = 0;
  uint32_t req_h = 0;
  uint32_t req_fps = 0;
};

class KeeperCore {
 public:
  KeeperCore() = default;
  ~KeeperCore() { shutdown_and_release(true); }

  bool stop_requested() const { return stop_.load() || g_sig_stop.load(); }

  void request_stop() {
    {
      std::lock_guard<std::mutex> lk(mu_);
      stop_.store(true);
    }
    cv_.notify_all();
    pump_cv_.notify_all();
  }

  void start_threads() {
    watchdog_thread_ = std::thread([this]() { watchdog_loop(); });
    pump_thread_ = std::thread([this]() { capture_pump_loop(); });
  }

  void stop_threads() {
    request_stop();
    if (pump_thread_.joinable()) pump_thread_.join();
    if (watchdog_thread_.joinable()) watchdog_thread_.join();
  }

  uint64_t claim_owner() {
    bool wake_pump = false;
    uint64_t id = 0;
    {
      std::lock_guard<std::mutex> lk(mu_);
      id = next_conn_id_++;
      owner_conn_id_ = id;
      owner_connected_ = true;
      has_grace_deadline_ = false;
      has_hold_until_ = false;
      last_activity_ = Clock::now();
      wake_pump = true;
      logf("owner claimed conn=%llu (active=%d vconn=%s)",
           static_cast<unsigned long long>(id),
           virtual_active_ ? 1 : 0,
           vconn_.c_str());
    }
    {
      std::shared_lock<std::shared_mutex> blk(backend_rw_);
      if (backend_open_.load()) {
        backend_.set_capture_paused(false);
        backend_.reset_cursor_tracking();
      }
    }
    if (wake_pump) pump_cv_.notify_all();
    cv_.notify_all();
    return id;
  }

  void on_owner_disconnected(uint64_t conn_id) {
    bool release_now = false;
    bool keep_lock_standby = false;
    {
      std::shared_lock<std::shared_mutex> blk(backend_rw_);
      keep_lock_standby = backend_open_.load() && (backend_.is_session_locked() || backend_.is_session_lost());
    }
    {
      std::lock_guard<std::mutex> lk(mu_);
      if (!owner_connected_ || owner_conn_id_ != conn_id) {
        return;
      }
      owner_connected_ = false;
      owner_conn_id_ = 0;
      last_activity_ = Clock::now();

      if (keep_lock_standby) {
        has_grace_deadline_ = false;
        has_hold_until_ = false;
        virtual_active_ = false;
        curtain_visible_ = false;
        vconn_.clear();
        logf("owner conn=%llu disconnected while compositor locked/lost; entering quiet standby",
             static_cast<unsigned long long>(conn_id));
      } else {
        const bool has_live_hold = has_hold_until_ && hold_until_ > last_activity_;
        const bool need_hold = virtual_active_ || (policy_.lock_on_disconnect && !policy_.extend) || has_live_hold;
        if (need_hold) {
          auto deadline = last_activity_ + std::chrono::milliseconds(policy_.grace_ms);
          if (has_live_hold && hold_until_ > deadline) {
            deadline = hold_until_;
          }
          grace_deadline_ = deadline;
          has_grace_deadline_ = true;
          const auto wait_ms =
              std::chrono::duration_cast<std::chrono::milliseconds>(deadline - last_activity_).count();
          logf("owner conn=%llu disconnected; entering grace hold %lldms (active=%d privacy=%d extend=%d lock=%d)",
               static_cast<unsigned long long>(conn_id), static_cast<long long>(wait_ms),
               virtual_active_ ? 1 : 0, policy_.privacy ? 1 : 0,
               policy_.extend ? 1 : 0, policy_.lock_on_disconnect ? 1 : 0);
        } else {
          has_grace_deadline_ = false;
          release_now = backend_open_.load();
          logf("owner conn=%llu disconnected (no virtual display; releasing immediately=%d)",
               static_cast<unsigned long long>(conn_id), release_now ? 1 : 0);
        }
      }
    }
    {
      std::unique_lock<std::shared_mutex> blk(backend_rw_);
      bool still_unowned = false;
      {
        std::lock_guard<std::mutex> slk(mu_);
        still_unowned = !owner_connected_;
      }
      if (still_unowned) {
        if (keep_lock_standby) {
          // Handled below under op_mu_ -> sync_backend_lock_state_locked().
        } else if (backend_open_.load()) {
          backend_.release_all_held_inputs();
          backend_.stop_native_clipboard();
          backend_.set_capture_paused(true);
        }
      }
    }
    if (keep_lock_standby) {
      std::lock_guard<std::mutex> olk(op_mu_);
      bool still_unowned = false;
      {
        std::lock_guard<std::mutex> slk(mu_);
        still_unowned = !owner_connected_;
      }
      if (still_unowned) {
        sync_backend_lock_state_locked();
      }
    }
    if (release_now) {
      std::lock_guard<std::mutex> olk(op_mu_);
      bool still_unowned = false;
      {
        std::lock_guard<std::mutex> slk(mu_);
        still_unowned = !owner_connected_ && !has_grace_deadline_ && !virtual_active_;
      }
      if (still_unowned) {
        release_locked(false);
      }
    }
    cv_.notify_all();
    pump_cv_.notify_all();
  }

  bool can_control(uint64_t conn_id) {
    std::lock_guard<std::mutex> lk(mu_);
    return !owner_connected_ || owner_conn_id_ == conn_id;
  }

  std::string format_status() {
    std::lock_guard<std::mutex> lk(mu_);
    int64_t hold_left = 0;
    const auto now = Clock::now();
    if (has_hold_until_ && hold_until_ > now) {
      hold_left = std::chrono::duration_cast<std::chrono::milliseconds>(hold_until_ - now).count();
    } else if (has_grace_deadline_ && grace_deadline_ > now) {
      hold_left = std::chrono::duration_cast<std::chrono::milliseconds>(grace_deadline_ - now).count();
    }
    const bool open = backend_open_.load();
    const bool locked = open && backend_.is_session_locked();
    const char* mode = !open ? "none" : (locked ? "locked" : (virtual_active_ ? "virtual" : "physical"));
    char buf[416]{};
    std::snprintf(
        buf, sizeof(buf),
        "OK ver=%d pid=%lu sid=%u active=%d index=%d owner=%d privacy=%d curtain=%d extend=%d lock=%d locked=%d hold_ms=%lld req_w=%u req_h=%u req_fps=%u mode=%s vconn=%s\n",
        proto::kProtocolVersion,
        static_cast<unsigned long>(::getpid()),
        static_cast<unsigned int>(::getuid()),
        virtual_active_ ? 1 : 0,
        virtual_active_ ? 0 : -1,
        owner_connected_ ? 1 : 0,
        policy_.privacy ? 1 : 0,
        curtain_visible_ ? 1 : 0,
        policy_.extend ? 1 : 0,
        policy_.lock_on_disconnect ? 1 : 0,
        locked ? 1 : 0,
        static_cast<long long>(hold_left),
        policy_.req_w,
        policy_.req_h,
        policy_.req_fps,
        mode,
        vconn_.empty() ? "-" : vconn_.c_str());
    return buf;
  }

  std::string cmd_stream_open() {
    std::lock_guard<std::mutex> olk(op_mu_);
    sync_backend_lock_state_locked();
    if (backend_open_.load()) {
      bool locked = false;
      bool cooldown = false;
      bool lost = false;
      bool settled = false;
      bool alive = false;
      {
        std::shared_lock<std::shared_mutex> blk(backend_rw_);
        locked = backend_.is_session_locked();
        cooldown = backend_.is_in_lock_cooldown();
        lost = backend_.is_session_lost();
        settled = backend_.is_unlock_settled();
        alive = backend_.is_alive();
      }
      if (locked || cooldown) {
        return "ERR code=session_locked\n";
      }
      if (lost) {
        if (!settled) {
          return "ERR code=session_settling\n";
        }
        std::unique_lock<std::shared_mutex> blk(backend_rw_);
        backend_.reset_after_session_loss();
        loss_cleaned_ = false;
        logf("STREAM_OPEN resumed after unlock without tearing down backend");
        return "OK backend=wayland-mutter reused=1\n";
      }
      if (alive) {
        return "OK backend=wayland-mutter reused=1\n";
      }
    }
    bool ok = false;
    bool open_locked = false;
    {
      std::unique_lock<std::shared_mutex> blk(backend_rw_);
      backend_.set_stay_open_when_locked(true);
      backend_.set_display_backup_path(proto::backup_path());
      ok = backend_.open();
      backend_open_.store(ok);
      loss_cleaned_ = false;
      if (ok) {
        open_locked = backend_.is_session_locked();
        backend_.set_capture_paused(open_locked);
      } else {
        open_locked = backend_.was_open_failed_locked();
      }
    }
    if (!ok) {
      if (open_locked) {
        logf("STREAM_OPEN skipped: session locked");
        return "ERR code=session_locked\n";
      }
      logf("STREAM_OPEN failed: Mutter Wayland backend unavailable");
      return "ERR code=unavailable\n";
    }
    if (open_locked) {
      logf("STREAM_OPEN deferred: session locked (standing by for unlock)");
      return "ERR code=session_locked\n";
    }
    logf("STREAM_OPEN ready (wayland-mutter)");
    return "OK backend=wayland-mutter reused=0\n";
  }

  std::string cmd_stream_config(const std::string& line) {
    // STREAM_CONFIG <disp_or_-> <use_vdd> <has_ov> <ov_w> <ov_h> <req_w> <req_h> <scale_pct> <fps> <privacy>
    auto toks = split_ws(line);
    if (toks.size() < 11) {
      return "ERR code=bad_args\n";
    }
    std::string disp_id = (toks[1] == "-") ? "" : toks[1];
    bool use_vdd = (toks[2] == "1");
    bool has_ov = (toks[3] == "1");
    uint32_t ov_w = static_cast<uint32_t>(std::strtoul(toks[4].c_str(), nullptr, 10));
    uint32_t ov_h = static_cast<uint32_t>(std::strtoul(toks[5].c_str(), nullptr, 10));
    uint32_t req_w = static_cast<uint32_t>(std::strtoul(toks[6].c_str(), nullptr, 10));
    uint32_t req_h = static_cast<uint32_t>(std::strtoul(toks[7].c_str(), nullptr, 10));
    int scale_pct = std::atoi(toks[8].c_str());
    uint32_t fps = static_cast<uint32_t>(std::strtoul(toks[9].c_str(), nullptr, 10));
    bool privacy = (toks[10] == "1");

    std::lock_guard<std::mutex> olk(op_mu_);
    if (!backend_open_.load()) {
      return "ERR code=not_open\n";
    }
    sync_backend_lock_state_locked();
    {
      bool locked = false;
      bool cooldown = false;
      bool lost = false;
      bool settled = false;
      {
        std::shared_lock<std::shared_mutex> blk(backend_rw_);
        locked = backend_.is_session_locked();
        cooldown = backend_.is_in_lock_cooldown();
        lost = backend_.is_session_lost();
        settled = backend_.is_unlock_settled();
      }
      if (locked || cooldown) {
        return "ERR code=session_locked\n";
      }
      if (lost) {
        if (!settled) {
          return "ERR code=session_settling\n";
        }
        std::unique_lock<std::shared_mutex> blk(backend_rw_);
        backend_.reset_after_session_loss();
        loss_cleaned_ = false;
      }
    }

    uint32_t out_w = 0, out_h = 0;
    bool out_virt = false;
    bool ok = false;
    bool err_locked = false;
    DisplayDescriptor active_disp{};
    bool curtain_vis = false;
    bool virt_sess = false;
    std::string vconn;
    {
      std::unique_lock<std::shared_mutex> blk(backend_rw_);
      backend_.set_capture_paused(false);
      backend_.set_privacy_screen(use_vdd && privacy);
      ok = backend_.configure_stream(
          disp_id, use_vdd, has_ov, ov_w, ov_h, req_w, req_h, scale_pct, fps, out_w, out_h, out_virt);
      if (ok) {
        active_disp = backend_.active_display();
        curtain_vis = backend_.is_curtain_visible();
        virt_sess = backend_.is_virtual_session_active();
        vconn = backend_.virtual_connector();
      } else {
        err_locked = backend_.is_session_locked() || backend_.last_error_was_locked();
      }
    }
    if (!ok) {
      if (err_locked) {
        sync_backend_lock_state_locked();
        logf("STREAM_CONFIG deferred: session locked/inhibited");
        return "ERR code=session_locked\n";
      }
      logf("STREAM_CONFIG failed (disp=%s vdd=%d req=%ux%u scale=%d privacy=%d)",
           disp_id.c_str(), use_vdd ? 1 : 0, req_w, req_h, scale_pct, privacy ? 1 : 0);
      return "ERR code=config_failed\n";
    }
    loss_cleaned_ = false;

    uint32_t shm_gen = 0;
    if (!ensure_frame_shm(active_disp.width, active_disp.height, shm_gen)) {
      return "ERR code=shm_failed\n";
    }

    {
      std::lock_guard<std::mutex> slk(mu_);
      virtual_active_ = virt_sess || out_virt;
      curtain_visible_ = curtain_vis;
      vconn_ = vconn;
      active_disp_w_ = active_disp.width;
      active_disp_h_ = active_disp.height;
      policy_.privacy = use_vdd && privacy;
      policy_.req_w = req_w;
      policy_.req_h = req_h;
      policy_.req_fps = fps;
      last_activity_ = Clock::now();
    }
    pump_cv_.notify_all();

    char buf[192]{};
    std::snprintf(buf, sizeof(buf), "OK w=%u h=%u virt=%d shm_gen=%u disp_w=%u disp_h=%u\n",
                  out_w, out_h, out_virt ? 1 : 0, shm_gen, active_disp.width, active_disp.height);
    return buf;
  }

  std::string cmd_get_frame_shm(int& out_fd) {
    out_fd = -1;
    std::lock_guard<std::mutex> lk(shm_mu_);
    if (shm_fd_ < 0 || !shm_ptr_) {
      return "ERR code=no_shm\n";
    }
    out_fd = ::dup(shm_fd_);
    if (out_fd < 0) {
      return "ERR code=dup_failed\n";
    }
    char buf[160]{};
    std::snprintf(buf, sizeof(buf), "OK gen=%u size=%zu w=%u h=%u stride=%u\n",
                  shm_gen_, shm_size_, shm_w_, shm_h_, shm_stride_);
    return buf;
  }

  std::string cmd_set_policy(const std::string& line) {
    std::lock_guard<std::mutex> lk(mu_);
    uint32_t v = 0;
    if (proto::parse_kv_uint(line, "privacy", v)) policy_.privacy = (v != 0);
    if (proto::parse_kv_uint(line, "curtain", v)) policy_.curtain = (v != 0);
    if (proto::parse_kv_uint(line, "extend", v)) policy_.extend = (v != 0);
    if (proto::parse_kv_uint(line, "lock", v)) policy_.lock_on_disconnect = (v != 0);
    if (proto::parse_kv_uint(line, "grace_ms", v)) policy_.grace_ms = std::min<uint32_t>(v, proto::kMaxHoldMs);
    if (proto::parse_kv_uint(line, "w", v)) policy_.req_w = v;
    if (proto::parse_kv_uint(line, "h", v)) policy_.req_h = v;
    if (proto::parse_kv_uint(line, "fps", v)) policy_.req_fps = v;
    last_activity_ = Clock::now();
    return "OK\n";
  }

  std::string cmd_hold(uint32_t ms) {
    ms = std::clamp<uint32_t>(ms, 1000, proto::kMaxHoldMs);
    std::lock_guard<std::mutex> lk(mu_);
    const auto now = Clock::now();
    const auto target = now + std::chrono::milliseconds(ms);
    if (!has_hold_until_ || target > hold_until_) {
      hold_until_ = target;
      has_hold_until_ = true;
    }
    if (!owner_connected_ && (has_grace_deadline_ || virtual_active_) && hold_until_ > grace_deadline_) {
      grace_deadline_ = hold_until_;
      has_grace_deadline_ = true;
    }
    last_activity_ = now;
    const auto left = std::chrono::duration_cast<std::chrono::milliseconds>(hold_until_ - now).count();
    logf("HOLD requested=%ums -> hold_ms=%lld (active=%d owner=%d)",
         static_cast<unsigned>(ms), static_cast<long long>(left),
         virtual_active_ ? 1 : 0, owner_connected_ ? 1 : 0);
    cv_.notify_all();
    char buf[96]{};
    std::snprintf(buf, sizeof(buf), "OK hold_ms=%lld\n", static_cast<long long>(left));
    return buf;
  }

  std::string cmd_tick_privacy() {
    std::lock_guard<std::mutex> olk(op_mu_);
    bool curtain_vis = false;
    {
      std::unique_lock<std::shared_mutex> blk(backend_rw_);
      if (!backend_open_.load()) return "OK\n";
      backend_.tick_privacy();
      curtain_vis = backend_.is_curtain_visible();
    }
    {
      std::lock_guard<std::mutex> slk(mu_);
      curtain_visible_ = curtain_vis;
    }
    return "OK\n";
  }

  std::string cmd_set_privacy(bool enabled) {
    std::lock_guard<std::mutex> olk(op_mu_);
    {
      std::unique_lock<std::shared_mutex> blk(backend_rw_);
      if (backend_open_.load()) {
        backend_.set_privacy_screen(enabled);
      }
    }
    {
      std::lock_guard<std::mutex> slk(mu_);
      policy_.privacy = enabled;
    }
    return "OK\n";
  }

  std::string cmd_enum_displays() {
    std::lock_guard<std::mutex> olk(op_mu_);
    std::vector<DisplayDescriptor> list;
    {
      std::shared_lock<std::shared_mutex> blk(backend_rw_);
      if (!backend_open_.load()) return "ERR code=not_open\n";
      list = backend_.enumerate_displays();
    }
    std::ostringstream oss;
    oss << "OK [";
    for (size_t i = 0; i < list.size(); ++i) {
      if (i > 0) oss << ',';
      oss << serialize_display_descriptor(list[i]);
    }
    oss << "]\n";
    return oss.str();
  }

  std::string cmd_active_display() {
    std::lock_guard<std::mutex> olk(op_mu_);
    DisplayDescriptor d;
    bool virt = false;
    {
      std::shared_lock<std::shared_mutex> blk(backend_rw_);
      if (!backend_open_.load()) return "ERR code=not_open\n";
      d = backend_.active_display();
      virt = backend_.is_virtual_session_active();
    }
    return "OK virt=" + std::string(virt ? "1" : "0") + " " + serialize_display_descriptor(d) + "\n";
  }

  std::string cmd_cursor_metrics() {
    std::shared_lock<std::shared_mutex> blk(backend_rw_);
    if (!backend_open_.load()) return "ERR code=not_open\n";
    CursorMetrics cm = backend_.query_cursor_metrics();
    char buf[96]{};
    std::snprintf(buf, sizeof(buf), "OK ref=%u scale=%u\n",
                  static_cast<unsigned>(cm.ref_height_px), static_cast<unsigned>(cm.scale_percent));
    return buf;
  }

  std::string cmd_is_alive() {
    std::shared_lock<std::shared_mutex> blk(backend_rw_);
    if (!backend_open_.load()) return "OK alive=0\n";
    if (backend_.is_session_locked()) return "OK alive=0 locked=1\n";
    if (backend_.is_session_lost()) return "OK alive=0 lost=1\n";
    return backend_.is_alive() ? "OK alive=1\n" : "OK alive=0\n";
  }

  std::string cmd_input(const std::string& cmd, const std::vector<std::string>& toks) {
    std::shared_lock<std::shared_mutex> blk(backend_rw_);
    if (!backend_open_.load()) return "ERR code=not_open\n";

    if (cmd == "KEY" && toks.size() >= 6) {
      backend_.inject_key_scancode(
          static_cast<uint16_t>(std::strtoul(toks[1].c_str(), nullptr, 10)),
          toks[2] == "1",
          toks[3] == "1",
          toks[4] == "1",
          toks[5] == "1");
      return "OK\n";
    }
    if (cmd == "MOUSE_MOVE" && toks.size() >= 5) {
      backend_.inject_mouse_move(
          static_cast<uint16_t>(std::strtoul(toks[1].c_str(), nullptr, 10)),
          static_cast<uint16_t>(std::strtoul(toks[2].c_str(), nullptr, 10)),
          static_cast<uint32_t>(std::strtoul(toks[3].c_str(), nullptr, 10)),
          static_cast<uint32_t>(std::strtoul(toks[4].c_str(), nullptr, 10)));
      return "OK\n";
    }
    if (cmd == "MOUSE_BTN" && toks.size() >= 7) {
      backend_.inject_mouse_button(
          static_cast<uint8_t>(std::strtoul(toks[1].c_str(), nullptr, 10)),
          toks[2] == "1",
          static_cast<uint16_t>(std::strtoul(toks[3].c_str(), nullptr, 10)),
          static_cast<uint16_t>(std::strtoul(toks[4].c_str(), nullptr, 10)),
          static_cast<uint32_t>(std::strtoul(toks[5].c_str(), nullptr, 10)),
          static_cast<uint32_t>(std::strtoul(toks[6].c_str(), nullptr, 10)));
      return "OK\n";
    }
    if (cmd == "MOUSE_SCROLL" && toks.size() >= 3) {
      backend_.inject_mouse_scroll(
          static_cast<int16_t>(std::atoi(toks[1].c_str())),
          static_cast<int16_t>(std::atoi(toks[2].c_str())));
      return "OK\n";
    }
    if (cmd == "ASCII_TEXT" && toks.size() >= 2) {
      std::string utf8;
      if (!proto::base64_decode(toks[1], utf8)) return "ERR code=bad_b64\n";
      backend_.inject_ascii_text(utf8);
      return "OK\n";
    }
    if (cmd == "UNICODE_TEXT" && toks.size() >= 2) {
      std::string utf8;
      if (!proto::base64_decode(toks[1], utf8)) return "ERR code=bad_b64\n";
      bool ok = backend_.inject_unicode_text(utf8);
      return ok ? "OK 1\n" : "OK 0\n";
    }
    if (cmd == "PASTE_SHORTCUT") {
      backend_.inject_paste_shortcut();
      return "OK\n";
    }
    if (cmd == "SPECIAL" && toks.size() >= 2) {
      backend_.inject_special_action(static_cast<uint8_t>(std::strtoul(toks[1].c_str(), nullptr, 10)));
      return "OK\n";
    }
    if (cmd == "RELEASE_INPUTS") {
      backend_.release_all_held_inputs();
      return "OK\n";
    }
    if (cmd == "CLIP_START") {
      bool ok = backend_.start_native_clipboard([this](const std::string& utf8) {
        std::lock_guard<std::mutex> clk(clip_mu_);
        local_clip_text_ = utf8;
        ++local_clip_gen_;
      });
      return ok ? "OK 1\n" : "OK 0\n";
    }
    if (cmd == "CLIP_STOP") {
      backend_.stop_native_clipboard();
      return "OK\n";
    }
    if (cmd == "CLIP_SET" && toks.size() >= 2) {
      std::string utf8;
      if (!proto::base64_decode(toks[1], utf8)) return "ERR code=bad_b64\n";
      backend_.apply_remote_clipboard(utf8);
      return "OK\n";
    }
    if (cmd == "CLIP_PASTE_UNICODE" && toks.size() >= 2) {
      std::string utf8;
      if (!proto::base64_decode(toks[1], utf8)) return "ERR code=bad_b64\n";
      backend_.paste_unicode_via_native_clipboard(utf8);
      return "OK\n";
    }
    if (cmd == "CLIP_POLL" && toks.size() >= 2) {
      uint64_t since = std::strtoull(toks[1].c_str(), nullptr, 10);
      std::lock_guard<std::mutex> clk(clip_mu_);
      if (local_clip_gen_ > since && !local_clip_text_.empty()) {
        return "OK " + std::to_string(local_clip_gen_) + " " + proto::base64_encode(local_clip_text_) + "\n";
      }
      return "OK " + std::to_string(local_clip_gen_) + " -\n";
    }
    if (cmd == "RESET_CURSOR") {
      backend_.reset_cursor_tracking();
      return "OK\n";
    }
    return "ERR code=bad_args\n";
  }

  std::string cmd_release() {
    std::lock_guard<std::mutex> olk(op_mu_);
    release_locked(false);
    return "OK\n";
  }

  std::string cmd_lock_and_release() {
    std::lock_guard<std::mutex> olk(op_mu_);
    release_locked(true);
    return "OK\n";
  }

  void shutdown_and_release(bool from_shutdown) {
    std::lock_guard<std::mutex> olk(op_mu_);
    (void)from_shutdown;
    release_locked(false);
    release_frame_shm();
  }

 private:
  bool ensure_frame_shm(uint32_t w, uint32_t h, uint32_t& out_gen) {
    const uint32_t safe_w = std::max<uint32_t>(1, w);
    const uint32_t safe_h = std::max<uint32_t>(1, h);
    const uint32_t stride = safe_w * 4;
    const size_t slot_bytes = static_cast<size_t>(stride) * safe_h;
    const size_t total_bytes = proto::calc_shm_total_bytes(slot_bytes);

    std::lock_guard<std::mutex> lk(shm_mu_);
    if (shm_fd_ >= 0 && shm_ptr_ && shm_w_ == safe_w && shm_h_ == safe_h && shm_stride_ == stride) {
      out_gen = shm_gen_;
      return true;
    }

    if (shm_ptr_) {
      ::munmap(shm_ptr_, shm_size_);
      shm_ptr_ = nullptr;
      shm_size_ = 0;
    }
    if (shm_fd_ >= 0) {
      ::close(shm_fd_);
      shm_fd_ = -1;
    }

    int fd = create_memfd_compat("ldq-vdd-frame");
    if (fd < 0) {
      logf("memfd_create failed errno=%d", errno);
      return false;
    }
    if (::ftruncate(fd, static_cast<off_t>(total_bytes)) != 0) {
      logf("ftruncate(%zu) failed errno=%d", total_bytes, errno);
      ::close(fd);
      return false;
    }
    void* ptr = ::mmap(nullptr, total_bytes, PROT_READ | PROT_WRITE, MAP_SHARED, fd, 0);
    if (ptr == MAP_FAILED) {
      logf("mmap(%zu) failed errno=%d", total_bytes, errno);
      ::close(fd);
      return false;
    }

    std::memset(ptr, 0, sizeof(proto::ShmFrameHeader));
    auto* hdr = static_cast<proto::ShmFrameHeader*>(ptr);
    hdr->magic = proto::kShmMagic;
    hdr->version = proto::kShmVersion;
    hdr->width = safe_w;
    hdr->height = safe_h;
    hdr->stride = stride;
    hdr->slot_bytes = static_cast<uint32_t>(slot_bytes);
    hdr->slot0_offset = static_cast<uint32_t>(proto::calc_shm_slot0_offset());
    hdr->slot1_offset = static_cast<uint32_t>(hdr->slot0_offset + proto::align_up_64(slot_bytes));
    hdr->active_slot.store(0, std::memory_order_relaxed);
    hdr->frame_seq.store(0, std::memory_order_relaxed);
    hdr->slot_seq[0].store(0, std::memory_order_relaxed);
    hdr->slot_seq[1].store(0, std::memory_order_relaxed);
    hdr->cur_seq.store(0, std::memory_order_relaxed);

    shm_fd_ = fd;
    shm_ptr_ = ptr;
    shm_size_ = total_bytes;
    shm_w_ = safe_w;
    shm_h_ = safe_h;
    shm_stride_ = stride;
    out_gen = ++shm_gen_;
    return true;
  }

  void release_frame_shm() {
    std::lock_guard<std::mutex> lk(shm_mu_);
    if (shm_ptr_) {
      ::munmap(shm_ptr_, shm_size_);
      shm_ptr_ = nullptr;
      shm_size_ = 0;
    }
    if (shm_fd_ >= 0) {
      ::close(shm_fd_);
      shm_fd_ = -1;
    }
    shm_w_ = shm_h_ = shm_stride_ = 0;
  }

  void sync_backend_lock_state_locked() {
    if (!backend_open_.load()) return;
    bool locked = false;
    bool lost = false;
    bool pending_restore = false;
    bool settled = false;
    {
      std::shared_lock<std::shared_mutex> blk(backend_rw_);
      backend_.refresh_lock_state();
      locked = backend_.is_session_locked();
      lost = backend_.is_session_lost();
      pending_restore = backend_.has_pending_unlock_restore();
      settled = backend_.is_unlock_settled();
    }
    if ((locked || lost) && !loss_cleaned_) {
      {
        std::unique_lock<std::shared_mutex> blk(backend_rw_);
        backend_.handle_session_lost_standby();
      }
      {
        std::lock_guard<std::mutex> slk(mu_);
        virtual_active_ = false;
        curtain_visible_ = false;
        vconn_.clear();
        has_grace_deadline_ = false;
        has_hold_until_ = false;
        active_disp_w_ = 0;
        active_disp_h_ = 0;
        last_activity_ = Clock::now();
      }
      loss_cleaned_ = true;
      logf("compositor session locked/lost (locked=%d lost=%d); cleared stale virtual display state cleanly",
           locked ? 1 : 0, lost ? 1 : 0);
      cv_.notify_all();
      pump_cv_.notify_all();
      return;
    }
    if (!locked && pending_restore && settled) {
      bool owner_on = false;
      {
        std::lock_guard<std::mutex> slk(mu_);
        owner_on = owner_connected_;
      }
      if (!owner_on) {
        std::unique_lock<std::shared_mutex> blk(backend_rw_);
        backend_.perform_deferred_unlock_restore();
        logf("completed deferred display restore after unlock");
      }
    }
  }

  void release_locked(bool do_lock_first) {
    bool was_open = backend_open_.load();
    {
      std::lock_guard<std::mutex> slk(mu_);
      policy_ = SessionPolicy{};
      has_grace_deadline_ = false;
      has_hold_until_ = false;
      virtual_active_ = false;
      curtain_visible_ = false;
      vconn_.clear();
      active_disp_w_ = 0;
      active_disp_h_ = 0;
      last_activity_ = Clock::now();
    }
    if (do_lock_first) {
      // Lock BEFORE hiding curtain / restoring physical displays so the desktop never flashes uncovered.
      lock_session_and_wait();
    }
    if (was_open) {
      std::unique_lock<std::shared_mutex> blk(backend_rw_);
      backend_.close();
      backend_open_.store(false);
      loss_cleaned_ = false;
      logf("released Mutter backend and restored physical displays");
    }
  }

  void capture_pump_loop() {
    while (!stop_requested()) {
      bool should_run = false;
      uint32_t disp_w = 0, disp_h = 0;
      {
        std::unique_lock<std::mutex> lk(mu_);
        if (!owner_connected_ || !backend_open_.load()) {
          pump_cv_.wait_for(lk, std::chrono::milliseconds(200), [this]() {
            return stop_requested() || (owner_connected_ && backend_open_.load());
          });
          continue;
        }
        should_run = true;
        disp_w = active_disp_w_;
        disp_h = active_disp_h_;
      }
      if (!should_run) continue;

      bool got_work = false;
      bool paused_locked = false;
      {
        std::shared_lock<std::shared_mutex> blk(backend_rw_);
        if (backend_open_.load()) {
          if (backend_.is_session_locked() || backend_.is_session_lost()) {
            paused_locked = true;
          } else {
          CapturedFrame frame{};
          if (backend_.capture_frame(frame) && frame.data && frame.width > 0 && frame.height > 0 && frame.stride > 0) {
            std::lock_guard<std::mutex> slk(shm_mu_);
            if (shm_ptr_ && frame.width == shm_w_ && frame.height == shm_h_) {
              auto* hdr = static_cast<proto::ShmFrameHeader*>(shm_ptr_);
              const uint32_t cur_seq = hdr->frame_seq.load(std::memory_order_relaxed);
              if (frame.dirty || cur_seq == 0) {
                const uint32_t next_slot = hdr->active_slot.load(std::memory_order_relaxed) ^ 1U;
                const uint32_t off = (next_slot == 0) ? hdr->slot0_offset : hdr->slot1_offset;
                uint8_t* dst = static_cast<uint8_t*>(shm_ptr_) + off;
                const uint32_t g = hdr->slot_seq[next_slot].load(std::memory_order_relaxed);
                hdr->slot_seq[next_slot].store(g + 1U, std::memory_order_release);
                const size_t dst_stride = hdr->stride;
                if (static_cast<size_t>(frame.stride) == dst_stride) {
                  std::memcpy(dst, frame.data, dst_stride * frame.height);
                } else {
                  const size_t row_bytes = std::min(dst_stride, static_cast<size_t>(frame.stride));
                  for (uint32_t y = 0; y < frame.height; ++y) {
                    std::memcpy(dst + static_cast<size_t>(y) * dst_stride,
                                frame.data + static_cast<size_t>(y) * static_cast<size_t>(frame.stride),
                                row_bytes);
                  }
                }
                hdr->slot_seq[next_slot].store(g + 2U, std::memory_order_release);
                hdr->active_slot.store(next_slot, std::memory_order_release);
                hdr->frame_seq.store(cur_seq + 1U, std::memory_order_release);
                got_work = true;
              }
            }
          }

          if (disp_w > 0 && disp_h > 0) {
            CursorUpdate cur{};
            if (backend_.poll_cursor(disp_w, disp_h, cur)) {
              std::lock_guard<std::mutex> slk(shm_mu_);
              if (shm_ptr_) {
                auto* hdr = static_cast<proto::ShmFrameHeader*>(shm_ptr_);
                const uint32_t cg = hdr->cur_seq.load(std::memory_order_relaxed);
                hdr->cur_seq.store(cg + 1U, std::memory_order_release);
                hdr->cur_visible = cur.visible ? 1U : 0U;
                hdr->cur_x = cur.x;
                hdr->cur_y = cur.y;
                if (cur.shape_changed && !cur.rgba.empty() && cur.rgba.size() <= proto::kMaxCursorBytes) {
                  hdr->cur_w = cur.shape_w;
                  hdr->cur_h = cur.shape_h;
                  hdr->cur_hot_x = cur.hot_x;
                  hdr->cur_hot_y = cur.hot_y;
                  hdr->cur_hash = cur.shape_hash;
                  hdr->cur_data_len = static_cast<uint32_t>(cur.rgba.size());
                  std::memcpy(hdr->cur_rgba, cur.rgba.data(), cur.rgba.size());
                } else if (!cur.visible) {
                  hdr->cur_data_len = 0;
                }
                hdr->cur_seq.store(cg + 2U, std::memory_order_release);
                got_work = true;
              }
            }
          }
          }
        }
      }
      std::this_thread::sleep_for(std::chrono::milliseconds(paused_locked ? 150 : (got_work ? 1 : 2)));
    }
  }

  void watchdog_loop() {
    while (true) {
      if (backend_open_.load()) {
        bool need_sync = false;
        {
          std::shared_lock<std::shared_mutex> blk(backend_rw_);
          need_sync = backend_.is_session_locked() || backend_.is_session_lost() ||
                      backend_.has_pending_unlock_restore();
        }
        if (need_sync) {
          std::lock_guard<std::mutex> olk(op_mu_);
          sync_backend_lock_state_locked();
        }
      }
      bool should_expire = false;
      bool should_idle_exit = false;
      bool should_locked_close = false;
      {
        std::unique_lock<std::mutex> lk(mu_);
        if (stop_requested()) break;
        const auto now = Clock::now();
        if (!owner_connected_ && has_grace_deadline_) {
          if (now >= grace_deadline_) {
            should_expire = true;
          } else {
            cv_.wait_until(lk, std::min(grace_deadline_, now + std::chrono::milliseconds(250)));
            continue;
          }
        } else if (!owner_connected_ && !virtual_active_ && backend_open_.load()) {
          const auto idle_deadline = last_activity_ + std::chrono::milliseconds(proto::kIdleExitMs);
          if (now >= idle_deadline) {
            should_locked_close = true;
          } else {
            cv_.wait_for(lk, std::chrono::milliseconds(250));
            continue;
          }
        } else if (!owner_connected_ && !virtual_active_ && !backend_open_.load()) {
          if (proto::is_self_exe_deleted()) {
            should_idle_exit = true;
          } else {
            const auto idle_deadline = last_activity_ + std::chrono::milliseconds(proto::kIdleExitMs);
            if (now >= idle_deadline) {
              should_idle_exit = true;
            } else {
              cv_.wait_until(lk, idle_deadline);
              continue;
            }
          }
        } else {
          cv_.wait_for(lk, std::chrono::milliseconds(250));
          continue;
        }
      }

      if (should_locked_close) {
        std::lock_guard<std::mutex> olk(op_mu_);
        bool still_idle = false;
        {
          std::lock_guard<std::mutex> slk(mu_);
          still_idle = !owner_connected_ && !virtual_active_ && backend_open_.load() &&
                       Clock::now() >= last_activity_ + std::chrono::milliseconds(proto::kIdleExitMs);
        }
        if (still_idle) {
          logf("standby backend idle timeout reached; closing cleanly");
          release_locked(false);
        }
      } else if (should_expire) {
        std::lock_guard<std::mutex> olk(op_mu_);
        bool still_expired = false;
        bool do_lock = false;
        {
          std::lock_guard<std::mutex> slk(mu_);
          still_expired = !owner_connected_ && has_grace_deadline_ && Clock::now() >= grace_deadline_;
          do_lock = still_expired && policy_.lock_on_disconnect && !policy_.extend;
        }
        if (still_expired) {
          logf("grace deadline expired; enforcing disconnect policy (lock=%d) and releasing display",
               do_lock ? 1 : 0);
          release_locked(do_lock);
        }
      } else if (should_idle_exit) {
        std::lock_guard<std::mutex> slk(mu_);
        const bool replaced = proto::is_self_exe_deleted();
        if (!owner_connected_ && !virtual_active_ && !backend_open_.load() && !has_grace_deadline_ &&
            (replaced || Clock::now() >= last_activity_ + std::chrono::milliseconds(proto::kIdleExitMs))) {
          if (replaced) {
            logf("executable replaced on disk; exiting immediately after session release");
          } else {
            logf("idle timeout reached (%ums), exiting cleanly", static_cast<unsigned>(proto::kIdleExitMs));
          }
          stop_.store(true);
          break;
        }
      }
    }
  }

  std::atomic<bool> stop_{false};

  std::mutex op_mu_;
  std::shared_mutex backend_rw_;
  std::atomic<bool> backend_open_{false};
  bool loss_cleaned_ = false;
  WaylandMutterBackend backend_;

  std::mutex shm_mu_;
  int shm_fd_ = -1;
  void* shm_ptr_ = nullptr;
  size_t shm_size_ = 0;
  uint32_t shm_gen_ = 0;
  uint32_t shm_w_ = 0;
  uint32_t shm_h_ = 0;
  uint32_t shm_stride_ = 0;

  std::mutex clip_mu_;
  uint64_t local_clip_gen_ = 0;
  std::string local_clip_text_;

  std::mutex mu_;
  std::condition_variable cv_;
  std::condition_variable pump_cv_;
  uint64_t next_conn_id_ = 1;
  uint64_t owner_conn_id_ = 0;
  bool owner_connected_ = false;
  bool virtual_active_ = false;
  bool curtain_visible_ = false;
  std::string vconn_;
  uint32_t active_disp_w_ = 0;
  uint32_t active_disp_h_ = 0;
  bool has_grace_deadline_ = false;
  Clock::time_point grace_deadline_{};
  bool has_hold_until_ = false;
  Clock::time_point hold_until_{};
  Clock::time_point last_activity_ = Clock::now();
  SessionPolicy policy_{};

  std::thread watchdog_thread_;
  std::thread pump_thread_;
};

void handle_client(int fd, KeeperCore* core) {
  struct timeval tv{};
  tv.tv_sec = 30;
  tv.tv_usec = 0;
  (void)::setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &tv, sizeof(tv));
  (void)::setsockopt(fd, SOL_SOCKET, SO_SNDTIMEO, &tv, sizeof(tv));

  uint64_t claimed_id = 0;
  std::string line;
  while (!core->stop_requested()) {
    struct pollfd pfd{};
    pfd.fd = fd;
    pfd.events = POLLIN;
    int pr = ::poll(&pfd, 1, 200);
    if (pr == 0) continue;
    if (pr < 0) {
      if (errno == EINTR) continue;
      break;
    }
    if (!proto::read_line_fd(fd, line)) break;
    std::string reply = "ERR code=unknown_cmd\n";
    int attach_fd = -1;

    if (line == "PING" || line == "STATUS") {
      reply = core->format_status();
    } else if (line == "CLAIM") {
      if (claimed_id == 0) {
        claimed_id = core->claim_owner();
      }
      reply = core->format_status();
    } else if (line.rfind("HOLD", 0) == 0) {
      uint32_t ms = proto::kUpdateHoldMs;
      (void)proto::parse_kv_uint(line, "ms", ms);
      reply = core->cmd_hold(ms);
    } else if (line == "RELOAD_PRIVACY" || line == "TICK_PRIVACY") {
      reply = core->cmd_tick_privacy();
    } else if (line == "SHUTDOWN") {
      reply = "OK\n";
      (void)proto::write_all_fd(fd, reply.data(), reply.size());
      core->shutdown_and_release(true);
      core->request_stop();
      break;
    } else if (line == "STREAM_OPEN") {
      if (claimed_id != 0 || core->can_control(0)) {
        if (claimed_id == 0) claimed_id = core->claim_owner();
        reply = core->cmd_stream_open();
      } else {
        reply = "ERR code=busy\n";
      }
    } else if (line.rfind("STREAM_CONFIG ", 0) == 0) {
      reply = (claimed_id != 0 && core->can_control(claimed_id))
                  ? core->cmd_stream_config(line)
                  : "ERR code=not_owner\n";
    } else if (line == "GET_FRAME_SHM") {
      reply = (claimed_id != 0 && core->can_control(claimed_id))
                  ? core->cmd_get_frame_shm(attach_fd)
                  : "ERR code=not_owner\n";
    } else if (line.rfind("SET_POLICY", 0) == 0) {
      reply = (claimed_id != 0 && core->can_control(claimed_id))
                  ? core->cmd_set_policy(line)
                  : "ERR code=not_owner\n";
    } else if (line.rfind("SET_PRIVACY ", 0) == 0) {
      reply = (claimed_id != 0 && core->can_control(claimed_id))
                  ? core->cmd_set_privacy(line.size() > 12 && line[12] == '1')
                  : "ERR code=not_owner\n";
    } else if (line == "ENUM_DISPLAYS") {
      reply = (claimed_id != 0 && core->can_control(claimed_id))
                  ? core->cmd_enum_displays()
                  : "ERR code=not_owner\n";
    } else if (line == "ACTIVE_DISPLAY") {
      reply = (claimed_id != 0 && core->can_control(claimed_id))
                  ? core->cmd_active_display()
                  : "ERR code=not_owner\n";
    } else if (line == "CURSOR_METRICS") {
      reply = (claimed_id != 0 && core->can_control(claimed_id))
                  ? core->cmd_cursor_metrics()
                  : "ERR code=not_owner\n";
    } else if (line == "IS_ALIVE") {
      reply = core->cmd_is_alive();
    } else if (line == "RELEASE") {
      reply = ((claimed_id != 0 && core->can_control(claimed_id)) || core->can_control(0))
                  ? core->cmd_release()
                  : "ERR code=not_owner\n";
    } else if (line.rfind("LOCK_AND_RELEASE", 0) == 0) {
      reply = ((claimed_id != 0 && core->can_control(claimed_id)) || core->can_control(0))
                  ? core->cmd_lock_and_release()
                  : "ERR code=not_owner\n";
    } else if (claimed_id != 0 && core->can_control(claimed_id)) {
      auto toks = split_ws(line);
      if (!toks.empty()) {
        reply = core->cmd_input(toks[0], toks);
      }
    } else {
      reply = "ERR code=not_owner\n";
    }

    bool sent = (attach_fd >= 0) ? proto::send_line_with_fd(fd, reply, attach_fd)
                                 : proto::write_all_fd(fd, reply.data(), reply.size());
    if (attach_fd >= 0) {
      ::close(attach_fd);
    }
    if (!sent) break;
  }

  if (claimed_id != 0) {
    core->on_owner_disconnected(claimed_id);
  }
  ::close(fd);
}

int send_one_shot(const std::string& sock_path, const std::string& cmd, std::string& out_reply) {
  int fd = proto::connect_unix_socket(sock_path, 1500);
  if (fd < 0) return 2;
  std::string req = cmd + "\n";
  bool ok = proto::write_all_fd(fd, req.data(), req.size()) && proto::read_line_fd(fd, out_reply);
  ::close(fd);
  return ok ? 0 : 3;
}

int create_listen_socket(const std::string& sock_path) {
  if (sock_path.size() >= sizeof(sockaddr_un::sun_path)) return -1;
  (void)::unlink(sock_path.c_str());
  int fd = ::socket(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC, 0);
  if (fd < 0) return -1;
  struct sockaddr_un addr{};
  addr.sun_family = AF_UNIX;
  std::strncpy(addr.sun_path, sock_path.c_str(), sizeof(addr.sun_path) - 1);
  if (::bind(fd, reinterpret_cast<struct sockaddr*>(&addr), sizeof(addr)) != 0) {
    ::close(fd);
    return -1;
  }
  (void)::chmod(sock_path.c_str(), 0600);
  if (::listen(fd, 16) != 0) {
    ::close(fd);
    (void)::unlink(sock_path.c_str());
    return -1;
  }
  return fd;
}

}  // namespace

int main(int argc, char** argv) {
  std::signal(SIGPIPE, SIG_IGN);
  const std::string rt_dir = proto::runtime_dir();
  const std::string sock_path = proto::socket_path();
  const std::string lck_path = proto::lock_path();
  const std::string bak_path = proto::backup_path();

  for (int i = 1; i < argc; ++i) {
    std::string arg(argv[i]);
    if (arg == "--status") {
      std::string reply;
      int rc = send_one_shot(sock_path, "STATUS", reply);
      if (rc == 0) {
        std::printf("%s\n", reply.c_str());
        std::fflush(stdout);
      } else {
        std::fprintf(stderr, "ldq-vdd-keeper: unable to query status at %s (rc=%d)\n",
                     sock_path.c_str(), rc);
      }
      return rc;
    }
    if (arg == "--shutdown") {
      std::string reply;
      int rc = send_one_shot(sock_path, "SHUTDOWN", reply);
      if (rc != 0) {
        std::fprintf(stderr, "ldq-vdd-keeper: unable to send SHUTDOWN to %s (rc=%d)\n",
                     sock_path.c_str(), rc);
        return rc;
      }
      // Wait briefly until the keeper actually finishes restoring displays and unlinks its socket.
      for (int w = 0; w < 30; ++w) {
        std::string probe;
        if (send_one_shot(sock_path, "PING", probe) != 0) {
          return 0;
        }
        std::this_thread::sleep_for(std::chrono::milliseconds(100));
      }
      std::fprintf(stderr, "ldq-vdd-keeper: SHUTDOWN sent to %s but daemon is still responding\n",
                   sock_path.c_str());
      return 4;
    }
    if (arg == "--hold-ms" && i + 1 < argc) {
      uint32_t ms = static_cast<uint32_t>(std::strtoul(argv[++i], nullptr, 10));
      if (ms == 0) ms = proto::kUpdateHoldMs;
      std::string reply;
      return send_one_shot(sock_path, "HOLD ms=" + std::to_string(ms), reply);
    }
    if (arg == "--restore-displays") {
      std::string reply;
      if (send_one_shot(sock_path, "STATUS", reply) == 0) {
        uint32_t active = 0;
        if (proto::parse_kv_uint(reply, "active", active) && active != 0) {
          return 0;
        }
      }
      return WaylandMutterBackend::restore_display_from_backup_file(bak_path) ? 0 : 1;
    }
    if (arg == "--help" || arg == "-h") {
      std::printf(
          "LDQ Remote Linux Virtual Display & Privacy Keeper\n"
          "Usage: ldq-vdd-keeper [--status | --hold-ms <ms> | --restore-displays | --shutdown]\n");
      return 0;
    }
  }

  open_log_file();
  if (!proto::ensure_private_dir(rt_dir)) {
    logf("failed to create runtime dir %s", rt_dir.c_str());
    return 1;
  }

  int lock_fd = ::open(lck_path.c_str(), O_RDWR | O_CREAT | O_CLOEXEC, 0600);
  if (lock_fd < 0) {
    logf("failed to open lock file %s errno=%d", lck_path.c_str(), errno);
    return 1;
  }
  if (::flock(lock_fd, LOCK_EX | LOCK_NB) != 0) {
    ::close(lock_fd);
    return 0;
  }

  std::signal(SIGINT, on_signal);
  std::signal(SIGTERM, on_signal);

  // Crash recovery: if a previous keeper died leaving display_backup.conf behind, restore first.
  if (std::filesystem::exists(bak_path)) {
    const bool restored = WaylandMutterBackend::restore_display_from_backup_file(bak_path);
    logf("startup stale display backup recovery (%s) -> %d", bak_path.c_str(), restored ? 1 : 0);
  }

  int lfd = create_listen_socket(sock_path);
  if (lfd < 0) {
    logf("failed to bind unix socket %s errno=%d", sock_path.c_str(), errno);
    ::close(lock_fd);
    return 1;
  }

  KeeperCore core;
  core.start_threads();
  logf("started (pid=%lu uid=%u ver=%d sock=%s)",
       static_cast<unsigned long>(::getpid()),
       static_cast<unsigned int>(::getuid()),
       proto::kProtocolVersion,
       sock_path.c_str());

  std::atomic<int> active_clients{0};
  std::mutex clients_mu;
  std::condition_variable clients_cv;

  while (!core.stop_requested()) {
    struct pollfd pfd{};
    pfd.fd = lfd;
    pfd.events = POLLIN;
    int pr = ::poll(&pfd, 1, 200);
    if (pr <= 0) continue;
    int cfd = ::accept4(lfd, nullptr, nullptr, SOCK_CLOEXEC);
    if (cfd < 0) {
      if (errno == EINTR || errno == EAGAIN || errno == EWOULDBLOCK) continue;
      break;
    }
    active_clients.fetch_add(1);
    std::thread([cfd, &core, &active_clients, &clients_mu, &clients_cv]() {
      handle_client(cfd, &core);
      if (active_clients.fetch_sub(1) == 1) {
        std::lock_guard<std::mutex> lk(clients_mu);
        clients_cv.notify_all();
      }
    }).detach();
  }

  {
    std::unique_lock<std::mutex> lk(clients_mu);
    clients_cv.wait_for(lk, std::chrono::milliseconds(2500), [&]() { return active_clients.load() == 0; });
  }
  core.stop_threads();
  core.shutdown_and_release(true);
  ::close(lfd);
  (void)::unlink(sock_path.c_str());
  ::close(lock_fd);
  logf("exited cleanly");
  if (g_log_fp) {
    std::fclose(g_log_fp);
    g_log_fp = nullptr;
  }
  return 0;
}
