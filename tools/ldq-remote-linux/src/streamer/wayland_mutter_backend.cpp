#include "wayland_mutter_backend.hpp"

#include "keymap_win_to_x11.hpp"
#include "protocol.hpp"
#include "vdd_keeper_protocol.hpp"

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
#include <numeric>
#include <poll.h>
#include <sstream>
#include <unistd.h>

namespace ldq::linux_streamer {

namespace {

constexpr const char* kDisplayConfigBus = "org.gnome.Mutter.DisplayConfig";
constexpr const char* kDisplayConfigPath = "/org/gnome/Mutter/DisplayConfig";
constexpr const char* kDisplayConfigIface = "org.gnome.Mutter.DisplayConfig";

constexpr const char* kRemoteDesktopBus = "org.gnome.Mutter.RemoteDesktop";
constexpr const char* kRemoteDesktopPath = "/org/gnome/Mutter/RemoteDesktop";
constexpr const char* kRemoteDesktopIface = "org.gnome.Mutter.RemoteDesktop";
constexpr const char* kRemoteDesktopSessionIface = "org.gnome.Mutter.RemoteDesktop.Session";

constexpr const char* kScreenCastBus = "org.gnome.Mutter.ScreenCast";
constexpr const char* kScreenCastPath = "/org/gnome/Mutter/ScreenCast";
constexpr const char* kScreenCastIface = "org.gnome.Mutter.ScreenCast";
constexpr const char* kScreenCastSessionIface = "org.gnome.Mutter.ScreenCast.Session";
constexpr const char* kScreenCastStreamIface = "org.gnome.Mutter.ScreenCast.Stream";

constexpr const char* kGnomeOverlayBus = "com.ldq.RemotePrivacy";
constexpr const char* kGnomeOverlayPath = "/com/ldq/RemotePrivacy";
constexpr const char* kGnomeOverlayIface = "com.ldq.RemotePrivacy";

constexpr const char* kScreenSaverBus = "org.gnome.ScreenSaver";
constexpr const char* kScreenSaverPath = "/org/gnome/ScreenSaver";
constexpr const char* kScreenSaverIface = "org.gnome.ScreenSaver";

bool contains_case_insensitive(const char* haystack, const char* needle) {
  if (!haystack || !needle || needle[0] == '\0') return false;
  std::string h(haystack);
  std::string n(needle);
  std::transform(h.begin(), h.end(), h.begin(),
                 [](unsigned char c) { return static_cast<char>(std::tolower(c)); });
  std::transform(n.begin(), n.end(), n.begin(),
                 [](unsigned char c) { return static_cast<char>(std::tolower(c)); });
  return h.find(n) != std::string::npos;
}

std::once_flag g_pw_init_once;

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

bool is_numpad_data_scancode(uint16_t sc, bool extended) {
  if (extended) return false;
  switch (sc) {
    case 0x47: case 0x48: case 0x49:
    case 0x4B: case 0x4C: case 0x4D:
    case 0x4F: case 0x50: case 0x51:
    case 0x52: case 0x53:
      return true;
    default:
      return false;
  }
}

std::vector<DisplayModeOption> default_virtual_mode_presets() {
  return {
      {3840, 2160, 60},
      {2560, 1600, 60},
      {2560, 1440, 60},
      {1920, 1200, 60},
      {1920, 1080, 60},
      {1680, 1050, 60},
      {1600, 900, 60},
      {1440, 900, 60},
      {1280, 800, 60},
      {1280, 720, 60},
  };
}

const spa_pod* build_pw_enum_format(
    spa_pod_builder* b, bool fixed_size, uint32_t w, uint32_t h, uint32_t fps) {
  spa_fraction fzero = SPA_FRACTION(0, 1);
  spa_fraction fdef = SPA_FRACTION(std::clamp<uint32_t>(fps, 15, 120), 1);
  spa_fraction fmn = SPA_FRACTION(1, 1);
  spa_fraction fmx = SPA_FRACTION(120, 1);

  if (fixed_size && w >= 320 && h >= 240) {
    spa_rectangle sz = SPA_RECTANGLE(w, h);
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
        SPA_FORMAT_VIDEO_size, SPA_POD_Rectangle(&sz),
        SPA_FORMAT_VIDEO_framerate, SPA_POD_Fraction(&fzero),
        SPA_FORMAT_VIDEO_maxFramerate, SPA_POD_CHOICE_RANGE_Fraction(&fdef, &fmn, &fmx)));
  }

  spa_rectangle def = SPA_RECTANGLE(w >= 320 ? w : 1920, h >= 240 ? h : 1080);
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

const pw_stream_events kPwEvents = {
    PW_VERSION_STREAM_EVENTS,
    nullptr,  // destroy
    [](void* data, enum pw_stream_state old, enum pw_stream_state state, const char* err) {
      WaylandMutterBackend::on_pw_state_changed(data, static_cast<int>(old), static_cast<int>(state), err);
    },
    nullptr,  // control_info
    nullptr,  // io_changed
    [](void* data, uint32_t id, const struct spa_pod* param) {
      WaylandMutterBackend::on_pw_param_changed(data, id, param);
    },
    nullptr,  // add_buffer
    nullptr,  // remove_buffer
    [](void* data) { WaylandMutterBackend::on_pw_process(data); },
    nullptr,  // drained
    nullptr,  // command
    nullptr,  // trigger_done
};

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

}  // namespace

WaylandMutterBackend::~WaylandMutterBackend() {
  close();
}

void WaylandMutterBackend::on_pw_state_changed(void* userdata, int old_state, int state, const char* err) {
  auto* self = static_cast<WaylandMutterBackend*>(userdata);
  if (err && err[0] != '\0') {
    std::fprintf(stderr, "[wayland] pipewire state %d -> %d error: %s\n", old_state, state, err);
    std::fflush(stderr);
  }
  if (self && !self->shutting_down_.load() && !self->pw_tearing_down_.load()) {
    if (state == PW_STREAM_STATE_ERROR ||
        (old_state == PW_STREAM_STATE_STREAMING && state == PW_STREAM_STATE_UNCONNECTED)) {
      std::fprintf(stderr, "[wayland] PipeWire stream lost (state %d -> %d); marking session dead\n", old_state, state);
      std::fflush(stderr);
      self->session_lost_.store(true);
    }
  }
}

void WaylandMutterBackend::on_pw_param_changed(void* userdata, uint32_t id, const spa_pod* param) {
  auto* self = static_cast<WaylandMutterBackend*>(userdata);
  if (self) self->handle_pw_param_changed(id, param);
}

void WaylandMutterBackend::on_pw_process(void* userdata) {
  auto* self = static_cast<WaylandMutterBackend*>(userdata);
  if (self) self->handle_pw_process();
}

bool WaylandMutterBackend::is_virtual_monitor_info(const MonitorInfo& m) {
  return m.vendor == "MetaVendor" ||
         m.product.find("Virtual") != std::string::npos ||
         m.connector.rfind("Meta-", 0) == 0;
}

bool WaylandMutterBackend::is_remote_virtual_monitor_info(const MonitorInfo& m) {
  return m.product == "Virtual remote monitor" ||
         m.product.find("remote monitor") != std::string::npos;
}

double WaylandMutterBackend::pick_closest_scale(const std::vector<double>& supported, double target) {
  if (supported.empty()) return 1.0;
  double best = supported[0];
  double best_diff = std::fabs(best - target);
  for (double s : supported) {
    double d = std::fabs(s - target);
    if (d < best_diff) {
      best = s;
      best_diff = d;
    }
  }
  return best;
}

void WaylandMutterBackend::align_virtual_dimensions_for_scale(
    uint32_t req_w, uint32_t req_h, int scale_pct, uint32_t& out_w, uint32_t& out_h) {
  uint32_t w = std::clamp<uint32_t>(req_w > 0 ? req_w : 1920, 320, 7680);
  uint32_t h = std::clamp<uint32_t>(req_h > 0 ? req_h : 1080, 240, 4320);
  int pct = scale_pct > 0 ? std::clamp(scale_pct, 100, 300) : 100;
  int g = std::gcd(pct, 100);
  int num = pct / g;
  uint32_t step = static_cast<uint32_t>(std::lcm(2, num));
  if (step < 2) step = 2;
  // Round to nearest multiple of `step` so both physical (even) and logical (W/scale, H/scale)
  // are exact integers — guaranteeing Mutter exposes exact `scale_pct / 100.0` in supported_scales.
  uint32_t aw = ((w + step / 2) / step) * step;
  uint32_t ah = ((h + step / 2) / step) * step;
  out_w = std::clamp<uint32_t>(aw, std::max<uint32_t>(320, step), (7680 / step) * step);
  out_h = std::clamp<uint32_t>(ah, std::max<uint32_t>(240, step), (4320 / step) * step);
}

std::string WaylandMutterBackend::normalize_utf8(const std::string& raw) {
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

void WaylandMutterBackend::dbus_thread_main() {
  gctx_ = g_main_context_new();
  gloop_ = g_main_loop_new(gctx_, FALSE);
  g_main_context_push_thread_default(gctx_);

  GError* err = nullptr;
  gchar* addr = g_dbus_address_get_for_bus_sync(G_BUS_TYPE_SESSION, nullptr, &err);
  if (!addr) {
    if (err) {
      std::fprintf(stderr, "[wayland] session D-Bus unavailable: %s\n", err->message);
      g_error_free(err);
    }
    {
      std::lock_guard<std::mutex> lk(dbus_init_mu_);
      dbus_init_done_ = true;
      dbus_init_ok_ = false;
    }
    dbus_init_cv_.notify_all();
    g_main_context_pop_thread_default(gctx_);
    return;
  }

  bus_ = g_dbus_connection_new_for_address_sync(
      addr,
      static_cast<GDBusConnectionFlags>(
          G_DBUS_CONNECTION_FLAGS_AUTHENTICATION_CLIENT |
          G_DBUS_CONNECTION_FLAGS_MESSAGE_BUS_CONNECTION),
      nullptr,
      nullptr,
      &err);
  g_free(addr);

  if (!bus_) {
    if (err) {
      std::fprintf(stderr, "[wayland] failed to connect private session D-Bus: %s\n", err->message);
      g_error_free(err);
    }
    {
      std::lock_guard<std::mutex> lk(dbus_init_mu_);
      dbus_init_done_ = true;
      dbus_init_ok_ = false;
    }
    dbus_init_cv_.notify_all();
    g_main_context_pop_thread_default(gctx_);
    return;
  }

  g_dbus_connection_set_exit_on_close(bus_, FALSE);

  auto sig_cb = [](GDBusConnection*, const gchar* sender, const gchar* path,
                   const gchar* iface, const gchar* sig, GVariant* params, gpointer data) {
    auto* self = static_cast<WaylandMutterBackend*>(data);
    if (self && !self->shutting_down_.load()) {
      self->on_dbus_signal(sender, path, iface, sig, params);
    }
  };

  sub_pw_added_ = g_dbus_connection_signal_subscribe(
      bus_, kScreenCastBus, kScreenCastStreamIface, "PipeWireStreamAdded",
      nullptr, nullptr, G_DBUS_SIGNAL_FLAGS_NONE, sig_cb, this, nullptr);
  sub_rd_closed_ = g_dbus_connection_signal_subscribe(
      bus_, kRemoteDesktopBus, kRemoteDesktopSessionIface, "Closed",
      nullptr, nullptr, G_DBUS_SIGNAL_FLAGS_NONE, sig_cb, this, nullptr);
  sub_sel_owner_ = g_dbus_connection_signal_subscribe(
      bus_, kRemoteDesktopBus, kRemoteDesktopSessionIface, "SelectionOwnerChanged",
      nullptr, nullptr, G_DBUS_SIGNAL_FLAGS_NONE, sig_cb, this, nullptr);
  sub_sel_xfer_ = g_dbus_connection_signal_subscribe(
      bus_, kRemoteDesktopBus, kRemoteDesktopSessionIface, "SelectionTransfer",
      nullptr, nullptr, G_DBUS_SIGNAL_FLAGS_NONE, sig_cb, this, nullptr);
  sub_rd_props_ = g_dbus_connection_signal_subscribe(
      bus_, kRemoteDesktopBus, "org.freedesktop.DBus.Properties", "PropertiesChanged",
      nullptr, nullptr, G_DBUS_SIGNAL_FLAGS_NONE, sig_cb, this, nullptr);
  sub_mon_changed_ = g_dbus_connection_signal_subscribe(
      bus_, kDisplayConfigBus, kDisplayConfigIface, "MonitorsChanged",
      kDisplayConfigPath, nullptr, G_DBUS_SIGNAL_FLAGS_NONE, sig_cb, this, nullptr);
  sub_screensaver_ = g_dbus_connection_signal_subscribe(
      bus_, nullptr, kScreenSaverIface, "ActiveChanged",
      kScreenSaverPath, nullptr, G_DBUS_SIGNAL_FLAGS_NONE, sig_cb, this, nullptr);

  {
    std::lock_guard<std::mutex> lk(dbus_init_mu_);
    dbus_init_done_ = true;
    dbus_init_ok_ = true;
  }
  dbus_init_cv_.notify_all();

  g_main_loop_run(gloop_);

  if (mon_reconcile_timer_id_ != 0 && gctx_) {
    if (GSource* src = g_main_context_find_source_by_id(gctx_, mon_reconcile_timer_id_)) {
      g_source_destroy(src);
    }
    mon_reconcile_timer_id_ = 0;
  }

  if (bus_) {
    if (sub_pw_added_) g_dbus_connection_signal_unsubscribe(bus_, sub_pw_added_);
    if (sub_rd_closed_) g_dbus_connection_signal_unsubscribe(bus_, sub_rd_closed_);
    if (sub_sel_owner_) g_dbus_connection_signal_unsubscribe(bus_, sub_sel_owner_);
    if (sub_sel_xfer_) g_dbus_connection_signal_unsubscribe(bus_, sub_sel_xfer_);
    if (sub_rd_props_) g_dbus_connection_signal_unsubscribe(bus_, sub_rd_props_);
    if (sub_mon_changed_) g_dbus_connection_signal_unsubscribe(bus_, sub_mon_changed_);
    if (sub_screensaver_) g_dbus_connection_signal_unsubscribe(bus_, sub_screensaver_);
    sub_pw_added_ = sub_rd_closed_ = sub_sel_owner_ = sub_sel_xfer_ = sub_rd_props_ = sub_mon_changed_ = sub_screensaver_ = 0;
    g_dbus_connection_close_sync(bus_, nullptr, nullptr);
    g_object_unref(bus_);
    bus_ = nullptr;
  }

  g_main_context_pop_thread_default(gctx_);
  g_main_loop_unref(gloop_);
  gloop_ = nullptr;
  g_main_context_unref(gctx_);
  gctx_ = nullptr;
}

void WaylandMutterBackend::on_dbus_signal(
    const char* sender,
    const char* path,
    const char* iface,
    const char* signal_name,
    _GVariant* params) {
  (void)sender;
  if (!iface || !signal_name) return;

  if (std::strcmp(iface, kScreenCastStreamIface) == 0 &&
      std::strcmp(signal_name, "PipeWireStreamAdded") == 0) {
    if (path && !sc_stream_path_.empty() && sc_stream_path_ == path && params) {
      guint32 node_id = 0;
      g_variant_get(params, "(u)", &node_id);
      {
        std::lock_guard<std::mutex> lk(node_mu_);
        pw_node_id_ = node_id;
        pw_node_ready_ = true;
      }
      node_cv_.notify_all();
    }
    return;
  }

  if (std::strcmp(iface, kRemoteDesktopSessionIface) == 0 &&
      path && !rd_session_path_.empty() && rd_session_path_ == path) {
    if (std::strcmp(signal_name, "SelectionOwnerChanged") == 0) {
      handle_selection_owner_changed(params);
    } else if (std::strcmp(signal_name, "SelectionTransfer") == 0 && params) {
      const gchar* mime = nullptr;
      guint32 serial = 0;
      g_variant_get(params, "(&su)", &mime, &serial);
      if (mime) {
        handle_selection_transfer(std::string(mime), serial);
      }
    } else if (std::strcmp(signal_name, "Closed") == 0) {
      std::printf("[wayland] Mutter RemoteDesktop session closed by compositor\n");
      std::fflush(stdout);
      if (!shutting_down_.load() && !pw_tearing_down_.load()) {
        session_lost_.store(true);
      }
    }
    return;
  }

  if (std::strcmp(iface, kDisplayConfigIface) == 0 &&
      std::strcmp(signal_name, "MonitorsChanged") == 0) {
    monitors_changed_gen_.fetch_add(1);
    schedule_monitors_changed_reconcile();
    return;
  }

  if (std::strcmp(iface, kScreenSaverIface) == 0 &&
      std::strcmp(signal_name, "ActiveChanged") == 0 && params) {
    gboolean active = FALSE;
    g_variant_get(params, "(b)", &active);
    if (active != FALSE) {
      session_locked_.store(true);
      session_inhibited_.store(true);
      last_error_locked_.store(true);
      unlock_settle_until_ms_.store(0);
      if (session_started_) {
        session_lost_.store(true);
      }
      std::printf("[wayland] ScreenSaver ActiveChanged -> locked=1 (session_started=%d)\n",
                  session_started_ ? 1 : 0);
      std::fflush(stdout);
    } else {
      session_locked_.store(false);
      session_inhibited_.store(false);
      lock_cooldown_until_ms_.store(0);
      // Give GNOME Shell time to dismiss the lock shield and re-attach displays before
      // calling CreateSession / ApplyMonitorsConfig / gsettings.
      unlock_settle_until_ms_.store(steady_now_ms() + 700);
      std::printf("[wayland] ScreenSaver ActiveChanged -> locked=0 (settling 700ms)\n");
      std::fflush(stdout);
    }
    return;
  }

  if (std::strcmp(iface, "org.freedesktop.DBus.Properties") == 0 &&
      std::strcmp(signal_name, "PropertiesChanged") == 0 &&
      path && !rd_session_path_.empty() && rd_session_path_ == path) {
    handle_rd_properties_changed(params);
  }
}

bool WaylandMutterBackend::extract_monitor_layout_state(
    const DisplayState& st,
    const std::string& connector,
    double& out_scale,
    uint32_t& out_w,
    uint32_t& out_h,
    bool& out_sole_logical) {
  out_scale = 1.0;
  out_w = 0;
  out_h = 0;
  out_sole_logical = false;
  if (connector.empty()) return false;

  bool found_lm = false;
  for (const auto& lm : st.logical_monitors) {
    if (std::find(lm.connectors.begin(), lm.connectors.end(), connector) != lm.connectors.end()) {
      out_scale = lm.scale > 0.1 ? lm.scale : 1.0;
      out_sole_logical = (st.logical_monitors.size() == 1 && lm.connectors.size() == 1);
      found_lm = true;
      break;
    }
  }
  for (const auto& m : st.monitors) {
    if (m.connector != connector) continue;
    for (const auto& md : m.modes) {
      if (md.is_current) {
        out_w = md.width;
        out_h = md.height;
        break;
      }
    }
    if (out_w == 0 && !m.modes.empty()) {
      out_w = m.modes[0].width;
      out_h = m.modes[0].height;
    }
    break;
  }
  return found_lm;
}

void WaylandMutterBackend::schedule_monitors_changed_reconcile() {
  if (!gctx_ || shutting_down_.load() || pw_tearing_down_.load()) return;
  if (mon_reconcile_timer_id_ != 0) {
    if (GSource* old = g_main_context_find_source_by_id(gctx_, mon_reconcile_timer_id_)) {
      g_source_destroy(old);
    }
    mon_reconcile_timer_id_ = 0;
  }
  GSource* src = g_timeout_source_new(120);
  g_source_set_callback(
      src,
      [](gpointer data) -> gboolean {
        auto* self = static_cast<WaylandMutterBackend*>(data);
        if (self) self->handle_monitors_changed_timer();
        return G_SOURCE_REMOVE;
      },
      this,
      nullptr);
  mon_reconcile_timer_id_ = g_source_attach(src, gctx_);
  g_source_unref(src);
}

void WaylandMutterBackend::handle_monitors_changed_timer() {
  mon_reconcile_timer_id_ = 0;
  if (shutting_down_.load() || pw_tearing_down_.load() || !bus_) return;

  std::string vconn;
  std::string vmode;
  std::string active_id;
  double vscale = 1.0;
  bool vsole = true;
  uint64_t enforce_until = 0;
  int retries = 0;
  bool is_virt = stream_is_virtual_atomic_.load();
  {
    std::lock_guard<std::mutex> lk(disp_mu_);
    vconn = desired_vconn_;
    vmode = desired_vmode_;
    vscale = desired_vscale_;
    vsole = desired_vsole_;
    enforce_until = enforce_vconfig_until_ms_;
    retries = enforce_vconfig_retries_;
    active_id = active_disp_.id;
  }

  DisplayState st;
  if (!query_display_state(st)) return;

  const std::string target_conn = !vconn.empty() ? vconn : active_id;
  double actual_sc = 1.0;
  uint32_t actual_w = 0;
  uint32_t actual_h = 0;
  bool sole = false;
  bool found = extract_monitor_layout_state(st, target_conn, actual_sc, actual_w, actual_h, sole);

  // Mutter 46 can asynchronously reset a newly resized virtual monitor's layout back to
  // 1.0x alongside Meta-0 shortly after pipewire renegotiation. Re-apply our desired scale
  // if it drifted within the post-reconfigure enforcement window.
  // Skip sole-monitor enforcement while privacy curtain intentionally keeps physical outputs attached
  // or while privacy_screen_enabled_ is active (otherwise calling bare ApplyMonitorsConfig without
  // a live curtain can freeze uncovered rearranged desktop windows onto physical outputs!).
  if (is_virt && vsole && !vconn.empty() && !vmode.empty() &&
      steady_now_ms() < enforce_until && retries < 6) {
    bool mode_present = false;
    double valid_sc = vscale;
    for (const auto& m : st.monitors) {
      if (m.connector != vconn) continue;
      for (const auto& md : m.modes) {
        if (md.id == vmode) {
          mode_present = true;
          valid_sc = pick_closest_scale(md.supported_scales, vscale);
          break;
        }
      }
      break;
    }
    if (mode_present && (!found || !sole || std::fabs(actual_sc - valid_sc) > 0.015)) {
      std::printf(
          "[wayland] MonitorsChanged drift detected: %s found=%d sole=%d n_lm=%zu actual=%.4f target=%.4f privacy=%d frozen=%d\n",
          vconn.c_str(), found ? 1 : 0, sole ? 1 : 0, st.logical_monitors.size(),
          actual_sc, valid_sc, privacy_screen_enabled_ ? 1 : 0, privacy_frozen_screensaver_ ? 1 : 0);
      std::fflush(stdout);
      if (privacy_screen_enabled_ && privacy_applied_initialized_) {
        std::printf("[wayland] skipping bare re-apply while privacy mode is active (avoiding uncovered CRTC freeze)\n");
        std::fflush(stdout);
      } else {
        int next_retry = retries + 1;
        {
          std::lock_guard<std::mutex> lk(disp_mu_);
          enforce_vconfig_retries_ = next_retry;
        }
        if (apply_single_monitor_config(vconn, vmode, valid_sc)) {
          DisplayState after;
          if (query_display_state(after)) {
            found = extract_monitor_layout_state(after, vconn, actual_sc, actual_w, actual_h, sole);
          }
          std::printf(
              "[wayland] re-applied virtual monitor config after MonitorsChanged: %s %s target=%.4f actual=%.4f sole=%d retry=%d\n",
              vconn.c_str(), vmode.c_str(), valid_sc, actual_sc, sole ? 1 : 0, next_retry);
          std::fflush(stdout);
        }
      }
    }
  }

  if (found && actual_sc > 0.1) {
    const double prev_sc = active_scale_.exchange(actual_sc);
    if (actual_w > 0 && actual_h > 0) {
      active_phys_w_.store(actual_w);
      active_phys_h_.store(actual_h);
    }
    const int pct = std::clamp<int>(static_cast<int>(std::llround(actual_sc * 100.0)), 100, 300);
    {
      std::lock_guard<std::mutex> lk(disp_mu_);
      active_disp_.scale_percent = pct;
    }
    if (std::fabs(prev_sc - actual_sc) > 0.01) {
      std::printf("[wayland] synced active scale from DisplayConfig: %s %.4f -> %.4f (%d%%)\n",
                  target_conn.c_str(), prev_sc, actual_sc, pct);
      std::fflush(stdout);
    }
  }
}

void WaylandMutterBackend::handle_rd_properties_changed(_GVariant* params) {
  if (!params) return;
  const gchar* iface = nullptr;
  GVariantIter* changed = nullptr;
  GVariantIter* invalidated = nullptr;
  g_variant_get(params, "(&sa{sv}as)", &iface, &changed, &invalidated);
  if (changed) {
    const gchar* key = nullptr;
    GVariant* val = nullptr;
    while (g_variant_iter_next(changed, "{&sv}", &key, &val)) {
      if (key && std::strcmp(key, "NumLockState") == 0 && val && g_variant_is_of_type(val, G_VARIANT_TYPE_BOOLEAN)) {
        numlock_state_.store(g_variant_get_boolean(val) != FALSE);
        numlock_known_.store(true);
      }
      if (val) g_variant_unref(val);
    }
    g_variant_iter_free(changed);
  }
  if (invalidated) g_variant_iter_free(invalidated);
}

void WaylandMutterBackend::handle_selection_owner_changed(_GVariant* params) {
  if (!params || !clipboard_enabled_) return;
  GVariant* opts = g_variant_get_child_value(params, 0);
  if (!opts) return;

  gboolean is_owner = FALSE;
  if (GVariant* v = g_variant_lookup_value(opts, "session-is-owner", G_VARIANT_TYPE_BOOLEAN)) {
    is_owner = g_variant_get_boolean(v);
    g_variant_unref(v);
  }
  if (is_owner) {
    g_variant_unref(opts);
    return;
  }

  std::string chosen_mime;
  if (GVariant* mimes = g_variant_lookup_value(opts, "mime-types", G_VARIANT_TYPE("(as)"))) {
    GVariant* arr = g_variant_get_child_value(mimes, 0);
    if (arr) {
      GVariantIter iter;
      g_variant_iter_init(&iter, arr);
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
      g_variant_unref(arr);
    }
    g_variant_unref(mimes);
  }
  g_variant_unref(opts);

  if (!chosen_mime.empty()) {
    read_remote_selection_async(chosen_mime);
  }
}

void WaylandMutterBackend::read_remote_selection_async(const std::string& mime_type) {
  if (!bus_ || rd_session_path_.empty() || shutting_down_.load()) return;
  GError* err = nullptr;
  GUnixFDList* fd_list = nullptr;
  GVariant* res = g_dbus_connection_call_with_unix_fd_list_sync(
      bus_,
      kRemoteDesktopBus,
      rd_session_path_.c_str(),
      kRemoteDesktopSessionIface,
      "SelectionRead",
      g_variant_new("(s)", mime_type.c_str()),
      G_VARIANT_TYPE("(h)"),
      G_DBUS_CALL_FLAGS_NONE,
      1500,
      nullptr,
      &fd_list,
      nullptr,
      &err);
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
    if (idx >= 0) {
      fd = g_unix_fd_list_get(fd_list, idx, nullptr);
    }
  }
  if (res) g_variant_unref(res);
  if (fd_list) g_object_unref(fd_list);
  if (fd < 0) return;

  // Read clipboard pipe on a short detached worker so the D-Bus main loop never stalls.
  {
    std::lock_guard<std::mutex> wlk(clip_worker_mu_);
    ++active_clip_workers_;
  }
  std::thread([this, fd]() {
    struct WorkerGuard {
      WaylandMutterBackend* self;
      ~WorkerGuard() {
        {
          std::lock_guard<std::mutex> wlk(self->clip_worker_mu_);
          --self->active_clip_workers_;
        }
        self->clip_worker_cv_.notify_all();
      }
    } guard{this};
    int fl = ::fcntl(fd, F_GETFL, 0);
    if (fl >= 0) ::fcntl(fd, F_SETFL, fl | O_NONBLOCK);
    std::string raw;
    raw.reserve(4096);
    uint8_t buf[8192];
    const auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(1500);
    while (!shutting_down_.load() && raw.size() < ldq::kMaxClipboardUtf8Bytes) {
      auto now = std::chrono::steady_clock::now();
      if (now >= deadline) break;
      int rem = static_cast<int>(std::chrono::duration_cast<std::chrono::milliseconds>(deadline - now).count());
      struct pollfd pfd{};
      pfd.fd = fd;
      pfd.events = POLLIN;
      int prc = ::poll(&pfd, 1, std::max(1, std::min(rem, 100)));
      if (prc <= 0) continue;
      ssize_t n = ::read(fd, buf, std::min<size_t>(sizeof(buf), ldq::kMaxClipboardUtf8Bytes - raw.size()));
      if (n > 0) {
        raw.append(reinterpret_cast<const char*>(buf), static_cast<size_t>(n));
      } else if (n == 0) {
        break;
      } else if (errno != EAGAIN && errno != EWOULDBLOCK && errno != EINTR) {
        break;
      }
    }
    ::close(fd);
    if (shutting_down_.load()) return;

    std::string clean = normalize_utf8(raw);
    if (clean.empty()) return;

    ClipboardChangeCallback cb;
    bool emit = false;
    {
      std::lock_guard<std::mutex> lk(clip_mu_);
      bool suppress = (steady_now_ms() < clip_suppress_until_ms_) && (clean == last_sent_clip_text_);
      if (!suppress && clean != last_sent_clip_text_) {
        last_sent_clip_text_ = clean;
        ++clip_gen_;
        cb = clip_cb_;
        emit = static_cast<bool>(cb);
      }
    }
    if (emit && cb) {
      cb(clean);
    }
  }).detach();
}

