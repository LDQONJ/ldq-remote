#include "wayland_clipboard_sync.hpp"

#include "ext-data-control-v1-client-protocol.h"
#include "protocol.hpp"

#include <wayland-client.h>

#include <algorithm>
#include <cerrno>
#include <chrono>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <fcntl.h>
#include <poll.h>
#include <unistd.h>
#include <unordered_map>

namespace ldq::linux_streamer {

namespace {

constexpr const char* kMimeUtf8Charset = "text/plain;charset=utf-8";
constexpr const char* kMimeUtf8String = "UTF8_STRING";
constexpr const char* kMimeTextPlain = "text/plain";
// Private marker MIME offered on our own data source so self-echoes are skipped deterministically.
constexpr const char* kMimeOwnerMarker = "application/x-ldq-remote-owner";
constexpr const char* kMimeKdePasswordHint = "x-kde-passwordManagerHint";

uint64_t wl_clip_now_ms() {
  using namespace std::chrono;
  return static_cast<uint64_t>(duration_cast<milliseconds>(steady_clock::now().time_since_epoch()).count());
}

void set_nonblock_cloexec(int fd) {
  if (fd < 0) return;
  int fl = ::fcntl(fd, F_GETFL, 0);
  if (fl >= 0) ::fcntl(fd, F_SETFL, fl | O_NONBLOCK);
  int fdfl = ::fcntl(fd, F_GETFD, 0);
  if (fdfl >= 0) ::fcntl(fd, F_SETFD, fdfl | FD_CLOEXEC);
}

struct ProbeState {
  bool has_seat = false;
  bool has_ext_dc = false;
};

void probe_registry_global(
    void* data, wl_registry*, uint32_t, const char* iface, uint32_t) {
  auto* st = static_cast<ProbeState*>(data);
  if (!st || !iface) return;
  if (std::strcmp(iface, wl_seat_interface.name) == 0) {
    st->has_seat = true;
  } else if (std::strcmp(iface, ext_data_control_manager_v1_interface.name) == 0) {
    st->has_ext_dc = true;
  }
}

void probe_registry_remove(void*, wl_registry*, uint32_t) {}

const wl_registry_listener kProbeRegListener = {
    probe_registry_global,
    probe_registry_remove,
};

struct OfferInfo {
  ext_data_control_offer_v1* offer = nullptr;
  bool has_utf8_charset = false;
  bool has_utf8_string = false;
  bool has_text_plain = false;
  bool is_ldq_owner = false;
  bool is_password_hint = false;

  const char* pick_mime() const {
    if (has_utf8_charset) return kMimeUtf8Charset;
    if (has_utf8_string) return kMimeUtf8String;
    if (has_text_plain) return kMimeTextPlain;
    return nullptr;
  }
};

struct LoopCtx {
  WaylandClipboardSync* self = nullptr;
  wl_display* dpy = nullptr;
  wl_seat* seat = nullptr;
  ext_data_control_manager_v1* mgr = nullptr;
  ext_data_control_device_v1* dev = nullptr;
  ext_data_control_source_v1* cur_source = nullptr;
  std::unordered_map<ext_data_control_offer_v1*, OfferInfo*> offers;
  bool initial_selection_seen = false;
  bool finished = false;

  // Accessed via self->mu_ / self->worker_mu_.
  std::mutex* mu = nullptr;
  std::string* owned_text = nullptr;
  std::string* last_sent_text = nullptr;
  uint64_t* suppress_until_ms = nullptr;
  std::atomic<bool>* stop = nullptr;
  WaylandClipboardSync::LocalChangeCallback* cb = nullptr;
  std::mutex* worker_mu = nullptr;
  std::condition_variable* worker_cv = nullptr;
  int* active_workers = nullptr;

  void cleanup_offer(ext_data_control_offer_v1* offer) {
    if (!offer) return;
    auto it = offers.find(offer);
    if (it != offers.end()) {
      delete it->second;
      offers.erase(it);
    }
    ext_data_control_offer_v1_destroy(offer);
  }

