#include "wayland_keeper_backend.hpp"

#include "vdd_keeper_protocol.hpp"

#include <algorithm>
#include <chrono>
#include <cmath>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <fcntl.h>
#include <sys/mman.h>
#include <sys/wait.h>
#include <unistd.h>

namespace ldq::linux_streamer {

namespace {

namespace proto = ldq::vdd_keeper;

bool parse_json_str(const std::string& js, size_t& pos, std::string& out) {
  out.clear();
  if (pos >= js.size() || js[pos] != '"') return false;
  ++pos;
  while (pos < js.size()) {
    char c = js[pos++];
    if (c == '"') return true;
    if (c == '\\' && pos < js.size()) {
      char e = js[pos++];
      switch (e) {
        case '"': out.push_back('"'); break;
        case '\\': out.push_back('\\'); break;
        case 'n': out.push_back('\n'); break;
        case 'r': out.push_back('\r'); break;
        case 't': out.push_back('\t'); break;
        default: out.push_back(e); break;
      }
    } else {
      out.push_back(c);
    }
  }
  return false;
}

bool find_json_key_pos(const std::string& obj, const char* key, size_t& out_val_pos) {
  std::string pat = std::string("\"") + key + "\":";
  size_t k = obj.find(pat);
  if (k == std::string::npos) return false;
  out_val_pos = k + pat.size();
  while (out_val_pos < obj.size() && (obj[out_val_pos] == ' ' || obj[out_val_pos] == '\t')) ++out_val_pos;
  return true;
}

bool get_json_string(const std::string& obj, const char* key, std::string& out) {
  size_t p = 0;
  if (!find_json_key_pos(obj, key, p)) return false;
  return parse_json_str(obj, p, out);
}

bool get_json_int(const std::string& obj, const char* key, int& out) {
  size_t p = 0;
  if (!find_json_key_pos(obj, key, p)) return false;
  char* end = nullptr;
  long v = std::strtol(obj.c_str() + p, &end, 10);
  if (end == obj.c_str() + p) return false;
  out = static_cast<int>(v);
  return true;
}

bool get_json_bool(const std::string& obj, const char* key, bool& out) {
  size_t p = 0;
  if (!find_json_key_pos(obj, key, p)) return false;
  if (obj.compare(p, 4, "true") == 0) {
    out = true;
    return true;
  }
  if (obj.compare(p, 5, "false") == 0) {
    out = false;
    return true;
  }
  return false;
}

bool parse_display_object(const std::string& obj, DisplayDescriptor& d) {
  d = DisplayDescriptor{};
  if (!get_json_string(obj, "id", d.id)) return false;
  (void)get_json_string(obj, "name", d.name);
  (void)get_json_bool(obj, "isPrimary", d.is_primary);
  (void)get_json_int(obj, "x", d.x);
  (void)get_json_int(obj, "y", d.y);
  int w = 0, h = 0, nw = 0, nh = 0;
  (void)get_json_int(obj, "width", w);
  (void)get_json_int(obj, "height", h);
  (void)get_json_int(obj, "nativeWidth", nw);
  (void)get_json_int(obj, "nativeHeight", nh);
  d.width = w > 0 ? static_cast<uint32_t>(w) : 0;
  d.height = h > 0 ? static_cast<uint32_t>(h) : 0;
  d.native_width = nw > 0 ? static_cast<uint32_t>(nw) : 0;
  d.native_height = nh > 0 ? static_cast<uint32_t>(nh) : 0;
  (void)get_json_int(obj, "refreshRate", d.refresh_hz);
  (void)get_json_int(obj, "scalePercent", d.scale_percent);
  (void)get_json_int(obj, "nativeScalePercent", d.native_scale_percent);

  size_t mp = obj.find("\"modes\":[");
  if (mp != std::string::npos) {
    size_t i = mp + 9;
    size_t arr_end = obj.find(']', i);
    while (i < arr_end && i != std::string::npos) {
      size_t ob = obj.find('{', i);
      if (ob == std::string::npos || ob >= arr_end) break;
      size_t cb = obj.find('}', ob);
      if (cb == std::string::npos || cb >= arr_end) break;
      std::string mo = obj.substr(ob, cb - ob + 1);
      int mw = 0, mh = 0, mhz = 60;
      if (get_json_int(mo, "w", mw) && get_json_int(mo, "h", mh) && mw > 0 && mh > 0) {
        (void)get_json_int(mo, "hz", mhz);
        d.modes.push_back({static_cast<uint32_t>(mw), static_cast<uint32_t>(mh), mhz > 0 ? mhz : 60});
      }
      i = cb + 1;
    }
  }
  return true;
}

std::vector<DisplayDescriptor> parse_display_array(const std::string& arr) {
  std::vector<DisplayDescriptor> out;
  size_t i = arr.find('[');
  if (i == std::string::npos) return out;
  ++i;
  while (i < arr.size()) {
    size_t ob = arr.find('{', i);
    if (ob == std::string::npos) break;
    int depth = 0;
    bool in_str = false;
    bool esc = false;
    size_t end = ob;
    for (; end < arr.size(); ++end) {
      char c = arr[end];
      if (in_str) {
        if (esc) {
          esc = false;
        } else if (c == '\\') {
          esc = true;
        } else if (c == '"') {
          in_str = false;
        }
        continue;
      }
      if (c == '"') {
        in_str = true;
      } else if (c == '{') {
        ++depth;
      } else if (c == '}') {
        --depth;
        if (depth == 0) break;
      }
    }
    if (depth != 0 || end >= arr.size()) break;
    DisplayDescriptor d;
    if (parse_display_object(arr.substr(ob, end - ob + 1), d)) {
      out.push_back(std::move(d));
    }
    i = end + 1;
  }
  return out;
}

}  // namespace

WaylandKeeperBackend::~WaylandKeeperBackend() {
  detach_on_disconnect();
}

bool WaylandKeeperBackend::spawn_keeper_detached() const {
  const std::string bin = proto::find_vdd_keeper_binary();
  if (bin.empty()) {
    return false;
  }

  pid_t pid = ::fork();
  if (pid < 0) return false;
  if (pid == 0) {
    // Double-fork so ldq-vdd-keeper is reparented to init/systemd --user and never inherits
    // ldq-remote-streamer's process group, pipes, or listening socket.
    (void)::setsid();
    pid_t grand = ::fork();
    if (grand != 0) _exit(grand < 0 ? 1 : 0);

    int ch_rc = ::chdir("/");
    (void)ch_rc;
    int devnull = ::open("/dev/null", O_RDWR);
    if (devnull >= 0) {
      (void)::dup2(devnull, STDIN_FILENO);
      (void)::dup2(devnull, STDOUT_FILENO);
      (void)::dup2(devnull, STDERR_FILENO);
      if (devnull > STDERR_FILENO) ::close(devnull);
    }
    long max_fd = ::sysconf(_SC_OPEN_MAX);
    if (max_fd < 0 || max_fd > 4096) max_fd = 1024;
    for (int fd = 3; fd < max_fd; ++fd) {
      ::close(fd);
    }
    char* args[] = {const_cast<char*>(bin.c_str()), nullptr};
    ::execv(bin.c_str(), args);
    _exit(127);
  }
  int status = 0;
  (void)::waitpid(pid, &status, 0);
  return true;
}

bool WaylandKeeperBackend::connect_or_spawn() {
  const std::string sock_path = proto::socket_path();
  int fd = proto::connect_unix_socket(sock_path, 500);
  if (fd < 0) {
    if (!spawn_keeper_detached()) {
      return false;
    }
    const auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(2500);
    while (std::chrono::steady_clock::now() < deadline) {
      std::this_thread::sleep_for(std::chrono::milliseconds(30));
      fd = proto::connect_unix_socket(sock_path, 500);
      if (fd >= 0) break;
    }
  }
  if (fd < 0) {
    return false;
  }
  struct timeval tv{};
  tv.tv_sec = 35;
  tv.tv_usec = 0;
  (void)::setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &tv, sizeof(tv));
  (void)::setsockopt(fd, SOL_SOCKET, SO_SNDTIMEO, &tv, sizeof(tv));