void WaylandMutterBackend::handle_selection_transfer(const std::string& mime_type, uint32_t serial) {
  (void)mime_type;
  std::string data;
  {
    std::lock_guard<std::mutex> lk(clip_mu_);
    data = owned_clip_text_;
  }
  write_selection_async(serial, std::move(data));
}

void WaylandMutterBackend::write_selection_async(uint32_t serial, std::string data) {
  if (!bus_ || rd_session_path_.empty() || shutting_down_.load()) return;
  GError* err = nullptr;
  GUnixFDList* fd_list = nullptr;
  GVariant* res = g_dbus_connection_call_with_unix_fd_list_sync(
      bus_,
      kRemoteDesktopBus,
      rd_session_path_.c_str(),
      kRemoteDesktopSessionIface,
      "SelectionWrite",
      g_variant_new("(u)", static_cast<guint32>(serial)),
      G_VARIANT_TYPE("(h)"),
      G_DBUS_CALL_FLAGS_NONE,
      1500,
      nullptr,
      &fd_list,
      nullptr,
      &err);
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
    if (idx >= 0) {
      fd = g_unix_fd_list_get(fd_list, idx, nullptr);
    }
  }
  if (res) g_variant_unref(res);
  if (fd_list) g_object_unref(fd_list);
  if (fd < 0) return;

  GDBusConnection* bus_ref = G_DBUS_CONNECTION(g_object_ref(bus_));
  std::string sess_path = rd_session_path_;
  std::thread([bus_ref, sess_path, serial, fd, payload = std::move(data)]() {
    int fl = ::fcntl(fd, F_GETFL, 0);
    if (fl >= 0) ::fcntl(fd, F_SETFL, fl | O_NONBLOCK);
    bool ok = true;
    size_t off = 0;
    const auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(1500);
    while (off < payload.size()) {
      auto now = std::chrono::steady_clock::now();
      if (now >= deadline) {
        ok = false;
        break;
      }
      int rem = static_cast<int>(std::chrono::duration_cast<std::chrono::milliseconds>(deadline - now).count());
      struct pollfd pfd{};
      pfd.fd = fd;
      pfd.events = POLLOUT;
      int prc = ::poll(&pfd, 1, std::max(1, std::min(rem, 100)));
      if (prc <= 0) continue;
      ssize_t n = ::write(fd, payload.data() + off, payload.size() - off);
      if (n > 0) {
        off += static_cast<size_t>(n);
      } else if (n < 0 && (errno == EAGAIN || errno == EWOULDBLOCK || errno == EINTR)) {
        continue;
      } else {
        ok = false;
        break;
      }
    }
    ::close(fd);
    GError* werr = nullptr;
    GVariant* wr = g_dbus_connection_call_sync(
        bus_ref,
        kRemoteDesktopBus,
        sess_path.c_str(),
        kRemoteDesktopSessionIface,
        "SelectionWriteDone",
        g_variant_new("(ub)", static_cast<guint32>(serial), ok ? TRUE : FALSE),
        nullptr,
        G_DBUS_CALL_FLAGS_NONE,
        1500,
        nullptr,
        &werr);
    if (werr) g_error_free(werr);
    if (wr) g_variant_unref(wr);
    g_object_unref(bus_ref);
  }).detach();
}

bool WaylandMutterBackend::open(const std::string& display_name) {
  (void)display_name;
  close();

  std::call_once(g_pw_init_once, []() { pw_init(nullptr, nullptr); });

  shutting_down_.store(false);
  session_lost_.store(false);
  pw_tearing_down_.store(false);
  session_locked_.store(false);
  session_inhibited_.store(false);
  open_failed_locked_.store(false);
  last_error_locked_.store(false);
  pending_unlock_restore_.store(false);
  lock_cooldown_until_ms_.store(0);
  unlock_settle_until_ms_.store(0);
  display_probed_ = false;
  {
    std::lock_guard<std::mutex> lk(dbus_init_mu_);
    dbus_init_done_ = false;
    dbus_init_ok_ = false;
  }

  dbus_thread_ = std::thread([this]() { dbus_thread_main(); });
  {
    std::unique_lock<std::mutex> lk(dbus_init_mu_);
    dbus_init_cv_.wait_for(lk, std::chrono::seconds(4), [this]() { return dbus_init_done_; });
    if (!dbus_init_done_ || !dbus_init_ok_ || !bus_) {
      lk.unlock();
      close();
      return false;
    }
  }

  bool locked = false;
  if (query_screensaver_active(locked) && locked) {
    session_locked_.store(true);
    session_inhibited_.store(true);
    last_error_locked_.store(true);
    if (stay_open_when_locked_.load()) {
      std::printf("[wayland] Mutter Wayland backend opened in locked standby (waiting for unlock)\n");
      std::fflush(stdout);
      return true;
    }
    open_failed_locked_.store(true);
    std::fprintf(stderr, "[wayland] screen is locked; skipping DisplayConfig probe and fallback\n");
    std::fflush(stderr);
    close();
    return false;
  }

  DisplayState st;
  if (!query_display_state(st)) {
    std::fprintf(stderr, "[wayland] org.gnome.Mutter.DisplayConfig not available\n");
    std::fflush(stderr);
    close();
    return false;
  }

  // Require native Wayland renderer (avoid intercepting X11 GNOME sessions that use renderer="xrandr").
  if (!st.renderer.empty() && st.renderer != "native") {
    std::fprintf(stderr, "[wayland] Mutter renderer is '%s' (not native Wayland); skipping Wayland backend\n",
                 st.renderer.c_str());
    std::fflush(stderr);
    close();
    return false;
  }

  bool any_non_virtual = false;
  for (const auto& m : st.monitors) {
    if (!is_virtual_monitor_info(m)) {
      any_non_virtual = true;
      break;
    }
  }
  headless_virtual_host_ = !st.monitors.empty() && !any_non_virtual;
  display_probed_ = true;

  std::printf("[wayland] Mutter Wayland backend opened (monitors=%zu, headlessVirtual=%d, renderer=%s)\n",
              st.monitors.size(), headless_virtual_host_ ? 1 : 0, st.renderer.c_str());
  std::fflush(stdout);
  return true;
}

void WaylandMutterBackend::close() {
  shutting_down_.store(true);
  release_all_held_inputs();
  stop_native_clipboard();
  privacy_curtain_.stop();
  stop_sessions();
  restore_saved_display_config();
  gnome_overlay_hide();

  if (gloop_) {
    g_main_loop_quit(gloop_);
  }
  if (dbus_thread_.joinable()) {
    dbus_thread_.join();
  }
  {
    std::unique_lock<std::mutex> wlk(clip_worker_mu_);
    clip_worker_cv_.wait_for(wlk, std::chrono::seconds(2), [this]() { return active_clip_workers_ == 0; });
  }
  {
    std::lock_guard<std::mutex> dlk(disp_mu_);
    active_disp_ = DisplayDescriptor{};
    desired_vconn_.clear();
    desired_vmode_.clear();
    desired_vscale_ = 1.0;
    desired_vsole_ = true;
    enforce_vconfig_until_ms_ = 0;
    enforce_vconfig_retries_ = 0;
  }
  privacy_screen_enabled_ = false;
  privacy_applied_initialized_ = false;
  privacy_applied_screensaver_ = false;
  privacy_fallback_black_ = false;
  privacy_frozen_screensaver_ = false;
  privacy_used_powersave_pulse_ = false;
  privacy_using_gnome_overlay_ = false;
  privacy_overlay_missing_logged_ = false;
  capture_paused_.store(false);
  active_scale_.store(1.0);
  active_phys_w_.store(0);
  active_phys_h_.store(0);
  stream_is_virtual_atomic_.store(false);
  display_probed_ = false;
  if (!pending_unlock_restore_.load()) {
    has_saved_config_ = false;
    saved_config_ = DisplayState{};
  }
}

bool WaylandMutterBackend::query_screensaver_active(bool& out_active) const {
  out_active = false;
  if (!bus_ || g_dbus_connection_is_closed(bus_)) return false;
  GError* err = nullptr;
  GVariant* res = g_dbus_connection_call_sync(
      bus_, kScreenSaverBus, kScreenSaverPath, kScreenSaverIface, "GetActive",
      nullptr, G_VARIANT_TYPE("(b)"), G_DBUS_CALL_FLAGS_NONE, 500, nullptr, &err);
  if (err || !res) {
    if (err) g_error_free(err);
    if (res) g_variant_unref(res);
    return false;
  }
  gboolean active = FALSE;
  g_variant_get(res, "(b)", &active);
  g_variant_unref(res);
  out_active = (active != FALSE);
  return true;
}

bool WaylandMutterBackend::is_unlock_settled() const {
  return steady_now_ms() >= unlock_settle_until_ms_.load();
}

bool WaylandMutterBackend::is_in_lock_cooldown() const {
  return steady_now_ms() < lock_cooldown_until_ms_.load();
}

void WaylandMutterBackend::refresh_lock_state() {
  if (!bus_ || g_dbus_connection_is_closed(bus_)) return;
  bool active = false;
  if (query_screensaver_active(active)) {
    const bool prev = session_locked_.exchange(active);
    if (active) {
      session_inhibited_.store(true);
      last_error_locked_.store(true);
      unlock_settle_until_ms_.store(0);
    } else if (prev && !active) {
      session_inhibited_.store(false);
      lock_cooldown_until_ms_.store(0);
      unlock_settle_until_ms_.store(steady_now_ms() + 700);
      std::printf("[wayland] ScreenSaver poll -> unlocked (settling 700ms)\n");
      std::fflush(stdout);
    }
  }
}

void WaylandMutterBackend::handle_session_lost_standby() {
  release_all_held_inputs();
  stop_native_clipboard();
  privacy_curtain_.stop();
  if (privacy_using_gnome_overlay_) {
    gnome_overlay_hide();
    privacy_using_gnome_overlay_ = false;
  }
  stop_sessions();
  if (has_saved_config_ || has_saved_experimental_features_ || privacy_used_powersave_pulse_) {
    pending_unlock_restore_.store(true);
  }
  privacy_applied_initialized_ = false;
  privacy_applied_screensaver_ = false;
  privacy_fallback_black_ = false;
  privacy_frozen_screensaver_ = false;
  capture_paused_.store(true);
  active_phys_w_.store(0);
  active_phys_h_.store(0);
}

void WaylandMutterBackend::reset_after_session_loss() {
  session_lost_.store(false);
  last_error_locked_.store(false);
  session_inhibited_.store(false);
  capture_paused_.store(false);
}

void WaylandMutterBackend::perform_deferred_unlock_restore() {
  refresh_lock_state();
  if (session_locked_.load() || !is_unlock_settled()) {
    return;
  }
  pending_unlock_restore_.store(false);
  restore_saved_display_config();
}

std::string WaylandMutterBackend::virtual_connector() const {
  std::lock_guard<std::mutex> lk(disp_mu_);
  return desired_vconn_;
}

void WaylandMutterBackend::set_display_backup_path(const std::string& path) {
  std::lock_guard<std::mutex> lk(disp_mu_);
  display_backup_path_ = path;
}

bool WaylandMutterBackend::query_display_state(DisplayState& out) const {
  out = DisplayState{};
  if (!bus_) return false;

  GError* err = nullptr;
  GVariant* res = g_dbus_connection_call_sync(
      bus_,
      kDisplayConfigBus,
      kDisplayConfigPath,
      kDisplayConfigIface,
      "GetCurrentState",
      nullptr,
      G_VARIANT_TYPE("(ua((ssss)a(siiddada{sv})a{sv})a(iiduba(ssss)a{sv})a{sv})"),
      G_DBUS_CALL_FLAGS_NONE,
      4000,
      nullptr,
      &err);
  if (err || !res) {
    if (err) g_error_free(err);
    if (res) g_variant_unref(res);
    return false;
  }

  guint32 serial = 0;
  GVariantIter* mon_iter = nullptr;
  GVariantIter* lm_iter = nullptr;
  GVariantIter* prop_iter = nullptr;
  g_variant_get(res, "(ua((ssss)a(siiddada{sv})a{sv})a(iiduba(ssss)a{sv})a{sv})",
                &serial, &mon_iter, &lm_iter, &prop_iter);
  out.serial = serial;

  if (prop_iter) {
    const gchar* k = nullptr;
    GVariant* v = nullptr;
    while (g_variant_iter_next(prop_iter, "{&sv}", &k, &v)) {
      if (k && std::strcmp(k, "renderer") == 0 && v && g_variant_is_of_type(v, G_VARIANT_TYPE_STRING)) {
        out.renderer = g_variant_get_string(v, nullptr);
      } else if (k && std::strcmp(k, "layout-mode") == 0 && v && g_variant_is_of_type(v, G_VARIANT_TYPE_UINT32)) {
        out.layout_mode = static_cast<int>(g_variant_get_uint32(v));
      }
      if (v) g_variant_unref(v);
    }
    g_variant_iter_free(prop_iter);
  }

  if (mon_iter) {
    const gchar *conn = nullptr, *vendor = nullptr, *prod = nullptr, *mser = nullptr;
    GVariantIter* modes_iter = nullptr;
    GVariantIter* mprops_iter = nullptr;
    while (g_variant_iter_next(mon_iter, "((&s&s&s&s)a(siiddada{sv})a{sv})",
                               &conn, &vendor, &prod, &mser, &modes_iter, &mprops_iter)) {
      MonitorInfo mi;
      mi.connector = conn ? conn : "";
      mi.vendor = vendor ? vendor : "";
      mi.product = prod ? prod : "";
      mi.serial = mser ? mser : "";
      mi.display_name = mi.connector;

      if (modes_iter) {
        const gchar* mid = nullptr;
        gint32 mw = 0, mh = 0;
        gdouble mref = 60.0, mpref = 1.0;
        GVariantIter* scales_iter = nullptr;
        GVariantIter* mode_props = nullptr;
        while (g_variant_iter_next(modes_iter, "(&siiddada{sv})",
                                   &mid, &mw, &mh, &mref, &mpref, &scales_iter, &mode_props)) {
          ModeInfo mode;
          mode.id = mid ? mid : "";
          mode.width = mw > 0 ? static_cast<uint32_t>(mw) : 0;
          mode.height = mh > 0 ? static_cast<uint32_t>(mh) : 0;
          mode.refresh = mref > 1.0 ? mref : 60.0;
          mode.pref_scale = mpref > 0.1 ? mpref : 1.0;
          if (scales_iter) {
            gdouble sc = 1.0;
            while (g_variant_iter_next(scales_iter, "d", &sc)) {
              if (sc > 0.1) mode.supported_scales.push_back(sc);
            }
            g_variant_iter_free(scales_iter);
          }
          if (mode_props) {
            const gchar* pk = nullptr;
            GVariant* pv = nullptr;
            while (g_variant_iter_next(mode_props, "{&sv}", &pk, &pv)) {
              if (pk && pv && g_variant_is_of_type(pv, G_VARIANT_TYPE_BOOLEAN)) {
                if (std::strcmp(pk, "is-current") == 0) mode.is_current = g_variant_get_boolean(pv) != FALSE;
                if (std::strcmp(pk, "is-preferred") == 0) mode.is_preferred = g_variant_get_boolean(pv) != FALSE;
              }
              if (pv) g_variant_unref(pv);
            }
            g_variant_iter_free(mode_props);
          }
          mi.modes.push_back(std::move(mode));
        }
        g_variant_iter_free(modes_iter);
      }

      if (mprops_iter) {
        const gchar* pk = nullptr;
        GVariant* pv = nullptr;
        while (g_variant_iter_next(mprops_iter, "{&sv}", &pk, &pv)) {
          if (pk && std::strcmp(pk, "display-name") == 0 && pv && g_variant_is_of_type(pv, G_VARIANT_TYPE_STRING)) {
            const char* dn = g_variant_get_string(pv, nullptr);
            if (dn && dn[0] != '\0') mi.display_name = dn;
          } else if (pk && std::strcmp(pk, "is-builtin") == 0 && pv && g_variant_is_of_type(pv, G_VARIANT_TYPE_BOOLEAN)) {
            mi.is_builtin = g_variant_get_boolean(pv) != FALSE;
          }
          if (pv) g_variant_unref(pv);
        }
        g_variant_iter_free(mprops_iter);
      }

      out.monitors.push_back(std::move(mi));
    }
    g_variant_iter_free(mon_iter);
  }

  if (lm_iter) {
    gint32 lx = 0, ly = 0;
    gdouble lscale = 1.0;
    guint32 lxf = 0;
    gboolean lprim = FALSE;
    GVariantIter* lmons = nullptr;
    GVariantIter* lprops = nullptr;
    while (g_variant_iter_next(lm_iter, "(iiduba(ssss)a{sv})",
                               &lx, &ly, &lscale, &lxf, &lprim, &lmons, &lprops)) {
      LogicalMonitorInfo lm;
      lm.x = lx;
      lm.y = ly;
      lm.scale = lscale > 0.1 ? lscale : 1.0;
      lm.transform = lxf;
      lm.primary = (lprim != FALSE);
      if (lmons) {
        const gchar *c = nullptr, *v = nullptr, *p = nullptr, *s = nullptr;
        while (g_variant_iter_next(lmons, "(&s&s&s&s)", &c, &v, &p, &s)) {
          if (c) lm.connectors.emplace_back(c);
        }
        g_variant_iter_free(lmons);
      }
      if (lprops) g_variant_iter_free(lprops);
      out.logical_monitors.push_back(std::move(lm));
    }
    g_variant_iter_free(lm_iter);
  }

  g_variant_unref(res);
  return true;
}

