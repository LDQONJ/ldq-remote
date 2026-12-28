#include "privacy_config.hpp"

#include <cairo.h>
#include <gdk-pixbuf/gdk-pixbuf.h>
#include <gtk/gtk.h>
#include <pango/pangocairo.h>

#include <algorithm>
#include <cmath>
#include <csignal>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <fcntl.h>
#include <map>
#include <memory>
#include <string>
#include <sys/prctl.h>
#include <unistd.h>
#include <unordered_map>
#include <vector>

namespace {

using namespace ldq::linux_privacy;

constexpr double kPi = 3.14159265358979323846;

enum class CurtainModeOverride {
  Auto = 0,
  Black = 1,
  Screensaver = 2,
};

struct CachedImage {
  PrivacyFileStamp stamp{};
  GdkPixbuf* pixbuf = nullptr;

  ~CachedImage() {
    if (pixbuf) g_object_unref(pixbuf);
  }
};

struct CurtainWindowEntry {
  GtkWidget* window = nullptr;
  GtkWidget* area = nullptr;
  GdkMonitor* monitor = nullptr;
  GdkFrameClock* frame_clock = nullptr;
  gulong after_paint_handler = 0;
  int monitor_index = -1;
  std::string display_id;
  uint32_t phys_w = 0;
  uint32_t phys_h = 0;
  int scale_percent = 100;
  uint64_t drawn_token = 0;
  uint64_t committed_token = 0;
  int commit_count = 0;
  int last_alloc_w = 0;
  int last_alloc_h = 0;
  bool size_ok = false;
};

struct CurtainApp {
  std::string conf_path = default_privacy_conf_path();
  std::string virtual_conn;
  std::vector<PhysicalMonitorSpec> display_specs;
  CurtainModeOverride mode_override = CurtainModeOverride::Auto;
  bool visible = false;
  bool watch_stdin = false;
  int ack_fd = -1;
  uint64_t wait_token = 0;
  uint64_t acked_token = 0;