  std::lock_guard<std::mutex> lk(rpc_mu_);
  if (sock_fd_ >= 0) ::close(sock_fd_);
  sock_fd_ = fd;
  lost_.store(false);
  return true;
}

bool WaylandKeeperBackend::transact(const std::string& cmd, std::string& out_reply) const {
  std::lock_guard<std::mutex> lk(rpc_mu_);
  if (sock_fd_ < 0) return false;
  std::string req = cmd + "\n";
  if (!proto::write_all_fd(sock_fd_, req.data(), req.size()) || !proto::read_line_fd(sock_fd_, out_reply)) {
    ::close(sock_fd_);
    sock_fd_ = -1;
    lost_.store(true);
    return false;
  }
  return true;
}

bool WaylandKeeperBackend::transact_fd(const std::string& cmd, std::string& out_reply, int& out_fd) const {
  out_fd = -1;
  std::lock_guard<std::mutex> lk(rpc_mu_);
  if (sock_fd_ < 0) return false;
  std::string req = cmd + "\n";
  if (!proto::write_all_fd(sock_fd_, req.data(), req.size()) ||
      !proto::recv_line_with_fd(sock_fd_, out_reply, &out_fd)) {
    ::close(sock_fd_);
    sock_fd_ = -1;
    lost_.store(true);
    if (out_fd >= 0) {
      ::close(out_fd);
      out_fd = -1;
    }
    return false;
  }
  return true;
}