bool WaylandMutterBackend::apply_monitors_config(
    uint32_t serial,
    const std::vector<std::pair<LogicalMonitorInfo, std::vector<std::pair<std::string, std::string>>>>& layout) const {
  if (!bus_ || layout.empty()) return false;

  GVariantBuilder lm_builder;
  g_variant_builder_init(&lm_builder, G_VARIANT_TYPE("a(iiduba(ssa{sv}))"));
  for (const auto& entry : layout) {
    const auto& lm = entry.first;
    GVariantBuilder mon_builder;
    g_variant_builder_init(&mon_builder, G_VARIANT_TYPE("a(ssa{sv})"));
    for (const auto& cm : entry.second) {
      GVariantBuilder mprops;
      g_variant_builder_init(&mprops, G_VARIANT_TYPE("a{sv}"));
      g_variant_builder_add(&mon_builder, "(ssa{sv})", cm.first.c_str(), cm.second.c_str(), &mprops);
    }
    g_variant_builder_add(&lm_builder, "(iiduba(ssa{sv}))",
                          static_cast<gint32>(lm.x),
                          static_cast<gint32>(lm.y),
                          static_cast<gdouble>(lm.scale),
                          static_cast<guint32>(lm.transform),
                          lm.primary ? TRUE : FALSE,
                          &mon_builder);
  }

  GVariantBuilder props_builder;
  g_variant_builder_init(&props_builder, G_VARIANT_TYPE("a{sv}"));

  // method=1: temporary configuration (never writes permanently to monitors.xml).
  GVariant* args = g_variant_new("(uua(iiduba(ssa{sv}))a{sv})",
                                 static_cast<guint32>(serial),
                                 static_cast<guint32>(1),
                                 &lm_builder,
                                 &props_builder);

  GError* err = nullptr;
  GVariant* res = g_dbus_connection_call_sync(
      bus_,
      kDisplayConfigBus,
      kDisplayConfigPath,
      kDisplayConfigIface,
      "ApplyMonitorsConfig",
      args,
      nullptr,
      G_DBUS_CALL_FLAGS_NONE,
      5000,
      nullptr,
      &err);
  if (err) {
    std::fprintf(stderr, "[wayland] ApplyMonitorsConfig failed: %s\n", err->message);
    std::fflush(stderr);
    g_error_free(err);
    if (res) g_variant_unref(res);
    return false;
  }
  if (res) g_variant_unref(res);
  return true;
}

bool WaylandMutterBackend::apply_single_monitor_config(
    const std::string& connector,
    const std::string& mode_id,
    double scale,
    uint32_t transform) const {
  DisplayState st;
  if (!query_display_state(st)) return false;
  LogicalMonitorInfo lm;
  lm.x = 0;
  lm.y = 0;
  lm.scale = scale;
  lm.transform = transform;
  lm.primary = true;
  lm.connectors = {connector};
  std::vector<std::pair<LogicalMonitorInfo, std::vector<std::pair<std::string, std::string>>>> layout;
  layout.push_back({lm, {{connector, mode_id}}});
  return apply_monitors_config(st.serial, layout);
}

std::vector<std::string> WaylandMutterBackend::collect_saved_physical_connectors() const {
  std::vector<std::string> out;
  for (const auto& lm : saved_config_.logical_monitors) {
    for (const auto& conn : lm.connectors) {
      auto it = std::find_if(saved_config_.monitors.begin(), saved_config_.monitors.end(),
                             [&](const MonitorInfo& m) { return m.connector == conn; });
      if (it == saved_config_.monitors.end()) continue;
      if (is_virtual_monitor_info(*it)) continue;
      if (std::find(out.begin(), out.end(), conn) == out.end()) {
        out.push_back(conn);
      }
    }
  }
  return out;
}

bool WaylandMutterBackend::get_mutter_power_save_mode(int& out_mode) const {
  out_mode = 0;
  if (!bus_) return false;
  GError* err = nullptr;
  GVariant* res = g_dbus_connection_call_sync(
      bus_, kDisplayConfigBus, kDisplayConfigPath,
      "org.freedesktop.DBus.Properties", "Get",
      g_variant_new("(ss)", kDisplayConfigIface, "PowerSaveMode"),
      G_VARIANT_TYPE("(v)"), G_DBUS_CALL_FLAGS_NONE, 2000, nullptr, &err);
  if (err || !res) {
    if (err) g_error_free(err);
    if (res) g_variant_unref(res);
    return false;
  }
  GVariant* inner = nullptr;
  g_variant_get(res, "(v)", &inner);
  if (inner && g_variant_is_of_type(inner, G_VARIANT_TYPE_INT32)) {
    out_mode = g_variant_get_int32(inner);
  }
  if (inner) g_variant_unref(inner);
  g_variant_unref(res);
  return true;
}

bool WaylandMutterBackend::set_mutter_power_save_mode(int mode) const {
  if (!bus_) return false;
  GError* err = nullptr;
  GVariant* res = g_dbus_connection_call_sync(
      bus_, kDisplayConfigBus, kDisplayConfigPath,
      "org.freedesktop.DBus.Properties", "Set",
      g_variant_new("(ssv)", kDisplayConfigIface, "PowerSaveMode", g_variant_new_int32(mode)),
      nullptr, G_DBUS_CALL_FLAGS_NONE, 2000, nullptr, &err);
  if (err) {
    std::fprintf(stderr, "[wayland] set PowerSaveMode=%d failed: %s\n", mode, err->message);
    std::fflush(stderr);
    g_error_free(err);
    if (res) g_variant_unref(res);
    return false;
  }
  if (res) g_variant_unref(res);
  return true;
}

bool WaylandMutterBackend::pulse_mutter_power_save_mode(const std::vector<std::string>& phys_conns) {
  int cur_psm = 0;
  (void)get_mutter_power_save_mode(cur_psm);
  if (!set_mutter_power_save_mode(1)) {
    return false;
  }
  privacy_used_powersave_pulse_ = true;
  bool found_drm = false;
  bool all_off = false;
  for (int i = 0; i < 10; ++i) {
    std::this_thread::sleep_for(std::chrono::milliseconds(60));
    all_off = ldq::linux_privacy::check_drm_physical_outputs_off(phys_conns, found_drm);
    if (all_off) break;
  }
  // Restore PowerSaveMode back to 0 immediately: Mutter keeps unmapped physical CRTCs at
  // dpms=Off (active=0) while letting Meta-0 run normally with zero power-save side effects.
  (void)set_mutter_power_save_mode(0);
  if (!all_off) {
    return false;
  }
  std::this_thread::sleep_for(std::chrono::milliseconds(150));
  return ldq::linux_privacy::check_drm_physical_outputs_off(phys_conns, found_drm);
}

bool WaylandMutterBackend::is_gnome_overlay_available() const {
  if (!bus_) return false;
  GError* err = nullptr;
  GVariant* res = g_dbus_connection_call_sync(
      bus_,
      "org.freedesktop.DBus",
      "/org/freedesktop/DBus",
      "org.freedesktop.DBus",
      "NameHasOwner",
      g_variant_new("(s)", kGnomeOverlayBus),
      G_VARIANT_TYPE("(b)"),
      G_DBUS_CALL_FLAGS_NONE,
      800,
      nullptr,
      &err);
  if (err || !res) {
    if (err) g_error_free(err);
    if (res) g_variant_unref(res);
    return false;
  }
  gboolean has_owner = FALSE;
  g_variant_get(res, "(b)", &has_owner);
  g_variant_unref(res);
  return has_owner != FALSE;
}

bool WaylandMutterBackend::gnome_overlay_show(
    const std::string& mode,
    const std::string& conf_path,
    const std::vector<std::string>& phys_conns,
    uint32_t& out_count,
    uint32_t& out_seq) const {
  out_count = 0;
  out_seq = 0;
  if (!bus_) return false;
  GVariantBuilder conns_b;
  g_variant_builder_init(&conns_b, G_VARIANT_TYPE("as"));
  for (const auto& c : phys_conns) {
    g_variant_builder_add(&conns_b, "s", c.c_str());
  }
  GError* err = nullptr;
  GVariant* res = g_dbus_connection_call_sync(
      bus_, kGnomeOverlayBus, kGnomeOverlayPath, kGnomeOverlayIface,
      "Show",
      g_variant_new("(ssas)", mode.c_str(), conf_path.c_str(), &conns_b),
      G_VARIANT_TYPE("(buu)"),
      G_DBUS_CALL_FLAGS_NONE, 2000, nullptr, &err);
  if (err || !res) {
    if (err) {
      std::fprintf(stderr, "[wayland] com.ldq.RemotePrivacy.Show failed: %s\n", err->message);
      std::fflush(stderr);
      g_error_free(err);
    }
    if (res) g_variant_unref(res);
    return false;
  }
  gboolean ok = FALSE;
  guint32 cnt = 0, seq = 0;
  g_variant_get(res, "(buu)", &ok, &cnt, &seq);
  g_variant_unref(res);
  out_count = cnt;
  out_seq = seq;
  return ok != FALSE;
}

bool WaylandMutterBackend::gnome_overlay_ping(
    bool& out_active, uint32_t& out_count, std::string& out_mode, uint32_t& out_seq) const {
  out_active = false;
  out_count = 0;
  out_mode.clear();
  out_seq = 0;
  if (!bus_) return false;
  GError* err = nullptr;
  GVariant* res = g_dbus_connection_call_sync(
      bus_, kGnomeOverlayBus, kGnomeOverlayPath, kGnomeOverlayIface,
      "Ping", nullptr, G_VARIANT_TYPE("(busu)"),
      G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, &err);
  if (err || !res) {
    if (err) g_error_free(err);
    if (res) g_variant_unref(res);
    return false;
  }
  gboolean act = FALSE;
  guint32 cnt = 0, seq = 0;
  const gchar* mode_s = nullptr;
  g_variant_get(res, "(busu)", &act, &cnt, &mode_s, &seq);
  out_active = (act != FALSE);
  out_count = cnt;
  out_mode = mode_s ? mode_s : "";
  out_seq = seq;
  g_variant_unref(res);
  return true;
}

bool WaylandMutterBackend::gnome_overlay_get_state_json(std::string& out_json) const {
  out_json.clear();
  if (!bus_) return false;
  GError* err = nullptr;
  GVariant* res = g_dbus_connection_call_sync(
      bus_, kGnomeOverlayBus, kGnomeOverlayPath, kGnomeOverlayIface,
      "GetOverlayState", nullptr, G_VARIANT_TYPE("(s)"),
      G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, &err);
  if (err || !res) {
    if (err) g_error_free(err);
    if (res) g_variant_unref(res);
    return false;
  }
  const gchar* s = nullptr;
  g_variant_get(res, "(&s)", &s);
  if (s) out_json = s;
  g_variant_unref(res);
  return !out_json.empty();
}

bool WaylandMutterBackend::verify_applied_physical_layout(
    const std::vector<std::pair<LogicalMonitorInfo, std::vector<std::pair<std::string, std::string>>>>& layout,
    int timeout_ms) const {
  const auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(std::max(100, timeout_ms));
  while (std::chrono::steady_clock::now() < deadline) {
    DisplayState cur;
    if (query_display_state(cur)) {
      bool all_match = true;
      for (const auto& entry : layout) {
        const auto& want_lm = entry.first;
        if (want_lm.connectors.empty()) continue;
        const std::string& conn = want_lm.connectors[0];
        bool found = false;
        for (const auto& lm : cur.logical_monitors) {
          if (std::find(lm.connectors.begin(), lm.connectors.end(), conn) == lm.connectors.end()) {
            continue;
          }
          found = true;
          if (lm.transform != want_lm.transform) {
            all_match = false;
          }
          break;
        }
        if (!found) {
          all_match = false;
        }
      }
      if (all_match) return true;
    }
    std::this_thread::sleep_for(std::chrono::milliseconds(40));
  }
  return false;
}

bool WaylandMutterBackend::wait_gnome_overlay_committed(
    const std::vector<ldq::linux_privacy::PhysicalMonitorSpec>& expected_specs,
    uint32_t base_seq,
    int timeout_ms) const {
  const size_t expected_count = expected_specs.size();
  const auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(std::max(100, timeout_ms));
  bool saw_all = false;
  uint32_t first_full_seq = 0;

  auto parse_json_uint = [](const std::string& obj, const char* key, uint32_t& out) -> bool {
    std::string pat = std::string("\"") + key + "\":";
    size_t p = obj.find(pat);
    if (p == std::string::npos) return false;
    p += pat.size();
    char* end = nullptr;
    unsigned long v = std::strtoul(obj.c_str() + p, &end, 10);
    if (end == obj.c_str() + p) return false;
    out = static_cast<uint32_t>(v);
    return true;
  };
  auto check_state_json = [&](const std::string& js, bool& out_active, uint32_t& out_seq, bool& out_ready) -> bool {
    out_active = (js.find("\"active\":true") != std::string::npos);
    out_seq = 0;
    out_ready = false;
    if (!parse_json_uint(js, "frameSeq", out_seq)) return false;
    if (!out_active) return true;
    bool all_ok = true;
    for (const auto& sp : expected_specs) {
      std::string pat = std::string("\"conn\":\"") + sp.connector + "\"";
      size_t kp = js.find(pat);
      if (kp == std::string::npos) {
        all_ok = false;
        break;
      }
      size_t ob = js.rfind('{', kp);
      size_t cb = js.find('}', kp);
      if (ob == std::string::npos || cb == std::string::npos || cb <= ob) {
        all_ok = false;
        break;
      }
      std::string entry = js.substr(ob, cb - ob + 1);
      uint32_t w = 0, h = 0, pw = 0, ph = 0;
      const bool painted = (entry.find("\"painted\":true") != std::string::npos);
      if (!parse_json_uint(entry, "w", w) || !parse_json_uint(entry, "h", h) ||
          !parse_json_uint(entry, "paintW", pw) || !parse_json_uint(entry, "paintH", ph) ||
          w == 0 || h == 0 || pw == 0 || ph == 0 || !painted) {
        all_ok = false;
        break;
      }
      const bool want_portrait = (sp.phys_h > sp.phys_w);
      const bool mon_portrait = (h > w);
      const bool paint_portrait = (ph > pw);
      if (want_portrait != mon_portrait || want_portrait != paint_portrait) {
        all_ok = false;
        break;
      }
    }
    out_ready = all_ok;
    return true;
  };

  bool logged_state = false;
  std::string last_js;
  while (std::chrono::steady_clock::now() < deadline) {
    std::string js;
    if (gnome_overlay_get_state_json(js)) {
      last_js = js;
      bool act = false;
      uint32_t seq = 0;
      bool ready = false;
      if (!check_state_json(js, act, seq, ready) || !act) {
        return false;
      }
      if (ready) {
        if (!saw_all) {
          saw_all = true;
          first_full_seq = seq;
        } else if (seq >= first_full_seq + 2 && seq > base_seq) {
          if (!logged_state) {
            std::printf("[wayland] gnome-overlay verified state=%s\n", js.c_str());
            std::fflush(stdout);
          }
          return true;
        }
      } else {
        saw_all = false;
      }
    } else {
      // Fallback for older loaded extension instance without GetOverlayState().
      bool has_portrait = false;
      for (const auto& sp : expected_specs) {
        if (sp.phys_h > sp.phys_w) {
          has_portrait = true;
          break;
        }
      }
      if (has_portrait) {
        // Cannot verify portrait orientation without GetOverlayState().
        return false;
      }
      bool act = false;
      uint32_t cnt = 0, seq = 0;
      std::string mode;
      if (!gnome_overlay_ping(act, cnt, mode, seq) || !act) {
        return false;
      }
      if (cnt >= expected_count) {
        if (!saw_all) {
          saw_all = true;
          first_full_seq = seq;
        } else if (seq >= first_full_seq + 2 && seq > base_seq) {
          return true;
        }
      }
    }
    std::this_thread::sleep_for(std::chrono::milliseconds(30));
  }
  if (!last_js.empty()) {
    std::fprintf(stderr, "[wayland] gnome-overlay wait timed out; last state=%s\n", last_js.c_str());
    std::fflush(stderr);
  }
  return false;
}

void WaylandMutterBackend::gnome_overlay_hide() const {
  if (!bus_) return;
  GError* err = nullptr;
  GVariant* res = g_dbus_connection_call_sync(
      bus_, kGnomeOverlayBus, kGnomeOverlayPath, kGnomeOverlayIface,
      "Hide", nullptr, G_VARIANT_TYPE("(b)"),
      G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, &err);
  if (err) g_error_free(err);
  if (res) g_variant_unref(res);
}

bool WaylandMutterBackend::gnome_overlay_evacuate_windows(
    const std::string& target_conn, uint32_t& out_moved) const {
  out_moved = 0;
  if (!bus_ || target_conn.empty() || gnome_evacuate_unsupported_) return false;
  GError* err = nullptr;
  GVariant* res = g_dbus_connection_call_sync(
      bus_, kGnomeOverlayBus, kGnomeOverlayPath, kGnomeOverlayIface,
      "EvacuatePhysicalWindows",
      g_variant_new("(s)", target_conn.c_str()),
      G_VARIANT_TYPE("(bu)"),
      G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, &err);
  if (err || !res) {
    if (err) {
      const char* msg = err->message ? err->message : "";
      if (std::strstr(msg, "UnknownMethod") != nullptr ||
          std::strstr(msg, "ServiceUnknown") != nullptr ||
          std::strstr(msg, "NameHasNoOwner") != nullptr ||
          std::strstr(msg, "NoSuchObject") != nullptr) {
        gnome_evacuate_unsupported_ = true;
      }
      g_error_free(err);
    }
    if (res) g_variant_unref(res);
    return false;
  }
  gboolean ok = FALSE;
  guint32 moved = 0;
  g_variant_get(res, "(bu)", &ok, &moved);
  g_variant_unref(res);
  out_moved = moved;
  return ok != FALSE;
}