  void spawn_worker_read(int fd, bool suppress_emit) {
    WaylandClipboardSync* s = self;
    std::mutex* wmu = worker_mu;
    std::condition_variable* wcv = worker_cv;
    int* wcnt = active_workers;
    std::mutex* state_mu = mu;
    std::string* last_txt = last_sent_text;
    uint64_t* suppress_ms = suppress_until_ms;
    std::atomic<bool>* stop_flag = stop;
    WaylandClipboardSync::LocalChangeCallback* cb_ptr = cb;
    (void)s;
    {
      std::lock_guard<std::mutex> wlk(*wmu);
      ++(*wcnt);
    }
    std::thread([wmu, wcv, wcnt, state_mu, last_txt, suppress_ms, stop_flag, cb_ptr, fd, suppress_emit]() {
      struct Guard {
        std::mutex* mu;
        std::condition_variable* cv;
        int* cnt;
        ~Guard() {
          std::lock_guard<std::mutex> lk(*mu);
          --(*cnt);
          cv->notify_all();
        }
      } guard{wmu, wcv, wcnt};

      std::string raw;
      raw.reserve(4096);
      set_nonblock_cloexec(fd);
      const uint64_t deadline = wl_clip_now_ms() + 1500;
      char buf[4096];
      while (!stop_flag->load() && raw.size() < ldq::kMaxClipboardUtf8Bytes) {
        const uint64_t now = wl_clip_now_ms();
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
          size_t take = std::min<size_t>(static_cast<size_t>(n), ldq::kMaxClipboardUtf8Bytes - raw.size());
          raw.append(buf, take);
        } else if (n == 0) {
          break;
        } else if (errno != EAGAIN && errno != EWOULDBLOCK && errno != EINTR) {
          break;
        }
      }
      ::close(fd);

      if (stop_flag->load() || raw.empty()) return;
      std::string clean = WaylandClipboardSync::normalize_utf8(raw);
      if (clean.empty()) return;

      WaylandClipboardSync::LocalChangeCallback local_cb;
      bool emit = false;
      {
        std::lock_guard<std::mutex> lk(*state_mu);
        if (suppress_emit) {
          *last_txt = clean;
          return;
        }
        const uint64_t now = wl_clip_now_ms();
        const bool suppressed = (now < *suppress_ms) && (clean == *last_txt);
        if (!suppressed && clean != *last_txt) {
          *last_txt = clean;
          local_cb = *cb_ptr;
          emit = true;
        }
      }
      if (emit && local_cb) {
        local_cb(clean);
      }
    }).detach();
  }