bool WaylandKeeperBackend::open(const std::string& display_name) {
  (void)display_name;
  detach_on_disconnect();
  session_locked_.store(false);
  open_failed_locked_.store(false);

  if (!connect_or_spawn()) {
    return false;
  }

  std::string reply;
  if (!transact("CLAIM", reply) || reply.rfind("OK ", 0) != 0) {
    detach_on_disconnect();
    return false;
  }
  uint32_t ver = 0;
  if (!proto::parse_kv_uint(reply, "ver", ver) || static_cast<int>(ver) != proto::kProtocolVersion) {
    std::fprintf(stderr, "[keeper-client] protocol version mismatch: %s\n", reply.c_str());
    std::fflush(stderr);
    detach_on_disconnect();
    return false;
  }
  if (!transact("STREAM_OPEN", reply) || reply.rfind("OK ", 0) != 0) {
    if (reply.rfind("ERR code=session_locked", 0) == 0 ||
        reply.rfind("ERR code=session_settling", 0) == 0) {
      session_locked_.store(true);
      open_failed_locked_.store(true);
    }
    detach_on_disconnect();
    return false;
  }
  std::printf("[keeper-client] attached to ldq-vdd-keeper (%s)\n", reply.c_str());
  std::fflush(stdout);
  return true;
}

void WaylandKeeperBackend::teardown_connection(const char* final_cmd) {
  stop_native_clipboard();
  if (final_cmd) {
    std::string reply;
    (void)transact(final_cmd, reply);
  }
  {
    std::lock_guard<std::mutex> lk(rpc_mu_);
    if (sock_fd_ >= 0) {
      ::close(sock_fd_);
      sock_fd_ = -1;
    }
  }
  unmap_frame_shm();
  lost_.store(false);
}

void WaylandKeeperBackend::close() {
  // Default close() detaches cleanly so keeper grace/update-hold stays intact.
  detach_on_disconnect();
}

void WaylandKeeperBackend::detach_on_disconnect() {
  release_all_held_inputs();
  teardown_connection(nullptr);
}

void WaylandKeeperBackend::release_on_disconnect() {
  release_all_held_inputs();
  teardown_connection("RELEASE");
}

bool WaylandKeeperBackend::lock_and_release_on_disconnect() {
  release_all_held_inputs();
  stop_native_clipboard();
  std::string reply;
  bool ok = transact("LOCK_AND_RELEASE restore=1", reply) && reply.rfind("OK", 0) == 0;
  teardown_connection(nullptr);
  return ok;
}

void WaylandKeeperBackend::sync_keeper_policy(
    bool privacy,
    bool extend,
    bool lock_on_disconnect,
    uint32_t grace_ms,
    uint32_t req_w,
    uint32_t req_h,
    uint32_t req_fps) {
  char cmd[224]{};
  std::snprintf(cmd, sizeof(cmd),
                "SET_POLICY privacy=%d curtain=0 extend=%d lock=%d grace_ms=%u w=%u h=%u fps=%u",
                privacy ? 1 : 0, extend ? 1 : 0, lock_on_disconnect ? 1 : 0,
                grace_ms, req_w, req_h, req_fps);
  std::string reply;
  (void)transact(cmd, reply);
}