bool WaylandMutterBackend::build_virtual_plus_physical_layout(
    const DisplayState& cur,
    const std::string& vconn,
    const std::string& vmode_id,
    uint32_t v_phys_w,
    uint32_t v_phys_h,
    double vscale,
    std::vector<std::pair<LogicalMonitorInfo, std::vector<std::pair<std::string, std::string>>>>& out_layout,
    std::vector<ldq::linux_privacy::PhysicalMonitorSpec>& out_phys_specs) const {
  out_layout.clear();
  out_phys_specs.clear();

  const double safe_vscale = vscale > 0.1 ? vscale : 1.0;
  // Mutter DisplayConfig enum: 1 = LOGICAL, 2 = PHYSICAL.
  const bool logical_layout = (cur.layout_mode == 1);

  LogicalMonitorInfo vlm;
  vlm.x = 0;
  vlm.y = 0;
  vlm.scale = safe_vscale;
  vlm.transform = 0;
  vlm.primary = true;
  vlm.connectors = {vconn};
  out_layout.push_back({vlm, {{vconn, vmode_id}}});

  int next_x = logical_layout
                   ? static_cast<int>(std::llround(static_cast<double>(v_phys_w) / safe_vscale))
                   : static_cast<int>(v_phys_w);
  next_x = std::max(1, next_x);

  for (const auto& saved_lm : saved_config_.logical_monitors) {
    for (const auto& conn : saved_lm.connectors) {
      if (conn == vconn) continue;
      auto cur_it = std::find_if(cur.monitors.begin(), cur.monitors.end(),
                                 [&](const MonitorInfo& m) { return m.connector == conn; });
      if (cur_it == cur.monitors.end() || cur_it->modes.empty()) continue;
      if (is_virtual_monitor_info(*cur_it)) continue;

      const ModeInfo* chosen_mode = &cur_it->modes[0];
      for (const auto& cm : cur_it->modes) {
        if (cm.is_preferred) {
          chosen_mode = &cm;
          break;
        }
      }
      auto saved_it = std::find_if(saved_config_.monitors.begin(), saved_config_.monitors.end(),
                                   [&](const MonitorInfo& m) { return m.connector == conn; });
      if (saved_it != saved_config_.monitors.end()) {
        for (const auto& sm : saved_it->modes) {
          if (sm.is_current) {
            auto match = std::find_if(cur_it->modes.begin(), cur_it->modes.end(),
                                      [&](const ModeInfo& cm) { return cm.id == sm.id; });
            if (match != cur_it->modes.end()) {
              chosen_mode = &(*match);
            }
            break;
          }
        }
      }

      const double phys_sc = pick_closest_scale(chosen_mode->supported_scales, saved_lm.scale);
      const bool swap_axes = (saved_lm.transform & 1U) == 1U;
      const uint32_t rot_w = swap_axes ? chosen_mode->height : chosen_mode->width;
      const uint32_t rot_h = swap_axes ? chosen_mode->width : chosen_mode->height;

      LogicalMonitorInfo plm;
      plm.x = next_x;
      plm.y = 0;
      plm.scale = phys_sc;
      plm.transform = saved_lm.transform;
      plm.primary = false;
      plm.connectors = {conn};
      out_layout.push_back({plm, {{conn, chosen_mode->id}}});

      ldq::linux_privacy::PhysicalMonitorSpec spec;
      spec.connector = conn;
      spec.vendor = cur_it->vendor;
      spec.product = cur_it->product;
      spec.x = plm.x;
      spec.y = plm.y;
      spec.phys_w = rot_w;
      spec.phys_h = rot_h;
      spec.scale_percent = std::clamp<int>(static_cast<int>(std::llround(phys_sc * 100.0)), 100, 400);
      std::printf("[wayland] privacy layout entry: conn=%s mode=%s phys=%ux%u rot=%ux%u scale=%.2f transform=%u pos=%d,%d\n",
                  conn.c_str(), chosen_mode->id.c_str(), chosen_mode->width, chosen_mode->height,
                  rot_w, rot_h, phys_sc, saved_lm.transform, plm.x, plm.y);
      std::fflush(stdout);
      out_phys_specs.push_back(std::move(spec));

      const int adv_w = logical_layout
                            ? static_cast<int>(std::llround(static_cast<double>(rot_w) / std::max(0.1, phys_sc)))
                            : static_cast<int>(rot_w);
      next_x += std::max(1, adv_w);
    }
  }
  return !out_layout.empty();
}

bool WaylandMutterBackend::apply_virtual_plus_physical_layout(
    const std::string& vconn,
    const std::string& vmode_id,
    uint32_t v_phys_w,
    uint32_t v_phys_h,
    double vscale,
    std::vector<ldq::linux_privacy::PhysicalMonitorSpec>& out_phys_specs) const {
  out_phys_specs.clear();
  DisplayState cur;
  if (!query_display_state(cur)) return false;
  std::vector<std::pair<LogicalMonitorInfo, std::vector<std::pair<std::string, std::string>>>> layout;
  if (!build_virtual_plus_physical_layout(cur, vconn, vmode_id, v_phys_w, v_phys_h, vscale, layout, out_phys_specs)) {
    return false;
  }
  return apply_monitors_config(cur.serial, layout);
}

void WaylandMutterBackend::set_privacy_screen(bool enabled) {
  if (!enabled && privacy_screen_enabled_) {
    privacy_curtain_.hide();
    gnome_overlay_hide();
    if (privacy_used_powersave_pulse_ && bus_) {
      int psm = 0;
      if (get_mutter_power_save_mode(psm) && psm != 0) {
        (void)set_mutter_power_save_mode(0);
      }
      privacy_used_powersave_pulse_ = false;
    }
    privacy_applied_initialized_ = false;
    privacy_fallback_black_ = false;
    privacy_frozen_screensaver_ = false;
    privacy_applied_screensaver_ = false;
    privacy_using_gnome_overlay_ = false;
    gnome_evacuate_unsupported_ = false;
    last_privacy_mon_gen_ = 0;
    last_privacy_heal_ms_ = 0;
  }
  privacy_screen_enabled_ = enabled;
}

void WaylandMutterBackend::apply_privacy_state_for_virtual(
    const std::string& vconn,
    const std::string& vmode_id,
    uint32_t aligned_w,
    uint32_t aligned_h,
    double chosen_sc) {
  const std::string conf_path = ldq::linux_privacy::default_privacy_conf_path();
  const std::string json_path = ldq::linux_privacy::sibling_settings_json_path(conf_path);
  privacy_conf_stamp_ = ldq::linux_privacy::stat_privacy_file(conf_path);
  privacy_json_stamp_ = ldq::linux_privacy::stat_privacy_file(json_path);
  {
    std::ifstream ifs(conf_path);
    std::ostringstream ss;
    if (ifs.is_open()) ss << ifs.rdbuf();
    privacy_applied_conf_content_ = ss.str();
  }
  const auto pcfg = ldq::linux_privacy::load_privacy_active_config(conf_path);
  privacy_applied_initialized_ = true;
  privacy_applied_screensaver_ = pcfg.screensaver_mode;
  privacy_fallback_black_ = false;
  privacy_frozen_screensaver_ = false;

  const auto phys_conns = collect_saved_physical_connectors();
  if (phys_conns.empty()) {
    // Headless virtual-only host: no physical monitors to hide or cover.
    privacy_curtain_.hide();
    {
      std::lock_guard<std::mutex> lk(disp_mu_);
      desired_vsole_ = true;
    }
    return;
  }

  auto park_pointer_on_virtual = [&](double x_frac, double y_frac) -> bool {
    if (!bus_ || !session_started_ || rd_session_path_.empty() || sc_stream_path_.empty()) return false;
    const double safe_sc = chosen_sc > 0.1 ? chosen_sc : 1.0;
    const double lw = std::max(1.0, static_cast<double>(aligned_w) / safe_sc);
    const double lh = std::max(1.0, static_cast<double>(aligned_h) / safe_sc);
    const double px = std::clamp(lw * x_frac, 0.0, std::max(0.0, lw - 1.0));
    const double py = std::clamp(lh * y_frac, 0.0, std::max(0.0, lh - 1.0));
    GError* err = nullptr;
    std::lock_guard<std::mutex> lk(inp_mu_);
    GVariant* r = g_dbus_connection_call_sync(
        bus_, kRemoteDesktopBus, rd_session_path_.c_str(), kRemoteDesktopSessionIface,
        "NotifyPointerMotionAbsolute",
        g_variant_new("(sdd)", sc_stream_path_.c_str(), px, py),
        nullptr, G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, &err);
    if (err) {
      std::fprintf(stderr, "[wayland] privacy park_pointer_on_virtual failed: %s\n", err->message);
      std::fflush(stderr);
      g_error_free(err);
      if (r) g_variant_unref(r);
      return false;
    }
    if (r) g_variant_unref(r);
    return true;
  };

  auto move_pointer_relative = [&](double dx, double dy) -> bool {
    if (!bus_ || !session_started_ || rd_session_path_.empty()) return false;
    GError* err = nullptr;
    std::lock_guard<std::mutex> lk(inp_mu_);
    GVariant* r = g_dbus_connection_call_sync(
        bus_, kRemoteDesktopBus, rd_session_path_.c_str(), kRemoteDesktopSessionIface,
        "NotifyPointerMotionRelative",
        g_variant_new("(dd)", dx, dy),
        nullptr, G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, &err);
    if (err) {
      std::fprintf(stderr, "[wayland] privacy move_pointer_relative failed: %s\n", err->message);
      std::fflush(stderr);
      g_error_free(err);
      if (r) g_variant_unref(r);
      return false;
    }
    if (r) g_variant_unref(r);
    return true;
  };

  // Sweep the pointer briefly onto each physical curtain window (which sets GDK_BLANK_CURSOR)
  // before parking it back onto Meta-0 and waiting for KMS to commit cursor-plane updates.
  // Without this, Mutter 46 + nouveau can leave the previous arrow cursor sprite (curs-0 / curs-1)
  // frozen on top of the black/screensaver physical output after removing it from logical_monitors.
  auto clear_physical_cursor_planes = [&](const std::vector<ldq::linux_privacy::PhysicalMonitorSpec>& specs) {
    if (specs.empty()) return;
    DisplayState cur;
    bool logical_layout = true;
    if (query_display_state(cur)) {
      logical_layout = (cur.layout_mode == 1);
    }
    const double safe_vsc = chosen_sc > 0.1 ? chosen_sc : 1.0;
    const double v_lw = logical_layout ? (static_cast<double>(aligned_w) / safe_vsc) : static_cast<double>(aligned_w);
    for (const auto& sp : specs) {
      const double start_x = std::max(0.0, v_lw - 4.0);
      if (!park_pointer_on_virtual(0.999, 0.25)) break;
      const double sp_sc = std::max(0.1, static_cast<double>(sp.scale_percent) / 100.0);
      const double sp_lw = logical_layout ? (static_cast<double>(sp.phys_w) / sp_sc) : static_cast<double>(sp.phys_w);
      const double target_x = static_cast<double>(sp.x) + std::max(40.0, sp_lw * 0.35);
      const double total_dx = target_x - start_x;
      if (total_dx > 0.0) {
        const int steps = std::clamp(static_cast<int>(total_dx / 80.0), 1, 40);
        const double step_dx = total_dx / static_cast<double>(steps);
        for (int s = 0; s < steps; ++s) {
          if (!move_pointer_relative(step_dx, 0.0)) break;
        }
        std::this_thread::sleep_for(std::chrono::milliseconds(80));
      }
    }
    (void)park_pointer_on_virtual(0.5, 0.5);
    std::this_thread::sleep_for(std::chrono::milliseconds(160));
  };

  auto apply_sole_and_check_drm = [&](bool& out_found_drm, bool enable_enforce = true) -> bool {
    {
      std::lock_guard<std::mutex> lk(disp_mu_);
      desired_vsole_ = true;
      enforce_vconfig_until_ms_ = enable_enforce ? (steady_now_ms() + 5000) : 0;
      enforce_vconfig_retries_ = 0;
    }
    (void)park_pointer_on_virtual(0.5, 0.5);
    std::this_thread::sleep_for(std::chrono::milliseconds(120));
    for (int round = 0; round < 2; ++round) {
      (void)apply_single_monitor_config(vconn, vmode_id, chosen_sc);
      std::this_thread::sleep_for(std::chrono::milliseconds(140));
      DisplayState check;
      double actual_sc = 1.0;
      uint32_t actual_w = 0, actual_h = 0;
      bool sole = false;
      if (query_display_state(check) &&
          extract_monitor_layout_state(check, vconn, actual_sc, actual_w, actual_h, sole) &&
          sole && std::fabs(actual_sc - chosen_sc) <= 0.015) {
        break;
      }
    }
    out_found_drm = false;
    bool all_off = false;
    for (int i = 0; i < 6; ++i) {
      all_off = ldq::linux_privacy::check_drm_physical_outputs_off(phys_conns, out_found_drm);
      if (all_off) break;
      std::this_thread::sleep_for(std::chrono::milliseconds(80));
    }
    return all_off;
  };

  if (!pcfg.screensaver_mode) {
    // Mode=off fast path: keep Meta-0 as sole logical monitor (zero flash, zero windows on
    // physical outputs, zero mouse escape). Keep any existing overlay/curtain armed until
    // physical outputs are confirmed off so switching screensaver->off does not flash bare desktop.
    bool found_drm = false;
    bool all_off = apply_sole_and_check_drm(found_drm);
    if (all_off) {
      privacy_curtain_.hide();
      gnome_overlay_hide();
      privacy_using_gnome_overlay_ = false;
      std::printf("[wayland] privacy mode=off: physical monitor(s) powered off (%zu)\n", phys_conns.size());
      std::fflush(stdout);
      return;
    }
    if (pulse_mutter_power_save_mode(phys_conns)) {
      privacy_curtain_.hide();
      gnome_overlay_hide();
      privacy_using_gnome_overlay_ = false;
      std::printf("[wayland] privacy mode=off: physical monitor(s) powered off via PowerSaveMode pulse (%zu)\n",
                  phys_conns.size());
      std::fflush(stdout);
      return;
    }

    // Last-resort fallback for drivers that do not stay dpms=Off after PowerSaveMode returns to 0:
    // prefer compositor-topmost GNOME Shell overlay, else pre-painted GTK black curtain.
    std::printf("[wayland] privacy mode=off: PowerSaveMode pulse did not keep outputs off (drmFound=%d); falling back to pre-painted black frame\n",
                found_drm ? 1 : 0);
    std::fflush(stdout);
    bool fallback_confirmed = false;
    DisplayState cur;
    std::vector<std::pair<LogicalMonitorInfo, std::vector<std::pair<std::string, std::string>>>> layout;
    std::vector<ldq::linux_privacy::PhysicalMonitorSpec> phys_specs;
    if (query_display_state(cur) &&
        build_virtual_plus_physical_layout(cur, vconn, vmode_id, aligned_w, aligned_h, chosen_sc, layout, phys_specs) &&
        !phys_specs.empty()) {
      {
        std::lock_guard<std::mutex> lk(disp_mu_);
        desired_vsole_ = false;
        enforce_vconfig_until_ms_ = 0;
        enforce_vconfig_retries_ = 0;
      }
      uint32_t ov_cnt = 0, ov_seq = 0;
      const bool use_ext = is_gnome_overlay_available() &&
                           gnome_overlay_show("black", conf_path, phys_conns, ov_cnt, ov_seq);
      if (!use_ext) {
        gnome_overlay_hide();
        privacy_using_gnome_overlay_ = false;
        const uint64_t tok = privacy_curtain_.next_ready_token();
        (void)privacy_curtain_.show("black", vconn, phys_specs, conf_path, tok);
        std::this_thread::sleep_for(std::chrono::milliseconds(40));
        if (apply_monitors_config(cur.serial, layout)) {
          fallback_confirmed = privacy_curtain_.wait_ready(tok, 2500);
          if (!fallback_confirmed) {
            std::fprintf(stderr, "[wayland] privacy mode=off fallback: curtain ACK timed out (tok=%llu)\n",
                         static_cast<unsigned long long>(tok));
            std::fflush(stderr);
          } else {
            std::this_thread::sleep_for(std::chrono::milliseconds(200));
            clear_physical_cursor_planes(phys_specs);
          }
        }
      } else {
        privacy_curtain_.hide();
        if (apply_monitors_config(cur.serial, layout)) {
          bool layout_ok = verify_applied_physical_layout(layout, 800);
          if (!layout_ok) {
            DisplayState retry_st;
            if (query_display_state(retry_st)) {
              (void)apply_monitors_config(retry_st.serial, layout);
              layout_ok = verify_applied_physical_layout(layout, 800);
            }
          }
          const bool ov_ok = layout_ok && wait_gnome_overlay_committed(phys_specs, ov_seq, 2500);
          if (!ov_ok) {
            std::fprintf(stderr, "[wayland] privacy mode=off fallback: gnome-overlay layout/commit failed (layoutOk=%d)\n",
                         layout_ok ? 1 : 0);
            std::fflush(stderr);
          } else {
            fallback_confirmed = true;
            std::this_thread::sleep_for(std::chrono::milliseconds(150));
            clear_physical_cursor_planes(phys_specs);
            std::this_thread::sleep_for(std::chrono::milliseconds(120));
          }
        }
        privacy_using_gnome_overlay_ = true;
      }
    }
    if (!fallback_confirmed) {
      std::fprintf(stderr, "[wayland] privacy mode=off fallback unconfirmed; refusing to freeze uncovered desktop\n");
      std::fflush(stderr);
      last_privacy_mon_gen_ = monitors_changed_gen_.load();
      return;
    }
    (void)apply_sole_and_check_drm(found_drm, false);
    privacy_curtain_.hide();
    privacy_fallback_black_ = true;
    last_privacy_mon_gen_ = monitors_changed_gen_.load();
    return;
  }

  // Mode=screensaver: prefer the GNOME Shell compositor-topmost overlay extension
  // (com.ldq.RemotePrivacy) which renders synchronously above ALL windows, docks, and popups
  // with zero GTK stacking/focus race. Fall back to ldq-privacy-curtain if not installed/enabled.
  DisplayState cur;
  std::vector<std::pair<LogicalMonitorInfo, std::vector<std::pair<std::string, std::string>>>> layout;
  std::vector<ldq::linux_privacy::PhysicalMonitorSpec> phys_specs;
  const bool built =
      query_display_state(cur) &&
      build_virtual_plus_physical_layout(cur, vconn, vmode_id, aligned_w, aligned_h, chosen_sc, layout, phys_specs) &&
      !phys_specs.empty();

  const bool use_gnome_overlay = is_gnome_overlay_available();
  bool curtain_confirmed = false;
  if (built && use_gnome_overlay) {
    privacy_curtain_.hide();
    {
      std::lock_guard<std::mutex> lk(disp_mu_);
      desired_vsole_ = false;
      enforce_vconfig_until_ms_ = 0;
      enforce_vconfig_retries_ = 0;
    }
    const uint64_t t0 = steady_now_ms();
    uint32_t ov_cnt = 0, ov_seq = 0;
    if (gnome_overlay_show("screensaver", conf_path, phys_conns, ov_cnt, ov_seq)) {
      privacy_using_gnome_overlay_ = true;
      if (apply_monitors_config(cur.serial, layout)) {
        if (!verify_applied_physical_layout(layout, 800)) {
          std::fprintf(stderr, "[wayland] privacy layout transform/presence mismatch after ApplyMonitorsConfig; retrying once\n");
          std::fflush(stderr);
          DisplayState retry_st;
          if (query_display_state(retry_st)) {
            (void)apply_monitors_config(retry_st.serial, layout);
            (void)verify_applied_physical_layout(layout, 800);
          }
        }
        curtain_confirmed = wait_gnome_overlay_committed(phys_specs, ov_seq, 3500);
        std::printf("[wayland] privacy mode=screensaver (gnome-overlay): committed=%d (elapsed=%llums)\n",
                    curtain_confirmed ? 1 : 0, static_cast<unsigned long long>(steady_now_ms() - t0));
        std::fflush(stdout);
        if (curtain_confirmed) {
          std::this_thread::sleep_for(std::chrono::milliseconds(180));
          clear_physical_cursor_planes(phys_specs);
          std::this_thread::sleep_for(std::chrono::milliseconds(120));
        }
      }
    }
  } else if (built) {
    privacy_using_gnome_overlay_ = false;
    if (!privacy_overlay_missing_logged_) {
      privacy_overlay_missing_logged_ = true;
      std::printf("[wayland] GNOME Shell extension com.ldq.RemotePrivacy not active; using GTK curtain fallback\n");
      std::fflush(stdout);
    }
    {
      std::lock_guard<std::mutex> lk(disp_mu_);
      desired_vsole_ = false;
      enforce_vconfig_until_ms_ = 0;
      enforce_vconfig_retries_ = 0;
    }
    const uint64_t t0 = steady_now_ms();
    const uint64_t tok = privacy_curtain_.next_ready_token();
    (void)privacy_curtain_.show("screensaver", vconn, phys_specs, conf_path, tok);
    std::this_thread::sleep_for(std::chrono::milliseconds(100));
    if (apply_monitors_config(cur.serial, layout)) {
      curtain_confirmed = privacy_curtain_.wait_ready(tok, 2500);
      std::printf("[wayland] privacy mode=screensaver: wait_ready tok=%llu -> %d (elapsed=%llums)\n",
                  static_cast<unsigned long long>(tok), curtain_confirmed ? 1 : 0,
                  static_cast<unsigned long long>(steady_now_ms() - t0));
      std::fflush(stdout);
      if (!curtain_confirmed) {
        privacy_curtain_.dump_state();
        std::fprintf(stderr, "[wayland] privacy mode=screensaver: curtain ACK timed out (tok=%llu); retrying once\n",
                     static_cast<unsigned long long>(tok));
        std::fflush(stderr);
        const uint64_t tok2 = privacy_curtain_.next_ready_token();
        (void)privacy_curtain_.show("screensaver", vconn, phys_specs, conf_path, tok2);
        curtain_confirmed = privacy_curtain_.wait_ready(tok2, 1500);
        if (!curtain_confirmed) {
          privacy_curtain_.dump_state();
        }
      }
      if (curtain_confirmed) {
        // Give Mutter/nouveau KMS a brief margin to scan out the confirmed fullscreen curtain
        // buffers before clearing hardware cursor planes and freezing the CRTCs.
        std::this_thread::sleep_for(std::chrono::milliseconds(250));
        clear_physical_cursor_planes(phys_specs);
        std::this_thread::sleep_for(std::chrono::milliseconds(200));
      } else {
        std::fprintf(stderr, "[wayland] privacy mode=screensaver: curtain still not confirmed; refusing to freeze uncovered desktop\n");
        std::fflush(stderr);
      }
    }
  }

  // Drop physical monitors back to sole Meta-0 so Mutter migrates every window onto Meta-0.
  bool found_drm = false;
  const bool all_off = apply_sole_and_check_drm(found_drm, false);
  if (built && !curtain_confirmed && !all_off) {
    // Safety net: never leave rearranged desktop windows frozen and illuminated on physical outputs.
    privacy_curtain_.hide();
    gnome_overlay_hide();
    privacy_using_gnome_overlay_ = false;
    if (pulse_mutter_power_save_mode(phys_conns)) {
      std::printf("[wayland] privacy mode=screensaver: fell back to PowerSaveMode off after unconfirmed curtain\n");
      std::fflush(stdout);
    } else {
      std::fprintf(stderr, "[wayland] privacy mode=screensaver: unconfirmed curtain and PowerSaveMode pulse failed\n");
      std::fflush(stderr);
    }
    last_privacy_mon_gen_ = monitors_changed_gen_.load();
    return;
  }
  if (!all_off) {
    const uint64_t applied_mon_gen = monitors_changed_gen_.load();
    std::this_thread::sleep_for(std::chrono::milliseconds(150));
    privacy_curtain_.hide();
    // Keep GNOME Shell overlay armed when using the extension so any future transient monitor
    // re-attach (e.g. Meta-0 resize) is covered on compositor frame 0 with zero desktop leak.
    privacy_frozen_screensaver_ = true;
    last_privacy_mon_gen_ = applied_mon_gen;
    std::printf("[wayland] privacy mode=screensaver: holding pre-painted screensaver frame on %zu physical monitor(s) with sole virtual monitor (backend=%s confirmed=%d)\n",
                phys_specs.size(), privacy_using_gnome_overlay_ ? "gnome-overlay" : "gtk-curtain",
                curtain_confirmed ? 1 : 0);
    std::fflush(stdout);
    return;
  }

  // Hardware genuinely powered off the physical outputs, so screensaver wouldn't be visible;
  // re-attach physical monitors with live fullscreen screensaver curtain windows.
  {
    std::lock_guard<std::mutex> lk(disp_mu_);
    desired_vsole_ = false;
    enforce_vconfig_until_ms_ = 0;
    enforce_vconfig_retries_ = 0;
  }
  phys_specs.clear();
  if (apply_virtual_plus_physical_layout(vconn, vmode_id, aligned_w, aligned_h, chosen_sc, phys_specs) &&
      !phys_specs.empty()) {
    (void)privacy_curtain_.show("screensaver", vconn, phys_specs, conf_path);
    uint32_t evacuated = 0;
    if (gnome_overlay_evacuate_windows(vconn, evacuated) && evacuated > 0) {
      std::printf("[wayland] privacy mode=screensaver: evacuated %u window(s) onto %s\n",
                  evacuated, vconn.c_str());
    }
    (void)park_pointer_on_virtual(0.5, 0.5);
    last_privacy_mon_gen_ = monitors_changed_gen_.load();
    std::printf("[wayland] privacy mode=screensaver: live curtain active on %zu physical monitor(s)\n",
                phys_specs.size());
    std::fflush(stdout);
  }
}

