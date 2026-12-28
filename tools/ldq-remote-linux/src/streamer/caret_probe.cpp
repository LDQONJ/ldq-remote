#include "caret_probe.hpp"

#include <algorithm>
#include <cctype>
#include <chrono>
#include <cmath>
#include <cstdio>
#include <cstring>
#include <deque>
#include <string>
#include <unordered_set>
#include <utility>
#include <vector>

#ifdef LDQ_HAVE_GIO
#include <gio/gio.h>
#endif

namespace ldq::linux_streamer {

namespace {

int64_t steady_now_ms() {
  return std::chrono::duration_cast<std::chrono::milliseconds>(
             std::chrono::steady_clock::now().time_since_epoch())
      .count();
}

// AT-SPI2 numeric constants (verified against atspi-constants.h).
constexpr uint32_t kAtspiCoordTypeScreen = 0;
constexpr uint32_t kAtspiStateActive = 1;
constexpr uint32_t kAtspiStateEditable = 7;
constexpr uint32_t kAtspiStateFocused = 12;
constexpr uint32_t kAtspiStateShowing = 25;
constexpr uint32_t kAtspiStateVisible = 30;

constexpr uint32_t kAtspiRoleComboBox = 11;
constexpr uint32_t kAtspiRoleFrame = 23;
constexpr uint32_t kAtspiRolePasswordText = 40;
constexpr uint32_t kAtspiRoleSpinButton = 52;
constexpr uint32_t kAtspiRoleTerminal = 60;
constexpr uint32_t kAtspiRoleText = 61;
constexpr uint32_t kAtspiRoleWindow = 69;
constexpr uint32_t kAtspiRoleParagraph = 73;
constexpr uint32_t kAtspiRoleAutocomplete = 76;
constexpr uint32_t kAtspiRoleEntry = 79;
constexpr uint32_t kAtspiRoleDocumentFrame = 82;
constexpr uint32_t kAtspiRoleDocumentText = 94;
constexpr uint32_t kAtspiRoleDocumentWeb = 95;

bool is_input_atspi_role(uint32_t role) {
  switch (role) {
    case kAtspiRolePasswordText:
    case kAtspiRoleEntry:
    case kAtspiRoleText:
    case kAtspiRoleComboBox:
    case kAtspiRoleSpinButton:
    case kAtspiRoleTerminal:
    case kAtspiRoleDocumentText:
    case kAtspiRoleDocumentWeb:
    case kAtspiRoleDocumentFrame:
    case kAtspiRoleParagraph:
    case kAtspiRoleAutocomplete:
      return true;
    default:
      return false;
  }
}

bool is_container_window_role(uint32_t role) {
  return role == kAtspiRoleFrame || role == kAtspiRoleWindow;
}

std::string to_lower_ascii(const std::string& in) {
  std::string out = in;
  for (char& ch : out) {
    ch = static_cast<char>(std::tolower(static_cast<unsigned char>(ch)));
  }
  return out;
}

}  // namespace

bool map_screen_rect_to_caret_sample(
    const CaretRect& screen_rc,
    const DesktopRect& desktop_rect,
    uint32_t stream_w,
    uint32_t stream_h,
    const char* source,
    CaretFocusSample& out_sample) {
  if (desktop_rect.width <= 0 || desktop_rect.height <= 0 || stream_w == 0 || stream_h == 0) {
    return false;
  }
  const int rect_right = desktop_rect.left + desktop_rect.width;
  const int rect_bottom = desktop_rect.top + desktop_rect.height;
  if (screen_rc.right < desktop_rect.left || screen_rc.left > rect_right ||
      screen_rc.bottom <= desktop_rect.top || screen_rc.top >= rect_bottom) {
    return false;
  }
  const int h_px = screen_rc.bottom - screen_rc.top;
  if (h_px < 4 || h_px > 240) {
    return false;
  }

  const double cx = 0.5 * (static_cast<double>(screen_rc.left) + static_cast<double>(screen_rc.right));
  const double clamped_x = std::clamp(cx, static_cast<double>(desktop_rect.left), static_cast<double>(rect_right - 1));
  const double clamped_y = std::clamp(static_cast<double>(screen_rc.bottom),
                                      static_cast<double>(desktop_rect.top),
                                      static_cast<double>(rect_bottom));

  const double sx = ((clamped_x - desktop_rect.left) * static_cast<double>(stream_w)) /
                    static_cast<double>(desktop_rect.width);
  const double sy = ((clamped_y - desktop_rect.top) * static_cast<double>(stream_h)) /
                    static_cast<double>(desktop_rect.height);
  const double sh = (static_cast<double>(h_px) * static_cast<double>(stream_h)) /
                    static_cast<double>(desktop_rect.height);

  const int w_px = std::max<int>(0, screen_rc.right - screen_rc.left);
  out_sample.valid = true;
  out_sample.x = static_cast<uint16_t>(
      std::clamp(sx + 0.5, 0.0, static_cast<double>(std::min<uint32_t>(stream_w - 1, 65535))));
  out_sample.y = static_cast<uint16_t>(
      std::clamp(sy + 0.5, 0.0, static_cast<double>(std::min<uint32_t>(stream_h, 65535))));
  out_sample.height = static_cast<uint16_t>(std::clamp(sh + 0.5, 1.0, 65535.0));
  out_sample.source = source ? source : "unknown";
  out_sample.raw_width = static_cast<uint16_t>(std::min<int>(w_px, 65535));
  return true;
}

bool is_plausible_caret_rect(
    const CaretRect& rc,
    const CaretRect* opt_focused_rc,
    const DesktopRect& desktop_rect) {
  if (opt_focused_rc) {
    const int fw = opt_focused_rc->right - opt_focused_rc->left;
    const int fh = opt_focused_rc->bottom - opt_focused_rc->top;
    const bool usable_focused_rc =
        (fw >= 16 && fh >= 8) &&
        !(fw >= desktop_rect.width - 16 && fh >= desktop_rect.height - 16);
    if (usable_focused_rc) {
      const int margin = 24;
      if (rc.right < opt_focused_rc->left - margin ||
          rc.left > opt_focused_rc->right + margin ||
          rc.bottom < opt_focused_rc->top - margin ||
          rc.top > opt_focused_rc->bottom + margin) {
        return false;
      }
    }
  }
  // Reject bogus uninitialized (0, 0) corner placeholders inside large/fullscreen hosts.
  if (rc.left <= desktop_rect.left + 4 && rc.top <= desktop_rect.top + 28 &&
      (rc.right - rc.left) <= 4) {
    if (!opt_focused_rc ||
        (opt_focused_rc->right - opt_focused_rc->left) >= 600 ||
        (opt_focused_rc->bottom - opt_focused_rc->top) >= 400) {
      return false;
    }
  }
  return true;
}

bool is_plausible_exact_caret_width(const CaretRect& rc) {
  const int w = rc.right - rc.left;
  const int h = rc.bottom - rc.top;
  if (w < 0 || h < 4 || h > 240) {
    return false;
  }
  const int max_caret_w = std::max<int>(96, h * 4);
  return w <= max_caret_w;
}

CaretRect collapsed_char_edge_rect(const CaretRect& char_rc, bool leading_edge) {
  const int x = leading_edge ? char_rc.left : char_rc.right;
  return CaretRect{x, char_rc.top, x + 2, char_rc.bottom};
}

bool try_map_focused_input_box(
    const CaretRect& rc,
    bool is_input_role_or_editable,
    const DesktopRect& desktop_rect,
    uint32_t stream_w,
    uint32_t stream_h,
    CaretFocusSample& out_sample) {
  if (!is_input_role_or_editable) {
    return false;
  }
  const int w = rc.right - rc.left;
  const int h = rc.bottom - rc.top;
  if (w < 24 || h < 10) {
    return false;
  }
  // 1. Compact single-line / small multi-line input box (e.g. GDM password entry, search bar, URL bar).
  const int max_compact_h = std::min<int>(160, std::max<int>(60, desktop_rect.height / 5));
  if (h <= max_compact_h) {
    return map_screen_rect_to_caret_sample(
        rc, desktop_rect, stream_w, stream_h, "atspi-edit-compact", out_sample);
  }
  // 2. Bottom-docked rich chat/IM composer spanning lower band of window (aligned with Windows uia-composer).
  const int min_lower_top = desktop_rect.top + (desktop_rect.height * 2) / 5;
  const int max_composer_h = (desktop_rect.height * 11) / 20;
  if (rc.top >= min_lower_top && h <= max_composer_h) {
    const int anchor_bottom = std::clamp<int>(rc.top + (h * 45) / 100, rc.top + 48, rc.bottom);
    CaretRect anchor_rc{rc.left, std::max<int>(rc.top, anchor_bottom - 24), rc.right, anchor_bottom};
    return map_screen_rect_to_caret_sample(
        anchor_rc, desktop_rect, stream_w, stream_h, "atspi-composer", out_sample);
  }
  return false;
}

uint8_t classify_linux_ime_engine(int fcitx_state, const std::string& engine_name) {
  const std::string lower = to_lower_ascii(engine_name);
  if (fcitx_state == 1) {
    return IME_MODE_ENGLISH;
  }
  if (lower.empty()) {
    return IME_MODE_UNKNOWN;
  }
  if (lower.rfind("keyboard-", 0) == 0 || lower == "xkb" || lower.rfind("xkb:", 0) == 0) {
    return IME_MODE_ENGLISH;
  }
  if (lower.find("pinyin") != std::string::npos ||
      lower.find("rime") != std::string::npos ||
      lower.find("wubi") != std::string::npos ||
      lower.find("shuangpin") != std::string::npos ||
      lower.find("cangjie") != std::string::npos ||
      lower.find("bopomofo") != std::string::npos ||
      lower.find("chewing") != std::string::npos ||
      lower.find("chinese") != std::string::npos ||
      lower.find("zh") != std::string::npos) {
    return IME_MODE_CHINESE;
  }
  if (fcitx_state == 2) {
    return IME_MODE_CHINESE;
  }
  return IME_MODE_UNKNOWN;
}

uint8_t resolve_ime_toggle_target_mode(uint8_t requested_mode, uint8_t current_mode) {
  if (requested_mode == IME_MODE_ENGLISH || requested_mode == IME_MODE_CHINESE) {
    return requested_mode;
  }
  if (current_mode == IME_MODE_CHINESE) {
    return IME_MODE_ENGLISH;
  }
  if (current_mode == IME_MODE_ENGLISH) {
    return IME_MODE_CHINESE;
  }
  return IME_MODE_UNKNOWN;
}

#ifdef LDQ_HAVE_GIO

struct LinuxCaretProbeSession::Impl {
  GMainContext* main_ctx = nullptr;
  GDBusConnection* session_bus = nullptr;
  GDBusConnection* a11y_bus = nullptr;
  bool enabled_a11y_temporarily = false;
  bool logged_connect_ok = false;
  int64_t last_connect_attempt_ms = 0;
  int64_t last_discovery_ms = 0;
  int64_t last_fcitx_miss_ms = 0;