  void spawn_worker_write(int fd, std::string payload) {
    std::mutex* wmu = worker_mu;
    std::condition_variable* wcv = worker_cv;
    int* wcnt = active_workers;
    std::atomic<bool>* stop_flag = stop;
    {
      std::lock_guard<std::mutex> wlk(*wmu);
      ++(*wcnt);
    }
    std::thread([wmu, wcv, wcnt, stop_flag, fd, data = std::move(payload)]() {
      struct Guard {
        std::mutex* mu;
        std::condition_variable* cv;
        int* cnt;
        ~Guard() {
          std::lock_guard<std::mutex> lk(*mu);
          --(*cnt);
          cv->notify_all();
        }
      } guard{wmu, wcv, wcnt};

      size_t off = 0;
      while (off < data.size() && !stop_flag->load()) {
        ssize_t n = ::write(fd, data.data() + off, data.size() - off);
        if (n > 0) {
          off += static_cast<size_t>(n);
        } else if (n < 0 && errno == EINTR) {
          continue;
        } else {
          break;
        }
      }
      ::close(fd);
    }).detach();
  }
};

void offer_handle_mime(void* data, ext_data_control_offer_v1*, const char* mime) {
  auto* info = static_cast<OfferInfo*>(data);
  if (!info || !mime) return;
  if (std::strcmp(mime, kMimeOwnerMarker) == 0) {
    info->is_ldq_owner = true;
  } else if (std::strcmp(mime, kMimeKdePasswordHint) == 0) {
    info->is_password_hint = true;
  } else if (std::strcmp(mime, kMimeUtf8Charset) == 0) {
    info->has_utf8_charset = true;
  } else if (std::strcmp(mime, kMimeUtf8String) == 0) {
    info->has_utf8_string = true;
  } else if (std::strcmp(mime, kMimeTextPlain) == 0) {
    info->has_text_plain = true;
  }
}

const ext_data_control_offer_v1_listener kOfferListener = {
    offer_handle_mime,
};

void dev_handle_data_offer(void* data, ext_data_control_device_v1*, ext_data_control_offer_v1* id) {
  auto* ctx = static_cast<LoopCtx*>(data);
  if (!ctx || !id) return;
  auto* info = new OfferInfo{};
  info->offer = id;
  ctx->offers[id] = info;
  ext_data_control_offer_v1_add_listener(id, &kOfferListener, info);
}

void dev_handle_selection(void* data, ext_data_control_device_v1*, ext_data_control_offer_v1* id) {
  auto* ctx = static_cast<LoopCtx*>(data);
  if (!ctx) return;
  const bool is_initial = !ctx->initial_selection_seen;
  ctx->initial_selection_seen = true;

  if (!id) return;
  auto it = ctx->offers.find(id);
  if (it == ctx->offers.end()) {
    ext_data_control_offer_v1_destroy(id);
    return;
  }
  OfferInfo* info = it->second;
  ctx->offers.erase(it);

  const char* mime = (!info->is_ldq_owner && !info->is_password_hint) ? info->pick_mime() : nullptr;
  if (mime) {
    int fds[2] = {-1, -1};
    if (::pipe2(fds, O_CLOEXEC) == 0) {
      ext_data_control_offer_v1_receive(id, mime, fds[1]);
      ::close(fds[1]);
      wl_display_flush(ctx->dpy);
      ctx->spawn_worker_read(fds[0], is_initial);
    }
  }
  delete info;
  ext_data_control_offer_v1_destroy(id);
}

void dev_handle_finished(void* data, ext_data_control_device_v1*) {
  auto* ctx = static_cast<LoopCtx*>(data);
  if (ctx) ctx->finished = true;
}

void dev_handle_primary_selection(void* data, ext_data_control_device_v1*, ext_data_control_offer_v1* id) {
  auto* ctx = static_cast<LoopCtx*>(data);
  if (!ctx || !id) return;
  ctx->cleanup_offer(id);
}

const ext_data_control_device_v1_listener kDevListener = {
    dev_handle_data_offer,
    dev_handle_selection,
    dev_handle_finished,
    dev_handle_primary_selection,
};

void src_handle_send(void* data, ext_data_control_source_v1* source, const char* mime, int32_t fd) {
  auto* ctx = static_cast<LoopCtx*>(data);
  if (!ctx || !mime || std::strcmp(mime, kMimeOwnerMarker) == 0 || source != ctx->cur_source) {
    ::close(fd);
    return;
  }
  std::string payload;
  {
    std::lock_guard<std::mutex> lk(*ctx->mu);
    payload = *ctx->owned_text;
  }
  ctx->spawn_worker_write(fd, std::move(payload));
}

void src_handle_cancelled(void* data, ext_data_control_source_v1* source) {
  auto* ctx = static_cast<LoopCtx*>(data);
  if (!ctx || !source) return;
  if (ctx->cur_source == source) {
    ctx->cur_source = nullptr;
    std::lock_guard<std::mutex> lk(*ctx->mu);
    ctx->owned_text->clear();
  }
  ext_data_control_source_v1_destroy(source);
}

const ext_data_control_source_v1_listener kSrcListener = {
    src_handle_send,
    src_handle_cancelled,
};

void loop_registry_global(
    void* data, wl_registry* reg, uint32_t name, const char* iface, uint32_t version) {
  auto* ctx = static_cast<LoopCtx*>(data);
  if (!ctx || !iface) return;
  if (!ctx->seat && std::strcmp(iface, wl_seat_interface.name) == 0) {
    ctx->seat = static_cast<wl_seat*>(wl_registry_bind(reg, name, &wl_seat_interface, std::min<uint32_t>(version, 1)));
  } else if (!ctx->mgr && std::strcmp(iface, ext_data_control_manager_v1_interface.name) == 0) {
    ctx->mgr = static_cast<ext_data_control_manager_v1*>(
        wl_registry_bind(reg, name, &ext_data_control_manager_v1_interface, 1));
  }
}

void loop_registry_remove(void*, wl_registry*, uint32_t) {}

const wl_registry_listener kLoopRegListener = {
    loop_registry_global,
    loop_registry_remove,
};

}  // namespace

WaylandClipboardSync::~WaylandClipboardSync() {
  stop();
}

std::string WaylandClipboardSync::normalize_utf8(const std::string& raw) {
  if (raw.empty()) return {};
  std::string out;
  out.reserve(std::min(raw.size(), ldq::kMaxClipboardUtf8Bytes));
  for (size_t i = 0; i < raw.size() && out.size() < ldq::kMaxClipboardUtf8Bytes; ++i) {
    char c = raw[i];
    if (c == '\0') continue;
    if (c == '\r') {
      if (i + 1 < raw.size() && raw[i + 1] == '\n') continue;
      out.push_back('\n');
      continue;
    }
    out.push_back(c);
  }
  if (out.size() >= 3 &&
      static_cast<unsigned char>(out[0]) == 0xEF &&
      static_cast<unsigned char>(out[1]) == 0xBB &&
      static_cast<unsigned char>(out[2]) == 0xBF) {
    out.erase(0, 3);
  }
  return out;
}