void WaylandMutterBackend::tick_privacy() {
  if (shutting_down_.load() || session_locked_.load() || session_lost_.load() ||
      !stream_is_virtual_ || !privacy_screen_enabled_) {
    return;
  }
  const std::string conf_path = ldq::linux_privacy::default_privacy_conf_path();
  const std::string json_path = ldq::linux_privacy::sibling_settings_json_path(conf_path);
  const auto st = ldq::linux_privacy::stat_privacy_file(conf_path);
  const auto jst = ldq::linux_privacy::stat_privacy_file(json_path);
  const bool need_curtain_restart =
      !privacy_using_gnome_overlay_ && privacy_curtain_.is_visible() && !privacy_curtain_.is_running();
  const bool conf_changed = (st != privacy_conf_stamp_ || jst != privacy_json_stamp_);

  bool want_sole = false;
  {
    std::lock_guard<std::mutex> lk(disp_mu_);
    want_sole = desired_vsole_;
  }
  bool layout_drift = false;
  const uint64_t cur_mon_gen = monitors_changed_gen_.load();
  if (!conf_changed && !need_curtain_restart && want_sole && privacy_applied_initialized_ &&
      cur_mon_gen != last_privacy_mon_gen_) {
    const uint64_t now_ms = steady_now_ms();
    if (now_ms >= last_privacy_heal_ms_ + 1500) {
      DisplayState chk;
      if (query_display_state(chk)) {
        last_privacy_mon_gen_ = cur_mon_gen;
        if (chk.logical_monitors.size() > 1) {
          layout_drift = true;
          last_privacy_heal_ms_ = now_ms;
          std::printf("[wayland] privacy drift detected (n_lm=%zu after MonitorsChanged); re-enforcing sole virtual monitor\n",
                      chk.logical_monitors.size());
          std::fflush(stdout);
        }
      }
    }
  }

  if (!need_curtain_restart && !layout_drift && !conf_changed) {
    if (!want_sole && !privacy_frozen_screensaver_ && privacy_applied_initialized_) {
      std::string vconn_cur;
      {
        std::lock_guard<std::mutex> lk(disp_mu_);
        vconn_cur = desired_vconn_;
      }
      uint32_t evacuated = 0;
      if (!vconn_cur.empty() && gnome_overlay_evacuate_windows(vconn_cur, evacuated) && evacuated > 0) {
        std::printf("[wayland] privacy mode=screensaver: evacuated %u window(s) onto %s\n",
                    evacuated, vconn_cur.c_str());
        std::fflush(stdout);
      }
    }
    return;
  }
  if (conf_changed) {
    privacy_conf_stamp_ = st;
    privacy_json_stamp_ = jst;
    std::string cur_content;
    {
      std::ifstream ifs(conf_path);
      std::ostringstream ss;
      if (ifs.is_open()) ss << ifs.rdbuf();
      cur_content = ss.str();
    }
    const auto pcfg = ldq::linux_privacy::load_privacy_active_config(conf_path);
    if (!need_curtain_restart && !layout_drift &&
        pcfg.screensaver_mode == privacy_applied_screensaver_ &&
        (!privacy_frozen_screensaver_ || cur_content == privacy_applied_conf_content_)) {
      // Live curtain windows hot-reload image/fit/crop changes directly; and ignore mtime-only
      // touches when the frozen screensaver configuration content is unchanged.
      return;
    }
  }

  std::string vconn;
  std::string vmode;
  double vscale = 1.0;
  {
    std::lock_guard<std::mutex> lk(disp_mu_);
    vconn = desired_vconn_;
    vmode = desired_vmode_;
    vscale = desired_vscale_;
  }
  const uint32_t pw = active_phys_w_.load();
  const uint32_t ph = active_phys_h_.load();
  if (vconn.empty() || vmode.empty() || pw == 0 || ph == 0) {
    return;
  }
  apply_privacy_state_for_virtual(vconn, vmode, pw, ph, vscale);
  last_privacy_mon_gen_ = monitors_changed_gen_.load();
}

void WaylandMutterBackend::save_display_backup_to_disk(const DisplayState& st, int power_save_mode) const {
  std::string path;
  {
    std::lock_guard<std::mutex> lk(disp_mu_);
    path = display_backup_path_;
  }
  if (path.empty() || st.logical_monitors.empty()) return;

  bool has_physical = false;
  for (const auto& lm : st.logical_monitors) {
    for (const auto& conn : lm.connectors) {
      auto it = std::find_if(st.monitors.begin(), st.monitors.end(),
                             [&](const MonitorInfo& m) { return m.connector == conn; });
      if (it != st.monitors.end() && !is_virtual_monitor_info(*it)) {
        has_physical = true;
        break;
      }
    }
    if (has_physical) break;
  }
  if (!has_physical) return;

  std::ostringstream os;
  os << "version=1\n";
  os << "power_save_mode=" << power_save_mode << "\n";
  for (const auto& lm : st.logical_monitors) {
    for (const auto& conn : lm.connectors) {
      std::string mode_id;
      auto it = std::find_if(st.monitors.begin(), st.monitors.end(),
                             [&](const MonitorInfo& m) { return m.connector == conn; });
      if (it == st.monitors.end() || is_virtual_monitor_info(*it)) continue;
      for (const auto& md : it->modes) {
        if (md.is_current) {
          mode_id = md.id;
          break;
        }
      }
      if (mode_id.empty() && !it->modes.empty()) mode_id = it->modes[0].id;
      os << "logical=" << conn
         << '|' << mode_id
         << '|' << lm.x
         << '|' << lm.y
         << '|' << lm.scale
         << '|' << lm.transform
         << '|' << (lm.primary ? 1 : 0)
         << "\n";
    }
  }
  if (has_saved_experimental_features_) {
    os << "experimental_features_saved=1\n";
    os << "experimental_features=";
    for (size_t i = 0; i < saved_experimental_features_.size(); ++i) {
      if (i > 0) os << '|';
      os << saved_experimental_features_[i];
    }
    os << "\n";
  }
  (void)ldq::vdd_keeper::write_file_atomic(path, os.str());
}

bool set_mutter_experimental_features(const std::vector<std::string>& features) {
  GSettingsSchemaSource* src = g_settings_schema_source_get_default();
  if (!src) return false;
  GSettingsSchema* schema = g_settings_schema_source_lookup(src, "org.gnome.mutter", TRUE);
  if (!schema) return false;
  const bool has_key = (g_settings_schema_has_key(schema, "experimental-features") != FALSE);
  g_settings_schema_unref(schema);
  if (!has_key) return false;

  GSettings* gs = g_settings_new("org.gnome.mutter");
  if (!gs) return false;
  std::vector<const char*> ptrs;
  ptrs.reserve(features.size() + 1);
  for (const auto& f : features) {
    if (!f.empty()) ptrs.push_back(f.c_str());
  }
  ptrs.push_back(nullptr);
  const gboolean ok = g_settings_set_strv(gs, "experimental-features", ptrs.data());
  g_settings_sync();
  g_object_unref(gs);
  return ok != FALSE;
}

bool read_mutter_experimental_features(std::vector<std::string>& out) {
  out.clear();
  GSettingsSchemaSource* src = g_settings_schema_source_get_default();
  if (!src) return false;
  GSettingsSchema* schema = g_settings_schema_source_lookup(src, "org.gnome.mutter", TRUE);
  if (!schema) return false;
  const bool has_key = (g_settings_schema_has_key(schema, "experimental-features") != FALSE);
  g_settings_schema_unref(schema);
  if (!has_key) return false;

  GSettings* gs = g_settings_new("org.gnome.mutter");
  if (!gs) return false;
  gchar** arr = g_settings_get_strv(gs, "experimental-features");
  if (arr) {
    for (gchar** p = arr; *p != nullptr; ++p) {
      if ((*p)[0] != '\0') out.emplace_back(*p);
    }
    g_strfreev(arr);
  }
  g_object_unref(gs);
  return true;
}

bool WaylandMutterBackend::ensure_fractional_scaling_enabled(double target_scale) {
  if (target_scale <= 1.01 || std::fabs(target_scale - std::round(target_scale)) <= 0.015) {
    return false;
  }
  std::vector<std::string> cur;
  if (!read_mutter_experimental_features(cur)) {
    return false;
  }
  for (const auto& f : cur) {
    if (f == "scale-monitor-framebuffer") {
      return false;
    }
  }
  if (!has_saved_experimental_features_) {
    saved_experimental_features_ = cur;
    has_saved_experimental_features_ = true;
  }
  cur.emplace_back("scale-monitor-framebuffer");
  if (!set_mutter_experimental_features(cur)) {
    std::fprintf(stderr, "[wayland] failed to enable org.gnome.mutter scale-monitor-framebuffer\n");
    std::fflush(stderr);
    return false;
  }
  if (has_saved_config_) {
    int psm = 0;
    (void)get_mutter_power_save_mode(psm);
    save_display_backup_to_disk(saved_config_, psm);
  }
  std::printf("[wayland] enabled org.gnome.mutter experimental-features scale-monitor-framebuffer for %.2fx scaling\n",
              target_scale);
  std::fflush(stdout);
  return true;
}

void WaylandMutterBackend::restore_saved_experimental_features() {
  if (!has_saved_experimental_features_) return;
  const bool ok = set_mutter_experimental_features(saved_experimental_features_);
  std::printf("[wayland] restored org.gnome.mutter experimental-features (entries=%zu ok=%d)\n",
              saved_experimental_features_.size(), ok ? 1 : 0);
  std::fflush(stdout);
  has_saved_experimental_features_ = false;
  saved_experimental_features_.clear();
}

void WaylandMutterBackend::remove_display_backup_file() const {
  std::string path;
  {
    std::lock_guard<std::mutex> lk(disp_mu_);
    path = display_backup_path_;
  }
  if (!path.empty()) {
    (void)::unlink(path.c_str());
  }
}

bool WaylandMutterBackend::restore_display_from_backup_file(const std::string& path) {
  if (path.empty()) return false;
  std::ifstream ifs(path);
  if (!ifs.is_open()) return false;

  int saved_psm = 0;
  bool has_saved_exp = false;
  std::vector<std::string> saved_exp;
  struct Entry {
    std::string connector;
    std::string mode_id;
    LogicalMonitorInfo lm;
  };
  std::vector<Entry> entries;
  std::string line;
  while (std::getline(ifs, line)) {
    while (!line.empty() && (line.back() == '\r' || line.back() == '\n')) line.pop_back();
    if (line.rfind("power_save_mode=", 0) == 0) {
      saved_psm = std::atoi(line.c_str() + 16);
    } else if (line == "experimental_features_saved=1") {
      has_saved_exp = true;
    } else if (line.rfind("experimental_features=", 0) == 0) {
      std::string rest = line.substr(22);
      if (!rest.empty()) {
        size_t start = 0;
        while (true) {
          size_t bar = rest.find('|', start);
          if (bar == std::string::npos) {
            if (start < rest.size()) saved_exp.push_back(rest.substr(start));
            break;
          }
          if (bar > start) saved_exp.push_back(rest.substr(start, bar - start));
          start = bar + 1;
        }
      }
    } else if (line.rfind("logical=", 0) == 0) {
      std::vector<std::string> parts;
      size_t start = 8;
      while (true) {
        size_t bar = line.find('|', start);
        if (bar == std::string::npos) {
          parts.push_back(line.substr(start));
          break;
        }
        parts.push_back(line.substr(start, bar - start));
        start = bar + 1;
      }
      if (parts.size() >= 7 && !parts[0].empty()) {
        Entry e;
        e.connector = parts[0];
        e.mode_id = parts[1];
        e.lm.x = std::atoi(parts[2].c_str());
        e.lm.y = std::atoi(parts[3].c_str());
        e.lm.scale = std::atof(parts[4].c_str());
        if (e.lm.scale <= 0.1) e.lm.scale = 1.0;
        e.lm.transform = static_cast<uint32_t>(std::strtoul(parts[5].c_str(), nullptr, 10));
        e.lm.primary = (parts[6] == "1");
        e.lm.connectors = {e.connector};
        entries.push_back(std::move(e));
      }
    }
  }
  ifs.close();

  WaylandMutterBackend tmp;
  if (!tmp.open()) {
    return false;
  }
  if (has_saved_exp) {
    (void)set_mutter_experimental_features(saved_exp);
    std::this_thread::sleep_for(std::chrono::milliseconds(150));
  }
  (void)saved_psm;
  int cur_psm = 0;
  if (tmp.get_mutter_power_save_mode(cur_psm) && cur_psm != 0) {
    (void)tmp.set_mutter_power_save_mode(0);
  }

  bool ok = true;
  if (!entries.empty()) {
    ok = false;
    for (int attempt = 0; attempt < 2; ++attempt) {
      DisplayState cur;
      if (!tmp.query_display_state(cur)) break;
      std::vector<std::pair<LogicalMonitorInfo, std::vector<std::pair<std::string, std::string>>>> layout;
      for (const auto& e : entries) {
        auto cur_it = std::find_if(cur.monitors.begin(), cur.monitors.end(),
                                   [&](const MonitorInfo& m) { return m.connector == e.connector; });
        if (cur_it == cur.monitors.end() || cur_it->modes.empty()) continue;
        std::string mode_id = cur_it->modes[0].id;
        for (const auto& cm : cur_it->modes) {
          if (cm.id == e.mode_id) {
            mode_id = cm.id;
            break;
          }
          if (cm.is_preferred) mode_id = cm.id;
        }
        LogicalMonitorInfo lm = e.lm;
        for (const auto& cm : cur_it->modes) {
          if (cm.id == mode_id && !cm.supported_scales.empty()) {
            lm.scale = pick_closest_scale(cm.supported_scales, lm.scale);
            break;
          }
        }
        layout.push_back({lm, {{e.connector, mode_id}}});
      }
      if (layout.empty() || tmp.apply_monitors_config(cur.serial, layout)) {
        ok = true;
        break;
      }
      if (attempt == 0) {
        std::this_thread::sleep_for(std::chrono::milliseconds(100));
      }
    }
  }
  tmp.close();
  if (ok) {
    (void)::unlink(path.c_str());
  }
  return ok;
}

void WaylandMutterBackend::save_initial_display_config_once(const DisplayState& st, bool allow_refresh) {
  if (st.logical_monitors.empty()) return;
  if (has_saved_config_) {
    if (!allow_refresh || stream_is_virtual_ || privacy_applied_initialized_) {
      return;
    }
    // Refresh only when every active logical monitor is physical so user rotation/mode changes
    // made between sessions are never lost to a stale transform=0 snapshot.
    for (const auto& lm : st.logical_monitors) {
      for (const auto& conn : lm.connectors) {
        auto it = std::find_if(st.monitors.begin(), st.monitors.end(),
                               [&](const MonitorInfo& m) { return m.connector == conn; });
        if (it == st.monitors.end() || is_virtual_monitor_info(*it)) {
          return;
        }
      }
    }
  }
  saved_config_ = st;
  has_saved_config_ = true;
  int psm = 0;
  (void)get_mutter_power_save_mode(psm);
  save_display_backup_to_disk(st, psm);
}

void WaylandMutterBackend::restore_saved_display_config() {
  if (privacy_using_gnome_overlay_) {
    gnome_overlay_hide();
    privacy_using_gnome_overlay_ = false;
  }
  if (bus_ && !session_locked_.load()) {
    bool locked = false;
    if (query_screensaver_active(locked) && locked) {
      session_locked_.store(true);
      session_inhibited_.store(true);
    }
  }
  if (session_locked_.load()) {
    if (has_saved_config_ || has_saved_experimental_features_ || privacy_used_powersave_pulse_) {
      pending_unlock_restore_.store(true);
    }
    std::printf("[wayland] screen locked; deferring display/experimental-features restore until unlock\n");
    std::fflush(stdout);
    return;
  }
  if (has_saved_experimental_features_) {
    restore_saved_experimental_features();
    std::this_thread::sleep_for(std::chrono::milliseconds(150));
  }
  if (privacy_used_powersave_pulse_ && bus_) {
    int psm = 0;
    if (get_mutter_power_save_mode(psm) && psm != 0) {
      (void)set_mutter_power_save_mode(0);
    }
    privacy_used_powersave_pulse_ = false;
  }
  privacy_applied_initialized_ = false;
  if (!has_saved_config_ || !bus_) {
    return;
  }
  bool restored_ok = false;
  for (int attempt = 0; attempt < 2; ++attempt) {
    DisplayState cur;
    if (!query_display_state(cur)) {
      if (session_locked_.load()) {
        pending_unlock_restore_.store(true);
      }
      return;
    }
    // If Mutter already removed all virtual monitors on lock/teardown and every saved physical
    // monitor is already active in logical_monitors, skip ApplyMonitorsConfig to avoid an
    // unnecessary modeset across unlock.
    bool any_virtual_active = false;
    for (const auto& lm : cur.logical_monitors) {
      for (const auto& conn : lm.connectors) {
        auto mit = std::find_if(cur.monitors.begin(), cur.monitors.end(),
                                [&](const MonitorInfo& m) { return m.connector == conn; });
        if (mit != cur.monitors.end() && is_virtual_monitor_info(*mit)) {
          any_virtual_active = true;
          break;
        }
      }
      if (any_virtual_active) break;
    }
    bool all_saved_present = true;
    for (const auto& slm : saved_config_.logical_monitors) {
      for (const auto& sconn : slm.connectors) {
        auto present = std::find_if(cur.monitors.begin(), cur.monitors.end(),
                                    [&](const MonitorInfo& m) { return m.connector == sconn; });
        if (present == cur.monitors.end()) continue;
        bool active_now = false;
        for (const auto& clm : cur.logical_monitors) {
          if (std::find(clm.connectors.begin(), clm.connectors.end(), sconn) != clm.connectors.end()) {
            active_now = true;
            break;
          }
        }
        if (!active_now) {
          all_saved_present = false;
          break;
        }
      }
      if (!all_saved_present) break;
    }
    if (!any_virtual_active && all_saved_present) {
      restored_ok = true;
      break;
    }
    std::vector<std::pair<LogicalMonitorInfo, std::vector<std::pair<std::string, std::string>>>> layout;
    for (const auto& lm : saved_config_.logical_monitors) {
      std::vector<std::pair<std::string, std::string>> mons;
      for (const auto& conn : lm.connectors) {
        // Only restore monitors still present in Mutter.
        auto cur_it = std::find_if(cur.monitors.begin(), cur.monitors.end(),
                                   [&](const MonitorInfo& m) { return m.connector == conn; });
        if (cur_it == cur.monitors.end() || cur_it->modes.empty()) continue;
        // Look up original mode_id if still valid, else preferred/first mode.
        std::string mode_id = cur_it->modes[0].id;
        auto saved_it = std::find_if(saved_config_.monitors.begin(), saved_config_.monitors.end(),
                                     [&](const MonitorInfo& m) { return m.connector == conn; });
        if (saved_it != saved_config_.monitors.end()) {
          for (const auto& sm : saved_it->modes) {
            if (sm.is_current) {
              auto match = std::find_if(cur_it->modes.begin(), cur_it->modes.end(),
                                        [&](const ModeInfo& cm) { return cm.id == sm.id; });
              if (match != cur_it->modes.end()) {
                mode_id = match->id;
              }
              break;
            }
          }
        }
        mons.push_back({conn, mode_id});
      }
      if (!mons.empty()) {
        LogicalMonitorInfo restored = lm;
        // Ensure saved scale is valid for the current monitor mode.
        auto cur_it = std::find_if(cur.monitors.begin(), cur.monitors.end(),
                                   [&](const MonitorInfo& m) { return m.connector == mons[0].first; });
        if (cur_it != cur.monitors.end()) {
          for (const auto& cm : cur_it->modes) {
            if (cm.id == mons[0].second && !cm.supported_scales.empty()) {
              restored.scale = pick_closest_scale(cm.supported_scales, restored.scale);
              break;
            }
          }
        }
        layout.push_back({restored, std::move(mons)});
      }
    }
    if (layout.empty() || apply_monitors_config(cur.serial, layout)) {
      restored_ok = true;
      break;
    }
    if (attempt == 0) {
      std::this_thread::sleep_for(std::chrono::milliseconds(100));
    }
  }
  if (restored_ok) {
    remove_display_backup_file();
    has_saved_config_ = false;
  }
}