  guint sub_caret_moved = 0;
  guint sub_state_changed = 0;
  guint sub_focus = 0;

  std::string focused_bus;
  std::string focused_path;
  std::string text_iface_node_key;
  bool text_iface_supported = false;
  int32_t event_caret_offset = -1;
  bool has_event_caret_offset = false;
  OsCaretHoldTracker os_caret_hold{750};

  static constexpr gint kDbusTimeoutMs = 120;

  Impl() {
    main_ctx = g_main_context_new();
    if (main_ctx) {
      g_main_context_push_thread_default(main_ctx);
    }
  }

  ~Impl() {
    disconnect();
    if (main_ctx) {
      g_main_context_pop_thread_default(main_ctx);
      g_main_context_unref(main_ctx);
      main_ctx = nullptr;
    }
  }

  void pump_events() {
    if (!main_ctx) return;
    for (int i = 0; i < 64; ++i) {
      if (!g_main_context_iteration(main_ctx, FALSE)) break;
    }
  }

  static void on_atspi_signal(
      GDBusConnection*,
      const gchar* sender_name,
      const gchar* object_path,
      const gchar* interface_name,
      const gchar* signal_name,
      GVariant* parameters,
      gpointer user_data) {
    auto* self = static_cast<Impl*>(user_data);
    if (!self || !sender_name || !object_path || !signal_name || !parameters) return;
    if (!g_variant_is_container(parameters) || g_variant_n_children(parameters) < 2) return;

    const gchar* detail = "";
    gint32 detail1 = 0;
    GVariant* v0 = g_variant_get_child_value(parameters, 0);
    GVariant* v1 = g_variant_get_child_value(parameters, 1);
    if (v0 && g_variant_is_of_type(v0, G_VARIANT_TYPE_STRING)) {
      detail = g_variant_get_string(v0, nullptr);
    }
    if (v1 && g_variant_is_of_type(v1, G_VARIANT_TYPE_INT32)) {
      detail1 = g_variant_get_int32(v1);
    }

    if (std::strcmp(signal_name, "TextCaretMoved") == 0) {
      self->focused_bus = sender_name;
      self->focused_path = object_path;
      self->event_caret_offset = detail1;
      self->has_event_caret_offset = true;
    } else if (std::strcmp(signal_name, "StateChanged") == 0 && detail &&
               std::strcmp(detail, "focused") == 0) {
      if (detail1 != 0) {
        if (self->focused_bus != sender_name || self->focused_path != object_path) {
          self->focused_bus = sender_name;
          self->focused_path = object_path;
          self->has_event_caret_offset = false;
          self->event_caret_offset = -1;
        }
      } else if (self->focused_bus == sender_name && self->focused_path == object_path) {
        self->focused_bus.clear();
        self->focused_path.clear();
        self->has_event_caret_offset = false;
        self->event_caret_offset = -1;
        self->os_caret_hold.clear();
      }
    } else if (std::strcmp(signal_name, "Focus") == 0 && interface_name &&
               std::strcmp(interface_name, "org.a11y.atspi.Event.Focus") == 0) {
      self->focused_bus = sender_name;
      self->focused_path = object_path;
      self->has_event_caret_offset = false;
      self->event_caret_offset = -1;
    }

    if (v0) g_variant_unref(v0);
    if (v1) g_variant_unref(v1);
  }