bool WaylandKeeperBackend::map_frame_shm() {
  std::string reply;
  int fd = -1;
  if (!transact_fd("GET_FRAME_SHM", reply, fd) || reply.rfind("OK ", 0) != 0 || fd < 0) {
    if (fd >= 0) ::close(fd);
    return false;
  }
  uint32_t gen = 0;
  uint32_t size = 0;
  (void)proto::parse_kv_uint(reply, "gen", gen);
  (void)proto::parse_kv_uint(reply, "size", size);
  if (size < sizeof(proto::ShmFrameHeader)) {
    ::close(fd);
    return false;
  }
  void* ptr = ::mmap(nullptr, size, PROT_READ, MAP_SHARED, fd, 0);
  ::close(fd);
  if (ptr == MAP_FAILED) {
    return false;
  }

  std::lock_guard<std::mutex> lk(shm_mu_);
  if (shm_ptr_) {
    ::munmap(shm_ptr_, shm_size_);
  }
  shm_ptr_ = ptr;
  shm_size_ = size;
  shm_gen_ = gen;
  last_frame_seq_ = 0;
  return true;
}

void WaylandKeeperBackend::unmap_frame_shm() {
  std::lock_guard<std::mutex> lk(shm_mu_);
  if (shm_ptr_) {
    ::munmap(shm_ptr_, shm_size_);
    shm_ptr_ = nullptr;
    shm_size_ = 0;
  }
  shm_gen_ = 0;
  last_frame_seq_ = 0;
  out_frame_.clear();
}

bool WaylandKeeperBackend::refresh_active_display() {
  std::string reply;
  if (!transact("ACTIVE_DISPLAY", reply) || reply.rfind("OK ", 0) != 0) return false;
  size_t brace = reply.find('{');
  if (brace == std::string::npos) return false;
  DisplayDescriptor d;
  if (!parse_display_object(reply.substr(brace), d)) return false;
  std::lock_guard<std::mutex> lk(disp_mu_);
  active_disp_ = std::move(d);
  return true;
}

std::vector<DisplayDescriptor> WaylandKeeperBackend::enumerate_displays() const {
  std::string reply;
  if (!transact("ENUM_DISPLAYS", reply) || reply.rfind("OK ", 0) != 0) return {};
  return parse_display_array(reply.substr(3));
}

bool WaylandKeeperBackend::select_display(const std::string& display_id) {
  (void)display_id;
  return refresh_active_display();
}

bool WaylandKeeperBackend::try_set_display_mode(const std::string&, uint32_t, uint32_t) {
  return false;
}

void WaylandKeeperBackend::restore_original_mode() {}

bool WaylandKeeperBackend::try_set_display_scale(int) {
  return false;
}

void WaylandKeeperBackend::restore_original_scale() {}

CursorMetrics WaylandKeeperBackend::query_cursor_metrics() const {
  CursorMetrics cm{};
  std::string reply;
  if (transact("CURSOR_METRICS", reply) && reply.rfind("OK ", 0) == 0) {
    uint32_t r = 24, sc = 100;
    if (proto::parse_kv_uint(reply, "ref", r)) cm.ref_height_px = static_cast<uint16_t>(r);
    if (proto::parse_kv_uint(reply, "scale", sc)) cm.scale_percent = static_cast<uint16_t>(sc);
  }
  return cm;
}

bool WaylandKeeperBackend::configure_stream(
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
  char cmd[512]{};
  std::snprintf(
      cmd, sizeof(cmd),
      "STREAM_CONFIG %s %d %d %u %u %u %u %d %u %d",
      display_id.empty() ? "-" : display_id.c_str(),
      use_vdd ? 1 : 0,
      has_display_override ? 1 : 0,
      override_w,
      override_h,
      req_w,
      req_h,
      target_scale_percent,
      fps,
      (use_vdd && privacy_screen_) ? 1 : 0);

  std::string reply;
  if (!transact(cmd, reply) || reply.rfind("OK ", 0) != 0) {
    if (reply.rfind("ERR code=session_locked", 0) == 0 ||
        reply.rfind("ERR code=session_settling", 0) == 0) {
      session_locked_.store(true);
    }
    return false;
  }
  session_locked_.store(false);

  uint32_t w = 0, h = 0, virt = 0, shm_gen = 0;
  (void)proto::parse_kv_uint(reply, "w", w);
  (void)proto::parse_kv_uint(reply, "h", h);
  (void)proto::parse_kv_uint(reply, "virt", virt);
  (void)proto::parse_kv_uint(reply, "shm_gen", shm_gen);
  out_target_w = w;
  out_target_h = h;
  out_virtual_active = (virt != 0);

  bool need_remap = false;
  {
    std::lock_guard<std::mutex> lk(shm_mu_);
    need_remap = (!shm_ptr_ || shm_gen_ != shm_gen);
  }
  if (need_remap && !map_frame_shm()) {
    return false;
  }
  (void)refresh_active_display();
  reset_cursor_tracking();
  return true;
}

