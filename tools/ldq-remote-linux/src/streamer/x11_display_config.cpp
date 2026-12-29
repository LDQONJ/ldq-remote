#include "x11_display_config.hpp"

#include "privacy_config.hpp"

#include <algorithm>
#include <cmath>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <filesystem>
#include <fstream>
#include <gio/gio.h>
#include <sstream>
#include <unistd.h>

namespace ldq::linux_streamer {

namespace {

constexpr const char* kMutterDispBus = "org.gnome.Mutter.DisplayConfig";
constexpr const char* kMutterDispPath = "/org/gnome/Mutter/DisplayConfig";
constexpr const char* kMutterDispIface = "org.gnome.Mutter.DisplayConfig";
constexpr const char* kGnomePrivacyBus = "com.ldq.RemotePrivacy";
constexpr const char* kGnomePrivacyPath = "/com/ldq/RemotePrivacy";
constexpr const char* kGnomePrivacyIface = "com.ldq.RemotePrivacy";
constexpr gint kDbusTimeoutMs = 2000;

bool is_virtual_connector_name(const std::string& conn) {
  return ldq::linux_privacy::is_virtual_monitor_fields(conn, "", "");
}

}  // namespace

X11MutterDisplayClient::~X11MutterDisplayClient() {
  if (conn_) {
    g_object_unref(conn_);
    conn_ = nullptr;
  }
}

bool X11MutterDisplayClient::ensure_connected() {
  if (conn_) return true;
  if (probed_ && !available_) return false;
  const char* sess_class = std::getenv("XDG_SESSION_CLASS");
  if (sess_class && std::strcmp(sess_class, "greeter") == 0) {
    probed_ = true;
    available_ = false;
    return false;
  }
  const char* bus_addr = std::getenv("DBUS_SESSION_BUS_ADDRESS");
  if (!bus_addr || bus_addr[0] == '\0') {
    probed_ = true;
    available_ = false;
    return false;
  }
  GError* err = nullptr;
  conn_ = g_bus_get_sync(G_BUS_TYPE_SESSION, nullptr, &err);
  if (err) {
    g_error_free(err);
    err = nullptr;
  }
  if (!conn_) {
    probed_ = true;
    available_ = false;
    return false;
  }
  return true;
}

bool X11MutterDisplayClient::is_available() {
  if (probed_) return available_;
  X11MutterState st;
  available_ = get_current_state(st) && !st.monitors.empty();
  probed_ = true;
  return available_;
}

bool X11MutterDisplayClient::get_current_state(X11MutterState& out) {
  out = X11MutterState{};
  if (!ensure_connected()) return false;

  GError* err = nullptr;
  GVariant* res = g_dbus_connection_call_sync(
      conn_,
      kMutterDispBus,
      kMutterDispPath,
      kMutterDispIface,
      "GetCurrentState",
      nullptr,
      G_VARIANT_TYPE("(ua((ssss)a(siiddada{sv})a{sv})a(iiduba(ssss)a{sv})a{sv})"),
      G_DBUS_CALL_FLAGS_NONE,
      kDbusTimeoutMs,
      nullptr,
      &err);
  if (err) {
    g_error_free(err);
    return false;
  }
  if (!res) return false;

  guint32 serial = 0;
  GVariantIter* mon_iter = nullptr;
  GVariantIter* lm_iter = nullptr;
  GVariantIter* props_iter = nullptr;
  g_variant_get(res, "(ua((ssss)a(siiddada{sv})a{sv})a(iiduba(ssss)a{sv})a{sv})",
                &serial, &mon_iter, &lm_iter, &props_iter);
  out.serial = serial;

  if (mon_iter) {
    const gchar* conn = nullptr;
    const gchar* vendor = nullptr;
    const gchar* product = nullptr;
    const gchar* mserial = nullptr;
    GVariantIter* mode_iter = nullptr;
    GVariantIter* mprop_iter = nullptr;
    while (g_variant_iter_loop(mon_iter, "((&s&s&s&s)a(siiddada{sv})a{sv})",
                               &conn, &vendor, &product, &mserial, &mode_iter, &mprop_iter)) {
      X11MutterMonitor m;
      m.connector = conn ? conn : "";
      m.vendor = vendor ? vendor : "";
      m.product = product ? product : "";
      m.serial = mserial ? mserial : "";

      if (mode_iter) {
        const gchar* mid = nullptr;
        gint32 mw = 0, mh = 0;
        gdouble mref = 60.0, mpref_sc = 1.0;
        GVariantIter* sc_iter = nullptr;
        GVariantIter* mp_iter = nullptr;
        while (g_variant_iter_loop(mode_iter, "(&siiddada{sv})",
                                   &mid, &mw, &mh, &mref, &mpref_sc, &sc_iter, &mp_iter)) {
          X11MutterMode md;
          md.id = mid ? mid : "";
          md.width = mw > 0 ? static_cast<uint32_t>(mw) : 0;
          md.height = mh > 0 ? static_cast<uint32_t>(mh) : 0;
          md.refresh = mref;
          if (sc_iter) {
            gdouble sc = 1.0;
            while (g_variant_iter_loop(sc_iter, "d", &sc)) {
              if (sc > 0.0) md.supported_scales.push_back(sc);
            }
          }
          if (mp_iter) {
            const gchar* pk = nullptr;
            GVariant* pv = nullptr;
            while (g_variant_iter_loop(mp_iter, "{&sv}", &pk, &pv)) {
              if (pk && pv && g_variant_is_of_type(pv, G_VARIANT_TYPE_BOOLEAN)) {
                if (std::strcmp(pk, "is-current") == 0) md.is_current = g_variant_get_boolean(pv) != FALSE;
                if (std::strcmp(pk, "is-preferred") == 0) md.is_preferred = g_variant_get_boolean(pv) != FALSE;
              }
            }
          }
          m.modes.push_back(std::move(md));
        }
      }
      if (mprop_iter) {
        const gchar* pk = nullptr;
        GVariant* pv = nullptr;
        while (g_variant_iter_loop(mprop_iter, "{&sv}", &pk, &pv)) {
          if (pk && pv && std::strcmp(pk, "display-name") == 0 &&
              g_variant_is_of_type(pv, G_VARIANT_TYPE_STRING)) {
            const gchar* dn = g_variant_get_string(pv, nullptr);
            if (dn) m.display_name = dn;
          }
        }
      }
      out.monitors.push_back(std::move(m));
    }
    g_variant_iter_free(mon_iter);
  }

  if (lm_iter) {
    gint32 lx = 0, ly = 0;
    gdouble lsc = 1.0;
    guint32 ltf = 0;
    gboolean lpri = FALSE;
    GVariantIter* lmon_iter = nullptr;
    GVariantIter* lp_iter = nullptr;
    while (g_variant_iter_loop(lm_iter, "(iiduba(ssss)a{sv})",
                               &lx, &ly, &lsc, &ltf, &lpri, &lmon_iter, &lp_iter)) {
      X11MutterLogicalMonitor lm;
      lm.x = lx;
      lm.y = ly;
      lm.scale = lsc;
      lm.transform = ltf;
      lm.primary = (lpri != FALSE);
      if (lmon_iter) {
        const gchar* c = nullptr;
        const gchar* v = nullptr;
        const gchar* p = nullptr;
        const gchar* s = nullptr;
        while (g_variant_iter_loop(lmon_iter, "(&s&s&s&s)", &c, &v, &p, &s)) {
          if (c && c[0] != '\0') lm.connectors.emplace_back(c);
        }
      }
      out.logical_monitors.push_back(std::move(lm));
    }
    g_variant_iter_free(lm_iter);
  }

  if (props_iter) {
    const gchar* pk = nullptr;
    GVariant* pv = nullptr;
    while (g_variant_iter_loop(props_iter, "{&sv}", &pk, &pv)) {
      if (!pk || !pv) continue;
      if (std::strcmp(pk, "layout-mode") == 0 && g_variant_is_of_type(pv, G_VARIANT_TYPE_UINT32)) {
        out.layout_mode = g_variant_get_uint32(pv);
      } else if (std::strcmp(pk, "global-scale-required") == 0 &&
                 g_variant_is_of_type(pv, G_VARIANT_TYPE_BOOLEAN)) {
        out.global_scale_required = (g_variant_get_boolean(pv) != FALSE);
      }
    }
    g_variant_iter_free(props_iter);
  }
  g_variant_unref(res);
  return true;
}

bool X11MutterDisplayClient::apply_monitors_config(
    uint32_t serial,
    const std::vector<X11MutterApplyLogical>& layout) {
  if (!ensure_connected() || layout.empty()) return false;

  GVariantBuilder lms_builder;
  g_variant_builder_init(&lms_builder, G_VARIANT_TYPE("a(iiduba(ssa{sv}))"));
  for (const auto& lm : layout) {
    if (lm.connector_modes.empty()) continue;
    GVariantBuilder mons_builder;
    g_variant_builder_init(&mons_builder, G_VARIANT_TYPE("a(ssa{sv})"));
    for (const auto& cm : lm.connector_modes) {
      GVariantBuilder mprops;
      g_variant_builder_init(&mprops, G_VARIANT_TYPE("a{sv}"));
      g_variant_builder_add(&mons_builder, "(ssa{sv})",
                            cm.first.c_str(), cm.second.c_str(), &mprops);
    }
    g_variant_builder_add(&lms_builder, "(iiduba(ssa{sv}))",
                          static_cast<gint32>(lm.x),
                          static_cast<gint32>(lm.y),
                          static_cast<gdouble>(lm.scale > 0.0 ? lm.scale : 1.0),
                          static_cast<guint32>(lm.transform),
                          static_cast<gboolean>(lm.primary ? TRUE : FALSE),
                          &mons_builder);
  }
  GVariantBuilder props_builder;
  g_variant_builder_init(&props_builder, G_VARIANT_TYPE("a{sv}"));

  // method = 1 (TEMPORARY): applies immediately without overwriting ~/.config/monitors.xml.
  GVariant* params = g_variant_new("(uua(iiduba(ssa{sv}))a{sv})",
                                   static_cast<guint32>(serial),
                                   static_cast<guint32>(1),
                                   &lms_builder,
                                   &props_builder);
  GError* err = nullptr;
  GVariant* ret = g_dbus_connection_call_sync(
      conn_,
      kMutterDispBus,
      kMutterDispPath,
      kMutterDispIface,
      "ApplyMonitorsConfig",
      params,
      nullptr,
      G_DBUS_CALL_FLAGS_NONE,
      kDbusTimeoutMs,
      nullptr,
      &err);
  if (err) {
    std::fprintf(stderr, "[x11-mutter] ApplyMonitorsConfig(serial=%u) failed: %s\n",
                 serial, err->message ? err->message : "unknown");
    std::fflush(stderr);
    g_error_free(err);
    return false;
  }
  if (ret) g_variant_unref(ret);
  return true;
}

bool X11MutterDisplayClient::mode_supports_scale(const X11MutterMode& mode, double scale) {
  if (scale <= 0.0) return false;
  if (mode.supported_scales.empty()) {
    return std::fabs(scale - 1.0) < 0.01;
  }
  for (double s : mode.supported_scales) {
    if (std::fabs(s - scale) < 0.01) return true;
  }
  return false;
}

bool X11MutterDisplayClient::find_mode_for_size(
    const X11MutterMonitor& mon,
    uint32_t width,
    uint32_t height,
    std::string& out_mode_id,
    const X11MutterMode** out_mode,
    double target_hz) {
  out_mode_id.clear();
  if (out_mode) *out_mode = nullptr;
  const double want_hz = (target_hz >= 15.0 && target_hz <= 240.0) ? target_hz : 60.0;
  double best_diff = 1e9;
  for (const auto& md : mon.modes) {
    if (md.width == width && md.height == height) {
      double diff = std::fabs(md.refresh - want_hz);
      if (out_mode_id.empty() || diff < best_diff) {
        out_mode_id = md.id;
        if (out_mode) *out_mode = &md;
        best_diff = diff;
      }
    }
  }
  return !out_mode_id.empty();
}

std::string X11MutterDisplayClient::current_or_preferred_mode_id(const X11MutterMonitor& mon) {
  for (const auto& md : mon.modes) {
    if (md.is_current) return md.id;
  }
  for (const auto& md : mon.modes) {
    if (md.is_preferred) return md.id;
  }
  return mon.modes.empty() ? std::string() : mon.modes[0].id;
}

std::vector<X11MutterApplyLogical> X11MutterDisplayClient::build_restore_layout(
    const X11MutterState& saved,
    const X11MutterState& current) {
  std::vector<X11MutterApplyLogical> layout;
  bool any_primary = false;

  auto find_mon = [](const X11MutterState& st, const std::string& conn) -> const X11MutterMonitor* {
    for (const auto& m : st.monitors) {
      if (m.connector == conn) return &m;
    }
    return nullptr;
  };

  for (const auto& slm : saved.logical_monitors) {
    X11MutterApplyLogical entry;
    entry.x = slm.x;
    entry.y = slm.y;
    entry.scale = slm.scale > 0.0 ? slm.scale : 1.0;
    entry.transform = slm.transform;
    entry.primary = slm.primary;

    for (const auto& conn : slm.connectors) {
      if (is_virtual_connector_name(conn)) continue;
      const X11MutterMonitor* cur_m = find_mon(current, conn);
      if (!cur_m || cur_m->modes.empty()) continue;

      std::string mode_id;
      if (const X11MutterMonitor* sav_m = find_mon(saved, conn)) {
        const std::string saved_id = current_or_preferred_mode_id(*sav_m);
        for (const auto& cm : cur_m->modes) {
          if (cm.id == saved_id) {
            mode_id = cm.id;
            break;
          }
        }
        if (mode_id.empty()) {
          for (const auto& sm : sav_m->modes) {
            if (sm.is_current || sm.is_preferred) {
              if (find_mode_for_size(*cur_m, sm.width, sm.height, mode_id)) break;
            }
          }
        }
      }
      if (mode_id.empty()) {
        mode_id = current_or_preferred_mode_id(*cur_m);
      }
      if (!mode_id.empty()) {
        entry.connector_modes.emplace_back(conn, mode_id);
      }
    }
    if (!entry.connector_modes.empty()) {
      if (entry.primary) any_primary = true;
      layout.push_back(std::move(entry));
    }
  }

  if (!layout.empty() && !any_primary) {
    layout[0].primary = true;
  }
  return layout;
}

bool X11MutterDisplayClient::restore_saved_state(const X11MutterState& saved) {
  for (int attempt = 0; attempt < 3; ++attempt) {
    X11MutterState cur;
    if (!get_current_state(cur)) return false;
    auto layout = build_restore_layout(saved, cur);
    if (layout.empty()) return false;
    if (apply_monitors_config(cur.serial, layout)) {
      return true;
    }
    ::usleep(120 * 1000);
  }
  return false;
}

bool X11MutterDisplayClient::evacuate_windows_via_gnome_overlay(
    const std::string& target_connector,
    uint32_t& out_moved,
    bool& out_unsupported) {
  out_moved = 0;
  out_unsupported = false;
  if (target_connector.empty() || !ensure_connected()) {
    out_unsupported = true;
    return false;
  }
  GError* err = nullptr;
  GVariant* res = g_dbus_connection_call_sync(
      conn_,
      kGnomePrivacyBus,
      kGnomePrivacyPath,
      kGnomePrivacyIface,
      "EvacuatePhysicalWindows",
      g_variant_new("(s)", target_connector.c_str()),
      G_VARIANT_TYPE("(bu)"),
      G_DBUS_CALL_FLAGS_NONE,
      1000,
      nullptr,
      &err);
  if (err || !res) {
    if (err) {
      const char* msg = err->message ? err->message : "";
      if (std::strstr(msg, "UnknownMethod") != nullptr ||
          std::strstr(msg, "ServiceUnknown") != nullptr ||
          std::strstr(msg, "NameHasNoOwner") != nullptr ||
          std::strstr(msg, "NoSuchObject") != nullptr) {
        out_unsupported = true;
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

std::string X11MutterDisplayClient::default_backup_path() {
  return ldq::linux_privacy::default_privacy_config_dir() + "/x11_display_backup.conf";
}

bool X11MutterDisplayClient::save_backup_file(const std::string& path, const X11MutterState& state) {
  if (path.empty() || state.logical_monitors.empty()) return false;
  std::error_code ec;
  std::filesystem::path p(path);
  if (p.has_parent_path()) {
    std::filesystem::create_directories(p.parent_path(), ec);
  }
  const std::string tmp = path + ".tmp";
  std::ofstream ofs(tmp, std::ios::trunc);
  if (!ofs.is_open()) return false;

  auto find_mode = [&](const std::string& conn) -> std::string {
    for (const auto& m : state.monitors) {
      if (m.connector == conn) return current_or_preferred_mode_id(m);
    }
    return {};
  };

  ofs << "VERSION 1\n";
  for (const auto& lm : state.logical_monitors) {
    std::vector<std::pair<std::string, std::string>> pairs;
    for (const auto& conn : lm.connectors) {
      if (is_virtual_connector_name(conn)) continue;
      std::string mid = find_mode(conn);
      if (!mid.empty()) pairs.emplace_back(conn, mid);
    }
    if (pairs.empty()) continue;
    ofs << "LOGICAL " << lm.x << ' ' << lm.y << ' ' << lm.scale << ' '
        << lm.transform << ' ' << (lm.primary ? 1 : 0) << ' ';
    for (size_t i = 0; i < pairs.size(); ++i) {
      if (i > 0) ofs << ',';
      ofs << pairs[i].first << '=' << pairs[i].second;
    }
    ofs << '\n';
  }
  ofs.flush();
  const bool ok = ofs.good();
  ofs.close();
  if (!ok) {
    std::filesystem::remove(tmp, ec);
    return false;
  }
  std::filesystem::rename(tmp, path, ec);
  return !ec;
}

bool X11MutterDisplayClient::remove_backup_file(const std::string& path) {
  if (path.empty()) return false;
  std::error_code ec;
  return std::filesystem::remove(path, ec);
}

bool X11MutterDisplayClient::restore_from_backup_file(const std::string& path) {
  std::ifstream ifs(path);
  if (!ifs.is_open()) return false;

  X11MutterState saved;
  std::string line;
  while (std::getline(ifs, line)) {
    if (line.rfind("LOGICAL ", 0) != 0) continue;
    std::istringstream iss(line.substr(8));
    X11MutterLogicalMonitor lm;
    int pri = 0;
    std::string pairs_str;
    if (!(iss >> lm.x >> lm.y >> lm.scale >> lm.transform >> pri >> pairs_str)) continue;
    lm.primary = (pri != 0);
    size_t pos = 0;
    while (pos < pairs_str.size()) {
      size_t comma = pairs_str.find(',', pos);
      std::string item = (comma == std::string::npos)
                             ? pairs_str.substr(pos)
                             : pairs_str.substr(pos, comma - pos);
      size_t eq = item.find('=');
      if (eq != std::string::npos && eq > 0 && eq + 1 < item.size()) {
        std::string conn = item.substr(0, eq);
        std::string mid = item.substr(eq + 1);
        lm.connectors.push_back(conn);
        X11MutterMonitor m;
        m.connector = conn;
        X11MutterMode md;
        md.id = mid;
        md.is_current = true;
        md.is_preferred = true;
        m.modes.push_back(std::move(md));
        saved.monitors.push_back(std::move(m));
      }
      if (comma == std::string::npos) break;
      pos = comma + 1;
    }
    if (!lm.connectors.empty()) {
      saved.logical_monitors.push_back(std::move(lm));
    }
  }
  ifs.close();
  if (saved.logical_monitors.empty()) {
    remove_backup_file(path);
    return false;
  }
  X11MutterDisplayClient client;
  const bool ok = client.restore_saved_state(saved);
  if (ok) {
    remove_backup_file(path);
  }
  return ok;
}

}  // namespace ldq::linux_streamer