  void register_atspi_event(const char* event_name) {
    if (!a11y_bus) return;
    const gchar* empty_props[] = {nullptr};
    GVariant* args = g_variant_new("(s^ass)", event_name, empty_props, "");
    GError* err = nullptr;
    GVariant* res = g_dbus_connection_call_sync(
        a11y_bus,
        "org.a11y.atspi.Registry",
        "/org/a11y/atspi/registry",
        "org.a11y.atspi.Registry",
        "RegisterEvent",
        args,
        nullptr,
        G_DBUS_CALL_FLAGS_NONE,
        250,
        nullptr,
        &err);
    if (res) g_variant_unref(res);
    if (err) g_error_free(err);
  }

  void set_a11y_status_enabled(bool enabled) {
    if (!session_bus) return;
    GError* err = nullptr;
    GVariant* res = g_dbus_connection_call_sync(
        session_bus,
        "org.a11y.Bus",
        "/org/a11y/bus",
        "org.freedesktop.DBus.Properties",
        "Set",
        g_variant_new("(ssv)", "org.a11y.Status", "IsEnabled", g_variant_new_boolean(enabled ? TRUE : FALSE)),
        nullptr,
        G_DBUS_CALL_FLAGS_NONE,
        250,
        nullptr,
        &err);
    if (res) g_variant_unref(res);
    if (err) g_error_free(err);
  }

  bool get_a11y_status_enabled(bool& out_enabled) {
    if (!session_bus) return false;
    GError* err = nullptr;
    GVariant* res = g_dbus_connection_call_sync(
        session_bus,
        "org.a11y.Bus",
        "/org/a11y/bus",
        "org.freedesktop.DBus.Properties",
        "Get",
        g_variant_new("(ss)", "org.a11y.Status", "IsEnabled"),
        G_VARIANT_TYPE("(v)"),
        G_DBUS_CALL_FLAGS_NONE,
        250,
        nullptr,
        &err);
    if (err) {
      g_error_free(err);
      return false;
    }
    if (!res) return false;
    GVariant* inner = nullptr;
    g_variant_get(res, "(v)", &inner);
    bool ok = false;
    if (inner && g_variant_is_of_type(inner, G_VARIANT_TYPE_BOOLEAN)) {
      out_enabled = (g_variant_get_boolean(inner) != FALSE);
      ok = true;
    }
    if (inner) g_variant_unref(inner);
    g_variant_unref(res);
    return ok;
  }

  void ensure_connected() {
    if (session_bus && g_dbus_connection_is_closed(session_bus)) {
      g_object_unref(session_bus);
      session_bus = nullptr;
    }
    if (a11y_bus && g_dbus_connection_is_closed(a11y_bus)) {
      disconnect_a11y();
    }
    if (session_bus && a11y_bus) {
      return;
    }

    const int64_t now = steady_now_ms();
    if (last_connect_attempt_ms != 0 && (now - last_connect_attempt_ms) < 2000) {
      return;
    }
    last_connect_attempt_ms = now;

    if (!session_bus) {
      GError* err = nullptr;
      session_bus = g_bus_get_sync(G_BUS_TYPE_SESSION, nullptr, &err);
      if (err) {
        g_error_free(err);
      }
    }
    if (!session_bus || a11y_bus) {
      return;
    }

    bool already_enabled = false;
    if (get_a11y_status_enabled(already_enabled) && !already_enabled) {
      set_a11y_status_enabled(true);
      enabled_a11y_temporarily = true;
    }

    GError* err = nullptr;
    GVariant* addr_res = g_dbus_connection_call_sync(
        session_bus,
        "org.a11y.Bus",
        "/org/a11y/bus",
        "org.a11y.Bus",
        "GetAddress",
        nullptr,
        G_VARIANT_TYPE("(s)"),
        G_DBUS_CALL_FLAGS_NONE,
        300,
        nullptr,
        &err);
    if (err || !addr_res) {
      if (err) g_error_free(err);
      return;
    }
    const gchar* raw_addr = nullptr;
    g_variant_get(addr_res, "(&s)", &raw_addr);
    std::string a11y_addr = raw_addr ? raw_addr : "";
    g_variant_unref(addr_res);
    if (a11y_addr.empty()) return;

    a11y_bus = g_dbus_connection_new_for_address_sync(
        a11y_addr.c_str(),
        static_cast<GDBusConnectionFlags>(
            G_DBUS_CONNECTION_FLAGS_AUTHENTICATION_CLIENT |
            G_DBUS_CONNECTION_FLAGS_MESSAGE_BUS_CONNECTION),
        nullptr,
        nullptr,
        &err);
    if (err || !a11y_bus) {
      if (err) g_error_free(err);
      return;
    }

    sub_caret_moved = g_dbus_connection_signal_subscribe(
        a11y_bus,
        nullptr,
        "org.a11y.atspi.Event.Object",
        "TextCaretMoved",
        nullptr,
        nullptr,
        G_DBUS_SIGNAL_FLAGS_NONE,
        &Impl::on_atspi_signal,
        this,
        nullptr);
    sub_state_changed = g_dbus_connection_signal_subscribe(
        a11y_bus,
        nullptr,
        "org.a11y.atspi.Event.Object",
        "StateChanged",
        nullptr,
        nullptr,
        G_DBUS_SIGNAL_FLAGS_NONE,
        &Impl::on_atspi_signal,
        this,
        nullptr);
    sub_focus = g_dbus_connection_signal_subscribe(
        a11y_bus,
        nullptr,
        "org.a11y.atspi.Event.Focus",
        "Focus",
        nullptr,
        nullptr,
        G_DBUS_SIGNAL_FLAGS_NONE,
        &Impl::on_atspi_signal,
        this,
        nullptr);

    register_atspi_event("object:text-caret-moved");
    register_atspi_event("object:state-changed:focused");
    register_atspi_event("focus:");

    if (!logged_connect_ok) {
      logged_connect_ok = true;
      std::printf("[caret] AT-SPI2 bus connected (temp_enable=%d)\n", enabled_a11y_temporarily ? 1 : 0);
      std::fflush(stdout);
    }
  }