std::vector<DisplayDescriptor> WaylandMutterBackend::enumerate_displays() const {
  std::vector<DisplayDescriptor> out;
  DisplayState st;
  if (!query_display_state(st)) return out;

  for (const auto& lm : st.logical_monitors) {
    for (const auto& conn : lm.connectors) {
      auto mit = std::find_if(st.monitors.begin(), st.monitors.end(),
                              [&](const MonitorInfo& m) { return m.connector == conn; });
      if (mit == st.monitors.end() || mit->modes.empty()) continue;

      const ModeInfo* cur_mode = &mit->modes[0];
      const ModeInfo* pref_mode = &mit->modes[0];
      for (const auto& md : mit->modes) {
        if (md.is_current) cur_mode = &md;
        if (md.is_preferred) pref_mode = &md;
      }

      DisplayDescriptor d;
      d.id = mit->connector;
      d.name = is_virtual_monitor_info(*mit)
                   ? ("Wayland 虚拟显示器 (" + mit->connector + ")")
                   : (mit->display_name.empty() ? mit->connector : (mit->display_name + " (" + mit->connector + ")"));
      d.is_primary = lm.primary;
      d.x = lm.x;
      d.y = lm.y;
      const bool swap_axes = (lm.transform & 1U) == 1U;
      d.width = swap_axes ? cur_mode->height : cur_mode->width;
      d.height = swap_axes ? cur_mode->width : cur_mode->height;
      d.native_width = swap_axes ? pref_mode->height : pref_mode->width;
      d.native_height = swap_axes ? pref_mode->width : pref_mode->height;
      d.refresh_hz = std::max(1, static_cast<int>(std::llround(cur_mode->refresh)));
      d.scale_percent = std::clamp<int>(static_cast<int>(std::llround(lm.scale * 100.0)), 100, 300);
      d.native_scale_percent = std::clamp<int>(static_cast<int>(std::llround(pref_mode->pref_scale * 100.0)), 100, 300);

      if (is_virtual_monitor_info(*mit)) {
        d.modes = default_virtual_mode_presets();
      } else {
        for (const auto& md : mit->modes) {
          bool dup = false;
          for (const auto& existing : d.modes) {
            if (existing.width == md.width && existing.height == md.height) {
              dup = true;
              break;
            }
          }
          if (!dup && md.width >= 640 && md.height >= 480) {
            d.modes.push_back({md.width, md.height, std::max(1, static_cast<int>(std::llround(md.refresh)))});
          }
        }
      }
      bool cur_present = false;
      for (const auto& existing : d.modes) {
        if (existing.width == d.width && existing.height == d.height) {
          cur_present = true;
          break;
        }
      }
      if (!cur_present && d.width > 0 && d.height > 0) {
        d.modes.insert(d.modes.begin(), {d.width, d.height, d.refresh_hz});
      }
      std::sort(d.modes.begin(), d.modes.end(), [](const DisplayModeOption& a, const DisplayModeOption& b) {
        if (a.width != b.width) return a.width > b.width;
        return a.height > b.height;
      });
      out.push_back(std::move(d));
    }
  }
  return out;
}

bool WaylandMutterBackend::select_display(const std::string& display_id) {
  auto list = enumerate_displays();
  if (list.empty()) return false;
  const DisplayDescriptor* chosen = &list[0];
  if (!display_id.empty()) {
    for (const auto& d : list) {
      if (d.id == display_id) {
        chosen = &d;
        break;
      }
    }
  } else {
    for (const auto& d : list) {
      if (d.is_primary) {
        chosen = &d;
        break;
      }
    }
  }
  {
    std::lock_guard<std::mutex> lk(disp_mu_);
    active_disp_ = *chosen;
  }
  active_scale_.store(std::max(1.0, static_cast<double>(chosen->scale_percent) / 100.0));
  active_phys_w_.store(chosen->width);
  active_phys_h_.store(chosen->height);
  return true;
}

bool WaylandMutterBackend::try_set_display_mode(const std::string& display_id, uint32_t width, uint32_t height) {
  DisplayState st;
  if (!query_display_state(st)) return false;
  save_initial_display_config_once(st);

  for (const auto& m : st.monitors) {
    if (m.connector != display_id) continue;
    for (const auto& md : m.modes) {
      if (md.width == width && md.height == height) {
        double sc = pick_closest_scale(md.supported_scales, active_scale_.load());
        uint32_t cur_transform = 0;
        for (const auto& lm : st.logical_monitors) {
          if (std::find(lm.connectors.begin(), lm.connectors.end(), m.connector) != lm.connectors.end()) {
            cur_transform = lm.transform;
            break;
          }
        }
        if (apply_single_monitor_config(m.connector, md.id, sc, cur_transform)) {
          active_scale_.store(sc);
          (void)select_display(display_id);
          return true;
        }
      }
    }
  }
  return false;
}

void WaylandMutterBackend::restore_original_mode() {
  restore_saved_display_config();
}

bool WaylandMutterBackend::try_set_display_scale(int scale_percent) {
  DisplayState st;
  if (!query_display_state(st)) return false;
  save_initial_display_config_once(st);

  std::string cur_id;
  {
    std::lock_guard<std::mutex> lk(disp_mu_);
    cur_id = active_disp_.id;
  }
  const double target = std::clamp(scale_percent, 100, 300) / 100.0;
  for (const auto& m : st.monitors) {
    if (m.connector != cur_id) continue;
    const ModeInfo* cur = nullptr;
    for (const auto& md : m.modes) {
      if (md.is_current) {
        cur = &md;
        break;
      }
    }
    if (!cur && !m.modes.empty()) cur = &m.modes[0];
    if (!cur) return false;
    double chosen = pick_closest_scale(cur->supported_scales, target);
    if (std::fabs(chosen - target) > 0.015 && ensure_fractional_scaling_enabled(target)) {
      for (int attempt = 0; attempt < 20; ++attempt) {
        std::this_thread::sleep_for(std::chrono::milliseconds(50));
        DisplayState refreshed;
        if (query_display_state(refreshed)) {
          for (const auto& rm : refreshed.monitors) {
            if (rm.connector != cur_id) continue;
            for (const auto& rmd : rm.modes) {
              if (rmd.is_current || rmd.id == cur->id) {
                double cand = pick_closest_scale(rmd.supported_scales, target);
                if (std::fabs(cand - target) <= 0.015) {
                  chosen = cand;
                  attempt = 20;
                }
                break;
              }
            }
            break;
          }
        }
      }
    }
    uint32_t cur_transform = 0;
    for (const auto& lm : st.logical_monitors) {
      if (std::find(lm.connectors.begin(), lm.connectors.end(), m.connector) != lm.connectors.end()) {
        cur_transform = lm.transform;
        break;
      }
    }
    if (apply_single_monitor_config(m.connector, cur->id, chosen, cur_transform)) {
      active_scale_.store(chosen);
      const int pct = std::clamp<int>(static_cast<int>(std::llround(chosen * 100.0)), 100, 300);
      {
        std::lock_guard<std::mutex> lk(disp_mu_);
        active_disp_.scale_percent = pct;
        if (stream_is_virtual_) {
          desired_vconn_ = m.connector;
          desired_vmode_ = cur->id;
          desired_vscale_ = chosen;
          enforce_vconfig_until_ms_ = steady_now_ms() + 4000;
          enforce_vconfig_retries_ = 0;
        }
      }
      std::printf("[wayland] native fractional scale applied: %s %.4f (%d%%)\n",
                  m.connector.c_str(), chosen, pct);
      std::fflush(stdout);
      return true;
    }
  }
  return false;
}

void WaylandMutterBackend::restore_original_scale() {
  restore_saved_display_config();
}

bool WaylandMutterBackend::ensure_sessions_started(
    bool want_virtual, const std::string& connector, uint32_t target_w, uint32_t target_h, uint32_t fps) {
  if (session_started_ && stream_is_virtual_ == want_virtual &&
      (want_virtual || stream_connector_ == connector)) {
    if (want_virtual) {
      return resize_pipewire_virtual(target_w, target_h, fps);
    }
    return true;
  }

  stop_sessions();
  if (!bus_) return false;

  refresh_lock_state();
  if (session_locked_.load() || !is_unlock_settled() || is_in_lock_cooldown()) {
    last_error_locked_.store(true);
    return false;
  }

  GError* err = nullptr;
  GVariant* rd_res = g_dbus_connection_call_sync(
      bus_, kRemoteDesktopBus, kRemoteDesktopPath, kRemoteDesktopIface, "CreateSession",
      nullptr, G_VARIANT_TYPE("(o)"), G_DBUS_CALL_FLAGS_NONE, 5000, nullptr, &err);
  if (err || !rd_res) {
    const char* msg = err ? err->message : "unknown";
    std::fprintf(stderr, "[wayland] RemoteDesktop.CreateSession failed: %s\n", msg);
    std::fflush(stderr);
    if (contains_case_insensitive(msg, "inhibited")) {
      session_inhibited_.store(true);
      last_error_locked_.store(true);
      lock_cooldown_until_ms_.store(steady_now_ms() + 2000);
      bool locked = false;
      if (query_screensaver_active(locked) && locked) {
        session_locked_.store(true);
      }
    }
    if (err) g_error_free(err);
    if (rd_res) g_variant_unref(rd_res);
    return false;
  }
  const gchar* rd_path_c = nullptr;
  g_variant_get(rd_res, "(&o)", &rd_path_c);
  rd_session_path_ = rd_path_c ? rd_path_c : "";
  g_variant_unref(rd_res);

  // Fetch RemoteDesktop SessionId to bind ScreenCast session.
  GVariant* id_res = g_dbus_connection_call_sync(
      bus_, kRemoteDesktopBus, rd_session_path_.c_str(),
      "org.freedesktop.DBus.Properties", "Get",
      g_variant_new("(ss)", kRemoteDesktopSessionIface, "SessionId"),
      G_VARIANT_TYPE("(v)"), G_DBUS_CALL_FLAGS_NONE, 5000, nullptr, &err);
  if (err || !id_res) {
    std::fprintf(stderr, "[wayland] failed to read RemoteDesktop SessionId: %s\n", err ? err->message : "unknown");
    std::fflush(stderr);
    if (err) g_error_free(err);
    if (id_res) g_variant_unref(id_res);
    stop_sessions();
    return false;
  }
  GVariant* id_inner = nullptr;
  g_variant_get(id_res, "(v)", &id_inner);
  if (id_inner && g_variant_is_of_type(id_inner, G_VARIANT_TYPE_STRING)) {
    rd_session_id_ = g_variant_get_string(id_inner, nullptr);
  }
  if (id_inner) g_variant_unref(id_inner);
  g_variant_unref(id_res);

  // Read initial NumLockState property.
  GVariant* nl_res = g_dbus_connection_call_sync(
      bus_, kRemoteDesktopBus, rd_session_path_.c_str(),
      "org.freedesktop.DBus.Properties", "Get",
      g_variant_new("(ss)", kRemoteDesktopSessionIface, "NumLockState"),
      G_VARIANT_TYPE("(v)"), G_DBUS_CALL_FLAGS_NONE, 2000, nullptr, nullptr);
  if (nl_res) {
    GVariant* nl_inner = nullptr;
    g_variant_get(nl_res, "(v)", &nl_inner);
    if (nl_inner && g_variant_is_of_type(nl_inner, G_VARIANT_TYPE_BOOLEAN)) {
      numlock_state_.store(g_variant_get_boolean(nl_inner) != FALSE);
      numlock_known_.store(true);
    }
    if (nl_inner) g_variant_unref(nl_inner);
    g_variant_unref(nl_res);
  }

  // Enable native Wayland clipboard on the RemoteDesktop session before Start().
  {
    GVariantBuilder cb_opts;
    g_variant_builder_init(&cb_opts, G_VARIANT_TYPE("a{sv}"));
    GError* cb_err = nullptr;
    GVariant* cb_res = g_dbus_connection_call_sync(
        bus_, kRemoteDesktopBus, rd_session_path_.c_str(), kRemoteDesktopSessionIface,
        "EnableClipboard", g_variant_new("(a{sv})", &cb_opts),
        nullptr, G_DBUS_CALL_FLAGS_NONE, 3000, nullptr, &cb_err);
    if (cb_err) {
      std::fprintf(stderr, "[wayland] EnableClipboard warning: %s\n", cb_err->message);
      g_error_free(cb_err);
      clipboard_enabled_ = false;
    } else {
      clipboard_enabled_ = true;
    }
    if (cb_res) g_variant_unref(cb_res);
  }

  // Create ScreenCast session linked to RemoteDesktop session.
  GVariantBuilder sc_props;
  g_variant_builder_init(&sc_props, G_VARIANT_TYPE("a{sv}"));
  g_variant_builder_add(&sc_props, "{sv}", "remote-desktop-session-id", g_variant_new_string(rd_session_id_.c_str()));
  GVariant* sc_res = g_dbus_connection_call_sync(
      bus_, kScreenCastBus, kScreenCastPath, kScreenCastIface, "CreateSession",
      g_variant_new("(a{sv})", &sc_props), G_VARIANT_TYPE("(o)"), G_DBUS_CALL_FLAGS_NONE, 5000, nullptr, &err);
  if (err || !sc_res) {
    std::fprintf(stderr, "[wayland] ScreenCast.CreateSession failed: %s\n", err ? err->message : "unknown");
    std::fflush(stderr);
    if (err) g_error_free(err);
    if (sc_res) g_variant_unref(sc_res);
    stop_sessions();
    return false;
  }
  const gchar* sc_path_c = nullptr;
  g_variant_get(sc_res, "(&o)", &sc_path_c);
  sc_session_path_ = sc_path_c ? sc_path_c : "";
  g_variant_unref(sc_res);

  // RecordVirtual or RecordMonitor with cursor-mode=2 (SPA_META_Cursor metadata).
  GVariant* st_res = nullptr;
  if (want_virtual) {
    GVariantBuilder props;
    g_variant_builder_init(&props, G_VARIANT_TYPE("a{sv}"));
    g_variant_builder_add(&props, "{sv}", "cursor-mode", g_variant_new_uint32(2));
    g_variant_builder_add(&props, "{sv}", "is-platform", g_variant_new_boolean(TRUE));
    st_res = g_dbus_connection_call_sync(
        bus_, kScreenCastBus, sc_session_path_.c_str(), kScreenCastSessionIface, "RecordVirtual",
        g_variant_new("(a{sv})", &props), G_VARIANT_TYPE("(o)"), G_DBUS_CALL_FLAGS_NONE, 5000, nullptr, &err);
  } else {
    GVariantBuilder props;
    g_variant_builder_init(&props, G_VARIANT_TYPE("a{sv}"));
    g_variant_builder_add(&props, "{sv}", "cursor-mode", g_variant_new_uint32(2));
    st_res = g_dbus_connection_call_sync(
        bus_, kScreenCastBus, sc_session_path_.c_str(), kScreenCastSessionIface, "RecordMonitor",
        g_variant_new("(sa{sv})", connector.c_str(), &props),
        G_VARIANT_TYPE("(o)"), G_DBUS_CALL_FLAGS_NONE, 5000, nullptr, &err);
  }
  if (err || !st_res) {
    std::fprintf(stderr, "[wayland] %s failed: %s\n",
                 want_virtual ? "RecordVirtual" : "RecordMonitor", err ? err->message : "unknown");
    std::fflush(stderr);
    if (err) g_error_free(err);
    if (st_res) g_variant_unref(st_res);
    stop_sessions();
    return false;
  }
  const gchar* st_path_c = nullptr;
  g_variant_get(st_res, "(&o)", &st_path_c);
  sc_stream_path_ = st_path_c ? st_path_c : "";
  g_variant_unref(st_res);

  {
    std::lock_guard<std::mutex> lk(node_mu_);
    pw_node_id_ = 0;
    pw_node_ready_ = false;
  }

  // Starting the RemoteDesktop session automatically starts the bound ScreenCast session.
  GVariant* start_res = g_dbus_connection_call_sync(
      bus_, kRemoteDesktopBus, rd_session_path_.c_str(), kRemoteDesktopSessionIface, "Start",
      nullptr, nullptr, G_DBUS_CALL_FLAGS_NONE, 5000, nullptr, &err);
  if (err) {
    std::fprintf(stderr, "[wayland] RemoteDesktop.Session.Start failed: %s\n", err->message);
    std::fflush(stderr);
    g_error_free(err);
    if (start_res) g_variant_unref(start_res);
    stop_sessions();
    return false;
  }
  if (start_res) g_variant_unref(start_res);
  session_started_ = true;
  stream_is_virtual_ = want_virtual;
  stream_is_virtual_atomic_.store(want_virtual);
  stream_connector_ = want_virtual ? "" : connector;

  uint32_t node_id = 0;
  {
    std::unique_lock<std::mutex> lk(node_mu_);
    if (!node_cv_.wait_for(lk, std::chrono::seconds(5), [this]() { return pw_node_ready_; }) || pw_node_id_ == 0) {
      std::fprintf(stderr, "[wayland] timed out waiting for PipeWireStreamAdded signal\n");
      std::fflush(stderr);
      lk.unlock();
      stop_sessions();
      return false;
    }
    node_id = pw_node_id_;
  }

  if (!connect_pipewire(node_id, want_virtual, target_w, target_h, fps)) {
    stop_sessions();
    return false;
  }

  // Wait for PipeWire format negotiation so virtual monitor creation / monitor frame size is settled.
  {
    std::unique_lock<std::mutex> lk(fmt_mu_);
    fmt_cv_.wait_for(lk, std::chrono::milliseconds(2500), [this]() { return negotiated_w_ > 0 && negotiated_h_ > 0; });
  }
  return negotiated_w_ > 0 && negotiated_h_ > 0;
}

void WaylandMutterBackend::stop_sessions() {
  privacy_curtain_.stop();
  {
    std::lock_guard<std::mutex> lk(disp_mu_);
    enforce_vconfig_until_ms_ = 0;
    enforce_vconfig_retries_ = 0;
    desired_vconn_.clear();
    desired_vmode_.clear();
    desired_vsole_ = true;
  }
  pw_tearing_down_.store(true);
  disconnect_pipewire();
  const bool dead_already = session_lost_.load();
  if (bus_ && !rd_session_path_.empty() && session_started_ && !dead_already) {
    GError* err = nullptr;
    GVariant* r = g_dbus_connection_call_sync(
        bus_, kRemoteDesktopBus, rd_session_path_.c_str(), kRemoteDesktopSessionIface, "Stop",
        nullptr, nullptr, G_DBUS_CALL_FLAGS_NONE, 2000, nullptr, &err);
    if (err) g_error_free(err);
    if (r) g_variant_unref(r);
  }
  session_started_ = false;
  stream_is_virtual_ = false;
  stream_is_virtual_atomic_.store(false);
  stream_connector_.clear();
  rd_session_path_.clear();
  rd_session_id_.clear();
  sc_session_path_.clear();
  sc_stream_path_.clear();
  clipboard_enabled_ = false;
  {
    std::lock_guard<std::mutex> lk(node_mu_);
    pw_node_id_ = 0;
    pw_node_ready_ = false;
  }
  pw_tearing_down_.store(false);
}

bool WaylandMutterBackend::connect_pipewire(
    uint32_t node_id, bool fixed_size, uint32_t target_w, uint32_t target_h, uint32_t fps) {
  disconnect_pipewire();

  pw_fps_ = std::clamp<uint32_t>(fps, 15, 120);
  {
    std::lock_guard<std::mutex> lk(fmt_mu_);
    negotiated_w_ = 0;
    negotiated_h_ = 0;
    negotiated_fmt_ = 0;
  }

  pw_loop_ = pw_thread_loop_new("ldq-pw", nullptr);
  if (!pw_loop_) return false;

  if (pw_thread_loop_start(pw_loop_) != 0) {
    pw_thread_loop_destroy(pw_loop_);
    pw_loop_ = nullptr;
    return false;
  }

  pw_thread_loop_lock(pw_loop_);
  pw_stream_ = pw_stream_new_simple(
      pw_thread_loop_get_loop(pw_loop_),
      "ldq-remote-streamer",
      pw_properties_new(
          PW_KEY_MEDIA_TYPE, "Video",
          PW_KEY_MEDIA_CATEGORY, "Capture",
          PW_KEY_MEDIA_ROLE, "Screen",
          nullptr),
      &kPwEvents,
      this);
  if (!pw_stream_) {
    pw_thread_loop_unlock(pw_loop_);
    disconnect_pipewire();
    return false;
  }

  uint8_t pod_buf[1024];
  spa_pod_builder b = SPA_POD_BUILDER_INIT(pod_buf, sizeof(pod_buf));
  const spa_pod* params[1] = {build_pw_enum_format(&b, fixed_size, target_w, target_h, pw_fps_)};

  int rc = pw_stream_connect(
      pw_stream_,
      PW_DIRECTION_INPUT,
      node_id,
      static_cast<pw_stream_flags>(PW_STREAM_FLAG_AUTOCONNECT | PW_STREAM_FLAG_MAP_BUFFERS),
      params,
      1);
  pw_thread_loop_unlock(pw_loop_);

  if (rc != 0) {
    std::fprintf(stderr, "[wayland] pw_stream_connect(node=%u) failed: %d\n", node_id, rc);
    std::fflush(stderr);
    disconnect_pipewire();
    return false;
  }
  return true;
}

bool WaylandMutterBackend::resize_pipewire_virtual(uint32_t target_w, uint32_t target_h, uint32_t fps) {
  if (!pw_loop_ || !pw_stream_) return false;
  pw_fps_ = std::clamp<uint32_t>(fps, 15, 120);

  uint64_t before_gen = 0;
  {
    std::lock_guard<std::mutex> lk(fmt_mu_);
    if (negotiated_w_ == target_w && negotiated_h_ == target_h) {
      return true;
    }
    before_gen = format_gen_;
  }

  pw_thread_loop_lock(pw_loop_);
  uint8_t pod_buf[1024];
  spa_pod_builder b = SPA_POD_BUILDER_INIT(pod_buf, sizeof(pod_buf));
  const spa_pod* params[1] = {build_pw_enum_format(&b, true, target_w, target_h, pw_fps_)};
  int rc = pw_stream_update_params(pw_stream_, params, 1);
  pw_thread_loop_unlock(pw_loop_);
  if (rc != 0) {
    std::fprintf(stderr, "[wayland] pw_stream_update_params(%ux%u) failed: %d\n", target_w, target_h, rc);
    std::fflush(stderr);
    return false;
  }

  std::unique_lock<std::mutex> lk(fmt_mu_);
  fmt_cv_.wait_for(lk, std::chrono::milliseconds(2000), [this, before_gen, target_w, target_h]() {
    return format_gen_ > before_gen && negotiated_w_ == target_w && negotiated_h_ == target_h;
  });
  return negotiated_w_ == target_w && negotiated_h_ == target_h;
}