  PrivacyActiveConfig cfg{};
  PrivacyFileStamp conf_stamp{};
  std::unordered_map<std::string, std::unique_ptr<CachedImage>> image_cache;
  std::vector<std::unique_ptr<CurtainWindowEntry>> windows;
  std::string stdin_buf;
  guint reload_timer_id = 0;
  guint rebuild_timer_id = 0;
  guint ready_poll_timer_id = 0;
  guint stdin_watch_id = 0;
  bool quitting = false;
};

void maybe_send_ready_ack(CurtainApp& app);
void dump_curtain_state(const CurtainApp& app, const char* tag);
void on_window_after_paint(GdkFrameClock*, gpointer user_data);
void detach_frame_clock(CurtainWindowEntry& entry);
void ensure_ready_poll_timer(CurtainApp& app);
void stop_ready_poll_timer(CurtainApp& app);

CurtainApp* g_app = nullptr;

void on_sigterm(int) {
  if (g_app && !g_app->quitting) {
    g_app->quitting = true;
    gtk_main_quit();
  }
}

void draw_builtin_logo_screensaver(cairo_t* cr, double dst_w, double dst_h) {
  const double dw = std::max(1.0, dst_w);
  const double dh = std::max(1.0, dst_h);

  cairo_set_source_rgb(cr, 0.0, 0.0, 0.0);
  cairo_rectangle(cr, 0.0, 0.0, dw, dh);
  cairo_fill(cr);

  const double base_logo = 120.0;
  const double max_logo = std::min(dw, dh) * 0.34;
  const double logo_size = std::max(32.0, std::min(base_logo, max_logo));
  const double ratio = logo_size / 120.0;
  const double gap = 24.0 * ratio;
  const double font_px = 27.0 * ratio;

  PangoLayout* layout = pango_cairo_create_layout(cr);
  PangoFontDescription* desc = pango_font_description_new();
  pango_font_description_set_family(desc, "Sans");
  pango_font_description_set_weight(desc, PANGO_WEIGHT_NORMAL);
  pango_font_description_set_absolute_size(desc, font_px * PANGO_SCALE);
  pango_layout_set_font_description(layout, desc);
  pango_layout_set_text(layout, "LDQ远程接管中", -1);

  int text_w = 0;
  int text_h = 0;
  pango_layout_get_pixel_size(layout, &text_w, &text_h);

  const double group_h = logo_size + gap + static_cast<double>(text_h);
  const double top_y = std::max(0.0, (dh - group_h) * 0.48);
  const double logo_x = (dw - logo_size) * 0.5;
  const double logo_y = top_y;

  // White squircle logo matching docs/logo.svg (outer stroke omitted), Windows, and macOS.
  cairo_save(cr);
  cairo_set_antialias(cr, CAIRO_ANTIALIAS_BEST);
  cairo_translate(cr, logo_x, logo_y);
  cairo_scale(cr, logo_size / 100.0, logo_size / 100.0);

  cairo_new_path(cr);
  cairo_move_to(cr, 50.0, 0.0);
  cairo_curve_to(cr, 10.0, 0.0, 0.0, 10.0, 0.0, 50.0);
  cairo_curve_to(cr, 0.0, 90.0, 10.0, 100.0, 50.0, 100.0);
  cairo_curve_to(cr, 90.0, 100.0, 100.0, 90.0, 100.0, 50.0);
  cairo_curve_to(cr, 100.0, 10.0, 90.0, 0.0, 50.0, 0.0);
  cairo_close_path(cr);
  cairo_set_source_rgb(cr, 1.0, 1.0, 1.0);
  cairo_fill(cr);

  // Inner brand blue (#0078FF) monitor + "L" glyph.
  cairo_translate(cr, 50.0, 50.0);
  cairo_scale(cr, 1.3889, 1.3889);
  cairo_translate(cr, -54.0, -54.0);
  cairo_set_source_rgb(cr, 0.0, 120.0 / 255.0, 1.0);

  auto add_rounded_rect = [&](double rx, double ry, double rw, double rh, double rad) {
    const double r = std::min(rad, std::min(rw, rh) * 0.5);
    cairo_new_sub_path(cr);
    cairo_arc(cr, rx + rw - r, ry + r, r, -kPi * 0.5, 0.0);
    cairo_arc(cr, rx + rw - r, ry + rh - r, r, 0.0, kPi * 0.5);
    cairo_arc(cr, rx + r, ry + rh - r, r, kPi * 0.5, kPi);
    cairo_arc(cr, rx + r, ry + r, r, kPi, kPi * 1.5);
    cairo_close_path(cr);
  };

  cairo_new_path(cr);
  cairo_set_fill_rule(cr, CAIRO_FILL_RULE_EVEN_ODD);
  add_rounded_rect(29.72, 31.56, 48.56, 37.54, 5.85);
  add_rounded_rect(33.94, 35.78, 40.12, 29.10, 1.90);
  cairo_fill(cr);

  cairo_set_fill_rule(cr, CAIRO_FILL_RULE_WINDING);
  cairo_new_path(cr);
  cairo_move_to(cr, 48.56, 68.96);
  cairo_line_to(cr, 48.56, 69.84);
  cairo_curve_to(cr, 48.56, 71.88, 46.86, 72.90, 44.82, 72.90);
  cairo_line_to(cr, 43.87, 72.90);
  cairo_arc_negative(cr, 43.87, 74.67, 1.77, -kPi * 0.5, kPi * 0.5);
  cairo_line_to(cr, 64.13, 76.44);
  cairo_arc_negative(cr, 64.13, 74.67, 1.77, kPi * 0.5, -kPi * 0.5);
  cairo_line_to(cr, 63.18, 72.90);
  cairo_curve_to(cr, 61.14, 72.90, 59.44, 71.88, 59.44, 69.84);
  cairo_line_to(cr, 59.44, 68.96);
  cairo_close_path(cr);
  cairo_fill(cr);

  cairo_new_path(cr);
  cairo_move_to(cr, 48.36, 43.32);
  cairo_arc(cr, 50.47, 43.32, 2.11, kPi, 0.0);
  cairo_line_to(cr, 52.58, 54.82);
  cairo_arc_negative(cr, 52.98, 54.82, 0.40, kPi, kPi * 0.5);
  cairo_line_to(cr, 57.54, 55.22);
  cairo_arc(cr, 57.54, 57.33, 2.11, -kPi * 0.5, kPi * 0.5);
  cairo_line_to(cr, 49.58, 59.44);
  cairo_arc(cr, 49.58, 58.22, 1.22, kPi * 0.5, kPi);
  cairo_close_path(cr);
  cairo_fill(cr);
  cairo_restore(cr);

  cairo_set_source_rgb(cr, 1.0, 1.0, 1.0);
  cairo_move_to(cr, (dw - static_cast<double>(text_w)) * 0.5, logo_y + logo_size + gap);
  pango_cairo_show_layout(cr, layout);

  pango_font_description_free(desc);
  g_object_unref(layout);
}

GdkPixbuf* load_cached_pixbuf(CurtainApp& app, const std::string& path) {
  if (path.empty()) return nullptr;
  const PrivacyFileStamp st = stat_privacy_file(path);
  if (!st.exists || st.size == 0) {
    app.image_cache.erase(path);
    return nullptr;
  }
  auto it = app.image_cache.find(path);
  if (it != app.image_cache.end() && it->second && it->second->stamp == st) {
    return it->second->pixbuf;
  }
  GError* err = nullptr;
  GdkPixbuf* raw = gdk_pixbuf_new_from_file(path.c_str(), &err);
  if (!raw || err) {
    std::fprintf(stderr, "[privacy-curtain] failed to load image %s: %s\n",
                 path.c_str(), err ? err->message : "unknown");
    std::fflush(stderr);
    if (err) g_error_free(err);
    if (raw) g_object_unref(raw);
    app.image_cache.erase(path);
    return nullptr;
  }
  GdkPixbuf* oriented = gdk_pixbuf_apply_embedded_orientation(raw);
  g_object_unref(raw);
  auto entry = std::make_unique<CachedImage>();
  entry->stamp = st;
  entry->pixbuf = oriented;
  GdkPixbuf* ret = entry->pixbuf;
  app.image_cache[path] = std::move(entry);
  return ret;
}

bool effective_screensaver_mode(const CurtainApp& app) {
  switch (app.mode_override) {
    case CurtainModeOverride::Black:
      return false;
    case CurtainModeOverride::Screensaver:
      return true;
    case CurtainModeOverride::Auto:
    default:
      return app.cfg.screensaver_mode;
  }
}

gboolean on_curtain_draw(GtkWidget* widget, cairo_t* cr, gpointer user_data) {
  auto* entry = static_cast<CurtainWindowEntry*>(user_data);
  if (!g_app || !entry) return FALSE;

  GtkAllocation alloc{};
  gtk_widget_get_allocation(widget, &alloc);
  const double w = std::max(1.0, static_cast<double>(alloc.width));
  const double h = std::max(1.0, static_cast<double>(alloc.height));
  entry->last_alloc_w = alloc.width;
  entry->last_alloc_h = alloc.height;
  const double exp_sc = std::max(1.0, static_cast<double>(entry->scale_percent) / 100.0);
  const double exp_w = entry->phys_w > 0 ? (static_cast<double>(entry->phys_w) / exp_sc) : w;
  const double exp_h = entry->phys_h > 0 ? (static_cast<double>(entry->phys_h) / exp_sc) : h;
  const bool orient_ok =
      (entry->phys_w == 0 || entry->phys_h == 0 || entry->phys_w == entry->phys_h) ||
      ((alloc.height > alloc.width) == (entry->phys_h > entry->phys_w));
  entry->size_ok = orient_ok && (w >= exp_w * 0.85 && h >= exp_h * 0.85);
  if (g_app->wait_token != 0 && entry->size_ok && entry->drawn_token != g_app->wait_token) {
    entry->drawn_token = g_app->wait_token;
    entry->commit_count = 0;
  }

  cairo_set_source_rgb(cr, 0.0, 0.0, 0.0);
  cairo_rectangle(cr, 0.0, 0.0, w, h);
  cairo_fill(cr);

  if (!effective_screensaver_mode(*g_app)) {
    return TRUE;
  }

  const PrivacyDisplayConfig dcfg = resolve_display_privacy_config(g_app->cfg, entry->display_id);
  GdkPixbuf* pb = (!dcfg.image_path.empty() && dcfg.selected_id != "builtin-logo")
                      ? load_cached_pixbuf(*g_app, dcfg.image_path)
                      : nullptr;
  if (pb) {
    const double src_w = std::max(1.0, static_cast<double>(gdk_pixbuf_get_width(pb)));
    const double src_h = std::max(1.0, static_cast<double>(gdk_pixbuf_get_height(pb)));
    const bool use_spec_px =
        entry->phys_w > 0 && entry->phys_h > 0 &&
        ((entry->phys_w == entry->phys_h) || ((h > w) == (entry->phys_h > entry->phys_w)));
    const double dst_px_w = use_spec_px ? static_cast<double>(entry->phys_w) : w;
    const double dst_px_h = use_spec_px ? static_cast<double>(entry->phys_h) : h;
    const PrivacyRect px_rect = compute_privacy_fit_rect(
        dst_px_w, dst_px_h, src_w, src_h,
        dcfg.fit_mode, dcfg.cover_offset_x, dcfg.cover_offset_y);
    const double sx_to_alloc = w / dst_px_w;
    const double sy_to_alloc = h / dst_px_h;
    const double draw_x = px_rect.x * sx_to_alloc;
    const double draw_y = px_rect.y * sy_to_alloc;
    const double draw_w = std::max(1.0, px_rect.w * sx_to_alloc);
    const double draw_h = std::max(1.0, px_rect.h * sy_to_alloc);

    cairo_save(cr);
    cairo_rectangle(cr, 0.0, 0.0, w, h);
    cairo_clip(cr);
    cairo_translate(cr, draw_x, draw_y);
    cairo_scale(cr, draw_w / src_w, draw_h / src_h);
    gdk_cairo_set_source_pixbuf(cr, pb, 0.0, 0.0);
    cairo_pattern_set_filter(cairo_get_source(cr), CAIRO_FILTER_BILINEAR);
    cairo_paint(cr);
    cairo_restore(cr);
    return TRUE;
  }

  draw_builtin_logo_screensaver(cr, w, h);
  return TRUE;
}

void detach_frame_clock(CurtainWindowEntry& entry) {
  if (entry.frame_clock && entry.after_paint_handler != 0) {
    g_signal_handler_disconnect(entry.frame_clock, entry.after_paint_handler);
  }
  entry.after_paint_handler = 0;
  entry.frame_clock = nullptr;
}

void maybe_attach_frame_clock(CurtainWindowEntry& entry) {
  if (entry.frame_clock || !entry.window) return;
  GdkFrameClock* fc = gtk_widget_get_frame_clock(entry.window);
  if (!fc) return;
  entry.frame_clock = fc;
  entry.after_paint_handler =
      g_signal_connect(fc, "after-paint", G_CALLBACK(on_window_after_paint), &entry);
}

void dump_curtain_state(const CurtainApp& app, const char* tag) {
  std::printf("[privacy-curtain] dump(%s) vis=%d tok=%llu acked=%llu specs=%zu wins=%zu\n",
              tag ? tag : "-", app.visible ? 1 : 0,
              static_cast<unsigned long long>(app.wait_token),
              static_cast<unsigned long long>(app.acked_token),
              app.display_specs.size(), app.windows.size());
  for (const auto& w : app.windows) {
    if (!w) continue;
    GdkWindow* gw = w->window ? gtk_widget_get_window(w->window) : nullptr;
    unsigned st = gw ? static_cast<unsigned>(gdk_window_get_state(gw)) : 0U;
    std::printf("[privacy-curtain]   win disp=%s idx=%d alloc=%dx%d phys=%ux%u scale=%d%% ok=%d dtok=%llu ctok=%llu commits=%d state=0x%x\n",
                w->display_id.c_str(), w->monitor_index, w->last_alloc_w, w->last_alloc_h,
                w->phys_w, w->phys_h, w->scale_percent, w->size_ok ? 1 : 0,
                static_cast<unsigned long long>(w->drawn_token),
                static_cast<unsigned long long>(w->committed_token),
                w->commit_count, st);
  }
  std::fflush(stdout);
}

void stop_ready_poll_timer(CurtainApp& app) {
  if (app.ready_poll_timer_id != 0) {
    g_source_remove(app.ready_poll_timer_id);
    app.ready_poll_timer_id = 0;
  }
}

gboolean on_ready_poll_timer(gpointer) {
  if (!g_app || !g_app->visible || g_app->wait_token == 0 || g_app->acked_token == g_app->wait_token) {
    if (g_app) g_app->ready_poll_timer_id = 0;
    return G_SOURCE_REMOVE;
  }
  GdkDisplay* dpy = gdk_display_get_default();
  GdkScreen* screen = dpy ? gdk_display_get_default_screen(dpy) : nullptr;
  for (const auto& w : g_app->windows) {
    if (!w || !w->window) continue;
    if (!w->size_ok && screen && w->monitor_index >= 0) {
      gtk_window_fullscreen_on_monitor(GTK_WINDOW(w->window), screen, w->monitor_index);
    }
    if (GdkWindow* gw = gtk_widget_get_window(w->window)) {
      gdk_window_raise(gw);
    }
    if (w->area && (!w->size_ok || w->committed_token != g_app->wait_token || w->commit_count < 2)) {
      gtk_widget_queue_draw(w->area);
    }
  }
  maybe_send_ready_ack(*g_app);
  if (g_app->acked_token == g_app->wait_token) {
    g_app->ready_poll_timer_id = 0;
    return G_SOURCE_REMOVE;
  }
  return G_SOURCE_CONTINUE;
}

void ensure_ready_poll_timer(CurtainApp& app) {
  if (app.ready_poll_timer_id != 0) return;
  app.ready_poll_timer_id = g_timeout_add(120, on_ready_poll_timer, nullptr);
}

void maybe_send_ready_ack(CurtainApp& app) {
  if (app.ack_fd < 0 || app.wait_token == 0 || app.acked_token == app.wait_token) return;
  const size_t expected = app.display_specs.empty() ? 1 : app.display_specs.size();
  if (app.windows.size() < expected) return;
  for (const auto& w : app.windows) {
    if (!w || !w->size_ok || w->committed_token != app.wait_token || w->commit_count < 2) {
      return;
    }
  }
  app.acked_token = app.wait_token;
  stop_ready_poll_timer(app);
  for (const auto& w : app.windows) {
    if (!w) continue;
    GdkWindow* gw = w->window ? gtk_widget_get_window(w->window) : nullptr;
    unsigned st = gw ? static_cast<unsigned>(gdk_window_get_state(gw)) : 0U;
    std::printf("[privacy-curtain] window ready disp=%s idx=%d alloc=%dx%d phys=%ux%u scale=%d%% state=0x%x commits=%d\n",
                w->display_id.c_str(), w->monitor_index, w->last_alloc_w, w->last_alloc_h,
                w->phys_w, w->phys_h, w->scale_percent, st, w->commit_count);
  }
  char msg[128]{};
  int n = std::snprintf(msg, sizeof(msg), "READY %llu %zu\n",
                        static_cast<unsigned long long>(app.wait_token), app.windows.size());
  if (n > 0) {
    ssize_t wr = ::write(app.ack_fd, msg, static_cast<size_t>(n));
    (void)wr;
  }
  std::printf("[privacy-curtain] confirmed fullscreen commit token=%llu monitors=%zu\n",
              static_cast<unsigned long long>(app.wait_token), app.windows.size());
  std::fflush(stdout);
}

void on_window_after_paint(GdkFrameClock*, gpointer user_data) {
  auto* entry = static_cast<CurtainWindowEntry*>(user_data);
  if (!g_app || !entry || !g_app->visible) return;
  if (g_app->wait_token == 0 || entry->drawn_token != g_app->wait_token || !entry->size_ok) {
    return;
  }
  if (entry->committed_token != g_app->wait_token) {
    entry->committed_token = g_app->wait_token;
    entry->commit_count = 1;
  } else if (entry->commit_count < 2) {
    ++entry->commit_count;
  }
  if (entry->commit_count < 2) {
    // Ask Mutter to raise the curtain window above any newly migrated window before the
    // second Wayland frame-callback commit completes.
    if (entry->window) {
      if (GdkWindow* gw = gtk_widget_get_window(entry->window)) {
        gdk_window_raise(gw);
      }
    }
    if (entry->area) gtk_widget_queue_draw(entry->area);
    return;
  }
  maybe_send_ready_ack(*g_app);
}

void on_curtain_realize(GtkWidget* widget, gpointer user_data) {
  auto* entry = static_cast<CurtainWindowEntry*>(user_data);
  if (entry && widget == entry->window) {
    maybe_attach_frame_clock(*entry);
  }
  GdkWindow* gw = gtk_widget_get_window(widget);
  if (!gw) return;
  GdkDisplay* dpy = gdk_window_get_display(gw);
  GdkCursor* blank = gdk_cursor_new_for_display(dpy, GDK_BLANK_CURSOR);
  if (blank) {
    gdk_window_set_cursor(gw, blank);
    g_object_unref(blank);
  }
}

void reload_config_if_changed(CurtainApp& app, bool force) {
  const PrivacyFileStamp st = stat_privacy_file(app.conf_path);
  const PrivacyFileStamp jst = stat_privacy_file(sibling_settings_json_path(app.conf_path));
  const bool changed = force || (st != app.conf_stamp);
  if (!changed && st.exists) return;
  // Also reload when privacy_active.conf doesn't exist yet and privacy_settings.json changed.
  static PrivacyFileStamp last_json_stamp{};
  if (!force && !st.exists && jst == last_json_stamp) return;
  last_json_stamp = jst;
  app.conf_stamp = st;
  app.cfg = load_privacy_active_config(app.conf_path);
  if (effective_screensaver_mode(app)) {
    // Pre-decode images before physical outputs are attached so the curtain maps instantly.
    if (!app.cfg.image_path.empty() && app.cfg.selected_id != "builtin-logo") {
      (void)load_cached_pixbuf(app, app.cfg.image_path);
    }
    for (const auto& kv : app.cfg.display_configs) {
      if (!kv.second.image_path.empty() && kv.second.selected_id != "builtin-logo") {
        (void)load_cached_pixbuf(app, kv.second.image_path);
      }
    }
  }
  for (const auto& w : app.windows) {
    if (w->area) {
      gtk_widget_queue_draw(w->area);
    }
  }
}

void destroy_all_windows(CurtainApp& app) {
  for (auto& entry : app.windows) {
    if (entry) detach_frame_clock(*entry);
    if (entry->window) {
      gtk_widget_destroy(entry->window);
      entry->window = nullptr;
      entry->area = nullptr;
    }
  }
  app.windows.clear();
}

const PhysicalMonitorSpec* match_gdk_monitor_to_spec(
    const CurtainApp& app,
    const std::string& mfg,
    const std::string& model,
    const GdkRectangle& geom,
    std::vector<bool>& used) {
  if (app.display_specs.empty()) return nullptr;
  const std::string mfg_t = to_lower_ascii(trim_ascii(mfg));
  const std::string model_t = to_lower_ascii(trim_ascii(model));

  // Pass 1: match vendor + product (breaking ties by closest x/y origin).
  int best_idx = -1;
  int64_t best_dist = 0;
  for (size_t i = 0; i < app.display_specs.size(); ++i) {
    if (used[i]) continue;
    const auto& sp = app.display_specs[i];
    if (!mfg_t.empty() && !model_t.empty() &&
        to_lower_ascii(trim_ascii(sp.vendor)) == mfg_t &&
        to_lower_ascii(trim_ascii(sp.product)) == model_t) {
      const int64_t dx = static_cast<int64_t>(sp.x) - geom.x;
      const int64_t dy = static_cast<int64_t>(sp.y) - geom.y;
      const int64_t d2 = dx * dx + dy * dy;
      if (best_idx < 0 || d2 < best_dist) {
        best_idx = static_cast<int>(i);
        best_dist = d2;
      }
    }
  }
  if (best_idx >= 0) {
    used[best_idx] = true;
    return &app.display_specs[best_idx];
  }

  // Pass 2: match exact (x, y) logical position.
  for (size_t i = 0; i < app.display_specs.size(); ++i) {
    if (used[i]) continue;
    const auto& sp = app.display_specs[i];
    if (sp.x == geom.x && sp.y == geom.y) {
      used[i] = true;
      return &app.display_specs[i];
    }
  }

  // Pass 3: match product only.
  if (!model_t.empty()) {
    for (size_t i = 0; i < app.display_specs.size(); ++i) {
      if (used[i]) continue;
      const auto& sp = app.display_specs[i];
      if (to_lower_ascii(trim_ascii(sp.product)) == model_t) {
        used[i] = true;
        return &app.display_specs[i];
      }
    }
  }
  return nullptr;
}

void rebuild_curtain_windows(CurtainApp& app) {
  if (!app.visible) {
    destroy_all_windows(app);
    return;
  }

  GdkDisplay* dpy = gdk_display_get_default();
  if (!dpy) return;
  GdkScreen* screen = gdk_display_get_default_screen(dpy);
  const int n_mons = gdk_display_get_n_monitors(dpy);

  std::vector<bool> used_specs(app.display_specs.size(), false);
  struct TargetMon {
    GdkMonitor* mon = nullptr;
    int idx = 0;
    std::string display_id;
    uint32_t phys_w = 0;
    uint32_t phys_h = 0;
    int scale_pct = 100;
  };
  std::vector<TargetMon> targets;

  for (int i = 0; i < n_mons; ++i) {
    GdkMonitor* mon = gdk_display_get_monitor(dpy, i);
    if (!mon) continue;
    const char* mfg_c = gdk_monitor_get_manufacturer(mon);
    const char* model_c = gdk_monitor_get_model(mon);
    const std::string mfg = mfg_c ? mfg_c : "";
    const std::string model = model_c ? model_c : "";
    GdkRectangle geom{};
    gdk_monitor_get_geometry(mon, &geom);
    const int scale = std::max(1, gdk_monitor_get_scale_factor(mon));

    // Never cover a virtual display (Meta-0 / MetaVendor / Virtual remote monitor).
    if (is_virtual_monitor_fields("", mfg, model)) {
      continue;
    }

    const PhysicalMonitorSpec* sp = match_gdk_monitor_to_spec(app, mfg, model, geom, used_specs);
    // When explicit physical specs were supplied (e.g. Mutter backend), refuse to cover
    // an unmatched output so a newly added virtual monitor can never be accidentally blanked.
    if (!app.display_specs.empty() && !sp) {
      continue;
    }

    TargetMon tm;
    tm.mon = mon;
    tm.idx = i;
    if (sp) {
      tm.display_id = sp->connector;
      tm.phys_w = sp->phys_w;
      tm.phys_h = sp->phys_h;
      tm.scale_pct = sp->scale_percent;
    } else {
      tm.display_id = !model.empty() ? model : ("monitor-" + std::to_string(i));
      tm.phys_w = static_cast<uint32_t>(std::max(1, geom.width * scale));
      tm.phys_h = static_cast<uint32_t>(std::max(1, geom.height * scale));
      tm.scale_pct = scale * 100;
    }
    targets.push_back(std::move(tm));
  }

  // Incrementally reconcile curtain windows by GdkMonitor* so adding/removing one monitor
  // never destroys and recreates an already-painted curtain window on another monitor.
  std::vector<std::unique_ptr<CurtainWindowEntry>> next_windows;
  next_windows.reserve(targets.size());
  std::vector<bool> old_used(app.windows.size(), false);
  bool changed = false;

  for (const auto& t : targets) {
    int reuse_idx = -1;
    for (size_t j = 0; j < app.windows.size(); ++j) {
      if (old_used[j]) continue;
      if (app.windows[j]->monitor == t.mon) {
        reuse_idx = static_cast<int>(j);
        break;
      }
    }
    if (reuse_idx >= 0) {
      old_used[reuse_idx] = true;
      auto& existing = app.windows[reuse_idx];
      existing->monitor_index = t.idx;
      existing->display_id = t.display_id;
      existing->phys_w = t.phys_w;
      existing->phys_h = t.phys_h;
      existing->scale_percent = t.scale_pct;
      if (existing->area) {
        gtk_widget_queue_draw(existing->area);
      }
      next_windows.push_back(std::move(existing));
      continue;
    }

    changed = true;
    auto entry = std::make_unique<CurtainWindowEntry>();
    entry->monitor = t.mon;
    entry->monitor_index = t.idx;
    entry->display_id = t.display_id;
    entry->phys_w = t.phys_w;
    entry->phys_h = t.phys_h;
    entry->scale_percent = t.scale_pct;
    entry->drawn_token = 0;
    entry->committed_token = 0;
    entry->commit_count = 0;
    entry->size_ok = false;

    GtkWidget* win = gtk_window_new(GTK_WINDOW_TOPLEVEL);
    gtk_window_set_title(GTK_WINDOW(win), "LDQ Privacy Curtain");
    gtk_window_set_decorated(GTK_WINDOW(win), FALSE);
    gtk_window_set_skip_taskbar_hint(GTK_WINDOW(win), TRUE);
    gtk_window_set_skip_pager_hint(GTK_WINDOW(win), TRUE);
    gtk_window_set_keep_above(GTK_WINDOW(win), TRUE);
    gtk_window_stick(GTK_WINDOW(win));
    gtk_window_set_accept_focus(GTK_WINDOW(win), FALSE);
    gtk_window_set_focus_on_map(GTK_WINDOW(win), FALSE);
    gtk_widget_set_app_paintable(win, TRUE);

    GtkCssProvider* css = gtk_css_provider_new();
    gtk_css_provider_load_from_data(css, "window { background-color: #000000; }", -1, nullptr);
    gtk_style_context_add_provider(gtk_widget_get_style_context(win),
                                   GTK_STYLE_PROVIDER(css), GTK_STYLE_PROVIDER_PRIORITY_APPLICATION);
    g_object_unref(css);

    GtkWidget* area = gtk_drawing_area_new();
    gtk_container_add(GTK_CONTAINER(win), area);
    g_signal_connect(area, "draw", G_CALLBACK(on_curtain_draw), entry.get());
    g_signal_connect(win, "realize", G_CALLBACK(on_curtain_realize), entry.get());
    g_signal_connect(area, "realize", G_CALLBACK(on_curtain_realize), nullptr);

    entry->window = win;
    entry->area = area;
    GdkRectangle mgeom{};
    gdk_monitor_get_geometry(t.mon, &mgeom);
    gtk_window_move(GTK_WINDOW(win), mgeom.x, mgeom.y);
    gtk_window_set_default_size(GTK_WINDOW(win), std::max(1, mgeom.width), std::max(1, mgeom.height));
    gtk_window_fullscreen_on_monitor(GTK_WINDOW(win), screen, t.idx);
    gtk_widget_show_all(win);
    maybe_attach_frame_clock(*entry);
    next_windows.push_back(std::move(entry));
  }

  for (size_t j = 0; j < app.windows.size(); ++j) {
    if (!old_used[j] && app.windows[j] && app.windows[j]->window) {
      changed = true;
      detach_frame_clock(*app.windows[j]);
      gtk_widget_destroy(app.windows[j]->window);
      app.windows[j]->window = nullptr;
      app.windows[j]->area = nullptr;
    }
  }
  app.windows = std::move(next_windows);

  if (changed) {
    std::printf("[privacy-curtain] active on %zu physical monitor(s) (mode=%s)\n",
                app.windows.size(), effective_screensaver_mode(app) ? "screensaver" : "black");
    std::fflush(stdout);
  }
}

void schedule_rebuild(CurtainApp& app) {
  if (!app.visible) return;
  if (app.rebuild_timer_id != 0) {
    g_source_remove(app.rebuild_timer_id);
    app.rebuild_timer_id = 0;
  }
  // Map curtains immediately when physical wl_outputs appear to minimize desktop flash.
  rebuild_curtain_windows(app);
}

void on_monitors_changed_cb(gpointer, gpointer) {
  if (g_app) schedule_rebuild(*g_app);
}

void on_monitor_event_cb(GdkDisplay*, GdkMonitor*, gpointer) {
  if (g_app) schedule_rebuild(*g_app);
}

gboolean on_reload_timer(gpointer) {
  if (!g_app) return G_SOURCE_REMOVE;
  if (g_app->visible) {
    reload_config_if_changed(*g_app, false);
  }
  return G_SOURCE_CONTINUE;
}

void handle_command(CurtainApp& app, const std::string& raw_line) {
  std::string line = raw_line;
  if (!line.empty() && line.back() == '\r') line.pop_back();
  if (line.empty()) return;

  if (line.rfind("CONFIG ", 0) == 0) {
    const std::string p = trim_ascii(line.substr(7));
    if (!p.empty()) {
      app.conf_path = p;
      reload_config_if_changed(app, true);
    }
  } else if (line.rfind("VIRTUAL ", 0) == 0) {
    const std::string v = trim_ascii(line.substr(8));
    app.virtual_conn = (v == "-") ? "" : v;
  } else if (line == "CLEAR_DISPLAYS") {
    app.display_specs.clear();
  } else if (line.rfind("DISPLAY ", 0) == 0) {
    PhysicalMonitorSpec sp{};
    if (PhysicalMonitorSpec::parse(line.substr(8), sp)) {
      app.display_specs.push_back(std::move(sp));
    }
  } else if (line.rfind("MODE ", 0) == 0) {
    const std::string m = to_lower_ascii(trim_ascii(line.substr(5)));
    if (m == "black" || m == "off") {
      app.mode_override = CurtainModeOverride::Black;
    } else if (m == "screensaver") {
      app.mode_override = CurtainModeOverride::Screensaver;
    } else {
      app.mode_override = CurtainModeOverride::Auto;
    }
  } else if (line.rfind("WAIT_READY ", 0) == 0) {
    app.wait_token = std::strtoull(line.c_str() + 11, nullptr, 10);
    app.acked_token = 0;
    for (const auto& w : app.windows) {
      if (w) {
        w->drawn_token = 0;
        w->committed_token = 0;
        w->commit_count = 0;
        if (w->area) gtk_widget_queue_draw(w->area);
      }
    }
    ensure_ready_poll_timer(app);
    maybe_send_ready_ack(app);
  } else if (line == "DUMP") {
    dump_curtain_state(app, "cmd");
  } else if (line == "APPLY") {
    app.visible = true;
    reload_config_if_changed(app, true);
    rebuild_curtain_windows(app);
    if (app.wait_token != 0 && app.acked_token != app.wait_token) {
      ensure_ready_poll_timer(app);
    }
  } else if (line == "HIDE") {
    app.visible = false;
    app.wait_token = 0;
    app.acked_token = 0;
    stop_ready_poll_timer(app);
    if (app.rebuild_timer_id != 0) {
      g_source_remove(app.rebuild_timer_id);
      app.rebuild_timer_id = 0;
    }
    destroy_all_windows(app);
    std::printf("[privacy-curtain] hidden\n");
    std::fflush(stdout);
  } else if (line == "QUIT") {
    app.visible = false;
    destroy_all_windows(app);
    if (!app.quitting) {
      app.quitting = true;
      gtk_main_quit();
    }
  }
}

gboolean on_stdin_readable(GIOChannel*, GIOCondition cond, gpointer) {
  if (!g_app) return G_SOURCE_REMOVE;
  if ((cond & (G_IO_HUP | G_IO_ERR | G_IO_NVAL)) != 0) {
    g_app->stdin_watch_id = 0;
    g_app->visible = false;
    destroy_all_windows(*g_app);
    if (!g_app->quitting) {
      g_app->quitting = true;
      gtk_main_quit();
    }
    return G_SOURCE_REMOVE;
  }

  char buf[4096];
  while (true) {
    ssize_t n = ::read(STDIN_FILENO, buf, sizeof(buf));
    if (n > 0) {
      g_app->stdin_buf.append(buf, static_cast<size_t>(n));
      size_t nl = 0;
      while ((nl = g_app->stdin_buf.find('\n')) != std::string::npos) {
        std::string cmd = g_app->stdin_buf.substr(0, nl);
        g_app->stdin_buf.erase(0, nl + 1);
        handle_command(*g_app, cmd);
        if (g_app->quitting) {
          g_app->stdin_watch_id = 0;
          return G_SOURCE_REMOVE;
        }
      }
      continue;
    }
    if (n == 0) {
      g_app->stdin_watch_id = 0;
      g_app->visible = false;
      destroy_all_windows(*g_app);
      if (!g_app->quitting) {
        g_app->quitting = true;
        gtk_main_quit();
      }
      return G_SOURCE_REMOVE;
    }
    if (errno == EAGAIN || errno == EWOULDBLOCK) {
      break;
    }
    if (errno == EINTR) {
      continue;
    }
    g_app->stdin_watch_id = 0;
    g_app->visible = false;
    destroy_all_windows(*g_app);
    if (!g_app->quitting) {
      g_app->quitting = true;
      gtk_main_quit();
    }
    return G_SOURCE_REMOVE;
  }
  return G_SOURCE_CONTINUE;
}

}  // namespace