  void disconnect_a11y() {
    if (a11y_bus) {
      if (sub_caret_moved) g_dbus_connection_signal_unsubscribe(a11y_bus, sub_caret_moved);
      if (sub_state_changed) g_dbus_connection_signal_unsubscribe(a11y_bus, sub_state_changed);
      if (sub_focus) g_dbus_connection_signal_unsubscribe(a11y_bus, sub_focus);
      sub_caret_moved = 0;
      sub_state_changed = 0;
      sub_focus = 0;
      g_object_unref(a11y_bus);
      a11y_bus = nullptr;
    }
    focused_bus.clear();
    focused_path.clear();
    has_event_caret_offset = false;
    event_caret_offset = -1;
    os_caret_hold.clear();
  }

  void disconnect() {
    disconnect_a11y();
    if (enabled_a11y_temporarily && session_bus && !g_dbus_connection_is_closed(session_bus)) {
      set_a11y_status_enabled(false);
    }
    enabled_a11y_temporarily = false;
    if (session_bus) {
      g_object_unref(session_bus);
      session_bus = nullptr;
    }
  }

  bool query_state_bits(const std::string& bus, const std::string& path, uint64_t& out_bits) {
    if (!a11y_bus) return false;
    GError* err = nullptr;
    GVariant* res = g_dbus_connection_call_sync(
        a11y_bus,
        bus.c_str(),
        path.c_str(),
        "org.a11y.atspi.Accessible",
        "GetState",
        nullptr,
        G_VARIANT_TYPE("(au)"),
        G_DBUS_CALL_FLAGS_NONE,
        kDbusTimeoutMs,
        nullptr,
        &err);
    if (err || !res) {
      if (err) g_error_free(err);
      return false;
    }
    GVariantIter* iter = nullptr;
    g_variant_get(res, "(au)", &iter);
    uint64_t bits = 0;
    guint32 word = 0;
    int idx = 0;
    while (iter && g_variant_iter_next(iter, "u", &word)) {
      if (idx == 0) bits |= static_cast<uint64_t>(word);
      else if (idx == 1) bits |= (static_cast<uint64_t>(word) << 32);
      ++idx;
    }
    if (iter) g_variant_iter_free(iter);
    g_variant_unref(res);
    out_bits = bits;
    return true;
  }

  static bool has_state_bit(uint64_t bits, uint32_t state) {
    return state < 64 && ((bits & (1ULL << state)) != 0);
  }

  bool query_role(const std::string& bus, const std::string& path, uint32_t& out_role) {
    if (!a11y_bus) return false;
    GError* err = nullptr;
    GVariant* res = g_dbus_connection_call_sync(
        a11y_bus,
        bus.c_str(),
        path.c_str(),
        "org.a11y.atspi.Accessible",
        "GetRole",
        nullptr,
        G_VARIANT_TYPE("(u)"),
        G_DBUS_CALL_FLAGS_NONE,
        kDbusTimeoutMs,
        nullptr,
        &err);
    if (err || !res) {
      if (err) g_error_free(err);
      return false;
    }
    guint32 role = 0;
    g_variant_get(res, "(u)", &role);
    g_variant_unref(res);
    out_role = role;
    return true;
  }

  std::string query_name(const std::string& bus, const std::string& path) {
    if (!a11y_bus) return {};
    GError* err = nullptr;
    GVariant* res = g_dbus_connection_call_sync(
        a11y_bus,
        bus.c_str(),
        path.c_str(),
        "org.freedesktop.DBus.Properties",
        "Get",
        g_variant_new("(ss)", "org.a11y.atspi.Accessible", "Name"),
        G_VARIANT_TYPE("(v)"),
        G_DBUS_CALL_FLAGS_NONE,
        kDbusTimeoutMs,
        nullptr,
        &err);
    if (err || !res) {
      if (err) g_error_free(err);
      return {};
    }
    GVariant* inner = nullptr;
    g_variant_get(res, "(v)", &inner);
    std::string out;
    if (inner && g_variant_is_of_type(inner, G_VARIANT_TYPE_STRING)) {
      const gchar* s = g_variant_get_string(inner, nullptr);
      if (s) out = s;
    }
    if (inner) g_variant_unref(inner);
    g_variant_unref(res);
    return out;
  }

  std::vector<std::pair<std::string, std::string>> query_children(const std::string& bus, const std::string& path) {
    std::vector<std::pair<std::string, std::string>> out;
    if (!a11y_bus) return out;
    GError* err = nullptr;
    GVariant* res = g_dbus_connection_call_sync(
        a11y_bus,
        bus.c_str(),
        path.c_str(),
        "org.a11y.atspi.Accessible",
        "GetChildren",
        nullptr,
        G_VARIANT_TYPE("(a(so))"),
        G_DBUS_CALL_FLAGS_NONE,
        kDbusTimeoutMs,
        nullptr,
        &err);
    if (err || !res) {
      if (err) g_error_free(err);
      return out;
    }
    GVariantIter* iter = nullptr;
    g_variant_get(res, "(a(so))", &iter);
    const gchar* cbus = nullptr;
    const gchar* cpath = nullptr;
    while (iter && g_variant_iter_next(iter, "(&s&o)", &cbus, &cpath)) {
      if (cbus && cpath && cbus[0] != '\0' && cpath[0] == '/') {
        out.emplace_back(cbus, cpath);
      }
    }
    if (iter) g_variant_iter_free(iter);
    g_variant_unref(res);
    return out;
  }