bool WaylandKeeperBackend::capture_frame(CapturedFrame& out) {
  out = CapturedFrame{};
  std::lock_guard<std::mutex> lk(shm_mu_);
  if (!shm_ptr_ || shm_size_ < sizeof(proto::ShmFrameHeader)) return false;

  const auto* hdr = static_cast<const proto::ShmFrameHeader*>(shm_ptr_);
  if (hdr->magic != proto::kShmMagic || hdr->width == 0 || hdr->height == 0 || hdr->stride == 0) {
    return false;
  }
  const uint32_t seq = hdr->frame_seq.load(std::memory_order_acquire);
  if (seq == 0) return false;

  const bool dirty = (seq != last_frame_seq_);
  if (dirty || out_frame_.size() != hdr->slot_bytes) {
    out_frame_.resize(hdr->slot_bytes);
    bool copied = false;
    for (int retry = 0; retry < 8; ++retry) {
      const uint32_t slot = hdr->active_slot.load(std::memory_order_acquire) & 1U;
      const uint32_t g1 = hdr->slot_seq[slot].load(std::memory_order_acquire);
      if (g1 & 1U) continue;
      const uint32_t off = (slot == 0) ? hdr->slot0_offset : hdr->slot1_offset;
      if (static_cast<size_t>(off) + hdr->slot_bytes > shm_size_) return false;
      const uint8_t* src = static_cast<const uint8_t*>(shm_ptr_) + off;
      std::memcpy(out_frame_.data(), src, hdr->slot_bytes);
      const uint32_t g2 = hdr->slot_seq[slot].load(std::memory_order_acquire);
      if (g1 == g2) {
        copied = true;
        break;
      }
    }
    if (!copied) return false;
    last_frame_seq_ = seq;
  }

  out.data = out_frame_.data();
  out.stride = static_cast<int>(hdr->stride);
  out.width = hdr->width;
  out.height = hdr->height;
  out.dirty = dirty;
  return true;
}

bool WaylandKeeperBackend::poll_cursor(uint32_t stream_w, uint32_t stream_h, CursorUpdate& out) {
  out = CursorUpdate{};
  if (stream_w == 0 || stream_h == 0) return false;

  uint32_t disp_w = 0, disp_h = 0;
  {
    std::lock_guard<std::mutex> dlk(disp_mu_);
    disp_w = active_disp_.width;
    disp_h = active_disp_.height;
  }
  if (disp_w == 0 || disp_h == 0) return false;

  std::lock_guard<std::mutex> slk(shm_mu_);
  if (!shm_ptr_ || shm_size_ < sizeof(proto::ShmFrameHeader)) return false;
  const auto* hdr = static_cast<const proto::ShmFrameHeader*>(shm_ptr_);

  bool vis = false;
  int32_t cx = 0, cy = 0;
  uint32_t cw = 0, ch = 0, hx = 0, hy = 0, hash = 0, len = 0;
  uint32_t seq = 0;
  std::lock_guard<std::mutex> clk(cur_mu_);
  bool ok = false;
  for (int retry = 0; retry < 8; ++retry) {
    uint32_t g1 = hdr->cur_seq.load(std::memory_order_acquire);
    if (g1 == 0) return false;
    if (g1 & 1U) continue;
    if (g1 == last_cur_seq_ && last_sent_cur_x_ >= 0) {
      return false;
    }
    vis = (hdr->cur_visible != 0);
    cx = hdr->cur_x;
    cy = hdr->cur_y;
    cw = hdr->cur_w;
    ch = hdr->cur_h;
    hx = hdr->cur_hot_x;
    hy = hdr->cur_hot_y;
    hash = hdr->cur_hash;
    len = hdr->cur_data_len;
    if (len > 0 && len <= proto::kMaxCursorBytes && hash != last_sent_cur_hash_) {
      cur_rgba_cache_.assign(hdr->cur_rgba, hdr->cur_rgba + len);
      cur_w_cache_ = static_cast<uint16_t>(cw);
      cur_h_cache_ = static_cast<uint16_t>(ch);
      cur_hot_x_cache_ = static_cast<uint16_t>(hx);
      cur_hot_y_cache_ = static_cast<uint16_t>(hy);
      cur_hash_cache_ = hash;
    }
    uint32_t g2 = hdr->cur_seq.load(std::memory_order_acquire);
    if (g1 == g2) {
      seq = g1;
      ok = true;
      break;
    }
  }
  if (!ok) return false;
  last_cur_seq_ = seq;

  int sx = std::clamp(static_cast<int>(std::llround(
                          static_cast<double>(cx) * static_cast<double>(stream_w) /
                          static_cast<double>(disp_w))),
                      0, static_cast<int>(stream_w - 1));
  int sy = std::clamp(static_cast<int>(std::llround(
                          static_cast<double>(cy) * static_cast<double>(stream_h) /
                          static_cast<double>(disp_h))),
                      0, static_cast<int>(stream_h - 1));

  bool pos_changed = (sx != last_sent_cur_x_ || sy != last_sent_cur_y_);
  bool vis_changed = (vis != last_sent_cur_visible_);
  bool shape_changed = (vis && cur_hash_cache_ != 0 && cur_hash_cache_ != last_sent_cur_hash_ && !cur_rgba_cache_.empty());
  if (!pos_changed && !vis_changed && !shape_changed) return false;

  last_sent_cur_x_ = sx;
  last_sent_cur_y_ = sy;
  last_sent_cur_visible_ = vis;

  out.visible = vis;
  out.position_changed = pos_changed;
  out.x = static_cast<uint16_t>(sx);
  out.y = static_cast<uint16_t>(sy);
  out.shape_w = cur_w_cache_;
  out.shape_h = cur_h_cache_;
  out.hot_x = cur_hot_x_cache_;
  out.hot_y = cur_hot_y_cache_;
  out.shape_hash = cur_hash_cache_;
  if (shape_changed) {
    out.shape_changed = true;
    out.rgba = cur_rgba_cache_;
    last_sent_cur_hash_ = cur_hash_cache_;
  }
  return true;
}

