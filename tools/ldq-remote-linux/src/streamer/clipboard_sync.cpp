#include "clipboard_sync.hpp"

#include "protocol.hpp"

#include <X11/Xatom.h>
#include <X11/Xlib.h>
#include <X11/extensions/Xfixes.h>
#include <algorithm>
#include <chrono>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <fcntl.h>
#include <poll.h>
#include <unistd.h>
#include <vector>

namespace ldq::linux_streamer {

namespace {

uint64_t clip_now_ms() {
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

std::string read_window_property_utf8(Display* dpy, Window win, Atom prop) {
  std::string out;
  long offset_words = 0;
  const long chunk_words = 16384; // 64 KiB per round trip
  while (out.size() < ldq::kMaxClipboardUtf8Bytes) {
    Atom actual_type = None;
    int actual_format = 0;
    unsigned long nitems = 0;
    unsigned long bytes_after = 0;
    unsigned char* data = nullptr;
    int rc = XGetWindowProperty(dpy, win, prop, offset_words, chunk_words, True,
                                AnyPropertyType, &actual_type, &actual_format,
                                &nitems, &bytes_after, &data);
    if (rc != Success) {
      if (data) XFree(data);
      break;
    }
    if (data && nitems > 0 && actual_format == 8) {
      size_t take = std::min<size_t>(nitems, ldq::kMaxClipboardUtf8Bytes - out.size());
      out.append(reinterpret_cast<const char*>(data), take);
      offset_words += static_cast<long>((nitems + 3) / 4);
    }
    if (data) XFree(data);
    if (bytes_after == 0 || nitems == 0 || actual_format != 8) break;
  }
  return out;
}

}  // namespace

ClipboardSync::~ClipboardSync() {
  stop();
}

std::string ClipboardSync::normalize_utf8(const std::string& raw) {
  if (raw.empty()) return {};
  std::string out;
  out.reserve(std::min(raw.size(), ldq::kMaxClipboardUtf8Bytes));
  for (size_t i = 0; i < raw.size() && out.size() < ldq::kMaxClipboardUtf8Bytes; ++i) {
    char c = raw[i];
    if (c == '\0') continue;
    if (c == '\r') {
      if (i + 1 < raw.size() && raw[i + 1] == '\n') {
        continue;
      }
      out.push_back('\n');
      continue;
    }
    out.push_back(c);
  }
  // Strip UTF-8 BOM if present.
  if (out.size() >= 3 &&
      static_cast<unsigned char>(out[0]) == 0xEF &&
      static_cast<unsigned char>(out[1]) == 0xBB &&
      static_cast<unsigned char>(out[2]) == 0xBF) {
    out.erase(0, 3);
  }
  return out;
}

bool ClipboardSync::start(LocalChangeCallback on_local_change, const std::string& display_name) {
  stop();
  on_local_change_ = std::move(on_local_change);
  display_name_ = display_name;
  stop_.store(false);

  if (::pipe(wake_fds_) == 0) {
    set_nonblock_cloexec(wake_fds_[0]);
    set_nonblock_cloexec(wake_fds_[1]);
  }
  thread_ = std::thread([this]() { run_loop(); });
  return true;
}

void ClipboardSync::stop() {
  stop_.store(true);
  notify_wakeup();
  if (thread_.joinable()) {
    thread_.join();
  }
  for (int& fd : wake_fds_) {
    if (fd >= 0) {
      ::close(fd);
      fd = -1;
    }
  }
}

void ClipboardSync::notify_wakeup() {
  if (wake_fds_[1] >= 0) {
    char b = 1;
    ssize_t ignored = ::write(wake_fds_[1], &b, 1);
    (void)ignored;
  }
}

void ClipboardSync::queue_set_clipboard(const std::string& utf8, bool suppress_echo) {
  {
    std::lock_guard<std::mutex> lk(state_mu_);
    pending_set_text_ = utf8;
    pending_suppress_echo_ = suppress_echo;
    has_pending_set_ = true;
    ++change_gen_;
    if (suppress_echo) {
      last_sent_text_ = utf8;
      suppress_until_ms_ = clip_now_ms() + 700;
    }
  }
  notify_wakeup();
}

void ClipboardSync::apply_remote_text(const std::string& utf8) {
  std::string clean = normalize_utf8(utf8);
  if (clean.empty()) return;
  {
    std::lock_guard<std::mutex> lk(restore_mu_);
    restore_pending_ = false;
  }
  {
    std::lock_guard<std::mutex> lk(state_mu_);
    last_known_local_ = clean;
  }
  queue_set_clipboard(clean, true);
}

void ClipboardSync::paste_unicode_text(const std::string& utf8, const std::function<void()>& trigger_paste) {
  std::string clean = normalize_utf8(utf8);
  if (clean.empty()) return;

  std::string prev;
  bool had_prev = false;
  uint64_t expected_gen = 0;
  bool keep_existing_restore = false;
  {
    std::lock_guard<std::mutex> rlk(restore_mu_);
    if (restore_pending_) {
      prev = restore_prev_text_;
      had_prev = restore_had_prev_;
      keep_existing_restore = true;
    }
  }
  {
    std::lock_guard<std::mutex> lk(state_mu_);
    if (!keep_existing_restore) {
      if (!owned_text_.empty()) {
        prev = owned_text_;
        had_prev = true;
      } else if (!last_known_local_.empty()) {
        prev = last_known_local_;
        had_prev = true;
      }
    }
    pending_set_text_ = clean;
    pending_suppress_echo_ = true;
    has_pending_set_ = true;
    expected_gen = ++change_gen_;
    last_sent_text_ = clean;
    suppress_until_ms_ = clip_now_ms() + 800;
  }
  notify_wakeup();

  // Give the X11 clipboard thread a brief moment to claim CLIPBOARD ownership before Ctrl+V.
  std::this_thread::sleep_for(std::chrono::milliseconds(18));
  if (trigger_paste) {
    trigger_paste();
  }

  // Schedule non-destructive restore once the target app has finished reading SelectionRequest.
  {
    std::lock_guard<std::mutex> lk(restore_mu_);
    restore_prev_text_ = std::move(prev);
    restore_had_prev_ = had_prev;
    restore_expected_gen_ = expected_gen;
    restore_at_ms_ = clip_now_ms() + 260;
    restore_pending_ = true;
  }
  notify_wakeup();
}

void ClipboardSync::run_loop() {
  const char* req = display_name_.empty() ? std::getenv("DISPLAY") : display_name_.c_str();
  if (!req || req[0] == '\0') req = ":0";

  Display* dpy = XOpenDisplay(req);
  if (!dpy) {
    std::fprintf(stderr, "[clip] failed to open X11 display %s\n", req);
    return;
  }

  const int screen = DefaultScreen(dpy);
  Window root = RootWindow(dpy, screen);
  Window win = XCreateSimpleWindow(dpy, root, -10, -10, 1, 1, 0, 0, 0);

  Atom atom_clipboard = XInternAtom(dpy, "CLIPBOARD", False);
  Atom atom_utf8 = XInternAtom(dpy, "UTF8_STRING", False);
  Atom atom_targets = XInternAtom(dpy, "TARGETS", False);
  Atom atom_text = XInternAtom(dpy, "TEXT", False);
  Atom atom_string = XA_STRING;
  Atom atom_prop = XInternAtom(dpy, "LDQ_CLIPBOARD_DATA", False);

  int xfixes_ev = 0, xfixes_err = 0;
  bool has_xfixes = XFixesQueryExtension(dpy, &xfixes_ev, &xfixes_err) != 0;
  if (has_xfixes) {
    XFixesSelectSelectionInput(dpy, win, atom_clipboard, XFixesSetSelectionOwnerNotifyMask);
  }
  XFlush(dpy);

  int xfd = ConnectionNumber(dpy);
  std::printf("[clip] X11 clipboard sync started (xfixes=%d)\n", has_xfixes ? 1 : 0);
  std::fflush(stdout);

  while (!stop_.load()) {
    // Handle any queued clipboard ownership updates from client or IME paste helper.
    {
      bool do_set = false;
      std::string text;
      {
        std::lock_guard<std::mutex> lk(state_mu_);
        if (has_pending_set_) {
          has_pending_set_ = false;
          text = pending_set_text_;
          owned_text_ = text;
          do_set = true;
        }
      }
      if (do_set) {
        XSetSelectionOwner(dpy, atom_clipboard, win, CurrentTime);
        XFlush(dpy);
      }
    }

    // Handle deferred clipboard restore after temporary Unicode paste.
    {
      bool do_restore = false;
      std::string restore_txt;
      bool had_prev = false;
      uint64_t expected_gen = 0;
      uint64_t now = clip_now_ms();
      {
        std::lock_guard<std::mutex> lk(restore_mu_);
        if (restore_pending_ && now >= restore_at_ms_) {
          restore_pending_ = false;
          restore_txt = std::move(restore_prev_text_);
          had_prev = restore_had_prev_;
          expected_gen = restore_expected_gen_;
          do_restore = true;
        }
      }
      if (do_restore) {
        bool still_ours = false;
        {
          std::lock_guard<std::mutex> lk(state_mu_);
          if (change_gen_ == expected_gen) {
            still_ours = true;
            if (had_prev) {
              owned_text_ = restore_txt;
              last_sent_text_ = restore_txt;
              suppress_until_ms_ = clip_now_ms() + 700;
            } else {
              owned_text_.clear();
            }
          }
        }
        if (still_ours) {
          if (had_prev) {
            XSetSelectionOwner(dpy, atom_clipboard, win, CurrentTime);
          } else {
            XSetSelectionOwner(dpy, atom_clipboard, None, CurrentTime);
          }
          XFlush(dpy);
        }
      }
    }

    while (XPending(dpy) > 0) {
      XEvent ev{};
      XNextEvent(dpy, &ev);

      if (has_xfixes && ev.type == xfixes_ev + XFixesSelectionNotify) {
        auto* sev = reinterpret_cast<XFixesSelectionNotifyEvent*>(&ev);
        if (sev->selection == atom_clipboard && sev->owner != win && sev->owner != None) {
          XConvertSelection(dpy, atom_clipboard, atom_utf8, atom_prop, win, CurrentTime);
          XFlush(dpy);
        }
      } else if (ev.type == SelectionNotify) {
        auto* sn = &ev.xselection;
        if (sn->selection == atom_clipboard && sn->property != None) {
          std::string raw = read_window_property_utf8(dpy, win, sn->property);
          if (raw.empty() && sn->target == atom_utf8) {
            XConvertSelection(dpy, atom_clipboard, atom_string, atom_prop, win, CurrentTime);
            XFlush(dpy);
            continue;
          }
          std::string clean = normalize_utf8(raw);
          if (!clean.empty()) {
            bool emit = false;
            {
              std::lock_guard<std::mutex> lk(state_mu_);
              bool suppress = (clip_now_ms() < suppress_until_ms_) && (clean == last_sent_text_);
              if (!suppress && clean != last_sent_text_) {
                last_sent_text_ = clean;
                last_known_local_ = clean;
                // A genuine host-side copy cancels any pending IME temp restore.
                ++change_gen_;
                emit = true;
              }
            }
            if (emit && on_local_change_) {
              on_local_change_(clean);
            }
          }
        }
      } else if (ev.type == SelectionRequest) {
        auto* req_ev = &ev.xselectionrequest;
        XSelectionEvent reply{};
        reply.type = SelectionNotify;
        reply.display = req_ev->display;
        reply.requestor = req_ev->requestor;
        reply.selection = req_ev->selection;
        reply.target = req_ev->target;
        reply.time = req_ev->time;
        reply.property = None;

        if (req_ev->selection == atom_clipboard && req_ev->property != None) {
          std::string data;
          {
            std::lock_guard<std::mutex> lk(state_mu_);
            data = owned_text_;
          }
          if (req_ev->target == atom_targets) {
            Atom targets[] = {atom_targets, atom_utf8, atom_text, atom_string};
            XChangeProperty(dpy, req_ev->requestor, req_ev->property, XA_ATOM, 32,
                            PropModeReplace, reinterpret_cast<unsigned char*>(targets), 4);
            reply.property = req_ev->property;
          } else if (req_ev->target == atom_utf8 || req_ev->target == atom_string || req_ev->target == atom_text) {
            Atom fmt_atom = (req_ev->target == atom_string) ? atom_string : atom_utf8;
            XChangeProperty(dpy, req_ev->requestor, req_ev->property, fmt_atom, 8,
                            PropModeReplace, reinterpret_cast<const unsigned char*>(data.data()),
                            static_cast<int>(data.size()));
            reply.property = req_ev->property;
          }
        }
        XSendEvent(dpy, req_ev->requestor, False, 0, reinterpret_cast<XEvent*>(&reply));
        XFlush(dpy);
      } else if (ev.type == SelectionClear) {
        // Another app took clipboard ownership; clear our owned buffer cleanly.
        std::lock_guard<std::mutex> lk(state_mu_);
        owned_text_.clear();
      }
    }

    struct pollfd pfds[2]{};
    nfds_t nfds = 1;
    pfds[0].fd = xfd;
    pfds[0].events = POLLIN;
    if (wake_fds_[0] >= 0) {
      pfds[1].fd = wake_fds_[0];
      pfds[1].events = POLLIN;
      nfds = 2;
    }
    int timeout_ms = 50;
    {
      std::lock_guard<std::mutex> lk(restore_mu_);
      if (restore_pending_) {
        uint64_t now = clip_now_ms();
        timeout_ms = (restore_at_ms_ > now) ? static_cast<int>(std::min<uint64_t>(50, restore_at_ms_ - now)) : 1;
      }
    }
    int prc = ::poll(pfds, nfds, timeout_ms);
    if (prc > 0 && nfds == 2 && (pfds[1].revents & POLLIN)) {
      char sink[64];
      while (::read(wake_fds_[0], sink, sizeof(sink)) > 0) {}
    }
  }

  XDestroyWindow(dpy, win);
  XCloseDisplay(dpy);
}

}  // namespace ldq::linux_streamer