  bool query_component_extents(const std::string& bus, const std::string& path, CaretRect& out_rc) {
    if (!a11y_bus) return false;
    GError* err = nullptr;
    GVariant* res = g_dbus_connection_call_sync(
        a11y_bus,
        bus.c_str(),
        path.c_str(),
        "org.a11y.atspi.Component",
        "GetExtents",
        g_variant_new("(u)", kAtspiCoordTypeScreen),
        G_VARIANT_TYPE("((iiii))"),
        G_DBUS_CALL_FLAGS_NONE,
        kDbusTimeoutMs,
        nullptr,
        &err);
    if (err || !res) {
      if (err) g_error_free(err);
      return false;
    }
    gint32 x = 0, y = 0, w = 0, h = 0;
    g_variant_get(res, "((iiii))", &x, &y, &w, &h);
    g_variant_unref(res);
    if (w <= 0 || h <= 0) return false;
    out_rc = CaretRect{x, y, x + w, y + h};
    return true;
  }

  bool query_has_text_interface(const std::string& bus, const std::string& path, const std::string& node_key) {
    if (text_iface_node_key == node_key) {
      return text_iface_supported;
    }
    text_iface_node_key = node_key;
    text_iface_supported = false;
    if (!a11y_bus) return false;
    GError* err = nullptr;
    GVariant* res = g_dbus_connection_call_sync(
        a11y_bus,
        bus.c_str(),
        path.c_str(),
        "org.a11y.atspi.Accessible",
        "GetInterfaces",
        nullptr,
        G_VARIANT_TYPE("(as)"),
        G_DBUS_CALL_FLAGS_NONE,
        kDbusTimeoutMs,
        nullptr,
        &err);
    if (err || !res) {
      if (err) g_error_free(err);
      // If GetInterfaces is unavailable, stay optimistic and let CaretOffset decide.
      text_iface_supported = true;
      return true;
    }
    GVariantIter* iter = nullptr;
    g_variant_get(res, "(as)", &iter);
    const gchar* iface = nullptr;
    while (iter && g_variant_iter_next(iter, "&s", &iface)) {
      if (iface && std::strcmp(iface, "org.a11y.atspi.Text") == 0) {
        text_iface_supported = true;
        break;
      }
    }
    if (iter) g_variant_iter_free(iter);
    g_variant_unref(res);
    return text_iface_supported;
  }

  bool query_text_caret_offset(const std::string& bus, const std::string& path, int32_t& out_offset) {
    if (!a11y_bus) return false;
    GError* err = nullptr;
    GVariant* res = g_dbus_connection_call_sync(
        a11y_bus,
        bus.c_str(),
        path.c_str(),
        "org.freedesktop.DBus.Properties",
        "Get",
        g_variant_new("(ss)", "org.a11y.atspi.Text", "CaretOffset"),
        G_VARIANT_TYPE("(v)"),
        G_DBUS_CALL_FLAGS_NONE,
        kDbusTimeoutMs,
        nullptr,
        &err);
    if (err || !res) {
      if (err) g_error_free(err);
      return false;
    }
    GVariant* inner = nullptr;
    g_variant_get(res, "(v)", &inner);
    bool ok = false;
    if (inner && g_variant_is_of_type(inner, G_VARIANT_TYPE_INT32)) {
      out_offset = g_variant_get_int32(inner);
      ok = true;
    }
    if (inner) g_variant_unref(inner);
    g_variant_unref(res);
    return ok;
  }

  bool query_char_extents(const std::string& bus, const std::string& path, int32_t offset, CaretRect& out_rc) {
    if (!a11y_bus || offset < 0) return false;
    GError* err = nullptr;
    GVariant* res = g_dbus_connection_call_sync(
        a11y_bus,
        bus.c_str(),
        path.c_str(),
        "org.a11y.atspi.Text",
        "GetCharacterExtents",
        g_variant_new("(iu)", offset, kAtspiCoordTypeScreen),
        nullptr,
        G_DBUS_CALL_FLAGS_NONE,
        kDbusTimeoutMs,
        nullptr,
        &err);
    if (err || !res) {
      if (err) g_error_free(err);
      return false;
    }
    gint32 x = 0, y = 0, w = 0, h = 0;
    bool parsed = false;
    if (g_variant_is_of_type(res, G_VARIANT_TYPE("(iiii)"))) {
      g_variant_get(res, "(iiii)", &x, &y, &w, &h);
      parsed = true;
    } else if (g_variant_is_of_type(res, G_VARIANT_TYPE("((iiii))"))) {
      g_variant_get(res, "((iiii))", &x, &y, &w, &h);
      parsed = true;
    }
    g_variant_unref(res);
    if (!parsed || h <= 0 || (x == 0 && y == 0 && w == 0)) return false;
    out_rc = CaretRect{x, y, x + std::max<int>(w, 0), y + h};
    return true;
  }

  bool query_collection_focused_matches(
      const std::string& bus,
      const std::string& path,
      std::vector<std::pair<std::string, std::string>>& out_matches) {
    out_matches.clear();
    if (!a11y_bus) return false;

    // AT-SPI2 Collection MatchRule: (ai i a{ss} i ai i as i b), sortby=1 (CANONICAL), count=32, traverse=true.
    GVariantBuilder states_b;
    g_variant_builder_init(&states_b, G_VARIANT_TYPE("ai"));
    g_variant_builder_add(&states_b, "i", static_cast<gint32>(1U << kAtspiStateFocused));
    g_variant_builder_add(&states_b, "i", static_cast<gint32>(0));

    GVariantBuilder attrs_b;
    g_variant_builder_init(&attrs_b, G_VARIANT_TYPE("a{ss}"));

    GVariantBuilder roles_b;
    g_variant_builder_init(&roles_b, G_VARIANT_TYPE("ai"));

    GVariantBuilder ifaces_b;
    g_variant_builder_init(&ifaces_b, G_VARIANT_TYPE("as"));

    GVariant* args = g_variant_new(
        "((aiia{ss}iaiiasib)uib)",
        &states_b,
        static_cast<gint32>(1),  // ATSPI_Collection_MATCH_ALL
        &attrs_b,
        static_cast<gint32>(1),
        &roles_b,
        static_cast<gint32>(1),
        &ifaces_b,
        static_cast<gint32>(1),
        FALSE,
        static_cast<guint32>(1),  // ATSPI_Collection_SORT_ORDER_CANONICAL
        static_cast<gint32>(32),
        TRUE);

    GError* err = nullptr;
    GVariant* res = g_dbus_connection_call_sync(
        a11y_bus,
        bus.c_str(),
        path.c_str(),
        "org.a11y.atspi.Collection",
        "GetMatches",
        args,
        G_VARIANT_TYPE("(a(so))"),
        G_DBUS_CALL_FLAGS_NONE,
        kDbusTimeoutMs,
        nullptr,
        &err);
    if (err || !res) {
      if (err) g_error_free(err);
      return false;
    }
    GVariantIter* iter = nullptr;
    g_variant_get(res, "(a(so))", &iter);
    const gchar* mbus = nullptr;
    const gchar* mpath = nullptr;
    while (iter && g_variant_iter_next(iter, "(&s&o)", &mbus, &mpath)) {
      if (mbus && mpath && mbus[0] != '\0' && mpath[0] == '/') {
        out_matches.emplace_back(mbus, mpath);
      }
    }
    if (iter) g_variant_iter_free(iter);
    g_variant_unref(res);
    return true;
  }