bool WaylandClipboardSync::probe_available(const std::string& wayland_display) const {
  const char* req = wayland_display.empty() ? std::getenv("WAYLAND_DISPLAY") : wayland_display.c_str();
  if (!req || req[0] == '\0') req = "wayland-0";
  wl_display* dpy = wl_display_connect(req);
  if (!dpy) return false;

  ProbeState st{};
  wl_registry* reg = wl_display_get_registry(dpy);
  if (reg) {
    wl_registry_add_listener(reg, &kProbeRegListener, &st);
    wl_display_roundtrip(dpy);
    wl_registry_destroy(reg);
  }
  wl_display_disconnect(dpy);
  return st.has_seat && st.has_ext_dc;
}

bool WaylandClipboardSync::start(LocalChangeCallback on_local_change, const std::string& wayland_display) {
  stop();
  {
    std::lock_guard<std::mutex> lk(mu_);
    on_local_change_ = std::move(on_local_change);
    has_pending_set_ = false;
    pending_set_text_.clear();
    owned_text_.clear();
    last_sent_text_.clear();
    suppress_until_ms_ = 0;
  }
  wayland_display_ = wayland_display;
  stop_.store(false);
  if (::pipe2(wake_fds_, O_NONBLOCK | O_CLOEXEC) != 0) {
    return false;
  }
  running_.store(true);
  thread_ = std::thread([this]() { run_loop(); });
  return true;
}

void WaylandClipboardSync::stop() {
  stop_.store(true);
  notify_wakeup();
  if (thread_.joinable()) {
    thread_.join();
  }
  running_.store(false);
  wait_workers();
  for (int& fd : wake_fds_) {
    if (fd >= 0) {
      ::close(fd);
      fd = -1;
    }
  }
}

void WaylandClipboardSync::wait_workers() {
  std::unique_lock<std::mutex> lk(worker_mu_);
  worker_cv_.wait(lk, [this]() { return active_workers_ == 0; });
}

void WaylandClipboardSync::notify_wakeup() {
  if (wake_fds_[1] >= 0) {
    char b = 1;
    ssize_t ignored = ::write(wake_fds_[1], &b, 1);
    (void)ignored;
  }
}

void WaylandClipboardSync::apply_remote_text(const std::string& utf8) {
  std::string clean = normalize_utf8(utf8);
  if (clean.empty() || !running_.load()) return;
  {
    std::lock_guard<std::mutex> lk(mu_);
    pending_set_text_ = std::move(clean);
    has_pending_set_ = true;
    ++queued_set_seq_;
    last_sent_text_ = pending_set_text_;
    suppress_until_ms_ = wl_clip_now_ms() + 800;
  }
  notify_wakeup();
}

void WaylandClipboardSync::paste_unicode_text(
    const std::string& utf8, const std::function<void()>& trigger_paste) {
  std::string clean = normalize_utf8(utf8);
  if (clean.empty() || !running_.load()) return;
  uint64_t target_seq = 0;
  {
    std::lock_guard<std::mutex> lk(mu_);
    pending_set_text_ = std::move(clean);
    has_pending_set_ = true;
    target_seq = ++queued_set_seq_;
    last_sent_text_ = pending_set_text_;
    suppress_until_ms_ = wl_clip_now_ms() + 800;
  }
  notify_wakeup();
  {
    std::unique_lock<std::mutex> lk(mu_);
    set_cv_.wait_for(lk, std::chrono::milliseconds(150), [&]() {
      return applied_set_seq_ >= target_seq || stop_.load() || !running_.load();
    });
  }
  std::this_thread::sleep_for(std::chrono::milliseconds(15));
  if (trigger_paste) {
    trigger_paste();
  }
}