void WaylandKeeperBackend::reset_cursor_tracking() {
  std::lock_guard<std::mutex> clk(cur_mu_);
  last_cur_seq_ = 0;
  last_sent_cur_x_ = -1;
  last_sent_cur_y_ = -1;
  last_sent_cur_hash_ = 0;
  last_sent_cur_visible_ = false;
  std::string reply;
  (void)transact("RESET_CURSOR", reply);
}

bool WaylandKeeperBackend::is_alive() const {
  if (lost_.load()) return false;
  std::string reply;
  if (!transact("IS_ALIVE", reply)) return false;
  if (reply.find("locked=1") != std::string::npos) {
    session_locked_.store(true);
    return false;
  }
  return reply.find("alive=1") != std::string::npos;
}

void WaylandKeeperBackend::set_privacy_screen(bool enabled) {
  privacy_screen_ = enabled;
  std::string reply;
  (void)transact(enabled ? "SET_PRIVACY 1" : "SET_PRIVACY 0", reply);
}

void WaylandKeeperBackend::tick_privacy() {
  std::string reply;
  (void)transact("TICK_PRIVACY", reply);
}

void WaylandKeeperBackend::inject_key_scancode(
    uint16_t scancode, bool is_down, bool extended, bool has_numlock, bool desired_numlock_on) {
  char cmd[96]{};
  std::snprintf(cmd, sizeof(cmd), "KEY %u %d %d %d %d",
                static_cast<unsigned>(scancode), is_down ? 1 : 0,
                extended ? 1 : 0, has_numlock ? 1 : 0, desired_numlock_on ? 1 : 0);
  std::string reply;
  (void)transact(cmd, reply);
}

void WaylandKeeperBackend::inject_mouse_move(
    uint16_t stream_x, uint16_t stream_y, uint32_t stream_w, uint32_t stream_h) {
  char cmd[96]{};
  std::snprintf(cmd, sizeof(cmd), "MOUSE_MOVE %u %u %u %u",
                static_cast<unsigned>(stream_x), static_cast<unsigned>(stream_y), stream_w, stream_h);
  std::string reply;
  (void)transact(cmd, reply);
}

void WaylandKeeperBackend::inject_mouse_button(
    uint8_t button, bool is_down, uint16_t stream_x, uint16_t stream_y, uint32_t stream_w, uint32_t stream_h) {
  char cmd[112]{};
  std::snprintf(cmd, sizeof(cmd), "MOUSE_BTN %u %d %u %u %u %u",
                static_cast<unsigned>(button), is_down ? 1 : 0,
                static_cast<unsigned>(stream_x), static_cast<unsigned>(stream_y), stream_w, stream_h);
  std::string reply;
  (void)transact(cmd, reply);
}