  // Discovers an already-focused input box (critical for GDM greeter where the password entry
  // is focused before ldq-remote-streamer connects to AT-SPI2). Uses Collection.GetMatches
  // (single D-Bus RPC per app) with a bounded BFS fallback for apps without Collection.
  bool discover_focused_accessible() {
    if (!a11y_bus) return false;
    auto apps = query_children("org.a11y.atspi.Registry", "/org/a11y/atspi/accessible/root");
    if (apps.empty()) return false;

    // Prioritize gnome-shell (handles GDM login screen, lock screen, Shell search) first.
    struct AppEntry {
      std::string bus;
      std::string path;
      bool is_gnome_shell = false;
    };
    std::vector<AppEntry> ordered;
    ordered.reserve(apps.size());
    std::vector<AppEntry> others;
    for (const auto& app : apps) {
      const std::string name = to_lower_ascii(query_name(app.first, app.second));
      if (name == "gnome-shell") {
        ordered.push_back(AppEntry{app.first, app.second, true});
      } else {
        others.push_back(AppEntry{app.first, app.second, false});
      }
    }
    ordered.insert(ordered.end(), others.begin(), others.end());

    auto accept_focused_input = [&](const std::string& cb, const std::string& cp, uint64_t st) -> bool {
      if (!has_state_bit(st, kAtspiStateFocused)) return false;
      if (!has_state_bit(st, kAtspiStateVisible) && !has_state_bit(st, kAtspiStateShowing)) {
        return false;
      }
      const bool editable = has_state_bit(st, kAtspiStateEditable);
      uint32_t role = 0;
      if (editable || (query_role(cb, cp, role) && is_input_atspi_role(role))) {
        focused_bus = cb;
        focused_path = cp;
        has_event_caret_offset = false;
        event_caret_offset = -1;
        return true;
      }
      return false;
    };

    // Fast path: single-RPC Collection.GetMatches(STATE_FOCUSED) per app.
    std::vector<AppEntry> bfs_fallback;
    for (const auto& app : ordered) {
      std::vector<std::pair<std::string, std::string>> matches;
      if (query_collection_focused_matches(app.bus, app.path, matches)) {
        // Iterate from deepest/last match backward so nested input fields win over container windows.
        for (auto it = matches.rbegin(); it != matches.rend(); ++it) {
          uint64_t st = 0;
          if (query_state_bits(it->first, it->second, st) &&
              accept_focused_input(it->first, it->second, st)) {
            return true;
          }
        }
      } else {
        bfs_fallback.push_back(app);
      }
    }

    int budget = 192;
    std::unordered_set<std::string> visited;

    auto search_subtree = [&](const std::string& start_bus, const std::string& start_path) -> bool {
      std::deque<std::pair<std::string, std::string>> q;
      q.emplace_back(start_bus, start_path);
      while (!q.empty() && budget > 0) {
        auto [cb, cp] = q.front();
        q.pop_front();
        std::string key = cb + "|" + cp;
        if (!visited.insert(key).second) continue;
        --budget;

        uint64_t st = 0;
        if (!query_state_bits(cb, cp, st)) continue;
        if (!has_state_bit(st, kAtspiStateVisible) && !has_state_bit(st, kAtspiStateShowing)) {
          continue;
        }
        if (accept_focused_input(cb, cp, st)) {
          return true;
        }
        auto kids = query_children(cb, cp);
        for (size_t i = 0; i < kids.size() && i < 64; ++i) {
          q.push_back(std::move(kids[i]));
        }
      }
      return false;
    };

    for (const auto& app : bfs_fallback) {
      if (budget <= 0) break;
      auto windows = query_children(app.bus, app.path);
      for (const auto& win : windows) {
        if (budget <= 0) break;
        uint64_t st = 0;
        if (!query_state_bits(win.first, win.second, st)) continue;
        uint32_t role = 0;
        (void)query_role(win.first, win.second, role);
        const bool is_active = has_state_bit(st, kAtspiStateActive);
        const bool is_showing = has_state_bit(st, kAtspiStateShowing);
        // Descend into active top-level windows, or gnome-shell's stage (which omits STATE_ACTIVE).
        if (!is_active && !(is_showing && (app.is_gnome_shell || !is_container_window_role(role)))) {
          continue;
        }
        if (search_subtree(win.first, win.second)) {
          return true;
        }
      }
    }
    return false;
  }