bool WaylandMutterBackend::is_alive() const {
  if (shutting_down_.load() || session_lost_.load()) return false;
  if (!bus_ || g_dbus_connection_is_closed(bus_)) return false;
  return true;
}

void WaylandMutterBackend::disconnect_pipewire() {
  const bool prev = pw_tearing_down_.exchange(true);
  if (pw_loop_) {
    pw_thread_loop_lock(pw_loop_);
    if (pw_stream_) {
      pw_stream_destroy(pw_stream_);
      pw_stream_ = nullptr;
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
    out_frame_w_ = out_frame_h_ = 0;
    out_frame_stride_ = 0;
    frame_dirty_ = false;
  }
}

void WaylandMutterBackend::handle_pw_param_changed(uint32_t id, const spa_pod* param) {
  if (!param || id != SPA_PARAM_Format || !pw_stream_) return;
  spa_video_info_raw info{};
  if (spa_format_video_raw_parse(param, &info) < 0) return;
  if (info.size.width == 0 || info.size.height == 0) return;

  {
    std::lock_guard<std::mutex> lk(fmt_mu_);
    negotiated_w_ = info.size.width;
    negotiated_h_ = info.size.height;
    negotiated_fmt_ = info.format;
    ++format_gen_;
  }
  fmt_cv_.notify_all();

  std::printf("[wayland] PipeWire negotiated format=%u size=%ux%u\n",
              info.format, info.size.width, info.size.height);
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

void WaylandMutterBackend::handle_pw_process() {
  if (!pw_stream_) return;
  // Drain to the latest queued buffer to minimize capture latency while still extracting cursor updates.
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
                // Unpremultiply straight RGBA to match viewer expectations.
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
            // Mutter 46 transiently emits a 0x0 bitmap (~15-35ms) during surface cursor switches.
            // Debounce hiding in poll_cursor() instead of immediately blanking the remote cursor.
            if (cur_empty_since_ms_ == 0) {
              cur_empty_since_ms_ = steady_now_ms();
            }
          }
        }
      }
    }

    bool has_video = sb && sb->n_datas > 0 && sb->datas[0].data != nullptr &&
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

  if (capture_paused_.load()) {
    pw_stream_queue_buffer(pw_stream_, latest_vid_buf);
    return;
  }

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

bool WaylandMutterBackend::configure_stream(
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
  refresh_lock_state();
  if (session_locked_.load() || !is_unlock_settled() || is_in_lock_cooldown()) {
    last_error_locked_.store(true);
    return false;
  }

  DisplayState st;
  if (!query_display_state(st) || st.monitors.empty()) {
    return false;
  }
  if (!display_probed_) {
    if (!st.renderer.empty() && st.renderer != "native") {
      std::fprintf(stderr, "[wayland] Mutter renderer is '%s' (not native Wayland); skipping Wayland backend\n",
                   st.renderer.c_str());
      std::fflush(stderr);
      return false;
    }
    bool any_non_virtual = false;
    for (const auto& m : st.monitors) {
      if (!is_virtual_monitor_info(m)) {
        any_non_virtual = true;
        break;
      }
    }
    headless_virtual_host_ = !st.monitors.empty() && !any_non_virtual;
    display_probed_ = true;
  }
  session_lost_.store(false);
  last_error_locked_.store(false);
  pending_unlock_restore_.store(false);
  save_initial_display_config_once(st, true);

  // Determine desired resolution and scale.
  uint32_t desired_w = 0;
  uint32_t desired_h = 0;
  if (use_vdd) {
    desired_w = req_w;
    desired_h = req_h;
  } else if (has_display_override && override_w > 0 && override_h > 0) {
    desired_w = override_w;
    desired_h = override_h;
  }

  // Decide whether to use RecordVirtual (arbitrary resolution + exact fractional scale alignment)
  // or RecordMonitor (capture an existing physical or matching baseline monitor).
  bool want_virtual = use_vdd;
  std::string chosen_connector;
  const MonitorInfo* chosen_mon = nullptr;

  if (!want_virtual) {
    for (const auto& m : st.monitors) {
      if (!display_id.empty() && m.connector == display_id) {
        chosen_mon = &m;
        break;
      }
    }
    if (!chosen_mon) {
      // Prefer active primary logical monitor.
      for (const auto& lm : st.logical_monitors) {
        if (lm.primary && !lm.connectors.empty()) {
          for (const auto& m : st.monitors) {
            if (m.connector == lm.connectors[0]) {
              chosen_mon = &m;
              break;
            }
          }
          break;
        }
      }
    }
    if (!chosen_mon) chosen_mon = &st.monitors[0];
    chosen_connector = chosen_mon->connector;

    if (is_virtual_monitor_info(*chosen_mon)) {
      // On a headless virtual-only host, whenever the requested resolution or exact fractional scale
      // isn't natively offered by the single boot virtual monitor mode, use RecordVirtual so any
      // resolution + 125%/150%/175%/200% scale works seamlessly!
      bool mode_matches = (desired_w == 0 || desired_h == 0);
      bool scale_exact = (target_scale_percent <= 0);
      if (!chosen_mon->modes.empty()) {
        const auto& m0 = chosen_mon->modes[0];
        if (desired_w > 0 && desired_h > 0) {
          mode_matches = (m0.width == desired_w && m0.height == desired_h);
        }
        if (target_scale_percent > 0) {
          double t = std::clamp(target_scale_percent, 100, 300) / 100.0;
          double best = pick_closest_scale(m0.supported_scales, t);
          scale_exact = std::fabs(best - t) < 0.015;
        }
      }
      if (!mode_matches || !scale_exact || stream_is_virtual_) {
        want_virtual = true;
        if (desired_w == 0 || desired_h == 0) {
          desired_w = req_w > 0 ? req_w : (chosen_mon->modes.empty() ? 1920 : chosen_mon->modes[0].width);
          desired_h = req_h > 0 ? req_h : (chosen_mon->modes.empty() ? 1080 : chosen_mon->modes[0].height);
        }
      }
    }
  }

  if (want_virtual) {
    const bool had_virtual_session = session_started_ && stream_is_virtual_;
    std::string prev_vconn;
    std::string prev_vmode;
    double prev_vscale = 1.0;
    {
      std::lock_guard<std::mutex> lk(disp_mu_);
      prev_vconn = desired_vconn_;
      prev_vmode = desired_vmode_;
      prev_vscale = desired_vscale_;
      enforce_vconfig_until_ms_ = 0;
      enforce_vconfig_retries_ = 0;
    }
    uint32_t base_w = desired_w > 0 ? desired_w : (req_w > 0 ? req_w : 1920);
    uint32_t base_h = desired_h > 0 ? desired_h : (req_h > 0 ? req_h : 1080);
    int scale_for_align = target_scale_percent > 0 ? target_scale_percent : 100;
    const uint32_t prev_phys_w = active_phys_w_.load();
    const uint32_t prev_phys_h = active_phys_h_.load();
    uint32_t aligned_w = 0, aligned_h = 0;
    align_virtual_dimensions_for_scale(base_w, base_h, scale_for_align, aligned_w, aligned_h);
    const bool virtual_size_changed = had_virtual_session &&
                                      (prev_phys_w != aligned_w || prev_phys_h != aligned_h);

    if (!ensure_sessions_started(true, "", aligned_w, aligned_h, fps)) {
      return false;
    }

    // Wait briefly for Mutter DisplayConfig to expose the remote virtual monitor at aligned_w x aligned_h.
    std::string vconn;
    std::string vmode_id;
    std::vector<double> vscales;
    for (int attempt = 0; attempt < 25; ++attempt) {
      DisplayState cur;
      if (query_display_state(cur)) {
        for (const auto& m : cur.monitors) {
          if (is_remote_virtual_monitor_info(m) && !m.modes.empty() &&
              m.modes[0].width == aligned_w && m.modes[0].height == aligned_h) {
            vconn = m.connector;
            vmode_id = m.modes[0].id;
            vscales = m.modes[0].supported_scales;
            break;
          }
        }
      }
      if (!vconn.empty()) break;
      std::this_thread::sleep_for(std::chrono::milliseconds(40));
    }

    if (vconn.empty() || vmode_id.empty()) {
      std::fprintf(stderr, "[wayland] virtual monitor %ux%u did not appear in DisplayConfig; aborting configure_stream\n",
                   aligned_w, aligned_h);
      std::fflush(stderr);
      return false;
    }

    double applied_scale = 1.0;
    {
      double target_sc = target_scale_percent > 0 ? (std::clamp(target_scale_percent, 100, 300) / 100.0) : 1.0;
      double chosen_sc = pick_closest_scale(vscales, target_sc);
      if (std::fabs(chosen_sc - target_sc) > 0.015 && ensure_fractional_scaling_enabled(target_sc)) {
        for (int attempt = 0; attempt < 24; ++attempt) {
          std::this_thread::sleep_for(std::chrono::milliseconds(50));
          DisplayState refreshed;
          if (!query_display_state(refreshed)) continue;
          bool found_exact = false;
          for (const auto& rm : refreshed.monitors) {
            if (rm.connector == vconn && !rm.modes.empty()) {
              vmode_id = rm.modes[0].id;
              vscales = rm.modes[0].supported_scales;
              chosen_sc = pick_closest_scale(vscales, target_sc);
              if (std::fabs(chosen_sc - target_sc) <= 0.015) {
                found_exact = true;
              }
              break;
            }
          }
          if (found_exact) break;
        }
      }

      const bool same_virtual_target =
          had_virtual_session &&
          !prev_vconn.empty() && prev_vconn == vconn &&
          !prev_vmode.empty() && prev_vmode == vmode_id &&
          std::fabs(prev_vscale - chosen_sc) <= 0.015;

      bool reused_layout_cleanly = false;
      bool privacy_conf_matches = false;
      if (privacy_screen_enabled_ && privacy_applied_initialized_) {
        const std::string conf_path = ldq::linux_privacy::default_privacy_conf_path();
        const std::string json_path = ldq::linux_privacy::sibling_settings_json_path(conf_path);
        const auto pcfg = ldq::linux_privacy::load_privacy_active_config(conf_path);
        privacy_conf_matches =
            (pcfg.screensaver_mode == privacy_applied_screensaver_) &&
            (ldq::linux_privacy::stat_privacy_file(conf_path) == privacy_conf_stamp_) &&
            (ldq::linux_privacy::stat_privacy_file(json_path) == privacy_json_stamp_);
      }

      if (same_virtual_target) {
        DisplayState check;
        double actual_sc = chosen_sc;
        uint32_t actual_w = 0, actual_h = 0;
        bool sole = false;
        const bool in_layout = query_display_state(check) &&
                               extract_monitor_layout_state(check, vconn, actual_sc, actual_w, actual_h, sole) &&
                               std::fabs(actual_sc - chosen_sc) <= 0.015;
        if (in_layout && privacy_screen_enabled_ && privacy_applied_initialized_ && privacy_conf_matches) {
          const auto phys_conns = collect_saved_physical_connectors();
          if (phys_conns.empty()) {
            reused_layout_cleanly = true;
          } else if (!privacy_applied_screensaver_ && sole) {
            if (privacy_fallback_black_) {
              reused_layout_cleanly = true;
            } else {
              bool found_drm = false;
              reused_layout_cleanly = ldq::linux_privacy::check_drm_physical_outputs_off(phys_conns, found_drm);
            }
          } else if (privacy_applied_screensaver_ &&
                     ((privacy_frozen_screensaver_ && sole) ||
                      (!privacy_frozen_screensaver_ &&
                       (privacy_using_gnome_overlay_ ||
                        (privacy_curtain_.is_visible() && privacy_curtain_.is_running()))))) {
            reused_layout_cleanly = true;
          }
        } else if (in_layout && !privacy_screen_enabled_ && !privacy_applied_initialized_ && sole) {
          reused_layout_cleanly = true;
        }
        if (reused_layout_cleanly) {
          applied_scale = actual_sc;
          std::printf("[wayland] reused active virtual monitor & privacy state without flicker: %s %ux%u scale=%.4f privacy=%d\n",
                      vconn.c_str(), aligned_w, aligned_h, applied_scale, privacy_screen_enabled_ ? 1 : 0);
          std::fflush(stdout);
        }
      }

      // Fast path when only Meta-0's scale changed (WITHOUT changing Meta-0's pixel size) while
      // physical monitors are already frozen on the screensaver frame. When Meta-0's pixel size
      // changes (e.g. 2800x1750 <-> 2802x1752), Mutter 46 briefly drops/re-attaches physical outputs,
      // so skip this fast path and run the full confirmed-curtain privacy re-apply right away.
      bool verified = reused_layout_cleanly;
      if (!reused_layout_cleanly && had_virtual_session && !virtual_size_changed &&
          privacy_screen_enabled_ && privacy_applied_initialized_ && privacy_conf_matches &&
          privacy_applied_screensaver_ && privacy_frozen_screensaver_) {
        const auto phys_conns = collect_saved_physical_connectors();
        bool found_drm = false;
        const bool all_off = !phys_conns.empty() &&
                             ldq::linux_privacy::check_drm_physical_outputs_off(phys_conns, found_drm);
        if (!phys_conns.empty() && !all_off) {
          const auto quiet_end = std::chrono::steady_clock::now() + std::chrono::milliseconds(450);
          uint64_t lg = monitors_changed_gen_.load();
          auto lg_at = std::chrono::steady_clock::now();
          while (std::chrono::steady_clock::now() < quiet_end) {
            std::this_thread::sleep_for(std::chrono::milliseconds(25));
            uint64_t cg = monitors_changed_gen_.load();
            if (cg != lg) {
              lg = cg;
              lg_at = std::chrono::steady_clock::now();
            } else if (std::chrono::steady_clock::now() - lg_at >= std::chrono::milliseconds(140)) {
              break;
            }
          }
          bool ok_sole = false;
          for (int round = 0; round < 3; ++round) {
            (void)apply_single_monitor_config(vconn, vmode_id, chosen_sc);
            std::this_thread::sleep_for(std::chrono::milliseconds(160));
            DisplayState check;
            double actual_sc = applied_scale;
            uint32_t actual_w = 0, actual_h = 0;
            bool sole = false;
            if (query_display_state(check) &&
                extract_monitor_layout_state(check, vconn, actual_sc, actual_w, actual_h, sole)) {
              applied_scale = actual_sc;
              if (sole && std::fabs(actual_sc - chosen_sc) <= 0.015) {
                ok_sole = true;
                break;
              }
            }
          }
          if (ok_sole) {
            // Confirm Mutter didn't immediately resurrect DP-1/eDP-1 after the mode switch.
            std::this_thread::sleep_for(std::chrono::milliseconds(250));
            DisplayState confirm;
            double confirm_sc = applied_scale;
            uint32_t cw = 0, ch = 0;
            bool confirm_sole = false;
            ok_sole = query_display_state(confirm) &&
                      extract_monitor_layout_state(confirm, vconn, confirm_sc, cw, ch, confirm_sole) &&
                      confirm_sole && std::fabs(confirm_sc - chosen_sc) <= 0.015;
          }
          if (ok_sole && !ldq::linux_privacy::check_drm_physical_outputs_off(phys_conns, found_drm)) {
            {
              std::lock_guard<std::mutex> lk(disp_mu_);
              desired_vconn_ = vconn;
              desired_vmode_ = vmode_id;
              desired_vscale_ = chosen_sc;
              desired_vsole_ = true;
              enforce_vconfig_until_ms_ = 0;
              enforce_vconfig_retries_ = 0;
            }
            last_privacy_mon_gen_ = monitors_changed_gen_.load();
            reused_layout_cleanly = true;
            verified = true;
            std::printf("[wayland] updated virtual monitor scale/size without disturbing frozen screensaver: %s %ux%u scale=%.4f (target=%.4f)\n",
                        vconn.c_str(), aligned_w, aligned_h, applied_scale, chosen_sc);
            std::fflush(stdout);
          }
        }
      }
      if (!reused_layout_cleanly) {
        // Let Mutter finish its initial async virtual-monitor reconfiguration burst before applying scale.
        const auto quiet_deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(240);
        uint64_t last_gen = monitors_changed_gen_.load();
        auto last_gen_at = std::chrono::steady_clock::now();
        while (std::chrono::steady_clock::now() < quiet_deadline) {
          std::this_thread::sleep_for(std::chrono::milliseconds(20));
          uint64_t cur_gen = monitors_changed_gen_.load();
          if (cur_gen != last_gen) {
            last_gen = cur_gen;
            last_gen_at = std::chrono::steady_clock::now();
          } else if (std::chrono::steady_clock::now() - last_gen_at >= std::chrono::milliseconds(80)) {
            break;
          }
        }

        if (privacy_screen_enabled_) {
          {
            std::lock_guard<std::mutex> lk(disp_mu_);
            desired_vconn_ = vconn;
            desired_vmode_ = vmode_id;
            desired_vscale_ = chosen_sc;
            desired_vsole_ = false;
            enforce_vconfig_until_ms_ = 0;
            enforce_vconfig_retries_ = 0;
          }
          apply_privacy_state_for_virtual(vconn, vmode_id, aligned_w, aligned_h, chosen_sc);
          DisplayState check;
          double actual_sc = applied_scale;
          uint32_t actual_w = 0, actual_h = 0;
          bool sole = false;
          if (query_display_state(check) &&
              extract_monitor_layout_state(check, vconn, actual_sc, actual_w, actual_h, sole)) {
            applied_scale = actual_sc;
            verified = (std::fabs(actual_sc - chosen_sc) <= 0.015);
          }
        } else {
          privacy_curtain_.hide();
          // Apply single-monitor fractional scale and verify Mutter didn't overwrite it back to 1.0x + Meta-0.
          for (int round = 0; round < 3; ++round) {
            (void)apply_single_monitor_config(vconn, vmode_id, chosen_sc);
            std::this_thread::sleep_for(std::chrono::milliseconds(120));
            DisplayState check;
            double actual_sc = 1.0;
            uint32_t actual_w = 0, actual_h = 0;
            bool sole = false;
            if (query_display_state(check) &&
                extract_monitor_layout_state(check, vconn, actual_sc, actual_w, actual_h, sole)) {
              applied_scale = actual_sc;
              if (sole && std::fabs(actual_sc - chosen_sc) <= 0.015) {
                verified = true;
                break;
              }
            }
          }
          {
            std::lock_guard<std::mutex> lk(disp_mu_);
            desired_vconn_ = vconn;
            desired_vmode_ = vmode_id;
            desired_vscale_ = chosen_sc;
            desired_vsole_ = true;
            enforce_vconfig_until_ms_ = steady_now_ms() + 5000;
            enforce_vconfig_retries_ = 0;
          }
        }

        std::printf("[wayland] virtual monitor active: %s %ux%u scale=%.4f (target=%.4f verified=%d privacy=%d requested=%ux%u @ %d%%)\n",
                    vconn.c_str(), aligned_w, aligned_h, applied_scale, chosen_sc, verified ? 1 : 0,
                    privacy_screen_enabled_ ? 1 : 0, base_w, base_h, scale_for_align);
        std::fflush(stdout);
      }
    }

    active_scale_.store(applied_scale);
    active_phys_w_.store(aligned_w);
    active_phys_h_.store(aligned_h);
    {
      std::lock_guard<std::mutex> lk(disp_mu_);
      active_disp_ = DisplayDescriptor{};
      active_disp_.id = vconn.empty() ? "Meta-virtual" : vconn;
      active_disp_.name = "Wayland 虚拟显示器 (" + active_disp_.id + ")";
      active_disp_.is_primary = true;
      active_disp_.width = aligned_w;
      active_disp_.height = aligned_h;
      active_disp_.native_width = aligned_w;
      active_disp_.native_height = aligned_h;
      active_disp_.refresh_hz = static_cast<int>(std::clamp<uint32_t>(fps, 15, 120));
      active_disp_.scale_percent = std::clamp<int>(static_cast<int>(std::llround(applied_scale * 100.0)), 100, 300);
      active_disp_.native_scale_percent = 100;
      active_disp_.modes = default_virtual_mode_presets();
    }

    out_target_w = aligned_w;
    out_target_h = aligned_h;
    out_virtual_active = use_vdd || headless_virtual_host_;
  } else {
    // Physical monitor (or exact-match baseline virtual monitor): apply mode + fractional scale first,
    // then bind RecordMonitor.
    privacy_curtain_.hide();
    if (stream_is_virtual_) {
      stop_sessions();
      restore_saved_display_config();
      (void)query_display_state(st);
    }
    const MonitorInfo* m = nullptr;
    for (const auto& cand : st.monitors) {
      if (cand.connector == chosen_connector) {
        m = &cand;
        break;
      }
    }
    if (!m && !st.monitors.empty()) m = &st.monitors[0];
    if (!m || m->modes.empty()) return false;

    const ModeInfo* target_mode = &m->modes[0];
    for (const auto& md : m->modes) {
      if (md.is_current) target_mode = &md;
    }
    if (desired_w > 0 && desired_h > 0) {
      for (const auto& md : m->modes) {
        if (md.width == desired_w && md.height == desired_h) {
          target_mode = &md;
          break;
        }
      }
    }

    double cur_scale = 1.0;
    uint32_t cur_transform = 0;
    for (const auto& lm : st.logical_monitors) {
      if (std::find(lm.connectors.begin(), lm.connectors.end(), m->connector) != lm.connectors.end()) {
        cur_scale = lm.scale;
        cur_transform = lm.transform;
        break;
      }
    }
    double desired_sc = target_scale_percent > 0
                            ? pick_closest_scale(target_mode->supported_scales,
                                                 std::clamp(target_scale_percent, 100, 300) / 100.0)
                            : pick_closest_scale(target_mode->supported_scales, cur_scale);
    if (target_scale_percent > 0) {
      const double target_sc = std::clamp(target_scale_percent, 100, 300) / 100.0;
      if (std::fabs(desired_sc - target_sc) > 0.015 && ensure_fractional_scaling_enabled(target_sc)) {
        for (int attempt = 0; attempt < 24; ++attempt) {
          std::this_thread::sleep_for(std::chrono::milliseconds(50));
          DisplayState refreshed;
          if (!query_display_state(refreshed)) continue;
          bool found_exact = false;
          for (const auto& rm : refreshed.monitors) {
            if (rm.connector != m->connector) continue;
            for (const auto& rmd : rm.modes) {
              if (rmd.id == target_mode->id) {
                const double cand = pick_closest_scale(rmd.supported_scales, target_sc);
                desired_sc = cand;
                if (std::fabs(cand - target_sc) <= 0.015) {
                  found_exact = true;
                }
                break;
              }
            }
            break;
          }
          if (found_exact) break;
        }
      }
    }

    if (!target_mode->is_current || std::fabs(desired_sc - cur_scale) > 0.005) {
      if (apply_single_monitor_config(m->connector, target_mode->id, desired_sc, cur_transform)) {
        cur_scale = desired_sc;
      }
    }

    if (!ensure_sessions_started(false, m->connector, target_mode->width, target_mode->height, fps)) {
      return false;
    }

    (void)select_display(m->connector);
    {
      DisplayState verify;
      double real_sc = cur_scale;
      uint32_t rw = 0, rh = 0;
      bool sole = false;
      if (query_display_state(verify) &&
          extract_monitor_layout_state(verify, m->connector, real_sc, rw, rh, sole)) {
        cur_scale = real_sc;
      }
    }
    active_scale_.store(cur_scale);
    {
      std::lock_guard<std::mutex> lk(disp_mu_);
      active_disp_.scale_percent = std::clamp<int>(static_cast<int>(std::llround(cur_scale * 100.0)), 100, 300);
      if (negotiated_w_ > 0 && negotiated_h_ > 0) {
        active_disp_.width = negotiated_w_;
        active_disp_.height = negotiated_h_;
      }
      active_phys_w_.store(active_disp_.width);
      active_phys_h_.store(active_disp_.height);
    }

    out_target_w = (req_w > 0 && req_h > 0) ? req_w : active_disp_.width;
    out_target_h = (req_w > 0 && req_h > 0) ? req_h : active_disp_.height;
    out_virtual_active = headless_virtual_host_;
  }

  // Wait briefly for the first PipeWire frame so VideoEncoder starts with real screen pixels.
  const auto wait_end = std::chrono::steady_clock::now() + std::chrono::milliseconds(1200);
  while (std::chrono::steady_clock::now() < wait_end) {
    {
      std::lock_guard<std::mutex> flk(frame_mu_);
      if (!latest_frame_.empty() && frame_w_ == active_disp_.width && frame_h_ == active_disp_.height) {
        break;
      }
    }
    std::this_thread::sleep_for(std::chrono::milliseconds(15));
  }

  reset_cursor_tracking();
  return true;
}