void WaylandClipboardSync::run_loop() {
  const char* req = wayland_display_.empty() ? std::getenv("WAYLAND_DISPLAY") : wayland_display_.c_str();
  if (!req || req[0] == '\0') req = "wayland-0";
  wl_display* dpy = wl_display_connect(req);
  if (!dpy) {
    std::fprintf(stderr, "[clip] failed to connect Wayland display %s for ext-data-control\n", req);
    std::fflush(stderr);
    running_.store(false);
    return;
  }

  LoopCtx ctx{};
  ctx.self = this;
  ctx.dpy = dpy;
  ctx.mu = &mu_;
  ctx.owned_text = &owned_text_;
  ctx.last_sent_text = &last_sent_text_;
  ctx.suppress_until_ms = &suppress_until_ms_;
  ctx.stop = &stop_;
  ctx.cb = &on_local_change_;
  ctx.worker_mu = &worker_mu_;
  ctx.worker_cv = &worker_cv_;
  ctx.active_workers = &active_workers_;

  wl_registry* reg = wl_display_get_registry(dpy);
  if (reg) {
    wl_registry_add_listener(reg, &kLoopRegListener, &ctx);
    wl_display_roundtrip(dpy);
  }
  if (!ctx.seat || !ctx.mgr) {
    std::fprintf(stderr, "[clip] ext_data_control_manager_v1 or wl_seat missing on %s\n", req);
    std::fflush(stderr);
    if (ctx.mgr) ext_data_control_manager_v1_destroy(ctx.mgr);
    if (ctx.seat) wl_seat_destroy(ctx.seat);
    if (reg) wl_registry_destroy(reg);
    wl_display_disconnect(dpy);
    running_.store(false);
    return;
  }

  ctx.dev = ext_data_control_manager_v1_get_data_device(ctx.mgr, ctx.seat);
  ext_data_control_device_v1_add_listener(ctx.dev, &kDevListener, &ctx);
  wl_display_roundtrip(dpy);

  std::printf("[clip] Wayland ext-data-control-v1 clipboard sync started (%s)\n", req);
  std::fflush(stdout);

  const int wl_fd = wl_display_get_fd(dpy);
  while (!stop_.load() && !ctx.finished) {
    // Apply any pending selection update queued by the remote viewer.
    bool do_set = false;
    std::string set_text;
    uint64_t set_seq = 0;
    {
      std::lock_guard<std::mutex> lk(mu_);
      if (has_pending_set_) {
        has_pending_set_ = false;
        set_text = pending_set_text_;
        set_seq = queued_set_seq_;
        owned_text_ = set_text;
        do_set = true;
      }
    }
    if (do_set) {
      if (ctx.cur_source) {
        ext_data_control_source_v1_destroy(ctx.cur_source);
        ctx.cur_source = nullptr;
      }
      ctx.cur_source = ext_data_control_manager_v1_create_data_source(ctx.mgr);
      ext_data_control_source_v1_add_listener(ctx.cur_source, &kSrcListener, &ctx);
      ext_data_control_source_v1_offer(ctx.cur_source, kMimeUtf8Charset);
      ext_data_control_source_v1_offer(ctx.cur_source, kMimeTextPlain);
      ext_data_control_source_v1_offer(ctx.cur_source, kMimeUtf8String);
      ext_data_control_source_v1_offer(ctx.cur_source, kMimeOwnerMarker);
      ext_data_control_device_v1_set_selection(ctx.dev, ctx.cur_source);
      wl_display_flush(dpy);
      {
        std::lock_guard<std::mutex> lk(mu_);
        if (set_seq > applied_set_seq_) {
          applied_set_seq_ = set_seq;
        }
      }
      set_cv_.notify_all();
    }

    while (wl_display_prepare_read(dpy) != 0) {
      if (wl_display_dispatch_pending(dpy) < 0) {
        ctx.finished = true;
        break;
      }
    }
    if (ctx.finished || stop_.load()) {
      wl_display_cancel_read(dpy);
      break;
    }
    if (wl_display_flush(dpy) < 0 && errno != EAGAIN) {
      wl_display_cancel_read(dpy);
      break;
    }

    pollfd pfds[2]{};
    pfds[0].fd = wl_fd;
    pfds[0].events = POLLIN;
    pfds[1].fd = wake_fds_[0];
    pfds[1].events = POLLIN;
    int prc = ::poll(pfds, 2, 200);
    if (prc > 0 && (pfds[0].revents & POLLIN)) {
      if (wl_display_read_events(dpy) < 0) {
        break;
      }
    } else {
      wl_display_cancel_read(dpy);
      if (prc > 0 && (pfds[0].revents & (POLLERR | POLLHUP))) {
        break;
      }
    }
    if (prc > 0 && (pfds[1].revents & POLLIN)) {
      char sink[64];
      while (::read(wake_fds_[0], sink, sizeof(sink)) > 0) {}
    }
    if (wl_display_dispatch_pending(dpy) < 0) {
      break;
    }
  }

  for (auto& kv : ctx.offers) {
    delete kv.second;
    ext_data_control_offer_v1_destroy(kv.first);
  }
  ctx.offers.clear();
  if (ctx.cur_source) {
    ext_data_control_source_v1_destroy(ctx.cur_source);
    ctx.cur_source = nullptr;
  }
  if (ctx.dev) ext_data_control_device_v1_destroy(ctx.dev);
  if (ctx.mgr) ext_data_control_manager_v1_destroy(ctx.mgr);
  if (ctx.seat) wl_seat_destroy(ctx.seat);
  if (reg) wl_registry_destroy(reg);
  wl_display_disconnect(dpy);
  running_.store(false);
  set_cv_.notify_all();
}

}  // namespace ldq::linux_streamer