  CaretFocusSample probe(const DesktopRect& rect, uint32_t stream_w, uint32_t stream_h) {
    CaretFocusSample out{};
    if (rect.width <= 0 || rect.height <= 0 || stream_w == 0 || stream_h == 0) {
      return out;
    }
    ensure_connected();
    if (!a11y_bus) return out;
    pump_events();

    const int64_t now_ms = steady_now_ms();
    if (focused_bus.empty() || focused_path.empty()) {
      if (last_discovery_ms == 0 || (now_ms - last_discovery_ms) >= 1200) {
        last_discovery_ms = now_ms;
        (void)discover_focused_accessible();
      }
    }
    if (focused_bus.empty() || focused_path.empty()) {
      os_caret_hold.clear();
      return out;
    }

    uint64_t st = 0;
    if (!query_state_bits(focused_bus, focused_path, st) || !has_state_bit(st, kAtspiStateFocused)) {
      focused_bus.clear();
      focused_path.clear();
      has_event_caret_offset = false;
      event_caret_offset = -1;
      os_caret_hold.clear();
      return out;
    }

    const std::string node_key = focused_bus + "|" + focused_path;
    const bool editable = has_state_bit(st, kAtspiStateEditable);
    uint32_t role = 0;
    const bool has_role = query_role(focused_bus, focused_path, role);
    const bool input_role = editable || (has_role && is_input_atspi_role(role));

    CaretRect focused_rc{};
    const bool has_focused_rc = query_component_extents(focused_bus, focused_path, focused_rc);
    const CaretRect* focused_rc_ptr = has_focused_rc ? &focused_rc : nullptr;

    // 1. Exact AT-SPI2 Text caret position (aligned with Windows GTI/MSAA/UIA-Text2 & macOS AX).
    int32_t caret_offset = -1;
    bool has_text = false;
    if (query_has_text_interface(focused_bus, focused_path, node_key)) {
      has_text = query_text_caret_offset(focused_bus, focused_path, caret_offset);
    }
    if (!has_text && has_event_caret_offset && event_caret_offset >= 0) {
      caret_offset = event_caret_offset;
      has_text = true;
    }
    if (has_text && caret_offset >= 0) {
      CaretRect ch_rc{};
      if (query_char_extents(focused_bus, focused_path, caret_offset, ch_rc)) {
        CaretRect edge = collapsed_char_edge_rect(ch_rc, true);
        if (is_plausible_exact_caret_width(edge) &&
            is_plausible_caret_rect(edge, focused_rc_ptr, rect) &&
            map_screen_rect_to_caret_sample(edge, rect, stream_w, stream_h, "atspi-caret", out)) {
          os_caret_hold.record_os_caret(node_key, out, now_ms);
          return out;
        }
      }
      if (caret_offset > 0 && query_char_extents(focused_bus, focused_path, caret_offset - 1, ch_rc)) {
        CaretRect edge = collapsed_char_edge_rect(ch_rc, false);
        if (is_plausible_exact_caret_width(edge) &&
            is_plausible_caret_rect(edge, focused_rc_ptr, rect) &&
            map_screen_rect_to_caret_sample(edge, rect, stream_w, stream_h, "atspi-char-trail", out)) {
          os_caret_hold.record_os_caret(node_key, out, now_ms);
          return out;
        }
      }
    }

    // 1b. Hold recent authoritative exact caret on the same node across brief blink/IME commit gaps.
    if (os_caret_hold.try_hold_for_same_node(node_key, now_ms, out)) {
      return out;
    }

    // 2. Focused input box fallback (handles empty GDM password box, search bars, chat composers).
    if (has_focused_rc &&
        try_map_focused_input_box(focused_rc, input_role || has_text, rect, stream_w, stream_h, out)) {
      return out;
    }
    return out;
  }

  HostImeStateSample probe_ime_state() {
    HostImeStateSample out{};
    ensure_connected();
    if (!session_bus) return out;
    const int64_t now_ms = steady_now_ms();
    if (last_fcitx_miss_ms != 0 && (now_ms - last_fcitx_miss_ms) < 3000) {
      return out;
    }

    // Try Fcitx5 first (most common CJK IME on Ubuntu desktop).
    GError* err = nullptr;
    GVariant* st_res = g_dbus_connection_call_sync(
        session_bus,
        "org.fcitx.Fcitx5",
        "/controller",
        "org.fcitx.Fcitx.Controller1",
        "State",
        nullptr,
        G_VARIANT_TYPE("(i)"),
        G_DBUS_CALL_FLAGS_NONE,
        kDbusTimeoutMs,
        nullptr,
        &err);
    if (!err && st_res) {
      last_fcitx_miss_ms = 0;
      gint32 fstate = 0;
      g_variant_get(st_res, "(i)", &fstate);
      g_variant_unref(st_res);
      std::string im_name;
      GError* err2 = nullptr;
      GVariant* im_res = g_dbus_connection_call_sync(
          session_bus,
          "org.fcitx.Fcitx5",
          "/controller",
          "org.fcitx.Fcitx.Controller1",
          "CurrentInputMethod",
          nullptr,
          G_VARIANT_TYPE("(s)"),
          G_DBUS_CALL_FLAGS_NONE,
          kDbusTimeoutMs,
          nullptr,
          &err2);
      if (!err2 && im_res) {
        const gchar* s = nullptr;
        g_variant_get(im_res, "(&s)", &s);
        if (s) im_name = s;
        g_variant_unref(im_res);
      } else if (err2) {
        g_error_free(err2);
      }
      out.mode = classify_linux_ime_engine(fstate, im_name);
      out.conversion_open = (fstate == 2 && out.mode == IME_MODE_CHINESE);
      return out;
    }
    if (err) g_error_free(err);
    last_fcitx_miss_ms = now_ms;
    return out;
  }