int main(int argc, char** argv) {
  CurtainApp app;
  g_app = &app;

  bool start_visible = false;
  for (int i = 1; i < argc; ++i) {
    std::string arg(argv[i]);
    if (arg == "--watch-stdin") {
      app.watch_stdin = true;
    } else if (arg == "--ack-fd" && i + 1 < argc) {
      app.ack_fd = std::atoi(argv[++i]);
    } else if (arg == "--conf" && i + 1 < argc) {
      app.conf_path = argv[++i];
    } else if (arg == "--mode" && i + 1 < argc) {
      const std::string m = to_lower_ascii(argv[++i]);
      if (m == "black" || m == "off") {
        app.mode_override = CurtainModeOverride::Black;
      } else if (m == "screensaver") {
        app.mode_override = CurtainModeOverride::Screensaver;
      } else {
        app.mode_override = CurtainModeOverride::Auto;
      }
    } else if (arg == "--show") {
      start_visible = true;
    }
  }

  if (app.watch_stdin) {
    ::prctl(PR_SET_PDEATHSIG, SIGTERM);
    // Guard against parent already dying between fork() and prctl().
    if (::getppid() == 1) {
      return 0;
    }
  }

  std::signal(SIGINT, on_sigterm);
  std::signal(SIGTERM, on_sigterm);

  if (!gtk_init_check(&argc, &argv)) {
    std::fprintf(stderr, "[privacy-curtain] failed to initialize GTK display\n");
    std::fflush(stderr);
    return 1;
  }

  GdkDisplay* dpy = gdk_display_get_default();
  GdkScreen* screen = gdk_display_get_default_screen(dpy);
  g_signal_connect(screen, "monitors-changed", G_CALLBACK(on_monitors_changed_cb), nullptr);
  g_signal_connect(dpy, "monitor-added", G_CALLBACK(on_monitor_event_cb), nullptr);
  g_signal_connect(dpy, "monitor-removed", G_CALLBACK(on_monitor_event_cb), nullptr);

  if (app.watch_stdin) {
    int flags = ::fcntl(STDIN_FILENO, F_GETFL, 0);
    if (flags >= 0) {
      (void)::fcntl(STDIN_FILENO, F_SETFL, flags | O_NONBLOCK);
    }
    GIOChannel* ch = g_io_channel_unix_new(STDIN_FILENO);
    g_io_channel_set_encoding(ch, nullptr, nullptr);
    g_io_channel_set_buffered(ch, FALSE);
    app.stdin_watch_id = g_io_add_watch(
        ch, static_cast<GIOCondition>(G_IO_IN | G_IO_HUP | G_IO_ERR | G_IO_NVAL),
        on_stdin_readable, nullptr);
    g_io_channel_unref(ch);
  }

  app.reload_timer_id = g_timeout_add(500, on_reload_timer, nullptr);
  reload_config_if_changed(app, true);

  if (start_visible) {
    app.visible = true;
    rebuild_curtain_windows(app);
  }

  gtk_main();

  if (app.reload_timer_id != 0) g_source_remove(app.reload_timer_id);
  if (app.rebuild_timer_id != 0) g_source_remove(app.rebuild_timer_id);
  stop_ready_poll_timer(app);
  if (app.stdin_watch_id != 0) g_source_remove(app.stdin_watch_id);
  destroy_all_windows(app);
  app.image_cache.clear();
  if (app.ack_fd >= 0) {
    ::close(app.ack_fd);
    app.ack_fd = -1;
  }
  g_app = nullptr;
  return 0;
}