void WaylandKeeperBackend::inject_mouse_scroll(int16_t dx, int16_t dy) {
  char cmd[64]{};
  std::snprintf(cmd, sizeof(cmd), "MOUSE_SCROLL %d %d", static_cast<int>(dx), static_cast<int>(dy));
  std::string reply;
  (void)transact(cmd, reply);
}

void WaylandKeeperBackend::inject_ascii_text(const std::string& utf8) {
  if (utf8.empty()) return;
  std::string reply;
  (void)transact("ASCII_TEXT " + proto::base64_encode(utf8), reply);
}

bool WaylandKeeperBackend::inject_unicode_text(const std::string& utf8) {
  if (utf8.empty()) return false;
  std::string reply;
  if (!transact("UNICODE_TEXT " + proto::base64_encode(utf8), reply)) return false;
  return reply.rfind("OK 1", 0) == 0;
}

void WaylandKeeperBackend::inject_paste_shortcut() {
  std::string reply;
  (void)transact("PASTE_SHORTCUT", reply);
}

void WaylandKeeperBackend::inject_special_action(uint8_t action) {
  std::string reply;
  (void)transact("SPECIAL " + std::to_string(static_cast<unsigned>(action)), reply);
}

void WaylandKeeperBackend::release_all_held_inputs() {
  std::string reply;
  (void)transact("RELEASE_INPUTS", reply);
}

bool WaylandKeeperBackend::start_native_clipboard(ClipboardChangeCallback on_local_change) {
  stop_native_clipboard();
  std::string reply;
  if (!transact("CLIP_START", reply) || reply.rfind("OK 1", 0) != 0) {
    return false;
  }
  {
    std::lock_guard<std::mutex> lk(clip_mu_);
    clip_cb_ = std::move(on_local_change);
    clip_stop_ = false;
  }
  clip_thread_ = std::thread([this]() { clip_poll_loop(); });
  return true;
}

void WaylandKeeperBackend::stop_native_clipboard() {
  {
    std::lock_guard<std::mutex> lk(clip_mu_);
    if (clip_stop_) return;
    clip_stop_ = true;
    clip_cb_ = nullptr;
  }
  clip_cv_.notify_all();
  if (clip_thread_.joinable()) {
    clip_thread_.join();
  }
  std::string reply;
  (void)transact("CLIP_STOP", reply);
}

void WaylandKeeperBackend::clip_poll_loop() {
  std::unique_lock<std::mutex> lk(clip_mu_);
  while (!clip_stop_) {
    clip_cv_.wait_for(lk, std::chrono::milliseconds(200), [this]() { return clip_stop_; });
    if (clip_stop_) break;
    uint64_t since = clip_last_gen_;
    auto cb = clip_cb_;
    lk.unlock();

    std::string reply;
    if (transact("CLIP_POLL " + std::to_string(since), reply) && reply.rfind("OK ", 0) == 0) {
      size_t sp1 = reply.find(' ');
      size_t sp2 = (sp1 != std::string::npos) ? reply.find(' ', sp1 + 1) : std::string::npos;
      if (sp1 != std::string::npos && sp2 != std::string::npos) {
        uint64_t gen = std::strtoull(reply.substr(sp1 + 1, sp2 - sp1 - 1).c_str(), nullptr, 10);
        std::string b64 = reply.substr(sp2 + 1);
        std::string decoded;
        if (gen > since && b64 != "-" && proto::base64_decode(b64, decoded) && !decoded.empty()) {
          lk.lock();
          clip_last_gen_ = gen;
          lk.unlock();
          if (cb) cb(decoded);
          lk.lock();
          continue;
        }
        lk.lock();
        if (gen > clip_last_gen_) clip_last_gen_ = gen;
        continue;
      }
    }
    lk.lock();
  }
}

void WaylandKeeperBackend::apply_remote_clipboard(const std::string& utf8) {
  std::string reply;
  (void)transact("CLIP_SET " + proto::base64_encode(utf8), reply);
}

void WaylandKeeperBackend::paste_unicode_via_native_clipboard(const std::string& utf8) {
  std::string reply;
  (void)transact("CLIP_PASTE_UNICODE " + proto::base64_encode(utf8), reply);
}

}  // namespace ldq::linux_streamer