  bool toggle_ime_mode(uint8_t requested_mode) {
    ensure_connected();
    if (!session_bus) return false;
    last_fcitx_miss_ms = 0;
    const HostImeStateSample before = probe_ime_state();
    const uint8_t target = resolve_ime_toggle_target_mode(requested_mode, before.mode);
    const char* method = "Toggle";
    if (target == IME_MODE_CHINESE) method = "Activate";
    else if (target == IME_MODE_ENGLISH) method = "Deactivate";

    GError* err = nullptr;
    GVariant* res = g_dbus_connection_call_sync(
        session_bus,
        "org.fcitx.Fcitx5",
        "/controller",
        "org.fcitx.Fcitx.Controller1",
        method,
        nullptr,
        nullptr,
        G_DBUS_CALL_FLAGS_NONE,
        250,
        nullptr,
        &err);
    if (err) {
      g_error_free(err);
      return false;
    }
    if (res) g_variant_unref(res);
    return true;
  }
};

#else

struct LinuxCaretProbeSession::Impl {
  CaretFocusSample probe(const DesktopRect&, uint32_t, uint32_t) { return {}; }
  HostImeStateSample probe_ime_state() { return {}; }
  bool toggle_ime_mode(uint8_t) { return false; }
};

#endif  // LDQ_HAVE_GIO

LinuxCaretProbeSession::LinuxCaretProbeSession() : impl_(std::make_unique<Impl>()) {}
LinuxCaretProbeSession::~LinuxCaretProbeSession() = default;

CaretFocusSample LinuxCaretProbeSession::probe(const DesktopRect& rect, uint32_t stream_w, uint32_t stream_h) {
  return impl_->probe(rect, stream_w, stream_h);
}

HostImeStateSample LinuxCaretProbeSession::probe_ime_state() {
  return impl_->probe_ime_state();
}

bool LinuxCaretProbeSession::toggle_ime_mode(uint8_t requested_mode) {
  return impl_->toggle_ime_mode(requested_mode);
}

int run_caret_probe_self_test() {
  const DesktopRect mon{0, 0, 2560, 1440};

  // 1. Exact caret scaling & bottom-Y anchoring.
  CaretFocusSample sample{};
  CaretRect prompt_caret{1280, 720, 1282, 744};
  if (!map_screen_rect_to_caret_sample(prompt_caret, mon, 1920, 1080, "test", sample) ||
      !sample.valid || sample.x != 961 || sample.y != 558 || sample.height != 18) {
    std::fprintf(stderr, "[caret-test] FAILED scaling valid=%d x=%u y=%u h=%u\n",
                 sample.valid ? 1 : 0, sample.x, sample.y, sample.height);
    return 1;
  }

  // 2. Oversized pane rejected.
  CaretFocusSample rejected{};
  CaretRect giant_pane{0, 0, 2560, 1400};
  if (map_screen_rect_to_caret_sample(giant_pane, mon, 2560, 1440, "test", rejected) || rejected.valid) {
    std::fprintf(stderr, "[caret-test] FAILED oversized pane was not rejected\n");
    return 2;
  }

  // 3. Off-monitor rect rejected (e.g. DP-0 at x=2560 while streaming DP-1 at x=0..2560).
  CaretFocusSample offmon{};
  CaretRect other_mon{2700, 400, 2702, 424};
  if (map_screen_rect_to_caret_sample(other_mon, mon, 2560, 1440, "test", offmon) || offmon.valid) {
    std::fprintf(stderr, "[caret-test] FAILED off-monitor rect was not rejected\n");
    return 3;
  }

  // 4. Compact GDM password entry mapped cleanly even when empty.
  CaretFocusSample gdm_pwd{};
  CaretRect pwd_box{1080, 690, 1480, 734};
  if (!try_map_focused_input_box(pwd_box, true, mon, 2560, 1440, gdm_pwd) ||
      !gdm_pwd.valid || gdm_pwd.x != 1280 || gdm_pwd.y != 734 || gdm_pwd.height != 44) {
    std::fprintf(stderr, "[caret-test] FAILED GDM password box valid=%d x=%u y=%u h=%u\n",
                 gdm_pwd.valid ? 1 : 0, gdm_pwd.x, gdm_pwd.y, gdm_pwd.height);
    return 4;
  }

  // 5. Fullscreen document box rejected; lower-band composer anchored cleanly.
  CaretFocusSample doc_rej{};
  if (try_map_focused_input_box(giant_pane, true, mon, 2560, 1440, doc_rej)) {
    std::fprintf(stderr, "[caret-test] FAILED fullscreen document box was not rejected\n");
    return 5;
  }
  CaretFocusSample comp{};
  CaretRect composer{300, 900, 1900, 1380};
  if (!try_map_focused_input_box(composer, true, mon, 2560, 1440, comp) ||
      !comp.valid || comp.y < 1050 || comp.y > 1200) {
    std::fprintf(stderr, "[caret-test] FAILED composer mapping valid=%d y=%u\n",
                 comp.valid ? 1 : 0, comp.y);
    return 6;
  }

  // 6. Bogus (0, 0) corner caret rejected.
  CaretRect bogus_origin{0, 0, 2, 20};
  if (is_plausible_caret_rect(bogus_origin, &composer, mon)) {
    std::fprintf(stderr, "[caret-test] FAILED out-of-focus origin caret was not rejected\n");
    return 7;
  }

  // 7. Debouncer suppresses transient invalid & sub-4px jitter, emits sustained invalid after 450ms.
  CaretValidityDebouncer deb(450);
  CaretFocusSample emit{};
  CaretFocusSample s1{true, 1000, 800, 24, "atspi-caret", 2};
  if (!deb.filter(s1, 1000, emit) || !emit.valid) {
    std::fprintf(stderr, "[caret-test] FAILED debouncer initial valid\n");
    return 8;
  }
  if (deb.filter(CaretFocusSample{}, 1100, emit)) {
    std::fprintf(stderr, "[caret-test] FAILED debouncer emitted transient invalid\n");
    return 9;
  }
  CaretFocusSample jitter{true, 1002, 802, 24, "atspi-caret", 2};
  if (deb.filter(jitter, 1200, emit)) {
    std::fprintf(stderr, "[caret-test] FAILED debouncer emitted sub-tolerance jitter\n");
    return 10;
  }
  if (deb.filter(CaretFocusSample{}, 1300, emit)) {
    std::fprintf(stderr, "[caret-test] FAILED debouncer emitted early invalid\n");
    return 11;
  }
  if (!deb.filter(CaretFocusSample{}, 1800, emit) || emit.valid) {
    std::fprintf(stderr, "[caret-test] FAILED debouncer did not emit sustained invalid\n");
    return 12;
  }

  // 8. OsCaretHoldTracker holds same node within 750ms and expires/clears on node switch.
  OsCaretHoldTracker hold(750);
  hold.record_os_caret(":1.1|/obj/1", s1, 2000);
  CaretFocusSample held{};
  if (!hold.try_hold_for_same_node(":1.1|/obj/1", 2500, held) || !held.valid) {
    std::fprintf(stderr, "[caret-test] FAILED OsCaretHoldTracker hold\n");
    return 13;
  }
  if (hold.try_hold_for_same_node(":1.1|/obj/1", 2800, held)) {
    std::fprintf(stderr, "[caret-test] FAILED OsCaretHoldTracker expiry\n");
    return 14;
  }
  hold.record_os_caret(":1.1|/obj/1", s1, 3000);
  if (hold.try_hold_for_same_node(":1.2|/obj/2", 3100, held)) {
    std::fprintf(stderr, "[caret-test] FAILED OsCaretHoldTracker leaked across node switch\n");
    return 15;
  }

  // 9. IME classification.
  if (classify_linux_ime_engine(2, "pinyin") != IME_MODE_CHINESE ||
      classify_linux_ime_engine(1, "pinyin") != IME_MODE_ENGLISH ||
      classify_linux_ime_engine(2, "keyboard-us") != IME_MODE_ENGLISH) {
    std::fprintf(stderr, "[caret-test] FAILED IME classification\n");
    return 16;
  }

  std::printf("[caret-test] ALL PASSED\n");
  return 0;
}

}  // namespace ldq::linux_streamer