CursorMetrics WaylandMutterBackend::query_cursor_metrics() const {
  CursorMetrics cm{};
  const double sc = active_scale_.load();
  int pct = std::clamp<int>(static_cast<int>(std::llround(sc * 100.0)), 100, 300);
  cm.scale_percent = static_cast<uint16_t>(pct);
  cm.ref_height_px = static_cast<uint16_t>(std::clamp<int>(static_cast<int>(std::llround(24.0 * sc)), 16, 128));
  return cm;
}

bool WaylandMutterBackend::capture_frame(CapturedFrame& out) {
  out = CapturedFrame{};
  std::lock_guard<std::mutex> lk(frame_mu_);
  bool dirty = frame_dirty_;
  if (dirty && !latest_frame_.empty() && frame_w_ > 0 && frame_h_ > 0) {
    latest_frame_.swap(out_frame_);
    out_frame_w_ = frame_w_;
    out_frame_h_ = frame_h_;
    out_frame_stride_ = frame_stride_;
    frame_dirty_ = false;
  } else if (out_frame_.empty() || out_frame_w_ == 0 || out_frame_h_ == 0) {
    if (latest_frame_.empty() || frame_w_ == 0 || frame_h_ == 0) {
      return false;
    }
    latest_frame_.swap(out_frame_);
    out_frame_w_ = frame_w_;
    out_frame_h_ = frame_h_;
    out_frame_stride_ = frame_stride_;
    frame_dirty_ = false;
    dirty = true;
  }
  out.data = out_frame_.data();
  out.stride = out_frame_stride_;
  out.width = out_frame_w_;
  out.height = out_frame_h_;
  out.dirty = dirty;
  return true;
}

bool WaylandMutterBackend::poll_cursor(uint32_t stream_w, uint32_t stream_h, CursorUpdate& out) {
  out = CursorUpdate{};
  const uint32_t phys_w = active_phys_w_.load();
  const uint32_t phys_h = active_phys_h_.load();
  if (phys_w == 0 || phys_h == 0 || stream_w == 0 || stream_h == 0) {
    return false;
  }
  std::lock_guard<std::mutex> lk(cur_mu_);
  if (!cur_has_data_) return false;

  if (cur_visible_ && cur_empty_since_ms_ != 0 && steady_now_ms() - cur_empty_since_ms_ >= 120) {
    cur_visible_ = false;
    cur_shape_dirty_ = true;
    cur_empty_since_ms_ = 0;
  }

  int sx = std::clamp(static_cast<int>(std::llround(
                          static_cast<double>(cur_x_) * static_cast<double>(stream_w) /
                          static_cast<double>(phys_w))),
                      0, static_cast<int>(stream_w - 1));
  int sy = std::clamp(static_cast<int>(std::llround(
                          static_cast<double>(cur_y_) * static_cast<double>(stream_h) /
                          static_cast<double>(phys_h))),
                      0, static_cast<int>(stream_h - 1));

  bool pos_changed = cur_pos_dirty_ || sx != last_sent_cur_x_ || sy != last_sent_cur_y_;
  bool vis_changed = cur_visible_ != last_sent_cur_visible_;
  bool shape_changed = cur_shape_dirty_ || (cur_visible_ && cur_hash_ != 0 && cur_hash_ != last_sent_cur_hash_);
  if (!pos_changed && !vis_changed && !shape_changed) {
    return false;
  }

  cur_pos_dirty_ = false;
  cur_shape_dirty_ = false;
  last_sent_cur_x_ = sx;
  last_sent_cur_y_ = sy;
  last_sent_cur_visible_ = cur_visible_;

  out.visible = cur_visible_;
  out.position_changed = pos_changed;
  out.x = static_cast<uint16_t>(sx);
  out.y = static_cast<uint16_t>(sy);
  out.shape_w = cur_w_;
  out.shape_h = cur_h_;
  out.hot_x = cur_hot_x_;
  out.hot_y = cur_hot_y_;
  out.shape_hash = cur_hash_;
  if (shape_changed && cur_visible_ && !cur_rgba_.empty()) {
    out.shape_changed = true;
    out.rgba = cur_rgba_;
    last_sent_cur_hash_ = cur_hash_;
  }
  return true;
}

void WaylandMutterBackend::reset_cursor_tracking() {
  std::lock_guard<std::mutex> lk(cur_mu_);
  last_sent_cur_x_ = -1;
  last_sent_cur_y_ = -1;
  last_sent_cur_hash_ = 0;
  last_sent_cur_visible_ = false;
  cur_empty_since_ms_ = 0;
  cur_pos_dirty_ = true;
  cur_shape_dirty_ = true;
}

bool WaylandMutterBackend::map_stream_to_pointer(
    uint16_t sx, uint16_t sy, uint32_t sw, uint32_t sh, double& px, double& py) const {
  const uint32_t phys_w = active_phys_w_.load();
  const uint32_t phys_h = active_phys_h_.load();
  if (phys_w == 0 || phys_h == 0 || sw == 0 || sh == 0) return false;
  // Verified on Mutter 46.2:
  // - RecordVirtual expects LOGICAL stream coordinates [0 .. phys_w/scale, 0 .. phys_h/scale)
  // - RecordMonitor expects PHYSICAL monitor coordinates [0 .. phys_w, 0 .. phys_h)
  const double raw_scale = active_scale_.load();
  const double div = stream_is_virtual_atomic_.load() ? (raw_scale > 0.1 ? raw_scale : 1.0) : 1.0;
  const double target_w = static_cast<double>(phys_w) / div;
  const double target_h = static_cast<double>(phys_h) / div;
  px = std::clamp(static_cast<double>(sx) * target_w / static_cast<double>(sw), 0.0, std::max(0.0, target_w - 0.001));
  py = std::clamp(static_cast<double>(sy) * target_h / static_cast<double>(sh), 0.0, std::max(0.0, target_h - 0.001));
  return true;
}

bool WaylandMutterBackend::is_numlock_on() const {
  if (numlock_known_.load()) {
    return numlock_state_.load();
  }
  if (!bus_ || rd_session_path_.empty()) return false;
  GVariant* r = g_dbus_connection_call_sync(
      bus_, kRemoteDesktopBus, rd_session_path_.c_str(),
      "org.freedesktop.DBus.Properties", "Get",
      g_variant_new("(ss)", kRemoteDesktopSessionIface, "NumLockState"),
      G_VARIANT_TYPE("(v)"), G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, nullptr);
  if (!r) return false;
  bool val = false;
  GVariant* inner = nullptr;
  g_variant_get(r, "(v)", &inner);
  if (inner && g_variant_is_of_type(inner, G_VARIANT_TYPE_BOOLEAN)) {
    val = g_variant_get_boolean(inner) != FALSE;
  }
  if (inner) g_variant_unref(inner);
  g_variant_unref(r);
  return val;
}

void WaylandMutterBackend::inject_key_scancode(
    uint16_t scancode,
    bool is_down,
    bool extended,
    bool has_numlock,
    bool desired_numlock_on) {
  if (!bus_ || !session_started_ || rd_session_path_.empty()) return;
  uint16_t evdev = ldq::keymap::win_scancode_to_evdev(scancode, extended);
  if (evdev == 0) return;

  std::lock_guard<std::mutex> lk(inp_mu_);
  if (is_down && has_numlock && is_numpad_data_scancode(scancode, extended)) {
    if (is_numlock_on() != desired_numlock_on) {
      GVariant* r1 = g_dbus_connection_call_sync(
          bus_, kRemoteDesktopBus, rd_session_path_.c_str(), kRemoteDesktopSessionIface,
          "NotifyKeyboardKeycode", g_variant_new("(ub)", static_cast<guint32>(KEY_NUMLOCK), TRUE),
          nullptr, G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, nullptr);
      if (r1) g_variant_unref(r1);
      GVariant* r2 = g_dbus_connection_call_sync(
          bus_, kRemoteDesktopBus, rd_session_path_.c_str(), kRemoteDesktopSessionIface,
          "NotifyKeyboardKeycode", g_variant_new("(ub)", static_cast<guint32>(KEY_NUMLOCK), FALSE),
          nullptr, G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, nullptr);
      if (r2) g_variant_unref(r2);
      numlock_state_.store(desired_numlock_on);
      numlock_known_.store(true);
    }
  }

  GVariant* r = g_dbus_connection_call_sync(
      bus_, kRemoteDesktopBus, rd_session_path_.c_str(), kRemoteDesktopSessionIface,
      "NotifyKeyboardKeycode", g_variant_new("(ub)", static_cast<guint32>(evdev), is_down ? TRUE : FALSE),
      nullptr, G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, nullptr);
  if (r) g_variant_unref(r);

  if (is_down) {
    held_keys_.insert(evdev);
  } else {
    held_keys_.erase(evdev);
  }
}

void WaylandMutterBackend::inject_mouse_move(
    uint16_t stream_x, uint16_t stream_y, uint32_t stream_w, uint32_t stream_h) {
  if (!bus_ || !session_started_ || rd_session_path_.empty() || sc_stream_path_.empty()) return;
  double px = 0.0, py = 0.0;
  if (!map_stream_to_pointer(stream_x, stream_y, stream_w, stream_h, px, py)) return;

  std::lock_guard<std::mutex> lk(inp_mu_);
  GVariant* r = g_dbus_connection_call_sync(
      bus_, kRemoteDesktopBus, rd_session_path_.c_str(), kRemoteDesktopSessionIface,
      "NotifyPointerMotionAbsolute",
      g_variant_new("(sdd)", sc_stream_path_.c_str(), px, py),
      nullptr, G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, nullptr);
  if (r) g_variant_unref(r);
}

void WaylandMutterBackend::inject_mouse_button(
    uint8_t button, bool is_down, uint16_t stream_x, uint16_t stream_y, uint32_t stream_w, uint32_t stream_h) {
  if (!bus_ || !session_started_ || rd_session_path_.empty()) return;
  int32_t evbtn = wire_button_to_evdev(button);
  if (evbtn == 0) return;

  std::lock_guard<std::mutex> lk(inp_mu_);
  double px = 0.0, py = 0.0;
  if (!sc_stream_path_.empty() && map_stream_to_pointer(stream_x, stream_y, stream_w, stream_h, px, py)) {
    GVariant* rm = g_dbus_connection_call_sync(
        bus_, kRemoteDesktopBus, rd_session_path_.c_str(), kRemoteDesktopSessionIface,
        "NotifyPointerMotionAbsolute",
        g_variant_new("(sdd)", sc_stream_path_.c_str(), px, py),
        nullptr, G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, nullptr);
    if (rm) g_variant_unref(rm);
  }
  GVariant* rb = g_dbus_connection_call_sync(
      bus_, kRemoteDesktopBus, rd_session_path_.c_str(), kRemoteDesktopSessionIface,
      "NotifyPointerButton",
      g_variant_new("(ib)", static_cast<gint32>(evbtn), is_down ? TRUE : FALSE),
      nullptr, G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, nullptr);
  if (rb) g_variant_unref(rb);

  if (is_down) {
    held_buttons_.insert(evbtn);
  } else {
    held_buttons_.erase(evbtn);
  }
}

void WaylandMutterBackend::inject_mouse_scroll(int16_t dx, int16_t dy) {
  if (!bus_ || !session_started_ || rd_session_path_.empty()) return;
  std::lock_guard<std::mutex> lk(inp_mu_);
  scroll_accum_y_ += dy;
  scroll_accum_x_ += dx;
  constexpr int kStep = 120;

  auto emit_discrete = [&](uint32_t axis, int32_t steps) {
    GVariant* r = g_dbus_connection_call_sync(
        bus_, kRemoteDesktopBus, rd_session_path_.c_str(), kRemoteDesktopSessionIface,
        "NotifyPointerAxisDiscrete",
        g_variant_new("(ui)", static_cast<guint32>(axis), static_cast<gint32>(steps)),
        nullptr, G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, nullptr);
    if (r) g_variant_unref(r);
  };

  int steps_y = 0;
  while (scroll_accum_y_ >= kStep && steps_y > -16) {
    --steps_y;  // dy > 0 = scroll UP = negative Wayland vertical axis
    scroll_accum_y_ -= kStep;
  }
  while (scroll_accum_y_ <= -kStep && steps_y < 16) {
    ++steps_y;  // dy < 0 = scroll DOWN = positive Wayland vertical axis
    scroll_accum_y_ += kStep;
  }
  if (steps_y != 0) emit_discrete(0, steps_y);

  int steps_x = 0;
  while (scroll_accum_x_ <= -kStep && steps_x > -16) {
    --steps_x;
    scroll_accum_x_ += kStep;
  }
  while (scroll_accum_x_ >= kStep && steps_x < 16) {
    ++steps_x;
    scroll_accum_x_ -= kStep;
  }
  if (steps_x != 0) emit_discrete(1, steps_x);
}

void WaylandMutterBackend::inject_ascii_text(const std::string& utf8) {
  if (!bus_ || !session_started_ || rd_session_path_.empty() || utf8.empty()) return;
  std::lock_guard<std::mutex> lk(inp_mu_);
  for (unsigned char ch : utf8) {
    uint32_t sym = 0;
    if (ch == '\n' || ch == '\r') {
      sym = 0xFF0DU;  // XK_Return
    } else if (ch == '\t') {
      sym = 0xFF09U;  // XK_Tab
    } else if (ch >= 0x20 && ch <= 0x7E) {
      sym = ch;
    } else {
      continue;
    }
    GVariant* r1 = g_dbus_connection_call_sync(
        bus_, kRemoteDesktopBus, rd_session_path_.c_str(), kRemoteDesktopSessionIface,
        "NotifyKeyboardKeysym", g_variant_new("(ub)", static_cast<guint32>(sym), TRUE),
        nullptr, G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, nullptr);
    if (r1) g_variant_unref(r1);
    GVariant* r2 = g_dbus_connection_call_sync(
        bus_, kRemoteDesktopBus, rd_session_path_.c_str(), kRemoteDesktopSessionIface,
        "NotifyKeyboardKeysym", g_variant_new("(ub)", static_cast<guint32>(sym), FALSE),
        nullptr, G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, nullptr);
    if (r2) g_variant_unref(r2);
  }
}

bool WaylandMutterBackend::inject_unicode_text(const std::string& utf8) {
  if (!bus_ || !session_started_ || rd_session_path_.empty() || utf8.empty()) return false;
  std::lock_guard<std::mutex> lk(inp_mu_);
  size_t pos = 0;
  uint32_t cp = 0;
  while (decode_next_utf8(utf8, pos, cp)) {
    if (cp == 0) continue;
    uint32_t sym = 0;
    if (cp == '\n' || cp == '\r') {
      sym = 0xFF0DU;
    } else if (cp == '\t') {
      sym = 0xFF09U;
    } else if (cp >= 0x20 && cp <= 0x7E) {
      sym = cp;
    } else if (cp >= 0xA0 && cp <= 0x10FFFF) {
      sym = 0x01000000U | cp;
    } else {
      continue;
    }
    GVariant* r1 = g_dbus_connection_call_sync(
        bus_, kRemoteDesktopBus, rd_session_path_.c_str(), kRemoteDesktopSessionIface,
        "NotifyKeyboardKeysym", g_variant_new("(ub)", static_cast<guint32>(sym), TRUE),
        nullptr, G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, nullptr);
    if (r1) g_variant_unref(r1);
    GVariant* r2 = g_dbus_connection_call_sync(
        bus_, kRemoteDesktopBus, rd_session_path_.c_str(), kRemoteDesktopSessionIface,
        "NotifyKeyboardKeysym", g_variant_new("(ub)", static_cast<guint32>(sym), FALSE),
        nullptr, G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, nullptr);
    if (r2) g_variant_unref(r2);
  }
  return true;
}

void WaylandMutterBackend::inject_paste_shortcut() {
  if (!bus_ || !session_started_ || rd_session_path_.empty()) return;
  std::lock_guard<std::mutex> lk(inp_mu_);
  auto key = [&](uint32_t kc, bool down) {
    GVariant* r = g_dbus_connection_call_sync(
        bus_, kRemoteDesktopBus, rd_session_path_.c_str(), kRemoteDesktopSessionIface,
        "NotifyKeyboardKeycode", g_variant_new("(ub)", static_cast<guint32>(kc), down ? TRUE : FALSE),
        nullptr, G_DBUS_CALL_FLAGS_NONE, 1000, nullptr, nullptr);
    if (r) g_variant_unref(r);
  };
  key(KEY_LEFTCTRL, true);
  key(KEY_V, true);
  key(KEY_V, false);
  key(KEY_LEFTCTRL, false);
}

void WaylandMutterBackend::inject_special_action(uint8_t action) {
  if (!bus_ || !session_started_ || rd_session_path_.empty()) return;
  std::lock_guard<std::mutex> lk(inp_mu_);
  auto key = [&](uint32_t kc, bool down) {
    GVariant* r = g_dbus_connection_call_sync(
        bus_, kRemoteDesktopBus, rd_session_path_.c_str(), kRemoteDesktopSessionIface,
        "NotifyKeyboardKeycode", g_variant_new("(ub)", static_cast<guint32>(kc), down ? TRUE : FALSE),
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

void WaylandMutterBackend::release_all_held_inputs() {
  std::lock_guard<std::mutex> lk(inp_mu_);
  if (bus_ && session_started_ && !rd_session_path_.empty()) {
    for (uint32_t kc : held_keys_) {
      GVariant* r = g_dbus_connection_call_sync(
          bus_, kRemoteDesktopBus, rd_session_path_.c_str(), kRemoteDesktopSessionIface,
          "NotifyKeyboardKeycode", g_variant_new("(ub)", static_cast<guint32>(kc), FALSE),
          nullptr, G_DBUS_CALL_FLAGS_NONE, 500, nullptr, nullptr);
      if (r) g_variant_unref(r);
    }
    for (int32_t btn : held_buttons_) {
      GVariant* r = g_dbus_connection_call_sync(
          bus_, kRemoteDesktopBus, rd_session_path_.c_str(), kRemoteDesktopSessionIface,
          "NotifyPointerButton", g_variant_new("(ib)", static_cast<gint32>(btn), FALSE),
          nullptr, G_DBUS_CALL_FLAGS_NONE, 500, nullptr, nullptr);
      if (r) g_variant_unref(r);
    }
  }
  held_keys_.clear();
  held_buttons_.clear();
}

bool WaylandMutterBackend::start_native_clipboard(ClipboardChangeCallback on_local_change) {
  std::lock_guard<std::mutex> lk(clip_mu_);
  clip_cb_ = std::move(on_local_change);
  return clipboard_enabled_;
}

void WaylandMutterBackend::stop_native_clipboard() {
  std::lock_guard<std::mutex> lk(clip_mu_);
  clip_cb_ = nullptr;
}

void WaylandMutterBackend::set_clipboard_internal(const std::string& utf8, bool suppress_echo) {
  if (!bus_ || !session_started_ || !clipboard_enabled_ || rd_session_path_.empty()) return;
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
  g_variant_builder_add(&opts, "{sv}", "mime-types", g_variant_new("(as)", &mimes));

  GError* err = nullptr;
  GVariant* r = g_dbus_connection_call_sync(
      bus_, kRemoteDesktopBus, rd_session_path_.c_str(), kRemoteDesktopSessionIface,
      "SetSelection", g_variant_new("(a{sv})", &opts),
      nullptr, G_DBUS_CALL_FLAGS_NONE, 1500, nullptr, &err);
  if (err) {
    std::fprintf(stderr, "[wayland] SetSelection failed: %s\n", err->message);
    g_error_free(err);
  }
  if (r) g_variant_unref(r);
}

void WaylandMutterBackend::apply_remote_clipboard(const std::string& utf8) {
  std::string clean = normalize_utf8(utf8);
  if (clean.empty()) return;
  set_clipboard_internal(clean, true);
}

void WaylandMutterBackend::paste_unicode_via_native_clipboard(const std::string& utf8) {
  std::string clean = normalize_utf8(utf8);
  if (clean.empty()) return;
  set_clipboard_internal(clean, true);
  std::this_thread::sleep_for(std::chrono::milliseconds(15));
  inject_paste_shortcut();
}

}  // namespace ldq::linux_streamer
