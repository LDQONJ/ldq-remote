#include "hud_panel.hpp"

#include "svg_icons_cairo.hpp"
#include "window_prefs.hpp"

#include <gdk/gdkkeysyms.h>

#include <algorithm>
#include <cmath>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <memory>

namespace ldq_viewer {
namespace {

struct ClickClosure {
  std::function<void()> fn;
};

void onBtnClicked(GtkWidget*, gpointer data) {
  auto* c = static_cast<ClickClosure*>(data);
  if (c && c->fn) c->fn();
}

void destroyClickClosure(gpointer data, GClosure*) {
  delete static_cast<ClickClosure*>(data);
}

void connectClicked(GtkWidget* btn, std::function<void()> fn) {
  auto* c = new ClickClosure{std::move(fn)};
  g_signal_connect_data(btn, "clicked", G_CALLBACK(onBtnClicked), c, destroyClickClosure, static_cast<GConnectFlags>(0));
}

void parseHexRgb(const std::string& hex, double& r, double& g, double& b) {
  unsigned int val = 0xF4F4F5;
  if (!hex.empty()) {
    const char* s = (hex[0] == '#') ? hex.c_str() + 1 : hex.c_str();
    val = static_cast<unsigned int>(std::strtoul(s, nullptr, 16));
  }
  r = static_cast<double>((val >> 16) & 0xFFU) / 255.0;
  g = static_cast<double>((val >> 8) & 0xFFU) / 255.0;
  b = static_cast<double>(val & 0xFFU) / 255.0;
}

void cairoRoundedRect(cairo_t* cr, double x, double y, double w, double h, double r) {
  const double rad = std::min(r, std::min(w, h) * 0.5);
  constexpr double kPi = 3.14159265358979323846;
  cairo_new_sub_path(cr);
  cairo_arc(cr, x + w - rad, y + rad, rad, -kPi * 0.5, 0.0);
  cairo_arc(cr, x + w - rad, y + h - rad, rad, 0.0, kPi * 0.5);
  cairo_arc(cr, x + rad, y + h - rad, rad, kPi * 0.5, kPi);
  cairo_arc(cr, x + rad, y + rad, rad, kPi, kPi * 1.5);
  cairo_close_path(cr);
}

struct SvgDrawState {
  const SvgStrokeIconSpec* spec = nullptr;
  double r = 1.0, g = 1.0, b = 1.0, a = 1.0;
};

gboolean onSvgDraw(GtkWidget* w, cairo_t* cr, gpointer data) {
  auto* st = static_cast<SvgDrawState*>(data);
  if (!st || !st->spec) return FALSE;
  const int allocW = gtk_widget_get_allocated_width(w);
  const int allocH = gtk_widget_get_allocated_height(w);
  const double sz = static_cast<double>(std::min(allocW, allocH));
  const double ox = (static_cast<double>(allocW) - sz) * 0.5;
  const double oy = (static_cast<double>(allocH) - sz) * 0.5;
  svg_cairo::drawSvgIcon(cr, *st->spec, ox, oy, sz, st->r, st->g, st->b, st->a);
  return FALSE;
}

struct ChevronDrawState {
  int dir = 1;  // 0=Left, 1=Right, 2=Down
  double r = 0.5, g = 0.5, b = 0.5;
};

gboolean onChevronDraw(GtkWidget* w, cairo_t* cr, gpointer data) {
  auto* st = static_cast<ChevronDrawState*>(data);
  if (!st) return FALSE;
  const double aw = static_cast<double>(gtk_widget_get_allocated_width(w));
  const double ah = static_cast<double>(gtk_widget_get_allocated_height(w));
  const double cx = aw * 0.5;
  const double cy = ah * 0.5;
  const double s = std::min(aw, ah) * 0.34;

  cairo_save(cr);
  cairo_set_source_rgb(cr, st->r, st->g, st->b);
  cairo_set_line_width(cr, 1.55);
  cairo_set_line_cap(cr, CAIRO_LINE_CAP_ROUND);
  cairo_set_line_join(cr, CAIRO_LINE_JOIN_ROUND);
  if (st->dir == 0) {
    // Left '<'
    cairo_move_to(cr, cx + s * 0.55, cy - s);
    cairo_line_to(cr, cx - s * 0.55, cy);
    cairo_line_to(cr, cx + s * 0.55, cy + s);
  } else if (st->dir == 1) {
    // Right '>'
    cairo_move_to(cr, cx - s * 0.55, cy - s);
    cairo_line_to(cr, cx + s * 0.55, cy);
    cairo_line_to(cr, cx - s * 0.55, cy + s);
  } else {
    // Down 'v'
    cairo_move_to(cr, cx - s, cy - s * 0.45);
    cairo_line_to(cr, cx, cy + s * 0.55);
    cairo_line_to(cr, cx + s, cy - s * 0.45);
  }
  cairo_stroke(cr);
  cairo_restore(cr);
  return FALSE;
}

struct DotDrawState {
  double r = 0.1, g = 0.7, b = 0.3;
  int diameter = 8;
};

gboolean onDotDraw(GtkWidget* w, cairo_t* cr, gpointer data) {
  auto* st = static_cast<DotDrawState*>(data);
  if (!st) return FALSE;
  const double cx = static_cast<double>(gtk_widget_get_allocated_width(w)) * 0.5;
  const double cy = static_cast<double>(gtk_widget_get_allocated_height(w)) * 0.5;
  const double rad = static_cast<double>(st->diameter) * 0.5;
  cairo_new_path(cr);
  cairo_arc(cr, cx, cy, rad, 0.0, 2.0 * 3.14159265358979323846);
  cairo_set_source_rgb(cr, st->r, st->g, st->b);
  cairo_fill(cr);
  return FALSE;
}

void setDotColor(GtkWidget* dotWidget, const std::string& hex) {
  if (!dotWidget) return;
  auto* st = static_cast<DotDrawState*>(g_object_get_data(G_OBJECT(dotWidget), "ldq-dot-state"));
  if (!st) return;
  parseHexRgb(hex, st->r, st->g, st->b);
  gtk_widget_queue_draw(dotWidget);
}

struct PillSwitchState {
  bool isOn = false;
  bool enabled = true;
  bool isLight = false;
};

gboolean onPillSwitchDraw(GtkWidget* w, cairo_t* cr, gpointer data) {
  auto* st = static_cast<PillSwitchState*>(data);
  if (!st) return FALSE;
  const double W = 40.0;
  const double H = 22.0;
  const double ox = (static_cast<double>(gtk_widget_get_allocated_width(w)) - W) * 0.5;
  const double oy = (static_cast<double>(gtk_widget_get_allocated_height(w)) - H) * 0.5;

  double bgR, bgG, bgB, bdR, bdG, bdB, thR, thG, thB;
  if (!st->enabled) {
    parseHexRgb(st->isLight ? "#F1F3F6" : "#1B1B20", bgR, bgG, bgB);
    parseHexRgb(st->isLight ? "#E2E5EB" : "#27272E", bdR, bdG, bdB);
    parseHexRgb(st->isLight ? "#9CA3AF" : "#71717A", thR, thG, thB);
  } else if (st->isOn) {
    parseHexRgb(st->isLight ? "#18181B" : "#FAFAFA", bgR, bgG, bgB);
    bdR = bgR; bdG = bgG; bdB = bgB;
    parseHexRgb(st->isLight ? "#FFFFFF" : "#09090B", thR, thG, thB);
  } else {
    parseHexRgb(st->isLight ? "#F1F3F6" : "#0A0A0C", bgR, bgG, bgB);
    parseHexRgb(st->isLight ? "#CBD0D8" : "#3A3A44", bdR, bdG, bdB);
    parseHexRgb(st->isLight ? "#4B5563" : "#A1A1AA", thR, thG, thB);
  }

  cairoRoundedRect(cr, ox + 0.5, oy + 0.5, W - 1.0, H - 1.0, (H - 1.0) * 0.5);
  cairo_set_source_rgb(cr, bgR, bgG, bgB);
  cairo_fill_preserve(cr);
  cairo_set_source_rgb(cr, bdR, bdG, bdB);
  cairo_set_line_width(cr, 1.0);
  cairo_stroke(cr);

  const double r = 7.0;
  const double cx = st->isOn ? (ox + W - 4.0 - r) : (ox + 4.0 + r);
  const double cy = oy + H * 0.5;
  cairo_new_path(cr);
  cairo_arc(cr, cx, cy, r, 0.0, 2.0 * 3.14159265358979323846);
  cairo_set_source_rgb(cr, thR, thG, thB);
  cairo_fill(cr);
  return FALSE;
}

struct MonochromeSliderState {
  double value = 0.0;
  bool isLight = false;
  bool enabled = true;
  bool dragging = false;
  bool hovered = false;
  std::function<void(double, bool)> onChange;
};

double sliderFracFromX(GtkWidget* w, double x) {
  const double aw = static_cast<double>(gtk_widget_get_allocated_width(w));
  const double thumbR = 7.0;
  const double trackL = thumbR;
  const double trackR = std::max(trackL + 1.0, aw - thumbR);
  return std::clamp((x - trackL) / (trackR - trackL), 0.0, 1.0);
}

gboolean onSliderDraw(GtkWidget* w, cairo_t* cr, gpointer data) {
  auto* st = static_cast<MonochromeSliderState*>(data);
  if (!st) return FALSE;
  const double aw = static_cast<double>(gtk_widget_get_allocated_width(w));
  const double ah = static_cast<double>(gtk_widget_get_allocated_height(w));
  const double thumbR = 7.0;
  const double trackH = 4.0;
  const double midY = ah * 0.5;
  const double trackL = thumbR;
  const double trackR = std::max(trackL + 1.0, aw - thumbR);
  const double span = trackR - trackL;
  const double frac = std::clamp(st->value, 0.0, 1.0);
  const double thumbX = trackL + span * frac;

  double trR, trG, trB, bdR, bdG, bdB, acR, acG, acB;
  parseHexRgb(st->isLight ? "#E5E7EB" : "#27272E", trR, trG, trB);
  parseHexRgb(st->isLight ? "#D1D5DB" : "#3A3A44", bdR, bdG, bdB);
  if (!st->enabled) {
    parseHexRgb(st->isLight ? "#9CA3AF" : "#52525B", acR, acG, acB);
  } else {
    parseHexRgb(st->isLight ? (st->dragging ? "#27272A" : "#18181B")
                            : (st->dragging ? "#FFFFFF" : "#FAFAFA"),
                acR, acG, acB);
  }
  const double alpha = st->enabled ? 1.0 : 0.48;

  // Track background
  cairoRoundedRect(cr, trackL, midY - trackH * 0.5, span, trackH, trackH * 0.5);
  cairo_set_source_rgba(cr, trR, trG, trB, alpha);
  cairo_fill_preserve(cr);
  cairo_set_source_rgba(cr, bdR, bdG, bdB, alpha);
  cairo_set_line_width(cr, 0.8);
  cairo_stroke(cr);

  // Filled active portion
  if (thumbX > trackL + 1.0) {
    cairoRoundedRect(cr, trackL, midY - trackH * 0.5, thumbX - trackL, trackH, trackH * 0.5);
    cairo_set_source_rgba(cr, acR, acG, acB, alpha);
    cairo_fill(cr);
  }

  // Circular thumb
  cairo_new_path(cr);
  cairo_arc(cr, thumbX, midY, (st->enabled && (st->dragging || st->hovered)) ? 7.5 : thumbR, 0.0, 2.0 * 3.14159265358979323846);
  cairo_set_source_rgba(cr, acR, acG, acB, alpha);
  cairo_fill(cr);
  return FALSE;
}

struct HeroIndicatorState {
  GtkAdjustment* hadj = nullptr;
  bool isLight = false;
};

gboolean onHeroIndicatorDraw(GtkWidget* w, cairo_t* cr, gpointer data) {
  auto* st = static_cast<HeroIndicatorState*>(data);
  if (!st || !st->hadj) return FALSE;
  const double upper = gtk_adjustment_get_upper(st->hadj);
  const double page = gtk_adjustment_get_page_size(st->hadj);
  const double maxScroll = upper - page;
  if (maxScroll <= 1.0 || upper <= 1.0) return FALSE;

  const double aw = static_cast<double>(gtk_widget_get_allocated_width(w));
  const double ah = static_cast<double>(gtk_widget_get_allocated_height(w));
  const double trackW = 44.0;
  const double trackH = 2.5;
  const double tx = (aw - trackW) * 0.5;
  const double ty = (ah - trackH) * 0.5;

  double trR, trG, trB, thR, thG, thB;
  parseHexRgb(st->isLight ? "#E2E5EB" : "#27272E", trR, trG, trB);
  parseHexRgb(st->isLight ? "#3F3F46" : "#A1A1AA", thR, thG, thB);

  cairoRoundedRect(cr, tx, ty, trackW, trackH, trackH * 0.5);
  cairo_set_source_rgb(cr, trR, trG, trB);
  cairo_fill(cr);

  const double thumbW = std::max(14.0, trackW * (page / upper));
  const double frac = std::clamp(gtk_adjustment_get_value(st->hadj) / maxScroll, 0.0, 1.0);
  const double thumbX = tx + (trackW - thumbW) * frac;
  cairoRoundedRect(cr, thumbX, ty, thumbW, trackH, trackH * 0.5);
  cairo_set_source_rgb(cr, thR, thG, thB);
  cairo_fill(cr);
  return FALSE;
}

int estimateUtf8ChipTextWidthPx(const std::string& utf8, double asciiPx = 7.0, double cjkPx = 12.0) {
  double total = 0.0;
  for (size_t i = 0; i < utf8.size();) {
    unsigned char c = static_cast<unsigned char>(utf8[i]);
    if (c < 0x80) {
      total += asciiPx;
      ++i;
    } else if ((c & 0xE0) == 0xC0) {
      total += asciiPx * 1.1;
      i += 2;
    } else if ((c & 0xF0) == 0xE0) {
      total += cjkPx;
      i += 3;
    } else {
      total += cjkPx;
      i += 4;
    }
  }
  return static_cast<int>(std::ceil(total));
}

int computeQuickTileWidth(int availableWidthPx, int tileCount, int spacingPx, int minTileWidthPx) {
  if (tileCount <= 0 || availableWidthPx <= 0) return minTileWidthPx;
  const int totalGaps = spacingPx * std::max(0, tileCount - 1);
  const int evenW = (availableWidthPx - totalGaps) / tileCount;
  return std::max(evenW, minTileWidthPx);
}

std::string routeStructuralKey(const RouteItem& rt) {
  return rt.kind + "|" + rt.addr;
}

std::string formatRouteRightText(const RouteItem& rt) {
  char buf[64]{};
  if (!rt.reachable) {
    std::snprintf(buf, sizeof(buf), "不可达");
  } else if (rt.lossPct >= 0.1) {
    std::snprintf(buf, sizeof(buf), "%.0fms · %.1f%%", rt.rttMs, rt.lossPct);
  } else {
    std::snprintf(buf, sizeof(buf), "%.0fms", rt.rttMs);
  }
  std::string out(buf);
  if (rt.current) out += "  当前";
  return out;
}

void clearContainer(GtkWidget* box) {
  if (!box) return;
  GList* children = gtk_container_get_children(GTK_CONTAINER(box));
  for (GList* it = children; it != nullptr; it = it->next) {
    gtk_widget_destroy(GTK_WIDGET(it->data));
  }
  g_list_free(children);
}

std::string buildPanelCss(bool isLight, const std::string& uiFont) {
  const char* panelBg = isLight ? "rgba(255, 255, 255, 0.97)" : "rgba(17, 17, 22, 0.96)";
  const char* modalBg = isLight ? "rgba(255, 255, 255, 0.96)" : "rgba(19, 19, 22, 0.96)";
  const char* panelBd = isLight ? "rgba(203, 208, 216, 0.88)" : "rgba(58, 58, 68, 0.72)";
  const char* appBg = isLight ? "#F4F5F7" : "#0A0A0C";
  const char* cardBg = isLight ? "#F8F9FB" : "#17171B";
  const char* elevBg = isLight ? "#F1F3F6" : "#1B1B20";
  const char* whiteBg = isLight ? "#FFFFFF" : "#1B1B20";
  const char* hairBd = isLight ? "#E2E5EB" : "#27272E";
  const char* strongBd = isLight ? "#CBD0D8" : "#3A3A44";
  const char* txtPri = isLight ? "#111827" : "#F4F4F5";
  const char* txtSec = isLight ? "#4B5563" : "#A1A1AA";
  const char* txtMut = isLight ? "#6B7280" : "#71717A";
  const char* accPri = isLight ? "#18181B" : "#FAFAFA";
  const char* accHover = isLight ? "#27272A" : "#FFFFFF";
  const char* accOn = isLight ? "#FFFFFF" : "#09090B";
  const char* okCol = isLight ? "#16A34A" : "#34C759";
  const char* okBg = isLight ? "rgba(22, 163, 74, 0.10)" : "rgba(52, 199, 89, 0.14)";
  const char* okBd = isLight ? "rgba(22, 163, 74, 0.45)" : "rgba(52, 199, 89, 0.58)";
  const char* warnCol = isLight ? "#D97706" : "#F59E0B";
  const char* warnBg = isLight ? "rgba(217, 119, 6, 0.10)" : "rgba(245, 158, 11, 0.14)";
  const char* warnBd = isLight ? "rgba(217, 119, 6, 0.42)" : "rgba(245, 158, 11, 0.55)";
  const char* errCol = isLight ? "#DC2626" : "#EF4444";
  const char* errBg = isLight ? "rgba(220, 38, 38, 0.06)" : "rgba(239, 68, 68, 0.10)";
  const char* errHover = isLight ? "rgba(220, 38, 38, 0.14)" : "rgba(239, 68, 68, 0.22)";
  const char* errBd = isLight ? "rgba(220, 38, 38, 0.36)" : "rgba(239, 68, 68, 0.52)";
  const char* rowHover = isLight ? "rgba(15, 23, 42, 0.05)" : "rgba(39, 39, 46, 0.40)";
  const char* segHover = isLight ? "rgba(15, 23, 42, 0.07)" : "rgba(39, 39, 46, 0.55)";
  const char* chipHover = isLight ? "#E5E7EB" : "#26262E";
  const char* routeHover = isLight ? "#EBEEF3" : "#24242C";
  const char* shadow = isLight ? "0 12px 32px rgba(15, 23, 42, 0.18)" : "0 14px 36px rgba(0, 0, 0, 0.58)";

  std::string fontRule;
  if (!uiFont.empty()) {
    fontRule = "font-family: \"" + uiFont + "\", \"Noto Sans CJK SC\", sans-serif;";
  } else {
    fontRule = "font-family: \"Noto Sans CJK SC\", \"Ubuntu\", sans-serif;";
  }

  std::string css;
  css.reserve(6144);
  css += ".ldq-panel-scrim { background: transparent; }\n";
  css += "window.ldq-panel-popup, window.ldq-panel-popup:backdrop { background-color: transparent; background-image: none; border: none; box-shadow: none; }\n";
  css += ".ldq-wait-scrim { background: transparent; }\n";
  css += ".ldq-panel-shell { " + fontRule + " background-color: " + panelBg + "; border: 1px solid " + panelBd + "; border-radius: 18px; box-shadow: " + shadow + "; color: " + txtPri + "; }\n";
  css += ".ldq-wait-card { " + fontRule + " background-color: " + modalBg + "; border: 1px solid " + panelBd + "; border-radius: 16px; box-shadow: " + shadow + "; color: " + txtPri + "; padding: 20px; }\n";
  css += ".ldq-pf-modal-card { " + fontRule + " background-color: " + modalBg + "; border: 1px solid " + panelBd + "; border-radius: 16px; box-shadow: " + shadow + "; color: " + txtPri + "; padding: 16px 18px; }\n";
  css += "entry.ldq-modal-input { background-color: " + std::string(appBg) + "; background-image: none; border: 1px solid " + hairBd + "; border-radius: 8px; padding: 6px 10px; min-height: 22px; color: " + txtPri + "; font-size: 12.5px; box-shadow: none; }\n";
  css += "entry.ldq-modal-input:focus { border-color: " + std::string(accPri) + "; }\n";
  css += ".ldq-modal-preview { background-color: " + std::string(elevBg) + "; border: 1px solid " + hairBd + "; border-radius: 8px; padding: 8px 10px; font-size: 11.5px; color: " + txtSec + "; }\n";
  css += ".ldq-modal-err-box { background-color: " + std::string(errBg) + "; border: 1px solid " + errBd + "; border-radius: 8px; padding: 7px 10px; color: " + errCol + "; font-size: 11.5px; font-weight: 500; }\n";

  // Transparent scrolled windows & viewports (prevent Yaru/Adwaita border/bg artifacts)
  css += "scrolledwindow.ldq-body-scroll, scrolledwindow.ldq-body-scroll viewport, scrolledwindow.ldq-hero-scroll, scrolledwindow.ldq-hero-scroll viewport { background-color: transparent; background-image: none; border: none; box-shadow: none; }\n";

  // Headers
  css += ".ldq-header-home { padding: 12px 12px 6px 14px; }\n";
  css += ".ldq-header-sub { padding: 8px 10px 8px 8px; }\n";
  css += ".ldq-header-divider { background-color: " + std::string(hairBd) + "; min-height: 1px; }\n";
  css += ".ldq-title { font-size: 14px; font-weight: 600; color: " + std::string(txtPri) + "; }\n";
  css += ".ldq-codec-badge { background-color: " + std::string(elevBg) + "; border: 1px solid " + hairBd + "; border-radius: 6px; padding: 1px 6px; font-size: 10.5px; font-weight: 500; color: " + txtSec + "; }\n";
  css += ".ldq-mic-badge { background-color: " + std::string(elevBg) + "; border: 1px solid " + hairBd + "; border-radius: 6px; padding: 1px 6px; font-size: 10.5px; font-weight: 500; color: " + warnCol + "; }\n";
  css += ".ldq-home-sub { font-size: 11.5px; color: " + std::string(txtSec) + "; }\n";
  css += ".ldq-home-sub-warn { font-size: 11.5px; color: " + std::string(warnCol) + "; }\n";
  css += ".ldq-home-sub-danger { font-size: 11.5px; color: " + std::string(errCol) + "; }\n";

  // Typography
  css += ".ldq-section-title { font-size: 12.5px; font-weight: 600; color: " + std::string(txtSec) + "; margin-top: 2px; margin-bottom: 0; padding-left: 2px; }\n";
  css += ".ldq-card-subtitle { font-size: 12px; font-weight: 500; color: " + std::string(txtSec) + "; }\n";
  css += ".ldq-label-pri { font-size: 13px; color: " + std::string(txtPri) + "; }\n";
  css += ".ldq-label-pri-med { font-size: 13px; font-weight: 500; color: " + std::string(txtPri) + "; }\n";
  css += ".ldq-label-sec { font-size: 12px; color: " + std::string(txtSec) + "; }\n";
  css += ".ldq-label-mut { font-size: 11px; color: " + std::string(txtMut) + "; }\n";
  css += ".ldq-label-hint-sel { font-size: 11px; font-weight: 500; color: " + std::string(txtPri) + "; }\n";
  css += ".ldq-mono { font-feature-settings: \"tnum\"; }\n";
  css += ".ldq-val-big { font-size: 14px; font-weight: 600; color: " + std::string(txtPri) + "; font-feature-settings: \"tnum\"; }\n";
  css += ".ldq-val-alert { font-size: 14px; font-weight: 600; color: " + std::string(errCol) + "; font-feature-settings: \"tnum\"; }\n";
  css += ".ldq-val-ok { font-size: 11.5px; font-weight: 600; color: " + std::string(okCol) + "; }\n";
  css += ".ldq-val-warn { font-size: 11.5px; font-weight: 500; color: " + std::string(warnCol) + "; }\n";
  css += ".ldq-val-err { font-size: 11.5px; font-weight: 500; color: " + std::string(errCol) + "; }\n";
  css += ".ldq-route-title-act { font-size: 11.5px; font-weight: 500; color: " + std::string(txtPri) + "; }\n";
  css += ".ldq-route-title-std { font-size: 11.5px; font-weight: 500; color: " + std::string(txtSec) + "; }\n";
  css += ".ldq-route-title-off { font-size: 11.5px; font-weight: 500; color: " + std::string(txtMut) + "; }\n";
  css += ".ldq-route-met-act { font-size: 11px; font-weight: 600; color: " + std::string(okCol) + "; font-feature-settings: \"tnum\"; }\n";
  css += ".ldq-route-met-std { font-size: 11px; font-weight: 500; color: " + std::string(txtMut) + "; font-feature-settings: \"tnum\"; }\n";

  // Cards
  css += ".ldq-card { background-color: " + std::string(cardBg) + "; border: 1px solid " + hairBd + "; border-radius: 12px; padding: 10px 12px; }\n";
  css += ".ldq-card-flush { background-color: " + std::string(cardBg) + "; border: 1px solid " + hairBd + "; border-radius: 12px; padding: 2px 10px; }\n";
  css += ".ldq-card-toggle { background-color: " + std::string(cardBg) + "; border: 1px solid " + hairBd + "; border-radius: 12px; padding: 4px 12px; }\n";
  css += ".ldq-card-shortcuts { background-color: " + std::string(cardBg) + "; border: 1px solid " + hairBd + "; border-radius: 12px; padding: 8px 10px; }\n";
  css += ".ldq-card-elev { background-color: " + std::string(cardBg) + "; border: 1px solid " + hairBd + "; border-radius: 10px; padding: 10px 10px; }\n";
  css += ".ldq-card-elev-flush { background-color: " + std::string(cardBg) + "; border: 1px solid " + hairBd + "; border-radius: 10px; padding: 4px 10px; }\n";
  css += ".ldq-metric-card { background-color: " + std::string(cardBg) + "; border: 1px solid " + hairBd + "; border-radius: 10px; padding: 7px 10px; min-height: 46px; }\n";
  css += ".ldq-pf-item { background-color: " + std::string(elevBg) + "; border: 1px solid " + hairBd + "; border-radius: 8px; padding: 8px 10px; }\n";

  // Banners
  css += ".ldq-banner-info { background-color: " + std::string(elevBg) + "; border: 1px solid " + strongBd + "; border-radius: 10px; padding: 7px 10px; color: " + txtPri + "; font-size: 11.5px; font-weight: 500; }\n";
  css += ".ldq-banner-warn { background-color: " + std::string(warnBg) + "; border: 1px solid " + warnBd + "; border-radius: 10px; padding: 7px 10px; color: " + warnCol + "; font-size: 11.5px; font-weight: 500; }\n";
  css += ".ldq-banner-danger { background-color: " + std::string(errBg) + "; border: 1px solid " + errBd + "; border-radius: 10px; padding: 7px 10px; color: " + errCol + "; font-size: 11.5px; font-weight: 500; }\n";

  // Reset native GTK button chrome uniformly
  css += "button.ldq-text-btn, button.ldq-action-btn, button.ldq-shortcut-btn, button.ldq-primary-btn, button.ldq-danger-btn, "
         "button.ldq-chip, button.ldq-chip-active, button.ldq-relay-chip, button.ldq-relay-chip-active, "
         "button.ldq-seg-item, button.ldq-seg-active, "
         "button.ldq-hero-tile, button.ldq-hero-tile-active, button.ldq-hero-tile-danger, "
         "button.ldq-nav-row, button.ldq-toggle-row, button.ldq-route-row, button.ldq-route-active "
         "{ background-image: none; text-shadow: none; -gtk-icon-shadow: none; box-shadow: none; outline: none; }\n";

  // Header & text buttons
  css += "button.ldq-text-btn { background-color: transparent; border: 1px solid transparent; border-radius: 8px; padding: 3px 8px; min-height: 26px; color: " + std::string(txtSec) + "; font-size: 12.5px; font-weight: 500; }\n";
  css += "button.ldq-text-btn:hover { background-color: " + std::string(elevBg) + "; border-color: " + hairBd + "; color: " + txtPri + "; }\n";

  // Top & shortcut action buttons
  css += "button.ldq-action-btn { background-color: " + std::string(cardBg) + "; border: 1px solid " + hairBd + "; border-radius: 9px; padding: 0 10px; min-height: 33px; color: " + txtPri + "; font-size: 12px; font-weight: 500; }\n";
  css += "button.ldq-action-btn:hover { background-color: " + std::string(chipHover) + "; border-color: " + strongBd + "; }\n";
  css += "button.ldq-action-btn:disabled { opacity: 0.45; }\n";

  css += "button.ldq-shortcut-btn { background-color: " + std::string(elevBg) + "; border: 1px solid " + hairBd + "; border-radius: 8px; padding: 0 8px; min-height: 31px; color: " + txtPri + "; font-size: 11.5px; font-weight: 500; }\n";
  css += "button.ldq-shortcut-btn:hover { background-color: " + std::string(chipHover) + "; border-color: " + strongBd + "; }\n";
  css += "button.ldq-shortcut-btn:disabled { opacity: 0.45; }\n";

  css += "button.ldq-primary-btn { background-color: " + std::string(accPri) + "; border: 1px solid " + accPri + "; border-radius: 9px; padding: 0 12px; min-height: 33px; color: " + accOn + "; font-size: 12px; font-weight: 600; }\n";
  css += "button.ldq-primary-btn:hover { background-color: " + std::string(accHover) + "; }\n";
  css += "button.ldq-primary-btn:disabled { opacity: 0.45; }\n";

  css += "button.ldq-danger-btn { background-color: " + std::string(errBg) + "; border: 1px solid " + errBd + "; border-radius: 9px; padding: 0 12px; min-height: 33px; color: " + errCol + "; font-size: 12px; font-weight: 600; }\n";
  css += "button.ldq-danger-btn:hover { background-color: " + std::string(errHover) + "; }\n";

  // Recessed Segmented Control (matching macOS HudSegmentedBar & Windows addSegGroup)
  css += ".ldq-seg-track { background-color: " + std::string(appBg) + "; border: 1px solid " + hairBd + "; border-radius: 9px; padding: 3px; }\n";
  css += "button.ldq-seg-item { background-color: transparent; border: none; border-radius: 7px; padding: 0 6px; min-height: 28px; color: " + std::string(txtSec) + "; font-size: 12px; font-weight: 500; }\n";
  css += "button.ldq-seg-item:hover { background-color: " + std::string(segHover) + "; color: " + txtPri + "; }\n";
  css += "button.ldq-seg-active { background-color: " + std::string(accPri) + "; border: none; border-radius: 7px; padding: 0 6px; min-height: 28px; color: " + accOn + "; font-size: 12px; font-weight: 600; }\n";
  css += "button.ldq-seg-active label { color: " + std::string(accOn) + "; }\n";

  // Compact Natural-Width Chips
  css += "button.ldq-chip { background-color: " + std::string(appBg) + "; border: 1px solid " + hairBd + "; border-radius: 8px; padding: 2px 8px; color: " + txtSec + "; font-size: 11.5px; font-weight: 500; min-height: 28px; }\n";
  css += "button.ldq-chip:hover { background-color: " + std::string(elevBg) + "; border-color: " + strongBd + "; color: " + txtPri + "; }\n";
  css += "button.ldq-chip-active { background-color: " + std::string(accPri) + "; border: 1px solid " + accPri + "; border-radius: 8px; padding: 2px 8px; color: " + accOn + "; font-size: 11.5px; font-weight: 600; min-height: 28px; }\n";
  css += "button.ldq-chip-active label { color: " + std::string(accOn) + "; }\n";
  css += "button.ldq-chip-active:hover { background-color: " + std::string(accHover) + "; }\n";
  css += "button.ldq-chip:disabled { opacity: 0.45; }\n";

  // Relay Pool Selectable Chips (matching Windows RELAY_POOL_CHIP: white/elev + dark border + green checkmark)
  css += "button.ldq-relay-chip { background-color: " + std::string(appBg) + "; border: 1px solid " + hairBd + "; border-radius: 8px; padding: 2px 9px; min-height: 28px; color: " + txtSec + "; font-size: 11.5px; font-weight: 500; }\n";
  css += "button.ldq-relay-chip:hover { background-color: " + std::string(elevBg) + "; border-color: " + strongBd + "; color: " + txtPri + "; }\n";
  css += "button.ldq-relay-chip-active { background-color: " + std::string(whiteBg) + "; border: 1px solid " + accPri + "; border-radius: 8px; padding: 2px 9px; min-height: 28px; color: " + txtPri + "; font-size: 11.5px; font-weight: 600; }\n";
  css += ".ldq-relay-plus { color: " + std::string(txtMut) + "; font-size: 12px; font-weight: 500; }\n";
  css += ".ldq-relay-check { color: " + std::string(okCol) + "; font-size: 12px; font-weight: 700; }\n";

  // Hero tiles (62px tall, 11px radius, matching Windows/macOS HudHeroTileButton)
  css += "button.ldq-hero-tile { background-color: " + std::string(cardBg) + "; border: 1px solid " + hairBd + "; border-radius: 11px; padding: 6px 4px; color: " + txtSec + "; font-size: 11px; font-weight: 500; }\n";
  css += "button.ldq-hero-tile:hover { background-color: " + std::string(elevBg) + "; border-color: " + strongBd + "; color: " + txtPri + "; }\n";
  css += "button.ldq-hero-tile-active { background-color: " + std::string(accPri) + "; border: 1px solid " + accPri + "; border-radius: 11px; padding: 6px 4px; color: " + accOn + "; font-size: 11px; font-weight: 600; }\n";
  css += "button.ldq-hero-tile-active label { color: " + std::string(accOn) + "; }\n";
  css += "button.ldq-hero-tile-danger { background-color: " + std::string(errBg) + "; border: 1px solid " + errBd + "; border-radius: 11px; padding: 6px 4px; color: " + errCol + "; font-size: 11px; font-weight: 600; }\n";
  css += "button.ldq-hero-tile-danger label { color: " + std::string(errCol) + "; }\n";
  css += "button.ldq-hero-tile-danger:hover { background-color: " + std::string(errHover) + "; }\n";
  css += "button.ldq-hero-tile-dragging { border-color: #3B82F6; border-width: 2px; box-shadow: 0 6px 16px rgba(0, 0, 0, 0.30); }\n";

  // Navigation, Split-Expand, Toggle & Route Rows
  css += "button.ldq-nav-row { background-color: transparent; border: none; border-radius: 8px; padding: 2px 4px; min-height: 38px; color: " + std::string(txtPri) + "; }\n";
  css += "button.ldq-nav-row:hover { background-color: " + std::string(rowHover) + "; }\n";
  css += "button.ldq-toggle-row { background-color: transparent; border: none; border-radius: 8px; padding: 6px 2px; color: " + std::string(txtPri) + "; }\n";
  css += "button.ldq-toggle-row:hover { background-color: " + std::string(rowHover) + "; }\n";
  css += "button.ldq-route-row { background-color: " + std::string(cardBg) + "; border: 1px solid " + hairBd + "; border-radius: 8px; padding: 4px 9px; min-height: 22px; color: " + txtSec + "; }\n";
  css += "button.ldq-route-row:hover { background-color: " + std::string(routeHover) + "; border-color: " + strongBd + "; }\n";
  css += "button.ldq-route-active { background-color: " + std::string(okBg) + "; border: 1px solid " + okBd + "; border-radius: 8px; padding: 4px 9px; min-height: 22px; color: " + txtPri + "; }\n";

  // Wait modal badges & status pill (aligned with Android SessionStatusModalCard)
  css += ".ldq-badge-neutral { background-color: " + std::string(elevBg) + "; border: 1px solid " + strongBd + "; border-radius: 99px; padding: 3px 10px; font-size: 11px; font-weight: 600; color: " + txtPri + "; }\n";
  css += ".ldq-badge-warn { background-color: " + std::string(warnBg) + "; border: 1px solid " + warnBd + "; border-radius: 99px; padding: 3px 10px; font-size: 11px; font-weight: 600; color: " + warnCol + "; }\n";
  css += ".ldq-badge-danger { background-color: " + std::string(errBg) + "; border: 1px solid " + errBd + "; border-radius: 99px; padding: 3px 10px; font-size: 11px; font-weight: 600; color: " + errCol + "; }\n";
  css += ".ldq-wait-status-pill { background-color: " + std::string(elevBg) + "; border: 1px solid " + hairBd + "; border-radius: 8px; padding: 0 10px; min-height: 32px; color: " + txtPri + "; font-size: 12px; font-weight: 500; }\n";
  css += "button.ldq-wait-btn { min-height: 36px; min-width: 96px; padding: 0 14px; border-radius: 9px; }\n";

  css += ".ldq-divider { background-color: " + std::string(hairBd) + "; min-height: 1px; margin: 0; }\n";
  css += "scrollbar trough { background-color: transparent; border: none; }\n";
  css += "scrollbar slider { background-color: " + std::string(strongBd) + "; border-radius: 99px; min-width: 4px; min-height: 24px; }\n";
  return css;
}

}  // namespace

HudPanel::~HudPanel() {
  cancelHeroTileReorder(true);
  if (heroSuppressTimerId_ != 0) {
    g_source_remove(heroSuppressTimerId_);
    heroSuppressTimerId_ = 0;
  }
  if (panelPopup_) {
    gtk_widget_destroy(panelPopup_);
    panelPopup_ = nullptr;
  }
  if (cssProvider_) {
    g_object_unref(cssProvider_);
    cssProvider_ = nullptr;
  }
}

void HudPanel::attachToOverlay(GtkOverlay* overlay, GtkWindow* parentWin, GtkWidget* anchorWidget, HudCallbacks cb) {
  parentWin_ = parentWin;
  anchorWidget_ = anchorWidget;
  cb_ = std::move(cb);

  cssProvider_ = gtk_css_provider_new();
  gtk_style_context_add_provider_for_screen(
      gdk_screen_get_default(),
      GTK_STYLE_PROVIDER(cssProvider_),
      GTK_STYLE_PROVIDER_PRIORITY_USER);

  // Force full-window overlay allocation for scrim children so panelShell docks flush right.
  g_signal_connect(overlay, "get-child-position", G_CALLBACK(+[](GtkOverlay* ov, GtkWidget*, GdkRectangle* alloc, gpointer) -> gboolean {
    alloc->x = 0;
    alloc->y = 0;
    alloc->width = gtk_widget_get_allocated_width(GTK_WIDGET(ov));
    alloc->height = gtk_widget_get_allocated_height(GTK_WIDGET(ov));
    return TRUE;
  }), nullptr);

  // 1. Control drawer scrim + shell
  panelScrim_ = gtk_event_box_new();
  gtk_event_box_set_visible_window(GTK_EVENT_BOX(panelScrim_), TRUE);
  gtk_style_context_add_class(gtk_widget_get_style_context(panelScrim_), "ldq-panel-scrim");
  gtk_widget_set_halign(panelScrim_, GTK_ALIGN_FILL);
  gtk_widget_set_valign(panelScrim_, GTK_ALIGN_FILL);
  g_signal_connect(panelScrim_, "button-press-event", G_CALLBACK(+[](GtkWidget*, GdkEventButton* ev, gpointer data) -> gboolean {
    auto* self = static_cast<HudPanel*>(data);
    if (!self || !self->open_ || !self->panelShell_) return FALSE;
    GtkAllocation alloc{};
    gtk_widget_get_allocation(self->panelShell_, &alloc);
    if (ev->x < alloc.x || ev->x > alloc.x + alloc.width || ev->y < alloc.y || ev->y > alloc.y + alloc.height) {
      self->close();
      if (self->cb_.onClosePanel) self->cb_.onClosePanel();
      return TRUE;
    }
    return FALSE;
  }), this);

  alignWrap_ = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 0);
  gtk_container_add(GTK_CONTAINER(panelScrim_), alignWrap_);

  GtkWidget* leftSpacer = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 0);
  gtk_widget_set_hexpand(leftSpacer, TRUE);
  gtk_box_pack_start(GTK_BOX(alignWrap_), leftSpacer, TRUE, TRUE, 0);

  panelShell_ = gtk_box_new(GTK_ORIENTATION_VERTICAL, 0);
  gtk_style_context_add_class(gtk_widget_get_style_context(panelShell_), "ldq-panel-shell");
  gtk_widget_set_hexpand_set(panelShell_, TRUE);
  gtk_widget_set_hexpand(panelShell_, FALSE);
  gtk_widget_set_halign(panelShell_, GTK_ALIGN_END);
  gtk_widget_set_valign(panelShell_, GTK_ALIGN_START);
  gtk_widget_set_margin_top(panelShell_, 12);
  gtk_widget_set_margin_bottom(panelShell_, 12);
  gtk_widget_set_margin_end(panelShell_, 10);
  gtk_widget_set_size_request(panelShell_, panelWidthPx_, -1);
  gtk_box_pack_end(GTK_BOX(alignWrap_), panelShell_, FALSE, FALSE, 0);

  // Dynamic header container (rebuilt cleanly for Home 2-line header vs Subpage centered header)
  headerContainer_ = gtk_box_new(GTK_ORIENTATION_VERTICAL, 0);
  gtk_box_pack_start(GTK_BOX(panelShell_), headerContainer_, FALSE, FALSE, 0);

  headerDivider_ = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 0);
  gtk_style_context_add_class(gtk_widget_get_style_context(headerDivider_), "ldq-header-divider");
  gtk_box_pack_start(GTK_BOX(panelShell_), headerDivider_, FALSE, FALSE, 0);

  // Subpage status notice banner
  bannerBox_ = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 7);
  gtk_widget_set_margin_start(bannerBox_, 12);
  gtk_widget_set_margin_end(bannerBox_, 12);
  gtk_widget_set_margin_top(bannerBox_, 8);
  bannerDot_ = makeDotWidget(6, "#4B5563");
  gtk_box_pack_start(GTK_BOX(bannerBox_), bannerDot_, FALSE, FALSE, 0);
  bannerLbl_ = gtk_label_new("");
  gtk_label_set_line_wrap(GTK_LABEL(bannerLbl_), TRUE);
  gtk_label_set_xalign(GTK_LABEL(bannerLbl_), 0.0f);
  gtk_box_pack_start(GTK_BOX(bannerBox_), bannerLbl_, TRUE, TRUE, 0);
  gtk_box_pack_start(GTK_BOX(panelShell_), bannerBox_, FALSE, FALSE, 0);

  // Scrollable content area (auto-fits short pages, scrolls cleanly on long pages)
  scrollWin_ = gtk_scrolled_window_new(nullptr, nullptr);
  gtk_style_context_add_class(gtk_widget_get_style_context(scrollWin_), "ldq-body-scroll");
  gtk_scrolled_window_set_shadow_type(GTK_SCROLLED_WINDOW(scrollWin_), GTK_SHADOW_NONE);
  gtk_scrolled_window_set_policy(GTK_SCROLLED_WINDOW(scrollWin_), GTK_POLICY_NEVER, GTK_POLICY_AUTOMATIC);
  gtk_scrolled_window_set_propagate_natural_height(GTK_SCROLLED_WINDOW(scrollWin_), TRUE);
  gtk_widget_set_vexpand(scrollWin_, TRUE);
  gtk_box_pack_start(GTK_BOX(panelShell_), scrollWin_, TRUE, TRUE, 0);

  contentBox_ = gtk_box_new(GTK_ORIENTATION_VERTICAL, 8);
  gtk_widget_set_margin_start(contentBox_, 12);
  gtk_widget_set_margin_end(contentBox_, 12);
  gtk_widget_set_margin_top(contentBox_, 8);
  gtk_widget_set_margin_bottom(contentBox_, 12);
  gtk_container_add(GTK_CONTAINER(scrollWin_), contentBox_);

  gtk_overlay_add_overlay(overlay, panelScrim_);
  gtk_widget_show_all(panelScrim_);
  gtk_widget_hide(panelScrim_);

  // 2. Wait / Reconnecting / Session-ended modal (aligned with Android SessionStatusModalCard)
  waitScrim_ = gtk_event_box_new();
  gtk_event_box_set_visible_window(GTK_EVENT_BOX(waitScrim_), TRUE);
  gtk_style_context_add_class(gtk_widget_get_style_context(waitScrim_), "ldq-wait-scrim");
  gtk_widget_set_halign(waitScrim_, GTK_ALIGN_FILL);
  gtk_widget_set_valign(waitScrim_, GTK_ALIGN_FILL);

  waitCard_ = gtk_box_new(GTK_ORIENTATION_VERTICAL, 10);
  gtk_style_context_add_class(gtk_widget_get_style_context(waitCard_), "ldq-wait-card");
  gtk_widget_set_halign(waitCard_, GTK_ALIGN_CENTER);
  gtk_widget_set_valign(waitCard_, GTK_ALIGN_CENTER);
  gtk_widget_set_size_request(waitCard_, 380, -1);
  gtk_container_add(GTK_CONTAINER(waitScrim_), waitCard_);

  waitBadgeBox_ = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
  gtk_widget_set_halign(waitBadgeBox_, GTK_ALIGN_START);
  gtk_style_context_add_class(gtk_widget_get_style_context(waitBadgeBox_), "ldq-badge-neutral");
  waitBadgeDot_ = makeDotWidget(7, "#FAFAFA");
  gtk_box_pack_start(GTK_BOX(waitBadgeBox_), waitBadgeDot_, FALSE, FALSE, 0);
  waitBadgeLbl_ = gtk_label_new("连接中");
  gtk_box_pack_start(GTK_BOX(waitBadgeBox_), waitBadgeLbl_, FALSE, FALSE, 0);
  gtk_box_pack_start(GTK_BOX(waitCard_), waitBadgeBox_, FALSE, FALSE, 0);

  waitTitleLbl_ = gtk_label_new("正在连接远端桌面");
  gtk_style_context_add_class(gtk_widget_get_style_context(waitTitleLbl_), "ldq-title");
  gtk_label_set_xalign(GTK_LABEL(waitTitleLbl_), 0.0f);
  gtk_box_pack_start(GTK_BOX(waitCard_), waitTitleLbl_, FALSE, FALSE, 0);

  waitSubLbl_ = gtk_label_new("");
  gtk_style_context_add_class(gtk_widget_get_style_context(waitSubLbl_), "ldq-label-sec");
  gtk_label_set_line_wrap(GTK_LABEL(waitSubLbl_), TRUE);
  gtk_label_set_xalign(GTK_LABEL(waitSubLbl_), 0.0f);
  gtk_box_pack_start(GTK_BOX(waitCard_), waitSubLbl_, FALSE, FALSE, 0);

  waitStatusPill_ = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
  gtk_style_context_add_class(gtk_widget_get_style_context(waitStatusPill_), "ldq-wait-status-pill");
  waitSpinner_ = gtk_spinner_new();
  gtk_widget_set_size_request(waitSpinner_, 14, 14);
  gtk_widget_set_valign(waitSpinner_, GTK_ALIGN_CENTER);
  gtk_box_pack_start(GTK_BOX(waitStatusPill_), waitSpinner_, FALSE, FALSE, 0);
  waitStatusDot_ = makeDotWidget(7, "#EF4444");
  gtk_box_pack_start(GTK_BOX(waitStatusPill_), waitStatusDot_, FALSE, FALSE, 0);
  waitElapsedLbl_ = gtk_label_new("已等待 00:00");
  gtk_style_context_add_class(gtk_widget_get_style_context(waitElapsedLbl_), "ldq-mono");
  gtk_label_set_xalign(GTK_LABEL(waitElapsedLbl_), 0.0f);
  gtk_box_pack_start(GTK_BOX(waitStatusPill_), waitElapsedLbl_, TRUE, TRUE, 0);
  gtk_box_pack_start(GTK_BOX(waitCard_), waitStatusPill_, FALSE, FALSE, 0);

  GtkWidget* btnRow = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
  gtk_widget_set_margin_top(btnRow, 4);
  gtk_widget_set_halign(btnRow, GTK_ALIGN_END);
  waitCancelBtn_ = makeActionButton("取消", "ldq-action-btn", true, [this]() {
    if (cb_.onWaitModalCancel) cb_.onWaitModalCancel();
  });
  gtk_style_context_add_class(gtk_widget_get_style_context(waitCancelBtn_), "ldq-wait-btn");
  waitRetryBtn_ = makeActionButton("立即重试", "ldq-primary-btn", true, [this]() {
    if (cb_.onWaitModalRetry) cb_.onWaitModalRetry();
  });
  gtk_style_context_add_class(gtk_widget_get_style_context(waitRetryBtn_), "ldq-wait-btn");
  gtk_box_pack_start(GTK_BOX(btnRow), waitCancelBtn_, FALSE, FALSE, 0);
  gtk_box_pack_start(GTK_BOX(btnRow), waitRetryBtn_, FALSE, FALSE, 0);
  gtk_box_pack_start(GTK_BOX(waitCard_), btnRow, FALSE, FALSE, 0);

  gtk_overlay_add_overlay(overlay, waitScrim_);
  gtk_widget_show_all(waitScrim_);
  gtk_widget_hide(waitScrim_);

  applyTheme(false, "");
}

void HudPanel::applyTheme(bool isLight, const std::string& uiFont) {
  if (themeApplied_ && lastThemeLight_ == isLight && lastUiFont_ == uiFont) return;
  themeApplied_ = true;
  lastThemeLight_ = isLight;
  lastUiFont_ = uiFont;
  snap_.isLightTheme = isLight;
  snap_.uiFont = uiFont;
  if (cssProvider_) {
    std::string css = buildPanelCss(isLight, uiFont);
    gtk_css_provider_load_from_data(cssProvider_, css.c_str(), static_cast<gssize>(css.size()), nullptr);
  }
  if (open_) {
    rebuildCurrentPage(true);
  }
}

void HudPanel::queryMonitorWorkArea(int& outW, int& outH) const {
  outW = 1920;
  outH = 1080;
  GdkDisplay* disp = gdk_display_get_default();
  if (!disp) return;
  GdkMonitor* mon = nullptr;
  if (parentWin_ && gtk_widget_get_window(GTK_WIDGET(parentWin_))) {
    mon = gdk_display_get_monitor_at_window(disp, gtk_widget_get_window(GTK_WIDGET(parentWin_)));
  }
  if (!mon) mon = gdk_display_get_primary_monitor(disp);
  if (!mon && gdk_display_get_n_monitors(disp) > 0) mon = gdk_display_get_monitor(disp, 0);
  if (mon) {
    GdkRectangle work{};
    gdk_monitor_get_workarea(mon, &work);
    if (work.width > 0 && work.height > 0) {
      outW = work.width;
      outH = work.height;
    }
  }
}

bool HudPanel::shouldDockOutside(int winW) const {
  return hud_fmt::shouldDockControlPanelOutsideRight(
      snap_.cfg.isAndroidHost(),
      snap_.fullscreen,
      snap_.isFloating,
      winW,
      hud_fmt::kDefaultControlPanelWidthDp);
}

void HudPanel::ensureExternalPopup() {
  if (panelPopup_) return;
  panelPopup_ = gtk_window_new(GTK_WINDOW_POPUP);
  gtk_window_set_transient_for(GTK_WINDOW(panelPopup_), parentWin_);
  gtk_window_set_type_hint(GTK_WINDOW(panelPopup_), GDK_WINDOW_TYPE_HINT_POPUP_MENU);
  gtk_window_set_decorated(GTK_WINDOW(panelPopup_), FALSE);
  gtk_window_set_resizable(GTK_WINDOW(panelPopup_), FALSE);
  gtk_window_set_skip_taskbar_hint(GTK_WINDOW(panelPopup_), TRUE);
  gtk_window_set_skip_pager_hint(GTK_WINDOW(panelPopup_), TRUE);
  gtk_widget_set_app_paintable(panelPopup_, TRUE);
  if (GdkScreen* scr = gtk_widget_get_screen(panelPopup_)) {
    if (GdkVisual* rgba = gdk_screen_get_rgba_visual(scr)) {
      gtk_widget_set_visual(panelPopup_, rgba);
    }
  }
  gtk_style_context_add_class(gtk_widget_get_style_context(panelPopup_), "ldq-panel-popup");
  g_signal_connect(panelPopup_, "key-press-event", G_CALLBACK(+[](GtkWidget*, GdkEventKey* ev, gpointer data) -> gboolean {
    auto* self = static_cast<HudPanel*>(data);
    if (self && self->open_ && ev->keyval == GDK_KEY_Escape) {
      self->close();
      if (self->cb_.onClosePanel) self->cb_.onClosePanel();
      return TRUE;
    }
    return FALSE;
  }), this);
}

void HudPanel::syncDockContainer(bool dockOutside) {
  if (!panelShell_ || !alignWrap_) return;
  if (dockOutside == dockedOutside_) return;
  if (dockOutside) {
    ensureExternalPopup();
  }
  g_object_ref(panelShell_);
  if (GtkWidget* curParent = gtk_widget_get_parent(panelShell_)) {
    gtk_container_remove(GTK_CONTAINER(curParent), panelShell_);
  }
  dockedOutside_ = dockOutside;
  lastAnchorX_ = -1;
  lastAnchorY_ = -1;
  lastParentRootX_ = -99999;
  lastParentRootY_ = -99999;
  lastPopupH_ = 0;
  if (dockOutside) {
    gtk_widget_set_halign(panelShell_, GTK_ALIGN_FILL);
    gtk_widget_set_valign(panelShell_, GTK_ALIGN_FILL);
    gtk_widget_set_margin_start(panelShell_, 12);
    gtk_widget_set_margin_end(panelShell_, 12);
    gtk_widget_set_margin_top(panelShell_, 12);
    gtk_widget_set_margin_bottom(panelShell_, 12);
    gtk_container_add(GTK_CONTAINER(panelPopup_), panelShell_);
    gtk_widget_show(panelShell_);
    if (panelScrim_) gtk_widget_hide(panelScrim_);
  } else {
    gtk_widget_set_halign(panelShell_, GTK_ALIGN_END);
    gtk_widget_set_valign(panelShell_, GTK_ALIGN_START);
    gtk_widget_set_margin_start(panelShell_, 0);
    gtk_widget_set_margin_end(panelShell_, 10);
    gtk_widget_set_margin_top(panelShell_, 10);
    gtk_widget_set_margin_bottom(panelShell_, 10);
    gtk_box_pack_end(GTK_BOX(alignWrap_), panelShell_, FALSE, FALSE, 0);
    gtk_widget_show(panelShell_);
    if (panelPopup_) gtk_widget_hide(panelPopup_);
  }
  g_object_unref(panelShell_);
}

void HudPanel::updateInternalPanelAnchor(int winH) {
  if (!panelShell_ || dockedOutside_ || winH <= 0) return;
  const int margin = 10;
  GtkRequisition nat{};
  gtk_widget_get_preferred_size(panelShell_, nullptr, &nat);
  const int maxH = std::max(220, winH - margin * 2);
  const int panelH = std::min(maxH, std::max(220, nat.height));
  const double frac = std::clamp(anchorFraction_, 0.0, 1.0);
  const double capH = 42.0;
  const double capSpan = std::max(1.0, static_cast<double>(winH) - capH - 16.0);
  const double capCenterY = 8.0 + capSpan * frac + capH * 0.5;
  const int maxTop = std::max(margin, winH - panelH - margin);
  const int desiredTop = std::clamp(static_cast<int>(std::lround(capCenterY - panelH * 0.5)), margin, maxTop);
  gtk_widget_set_margin_top(panelShell_, desiredTop);
  gtk_widget_set_margin_bottom(panelShell_, margin);
}

void HudPanel::updatePanelGeometry(int winW, int winH) {
  int workW = 1920, workH = 1080;
  queryMonitorWorkArea(workW, workH);
  panelWidthPx_ = hud_fmt::computeControlPanelWidth(dockedOutside_, winW, workW);
  const int maxH = dockedOutside_
      ? std::max(260, workH - 20 - 24)
      : std::max(240, winH - 20);
  gtk_widget_set_size_request(panelShell_, panelWidthPx_, -1);
  gtk_scrolled_window_set_max_content_height(GTK_SCROLLED_WINDOW(scrollWin_), std::max(160, maxH - 72));
  if (!dockedOutside_) {
    updateInternalPanelAnchor(winH);
  }
}

void HudPanel::showOrRepositionExternalPopup(bool forceReanchor) {
  if (!dockedOutside_ || !open_) return;
  ensureExternalPopup();
  if (!panelPopup_ || !parentWin_ || !anchorWidget_) return;
  if (!gtk_widget_get_realized(GTK_WIDGET(parentWin_)) || !gtk_widget_get_realized(anchorWidget_)) return;
  if (!gtk_widget_get_window(GTK_WIDGET(parentWin_))) return;

  const int aw = std::max(1, gtk_widget_get_allocated_width(anchorWidget_));
  const int ah = std::max(1, gtk_widget_get_allocated_height(anchorWidget_));
  const double frac = std::clamp(anchorFraction_, 0.0, 1.0);
  const double capH = 42.0;
  const double minY = 8.0;
  const double maxY = std::max(minY, static_cast<double>(ah) - capH - 8.0);
  const int anchorLocalY = static_cast<int>(std::lround(minY + (maxY - minY) * frac + capH * 0.5));

  gint lx = 0;
  gint ly = anchorLocalY;
  if (!gtk_widget_translate_coordinates(anchorWidget_, GTK_WIDGET(parentWin_), 0, anchorLocalY, &lx, &ly)) {
    GtkAllocation ca{};
    gtk_widget_get_allocation(anchorWidget_, &ca);
    lx = ca.x;
    ly = ca.y + anchorLocalY;
  }

  gtk_widget_show(panelShell_);
  if (!gtk_widget_get_realized(panelPopup_)) {
    gtk_widget_realize(panelPopup_);
  }
  GdkWindow* popGdk = gtk_widget_get_window(panelPopup_);
  if (!popGdk) return;

  GtkRequisition nat{};
  gtk_widget_get_preferred_size(panelShell_, nullptr, &nat);
  const int natH = nat.height;
  const int rx = lx + aw;
  int prx = 0, pry = 0;
  gdk_window_get_origin(gtk_widget_get_window(GTK_WIDGET(parentWin_)), &prx, &pry);
  const bool mapped = gtk_widget_get_mapped(panelPopup_);
  const bool anchorChanged = (std::abs(rx - lastAnchorX_) >= 2 || std::abs(ly - lastAnchorY_) >= 2 ||
                              prx != lastParentRootX_ || pry != lastParentRootY_);
  const bool heightChanged = (std::abs(natH - lastPopupH_) >= 4);
  const bool pageChanged = (page_ != lastPopupPage_);
  if (mapped && !forceReanchor && !anchorChanged && !heightChanged && !pageChanged) {
    return;
  }

  lastAnchorX_ = rx;
  lastAnchorY_ = ly;
  lastParentRootX_ = prx;
  lastParentRootY_ = pry;
  lastPopupH_ = natH;
  lastPopupPage_ = page_;

  if (mapped) {
    gtk_widget_hide(panelPopup_);
  }

  // Span the full canvas width so GDK_ANCHOR_FLIP_X flips cleanly to the window's left edge
  // instead of overlapping the remote screen. panelShell_ has symmetric 12px transparent margins
  // for box-shadow inside panelPopup_; rect_anchor_dx = -4 yields an 8px visible gap.
  GdkRectangle rect{};
  rect.x = lx;
  rect.y = ly;
  rect.width = aw;
  rect.height = 1;
  gdk_window_move_to_rect(
      popGdk,
      &rect,
      GDK_GRAVITY_EAST,
      GDK_GRAVITY_WEST,
      static_cast<GdkAnchorHints>(GDK_ANCHOR_FLIP_X | GDK_ANCHOR_SLIDE_Y),
      -4,
      0);
  gtk_widget_show(panelPopup_);
}

void HudPanel::open(HudPage page, const HudSnapshot& snap, int winW, int winH, double anchorFraction) {
  snap_ = snap;
  page_ = page;
  anchorFraction_ = anchorFraction;
  open_ = true;
  heroScrollX_ = 0.0;
  applyTheme(snap.isLightTheme, snap.uiFont);

  syncDockContainer(shouldDockOutside(winW));
  updatePanelGeometry(winW, winH);

  rebuildCurrentPage(false);
  if (dockedOutside_) {
    if (panelScrim_) gtk_widget_hide(panelScrim_);
    showOrRepositionExternalPopup(true);
  } else {
    if (panelPopup_) gtk_widget_hide(panelPopup_);
    updateInternalPanelAnchor(winH);
    gtk_widget_show(panelScrim_);
  }
}

void HudPanel::close() {
  cancelHeroTileReorder(true);
  open_ = false;
  lastAnchorX_ = -1;
  lastAnchorY_ = -1;
  lastParentRootX_ = -99999;
  lastParentRootY_ = -99999;
  lastPopupH_ = 0;
  if (panelPopup_) gtk_widget_hide(panelPopup_);
  if (panelScrim_) gtk_widget_hide(panelScrim_);
}

void HudPanel::updateSnapshot(const HudSnapshot& snap, int winW, int winH, double anchorFraction) {
  snap_ = snap;
  anchorFraction_ = anchorFraction;
  applyTheme(snap.isLightTheme, snap.uiFont);
  if (!open_) return;
  const bool wantDock = shouldDockOutside(winW);
  const bool dockChanged = (wantDock != dockedOutside_);
  if (dockChanged) {
    syncDockContainer(wantDock);
  }
  if (heroReordering_) return;
  updatePanelGeometry(winW, winH);
  rebuildCurrentPage(true);
  if (dockedOutside_) {
    if (panelScrim_) gtk_widget_hide(panelScrim_);
    showOrRepositionExternalPopup(dockChanged);
  } else {
    if (panelPopup_) gtk_widget_hide(panelPopup_);
    updateInternalPanelAnchor(winH);
    gtk_widget_show(panelScrim_);
  }
}

void HudPanel::repositionIfDocked(int winW, int winH, double anchorFraction) {
  anchorFraction_ = anchorFraction;
  if (!open_ || !dockedOutside_) return;
  updatePanelGeometry(winW, winH);
  showOrRepositionExternalPopup(false);
}

void HudPanel::updateLiveHomeHeader() {
  if (!open_ || page_ != HudPage::Home) return;
  const char* okHex = snap_.isLightTheme ? "#16A34A" : "#34C759";
  const char* warnHex = snap_.isLightTheme ? "#D97706" : "#F59E0B";
  if (homeDotWidget_) {
    setDotColor(homeDotWidget_, (snap_.connected && !snap_.isAdaptingResolution && !snap_.interceptPaused) ? okHex : warnHex);
  }
  if (homeCodecBadgeLbl_) {
    std::string codec = snap_.streamCodecTag.empty() ? (snap_.cfg.preferHevc ? "HEVC" : "H.264") : snap_.streamCodecTag;
    if (codec == "H264") codec = "H.264";
    gtk_label_set_text(GTK_LABEL(homeCodecBadgeLbl_), codec.c_str());
  }
  if (homeMicBadgeLbl_) {
    gtk_widget_set_visible(homeMicBadgeLbl_, snap_.microphoneStreaming);
  }
  if (!homeSubtitleLbl_) return;

  std::string subText;
  const char* subCls = "ldq-home-sub";
  if (!snap_.statusNotice.empty()) {
    subText = snap_.statusNotice;
    auto tone = hud_fmt::classifyStatusNoticeTone(snap_.statusNotice, snap_.isAdaptingResolution, snap_.interceptPaused);
    if (tone == hud_fmt::HudNoticeTone::Warning) subCls = "ldq-home-sub-warn";
    else if (tone == hud_fmt::HudNoticeTone::Danger) subCls = "ldq-home-sub-danger";
  } else {
    std::string modeTxt;
    for (const auto& rt : snap_.telemetry.routes) {
      if (rt.current && !rt.label.empty()) {
        modeTxt = rt.label;
        break;
      }
    }
    if (modeTxt.empty()) {
      modeTxt = !snap_.telemetry.modeLabel.empty()
                    ? snap_.telemetry.modeLabel
                    : hud_fmt::resolveHudTransportModeLabel(snap_.cfg, snap_.telemetry);
    }
    subText = modeTxt;
    if (snap_.actualW > 0 && snap_.actualH > 0) {
      subText += " · " + std::to_string(snap_.actualW) + "×" + std::to_string(snap_.actualH);
    }
    if (snap_.interceptPaused) {
      subText += " · 拦截暂停";
      subCls = "ldq-home-sub-warn";
    } else if (snap_.isAdaptingResolution) {
      subCls = "ldq-home-sub-warn";
    }
  }
  gtk_label_set_text(GTK_LABEL(homeSubtitleLbl_), subText.c_str());
  GtkStyleContext* sc = gtk_widget_get_style_context(homeSubtitleLbl_);
  gtk_style_context_remove_class(sc, "ldq-home-sub");
  gtk_style_context_remove_class(sc, "ldq-home-sub-warn");
  gtk_style_context_remove_class(sc, "ldq-home-sub-danger");
  gtk_style_context_add_class(sc, subCls);
}

void HudPanel::updateLiveTelemetryOnly(const HudSnapshot& snap) {
  snap_.telemetry = snap.telemetry;
  snap_.connected = snap.connected;
  snap_.actualW = snap.actualW;
  snap_.actualH = snap.actualH;
  snap_.elapsedSeconds = snap.elapsedSeconds;
  snap_.streamFpsNow = snap.streamFpsNow;
  snap_.streamRxMbps = snap.streamRxMbps;
  snap_.streamCodecTag = snap.streamCodecTag;
  snap_.networkLabel = snap.networkLabel;
  snap_.streamRetransTotal = snap.streamRetransTotal;
  snap_.statusNotice = snap.statusNotice;
  snap_.isAdaptingResolution = snap.isAdaptingResolution;
  snap_.interceptPaused = snap.interceptPaused;

  if (!open_) return;
  if (page_ == HudPage::Home) {
    updateLiveHomeHeader();
    return;
  }
  if (page_ != HudPage::Network || !netRttValLbl_) return;

  char buf[96]{};
  if (snap_.telemetry.rttMs >= 0.0) {
    std::snprintf(buf, sizeof(buf), "%.1f ms", snap_.telemetry.rttMs);
    gtk_label_set_text(GTK_LABEL(netRttValLbl_), buf);
    GtkStyleContext* sc = gtk_widget_get_style_context(netRttValLbl_);
    gtk_style_context_remove_class(sc, "ldq-val-big");
    gtk_style_context_remove_class(sc, "ldq-val-alert");
    gtk_style_context_add_class(sc, snap_.telemetry.rttMs > kHudRttAlertThresholdMs ? "ldq-val-alert" : "ldq-val-big");
    if (snap_.telemetry.minRttMs >= 0.0) {
      std::snprintf(buf, sizeof(buf), "最小 %.1f ms", snap_.telemetry.minRttMs);
      gtk_label_set_text(GTK_LABEL(netRttSubLbl_), buf);
    }
  }
  const double loss = std::max(0.0, snap_.telemetry.lossPct);
  const double jit = std::max(0.0, snap_.telemetry.jitterMs);
  if (loss > 0.0 && loss < 10.0) {
    std::snprintf(buf, sizeof(buf), "%.2f%% · ±%.1f ms", loss, jit);
  } else {
    std::snprintf(buf, sizeof(buf), "%.1f%% · ±%.1f ms", loss, jit);
  }
  gtk_label_set_text(GTK_LABEL(netLossValLbl_), buf);
  {
    GtkStyleContext* sc = gtk_widget_get_style_context(netLossValLbl_);
    gtk_style_context_remove_class(sc, "ldq-val-big");
    gtk_style_context_remove_class(sc, "ldq-val-alert");
    gtk_style_context_add_class(sc, loss > kHudLossAlertThresholdPercent ? "ldq-val-alert" : "ldq-val-big");
  }
  std::string retStr = "重传 " + std::to_string(hud_fmt::resolveEffectiveRetransTotal(snap_.streamRetransTotal, snap_.telemetry));
  gtk_label_set_text(GTK_LABEL(netLossSubLbl_), retStr.c_str());

  const uint64_t rxBps = hud_fmt::resolveEffectiveRxBytesPerSec(snap_.cfg, snap_.telemetry, snap_.streamRxMbps);
  gtk_label_set_text(GTK_LABEL(netRxValLbl_), hud_fmt::formatBitrateSpaced(rxBps).c_str());
  gtk_label_set_text(GTK_LABEL(netRxSubLbl_), ("累计 " + hud_fmt::formatBytesTotal(snap_.telemetry.totalRxBytes)).c_str());

  gtk_label_set_text(GTK_LABEL(netTxValLbl_), hud_fmt::formatBitrateSpaced(snap_.telemetry.txBytesPerSec).c_str());
  gtk_label_set_text(GTK_LABEL(netTxSubLbl_), ("累计 " + hud_fmt::formatBytesTotal(snap_.telemetry.totalTxBytes)).c_str());

  int fpsInt = static_cast<int>(std::llround(snap_.streamFpsNow > 0.5 ? snap_.streamFpsNow : static_cast<double>(snap_.cfg.streamFps)));
  std::snprintf(buf, sizeof(buf), "%d fps", std::max(0, fpsInt));
  gtk_label_set_text(GTK_LABEL(netParamValLbl_), buf);
  std::string codec = snap_.streamCodecTag.empty() ? (snap_.cfg.preferHevc ? "HEVC" : "H.264") : snap_.streamCodecTag;
  if (codec == "H264") codec = "H.264";
  std::snprintf(buf, sizeof(buf), "%d×%d · %s", snap_.actualW, snap_.actualH, codec.c_str());
  gtk_label_set_text(GTK_LABEL(netParamSubLbl_), buf);

  std::string infoTop = hud_fmt::formatElapsedHms(snap_.elapsedSeconds) + " · " + (snap_.networkLabel.empty() ? "Network" : snap_.networkLabel);
  gtk_label_set_text(GTK_LABEL(netInfoValLbl_), infoTop.c_str());
  std::string infoBot = !snap_.telemetry.activeAddr.empty()
                            ? hud_fmt::formatRouteAddrForDisplay(snap_.telemetry.activeAddr)
                            : hud_fmt::resolveHudTransportModeLabel(snap_.cfg, snap_.telemetry);
  gtk_label_set_text(GTK_LABEL(netInfoSubLbl_), infoBot.c_str());

  // Refresh single-line route monitor metrics in-place
  auto routes = hud_fmt::filterMonitorRoutesForDisplay(snap_.telemetry.routes);
  if (netReachCountLbl_) {
    int reachCnt = 0;
    for (const auto& rt : routes) {
      if (rt.reachable) ++reachCnt;
    }
    gtk_label_set_text(GTK_LABEL(netReachCountLbl_), (std::to_string(reachCnt) + " 条可达").c_str());
  }
  const char* okHex = snap_.isLightTheme ? "#16A34A" : "#34C759";
  const char* mutHex = snap_.isLightTheme ? "#9CA3AF" : "#71717A";
  const char* errHex = snap_.isLightTheme ? "#DC2626" : "#EF4444";
  for (const auto& rt : routes) {
    auto it = liveRouteRows_.find(routeStructuralKey(rt));
    if (it == liveRouteRows_.end()) continue;
    if (it->second.metricLbl) {
      gtk_label_set_text(GTK_LABEL(it->second.metricLbl), formatRouteRightText(rt).c_str());
    }
    if (it->second.dotWidget) {
      setDotColor(it->second.dotWidget, rt.current ? okHex : (rt.reachable ? mutHex : errHex));
    }
  }
}

void HudPanel::showWaitModal(
    WaitModalMode mode,
    const std::string& badge,
    const std::string& title,
    const std::string& subtitle,
    const std::string& primaryBtnLabel,
    const std::string& elapsedText,
    bool isDanger,
    bool isWarning) {
  waitMode_ = mode;
  if (!waitScrim_) return;
  gtk_label_set_text(GTK_LABEL(waitBadgeLbl_), badge.c_str());
  GtkStyleContext* sc = gtk_widget_get_style_context(waitBadgeBox_);
  gtk_style_context_remove_class(sc, "ldq-badge-neutral");
  gtk_style_context_remove_class(sc, "ldq-badge-warn");
  gtk_style_context_remove_class(sc, "ldq-badge-danger");
  gtk_style_context_add_class(sc, isDanger ? "ldq-badge-danger" : (isWarning ? "ldq-badge-warn" : "ldq-badge-neutral"));

  const char* accentHex = isDanger
      ? (snap_.isLightTheme ? "#DC2626" : "#EF4444")
      : (isWarning ? (snap_.isLightTheme ? "#D97706" : "#F59E0B")
                   : (snap_.isLightTheme ? "#18181B" : "#FAFAFA"));
  if (waitBadgeDot_) setDotColor(waitBadgeDot_, accentHex);
  if (waitStatusDot_) setDotColor(waitStatusDot_, accentHex);

  gtk_label_set_text(GTK_LABEL(waitTitleLbl_), title.c_str());
  gtk_label_set_text(GTK_LABEL(waitSubLbl_), subtitle.c_str());

  const bool isEnded = (mode == WaitModalMode::SessionEnded);
  const bool isConnectingOnly = (mode == WaitModalMode::Connecting || mode == WaitModalMode::AwaitingConsent);
  if (elapsedText.empty()) {
    gtk_spinner_stop(GTK_SPINNER(waitSpinner_));
    gtk_widget_hide(waitStatusPill_);
  } else {
    gtk_label_set_text(GTK_LABEL(waitElapsedLbl_), elapsedText.c_str());
    gtk_widget_show(waitStatusPill_);
    if (isEnded) {
      gtk_spinner_stop(GTK_SPINNER(waitSpinner_));
      gtk_widget_hide(waitSpinner_);
      gtk_widget_show(waitStatusDot_);
    } else {
      gtk_widget_hide(waitStatusDot_);
      gtk_widget_show(waitSpinner_);
      gtk_spinner_start(GTK_SPINNER(waitSpinner_));
    }
  }

  GtkStyleContext* cancelSc = gtk_widget_get_style_context(waitCancelBtn_);
  gtk_style_context_remove_class(cancelSc, "ldq-action-btn");
  gtk_style_context_remove_class(cancelSc, "ldq-danger-btn");
  if (isConnectingOnly) {
    gtk_style_context_add_class(cancelSc, "ldq-action-btn");
    gtk_button_set_label(GTK_BUTTON(waitCancelBtn_), "取消");
  } else {
    gtk_style_context_add_class(cancelSc, "ldq-danger-btn");
    gtk_button_set_label(GTK_BUTTON(waitCancelBtn_), isEnded ? "退出会话" : "退出");
  }

  if (primaryBtnLabel.empty()) {
    gtk_widget_hide(waitRetryBtn_);
  } else {
    gtk_button_set_label(GTK_BUTTON(waitRetryBtn_), primaryBtnLabel.c_str());
    gtk_widget_show(waitRetryBtn_);
  }
  gtk_widget_show(waitScrim_);
}

void HudPanel::updateWaitModalElapsed(const std::string& elapsedText) {
  if (waitMode_ == WaitModalMode::Hidden || !waitElapsedLbl_) return;
  if (elapsedText.empty()) {
    gtk_spinner_stop(GTK_SPINNER(waitSpinner_));
    gtk_widget_hide(waitStatusPill_);
  } else {
    gtk_label_set_text(GTK_LABEL(waitElapsedLbl_), elapsedText.c_str());
    gtk_widget_show(waitStatusPill_);
  }
}

void HudPanel::hideWaitModal() {
  waitMode_ = WaitModalMode::Hidden;
  if (waitSpinner_) gtk_spinner_stop(GTK_SPINNER(waitSpinner_));
  if (waitScrim_) gtk_widget_hide(waitScrim_);
}

bool HudPanel::isActiveDisplayPhysical() const {
  if (snap_.cfg.isAndroidHost()) return false;
  const std::string curId = currentEffectiveDisplayId();
  if (curId == "vdd") return false;
  if (!curId.empty()) {
    for (const auto& d : snap_.displays.displays) {
      if (d.id == curId) return !d.isVirtual;
    }
    return true;
  }
  return !snap_.cfg.useVirtualDisplay;
}

std::string HudPanel::currentEffectiveDisplayId() const {
  if (!snap_.cfg.selectedDisplayId.empty()) return snap_.cfg.selectedDisplayId;
  if (!snap_.displays.activeDisplayId.empty()) return snap_.displays.activeDisplayId;
  return snap_.cfg.useVirtualDisplay ? "vdd" : "";
}

int HudPanel::currentPanelInnerWidth(int cardPadX) const {
  // panelWidthPx_ minus 24px contentBox horizontal margins minus card inner padding
  return std::max(220, panelWidthPx_ - 24 - cardPadX * 2);
}

GtkWidget* HudPanel::makeSvgIconWidget(const SvgStrokeIconSpec& spec, int sizePx, const std::string& colorHex) {
  GtkWidget* da = gtk_drawing_area_new();
  gtk_widget_set_size_request(da, sizePx, sizePx);
  gtk_widget_set_halign(da, GTK_ALIGN_CENTER);
  gtk_widget_set_valign(da, GTK_ALIGN_CENTER);
  auto* st = new SvgDrawState{};
  st->spec = &spec;
  parseHexRgb(colorHex, st->r, st->g, st->b);
  st->a = 1.0;
  g_signal_connect_data(da, "draw", G_CALLBACK(onSvgDraw), st,
                        +[](gpointer d, GClosure*) { delete static_cast<SvgDrawState*>(d); },
                        static_cast<GConnectFlags>(0));
  return da;
}

GtkWidget* HudPanel::makeChevronWidget(ChevronDir dir, int sizePx, const std::string& colorHex) {
  GtkWidget* da = gtk_drawing_area_new();
  gtk_widget_set_size_request(da, sizePx, sizePx);
  gtk_widget_set_halign(da, GTK_ALIGN_CENTER);
  gtk_widget_set_valign(da, GTK_ALIGN_CENTER);
  auto* st = new ChevronDrawState{};
  st->dir = (dir == ChevronDir::Left) ? 0 : (dir == ChevronDir::Right ? 1 : 2);
  parseHexRgb(colorHex, st->r, st->g, st->b);
  g_signal_connect_data(da, "draw", G_CALLBACK(onChevronDraw), st,
                        +[](gpointer d, GClosure*) { delete static_cast<ChevronDrawState*>(d); },
                        static_cast<GConnectFlags>(0));
  return da;
}

GtkWidget* HudPanel::makeDotWidget(int diameterPx, const std::string& colorHex) {
  GtkWidget* da = gtk_drawing_area_new();
  gtk_widget_set_size_request(da, diameterPx, diameterPx);
  gtk_widget_set_halign(da, GTK_ALIGN_CENTER);
  gtk_widget_set_valign(da, GTK_ALIGN_CENTER);
  auto* st = new DotDrawState{};
  st->diameter = diameterPx;
  parseHexRgb(colorHex, st->r, st->g, st->b);
  g_object_set_data(G_OBJECT(da), "ldq-dot-state", st);
  g_signal_connect_data(da, "draw", G_CALLBACK(onDotDraw), st,
                        +[](gpointer d, GClosure*) { delete static_cast<DotDrawState*>(d); },
                        static_cast<GConnectFlags>(0));
  return da;
}

GtkWidget* HudPanel::makeDivider() {
  GtkWidget* d = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 0);
  gtk_style_context_add_class(gtk_widget_get_style_context(d), "ldq-divider");
  gtk_widget_set_hexpand(d, TRUE);
  return d;
}

GtkWidget* HudPanel::makeSectionTitle(const std::string& title) {
  GtkWidget* lbl = gtk_label_new(title.c_str());
  gtk_label_set_xalign(GTK_LABEL(lbl), 0.0f);
  gtk_style_context_add_class(gtk_widget_get_style_context(lbl), "ldq-section-title");
  return lbl;
}

GtkWidget* HudPanel::makePillSwitch(bool isOn, bool enabled) {
  GtkWidget* da = gtk_drawing_area_new();
  gtk_widget_set_size_request(da, 40, 22);
  gtk_widget_set_valign(da, GTK_ALIGN_CENTER);
  auto* st = new PillSwitchState{isOn, enabled, snap_.isLightTheme};
  g_signal_connect_data(da, "draw", G_CALLBACK(onPillSwitchDraw), st,
                        +[](gpointer d, GClosure*) { delete static_cast<PillSwitchState*>(d); },
                        static_cast<GConnectFlags>(0));
  return da;
}

GtkWidget* HudPanel::makeToggleRow(
    const std::string& title,
    const std::string& subtitle,
    bool isOn,
    bool enabled,
    std::function<void(bool)> onToggle) {
  GtkWidget* btn = gtk_button_new();
  gtk_style_context_add_class(gtk_widget_get_style_context(btn), "ldq-toggle-row");
  gtk_widget_set_sensitive(btn, enabled);

  GtkWidget* row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 10);
  gtk_container_add(GTK_CONTAINER(btn), row);

  GtkWidget* txtCol = gtk_box_new(GTK_ORIENTATION_VERTICAL, 2);
  gtk_widget_set_hexpand(txtCol, TRUE);
  GtkWidget* tLbl = gtk_label_new(title.c_str());
  gtk_label_set_xalign(GTK_LABEL(tLbl), 0.0f);
  gtk_style_context_add_class(gtk_widget_get_style_context(tLbl), enabled ? "ldq-label-pri" : "ldq-label-mut");
  gtk_box_pack_start(GTK_BOX(txtCol), tLbl, FALSE, FALSE, 0);
  if (!subtitle.empty()) {
    GtkWidget* sLbl = gtk_label_new(subtitle.c_str());
    gtk_label_set_xalign(GTK_LABEL(sLbl), 0.0f);
    gtk_label_set_line_wrap(GTK_LABEL(sLbl), TRUE);
    gtk_label_set_max_width_chars(GTK_LABEL(sLbl), 34);
    gtk_style_context_add_class(gtk_widget_get_style_context(sLbl), "ldq-label-mut");
    gtk_box_pack_start(GTK_BOX(txtCol), sLbl, FALSE, FALSE, 0);
  }
  gtk_box_pack_start(GTK_BOX(row), txtCol, TRUE, TRUE, 0);

  GtkWidget* sw = makePillSwitch(isOn, enabled);
  gtk_box_pack_end(GTK_BOX(row), sw, FALSE, FALSE, 0);

  if (enabled && onToggle) {
    bool nextVal = !isOn;
    connectClicked(btn, [cb = std::move(onToggle), nextVal]() { cb(nextVal); });
  }
  return btn;
}

void HudPanel::beginHeroTileReorder() {
  heroHoldTimerId_ = 0;
  if (!heroDragBtn_ || !heroRow_ || heroDragKey_.empty() || heroTileOrder_.size() <= 1 || heroReordering_) return;
  heroReordering_ = true;
  heroDragMoved_ = false;
  heroSuppressNextClick_ = true;
  heroDragStartXRoot_ = heroLastXRoot_;
  heroDragAnchorXRoot_ = heroLastXRoot_;
  gtk_style_context_add_class(gtk_widget_get_style_context(heroDragBtn_), "ldq-hero-tile-dragging");
  if (heroAutoScrollTimerId_ == 0) {
    heroAutoScrollTimerId_ = g_timeout_add(16, +[](gpointer data) -> gboolean {
      auto* self = static_cast<HudPanel*>(data);
      if (!self || !self->heroReordering_ || !self->heroScroll_) {
        if (self) self->heroAutoScrollTimerId_ = 0;
        return G_SOURCE_REMOVE;
      }
      if (!self->heroDragMoved_ || !self->heroHasValidScrollLocalX_) {
        return G_SOURCE_CONTINUE;
      }
      GtkAdjustment* adj = gtk_scrolled_window_get_hadjustment(GTK_SCROLLED_WINDOW(self->heroScroll_));
      if (!adj) return G_SOURCE_CONTINUE;
      const double upper = gtk_adjustment_get_upper(adj);
      const double page = gtk_adjustment_get_page_size(adj);
      const double maxV = std::max(0.0, upper - page);
      if (maxV <= 0.5) return G_SOURCE_CONTINUE;
      // Compare in heroScroll's own viewport coordinate space (safe on both Wayland and X11/CSD).
      const double vpWidth = static_cast<double>(gtk_widget_get_allocated_width(self->heroScroll_));
      if (vpWidth <= 1.0) return G_SOURCE_CONTINUE;
      const double delta = hud_fmt::computeHeroTileAutoScrollDeltaPx(self->heroLastScrollLocalX_, 0.0, vpWidth, 36.0, 10.0);
      if (std::fabs(delta) > 0.01) {
        const double cur = gtk_adjustment_get_value(adj);
        const double next = std::clamp(cur + delta, 0.0, maxV);
        const double consumed = next - cur;
        if (std::fabs(consumed) > 0.01) {
          gtk_adjustment_set_value(adj, next);
          self->heroDragAnchorXRoot_ -= consumed;
          self->updateHeroTileReorder(self->heroLastXRoot_);
        }
      }
      return G_SOURCE_CONTINUE;
    }, this);
  }
}

void HudPanel::updateHeroTileReorder(double xRoot) {
  if (!heroReordering_ || !heroRow_ || !heroDragBtn_ || heroDragKey_.empty()) return;
  heroLastXRoot_ = xRoot;
  if (heroHasValidScrollLocalX_) {
    heroLastScrollLocalX_ = heroPressScrollLocalX_ + (xRoot - heroPressStartXRoot_);
  }
  if (!heroDragMoved_ && std::fabs(xRoot - heroDragStartXRoot_) >= 3.0) {
    heroDragMoved_ = true;
  }
  auto it = std::find(heroTileOrder_.begin(), heroTileOrder_.end(), heroDragKey_);
  if (it == heroTileOrder_.end()) return;
  const int curIdx = static_cast<int>(std::distance(heroTileOrder_.begin(), it));
  const double dx = xRoot - heroDragAnchorXRoot_;
  const int targetIdx = hud_fmt::computeHeroTileSwapTargetIndex(
      curIdx, heroTileW_, heroTileSpacing_, dx, static_cast<int>(heroTileOrder_.size()));
  if (targetIdx != curIdx && targetIdx >= 0 && static_cast<size_t>(targetIdx) < heroTileOrder_.size()) {
    const std::string targetKey = heroTileOrder_[static_cast<size_t>(targetIdx)];
    heroTileOrder_ = hud_fmt::reorderHeroFullOrderByVisibleSwap(heroTileOrder_, heroDragKey_, targetKey);
    gtk_box_reorder_child(GTK_BOX(heroRow_), heroDragBtn_, targetIdx);
    heroDragAnchorXRoot_ += static_cast<double>((targetIdx - curIdx) * (heroTileW_ + heroTileSpacing_));
  }
}

void HudPanel::finishHeroTileReorder() {
  if (heroHoldTimerId_ != 0) {
    g_source_remove(heroHoldTimerId_);
    heroHoldTimerId_ = 0;
  }
  if (heroAutoScrollTimerId_ != 0) {
    g_source_remove(heroAutoScrollTimerId_);
    heroAutoScrollTimerId_ = 0;
  }
  if (heroDragBtn_) {
    gtk_style_context_remove_class(gtk_widget_get_style_context(heroDragBtn_), "ldq-hero-tile-dragging");
  }
  const bool wasReordering = heroReordering_;
  const bool changed = wasReordering && (heroTileOrder_ != heroReorderStartOrder_);
  heroReordering_ = false;
  heroDragMoved_ = false;
  heroHasValidScrollLocalX_ = false;
  heroDragBtn_ = nullptr;
  heroDragKey_.clear();
  heroReorderStartOrder_.clear();
  if (changed) {
    saveHudHeroTileOrderRaw(hud_fmt::formatHeroTileOrder(heroTileOrder_));
  }
  if (wasReordering) {
    if (heroSuppressTimerId_ != 0) {
      g_source_remove(heroSuppressTimerId_);
    }
    heroSuppressTimerId_ = g_timeout_add(220, +[](gpointer data) -> gboolean {
      auto* self = static_cast<HudPanel*>(data);
      if (self) {
        self->heroSuppressNextClick_ = false;
        self->heroSuppressTimerId_ = 0;
      }
      return G_SOURCE_REMOVE;
    }, this);
  }
}

void HudPanel::cancelHeroTileReorder(bool restoreOrder) {
  if (heroHoldTimerId_ != 0) {
    g_source_remove(heroHoldTimerId_);
    heroHoldTimerId_ = 0;
  }
  if (heroAutoScrollTimerId_ != 0) {
    g_source_remove(heroAutoScrollTimerId_);
    heroAutoScrollTimerId_ = 0;
  }
  if (heroDragBtn_) {
    gtk_style_context_remove_class(gtk_widget_get_style_context(heroDragBtn_), "ldq-hero-tile-dragging");
  }
  if (heroReordering_ && restoreOrder && !heroReorderStartOrder_.empty()) {
    heroTileOrder_ = heroReorderStartOrder_;
  }
  heroReordering_ = false;
  heroDragMoved_ = false;
  heroHasValidScrollLocalX_ = false;
  heroSuppressNextClick_ = false;
  heroDragBtn_ = nullptr;
  heroRow_ = nullptr;
  heroScroll_ = nullptr;
  heroDragKey_.clear();
  heroReorderStartOrder_.clear();
}

GtkWidget* HudPanel::makeHeroTile(
    const std::string& tileKey,
    const SvgStrokeIconSpec& icon,
    const std::string& label,
    int tileW,
    bool selected,
    bool danger,
    std::function<void()> onClick) {
  GtkWidget* btn = gtk_button_new();
  const char* cls = danger ? "ldq-hero-tile-danger" : (selected ? "ldq-hero-tile-active" : "ldq-hero-tile");
  gtk_style_context_add_class(gtk_widget_get_style_context(btn), cls);
  gtk_widget_set_size_request(btn, tileW, 62);
  gtk_widget_add_events(btn, GDK_BUTTON_PRESS_MASK | GDK_BUTTON_RELEASE_MASK | GDK_POINTER_MOTION_MASK);

  std::string iconHex;
  if (danger) {
    iconHex = snap_.isLightTheme ? "#DC2626" : "#EF4444";
  } else if (selected) {
    iconHex = snap_.isLightTheme ? "#FFFFFF" : "#09090B";
  } else {
    iconHex = snap_.isLightTheme ? "#374151" : "#D4D4D8";
  }

  GtkWidget* col = gtk_box_new(GTK_ORIENTATION_VERTICAL, 5);
  gtk_widget_set_halign(col, GTK_ALIGN_CENTER);
  gtk_widget_set_valign(col, GTK_ALIGN_CENTER);
  gtk_box_pack_start(GTK_BOX(col), makeSvgIconWidget(icon, 19, iconHex), FALSE, FALSE, 0);
  GtkWidget* lbl = gtk_label_new(label.c_str());
  gtk_box_pack_start(GTK_BOX(col), lbl, FALSE, FALSE, 0);
  gtk_container_add(GTK_CONTAINER(btn), col);

  struct TileDragCtx {
    HudPanel* self;
    GtkWidget* btn;
    std::string key;
  };
  auto* dragCtx = new TileDragCtx{this, btn, tileKey};
  g_object_set_data_full(G_OBJECT(btn), "ldq-tile-drag-ctx", dragCtx, +[](gpointer d) {
    delete static_cast<TileDragCtx*>(d);
  });

  auto pressHandler = +[](GtkWidget*, GdkEventButton* ev, gpointer data) -> gboolean {
    auto* c = static_cast<TileDragCtx*>(data);
    if (!c || !c->self || ev->button != 1) return FALSE;
    HudPanel* self = c->self;
    if (self->heroTileOrder_.size() <= 1) return FALSE;
    if (self->heroHoldTimerId_ != 0) {
      g_source_remove(self->heroHoldTimerId_);
      self->heroHoldTimerId_ = 0;
    }
    self->heroDragBtn_ = c->btn;
    self->heroDragKey_ = c->key;
    self->heroReorderStartOrder_ = self->heroTileOrder_;
    self->heroPressStartXRoot_ = ev->x_root;
    self->heroPressStartYRoot_ = ev->y_root;
    self->heroLastXRoot_ = ev->x_root;
    self->heroDragStartXRoot_ = ev->x_root;
    self->heroHasValidScrollLocalX_ = false;
    self->heroPressScrollLocalX_ = 0.0;
    self->heroLastScrollLocalX_ = 0.0;
    if (self->heroScroll_) {
      gint sx = 0;
      gint sy = 0;
      if (gtk_widget_translate_coordinates(c->btn, self->heroScroll_,
                                           static_cast<gint>(std::lround(ev->x)),
                                           static_cast<gint>(std::lround(ev->y)),
                                           &sx, &sy)) {
        self->heroHasValidScrollLocalX_ = true;
        self->heroPressScrollLocalX_ = static_cast<double>(sx);
        self->heroLastScrollLocalX_ = static_cast<double>(sx);
      }
    }
    self->heroReordering_ = false;
    self->heroDragMoved_ = false;
    self->heroSuppressNextClick_ = false;
    self->heroHoldTimerId_ = g_timeout_add(300, +[](gpointer d) -> gboolean {
      auto* s = static_cast<HudPanel*>(d);
      if (s) s->beginHeroTileReorder();
      return G_SOURCE_REMOVE;
    }, self);
    return FALSE;
  };
  g_signal_connect(btn, "button-press-event", G_CALLBACK(pressHandler), dragCtx);

  g_signal_connect(btn, "motion-notify-event", G_CALLBACK(+[](GtkWidget*, GdkEventMotion* ev, gpointer data) -> gboolean {
    auto* c = static_cast<TileDragCtx*>(data);
    if (!c || !c->self || c->self->heroDragBtn_ != c->btn) return FALSE;
    HudPanel* self = c->self;
    self->heroLastXRoot_ = ev->x_root;
    if (self->heroHasValidScrollLocalX_) {
      self->heroLastScrollLocalX_ = self->heroPressScrollLocalX_ + (ev->x_root - self->heroPressStartXRoot_);
    }
    if (!self->heroReordering_) {
      if (std::hypot(ev->x_root - self->heroPressStartXRoot_, ev->y_root - self->heroPressStartYRoot_) > 6.0) {
        if (self->heroHoldTimerId_ != 0) {
          g_source_remove(self->heroHoldTimerId_);
          self->heroHoldTimerId_ = 0;
        }
        self->heroDragBtn_ = nullptr;
        self->heroDragKey_.clear();
      }
      return FALSE;
    }
    self->updateHeroTileReorder(ev->x_root);
    return TRUE;
  }), dragCtx);

  g_signal_connect(btn, "button-release-event", G_CALLBACK(+[](GtkWidget*, GdkEventButton* ev, gpointer data) -> gboolean {
    auto* c = static_cast<TileDragCtx*>(data);
    if (!c || !c->self || ev->button != 1) return FALSE;
    HudPanel* self = c->self;
    if (self->heroDragBtn_ != c->btn && !self->heroReordering_) return FALSE;
    if (self->heroReordering_) {
      self->finishHeroTileReorder();
      return TRUE;
    }
    if (self->heroHoldTimerId_ != 0) {
      g_source_remove(self->heroHoldTimerId_);
      self->heroHoldTimerId_ = 0;
    }
    self->heroDragBtn_ = nullptr;
    self->heroDragKey_.clear();
    self->heroReorderStartOrder_.clear();
    return FALSE;
  }), dragCtx);

  connectClicked(btn, [this, fn = std::move(onClick)]() {
    if (heroSuppressNextClick_) {
      heroSuppressNextClick_ = false;
      return;
    }
    if (fn) fn();
  });
  return btn;
}

GtkWidget* HudPanel::makeNavRow(const SvgStrokeIconSpec& icon, const std::string& label, std::function<void()> onClick) {
  GtkWidget* btn = gtk_button_new();
  gtk_style_context_add_class(gtk_widget_get_style_context(btn), "ldq-nav-row");
  GtkWidget* row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 9);
  gtk_container_add(GTK_CONTAINER(btn), row);

  const std::string iconHex = snap_.isLightTheme ? "#4B5563" : "#A1A1AA";
  const std::string chevHex = snap_.isLightTheme ? "#6B7280" : "#71717A";
  gtk_box_pack_start(GTK_BOX(row), makeSvgIconWidget(icon, 16, iconHex), FALSE, FALSE, 0);

  GtkWidget* lbl = gtk_label_new(label.c_str());
  gtk_label_set_xalign(GTK_LABEL(lbl), 0.0f);
  gtk_widget_set_hexpand(lbl, TRUE);
  gtk_style_context_add_class(gtk_widget_get_style_context(lbl), "ldq-label-pri");
  gtk_box_pack_start(GTK_BOX(row), lbl, TRUE, TRUE, 0);

  gtk_box_pack_end(GTK_BOX(row), makeChevronWidget(ChevronDir::Right, 11, chevHex), FALSE, FALSE, 0);

  connectClicked(btn, std::move(onClick));
  return btn;
}

GtkWidget* HudPanel::makeSplitExpandRow(
    const std::string& title,
    const std::string& value,
    bool expanded,
    std::function<void()> onClick,
    GtkWidget** outValueLbl) {
  GtkWidget* btn = gtk_button_new();
  gtk_style_context_add_class(gtk_widget_get_style_context(btn), "ldq-nav-row");
  GtkWidget* row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
  gtk_container_add(GTK_CONTAINER(btn), row);

  GtkWidget* tLbl = gtk_label_new(title.c_str());
  gtk_label_set_xalign(GTK_LABEL(tLbl), 0.0f);
  gtk_style_context_add_class(gtk_widget_get_style_context(tLbl), "ldq-label-pri");
  gtk_box_pack_start(GTK_BOX(row), tLbl, FALSE, FALSE, 0);

  const std::string chevHex = snap_.isLightTheme ? "#6B7280" : "#71717A";
  gtk_box_pack_end(GTK_BOX(row), makeChevronWidget(expanded ? ChevronDir::Down : ChevronDir::Right, 11, chevHex), FALSE, FALSE, 0);

  GtkWidget* vLbl = gtk_label_new(value.c_str());
  gtk_label_set_xalign(GTK_LABEL(vLbl), 1.0f);
  gtk_label_set_ellipsize(GTK_LABEL(vLbl), PANGO_ELLIPSIZE_END);
  gtk_widget_set_hexpand(vLbl, TRUE);
  gtk_style_context_add_class(gtk_widget_get_style_context(vLbl), "ldq-label-sec");
  gtk_box_pack_end(GTK_BOX(row), vLbl, TRUE, TRUE, 0);
  if (outValueLbl) *outValueLbl = vLbl;

  connectClicked(btn, std::move(onClick));
  return btn;
}

GtkWidget* HudPanel::makeSegmentedBar(const std::vector<SegOption>& options) {
  GtkWidget* track = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 3);
  gtk_box_set_homogeneous(GTK_BOX(track), TRUE);
  gtk_style_context_add_class(gtk_widget_get_style_context(track), "ldq-seg-track");
  for (const auto& opt : options) {
    GtkWidget* btn = gtk_button_new_with_label(opt.label.c_str());
    gtk_style_context_add_class(gtk_widget_get_style_context(btn), opt.selected ? "ldq-seg-active" : "ldq-seg-item");
    gtk_widget_set_sensitive(btn, opt.enabled);
    if (opt.enabled && opt.onSelect) {
      connectClicked(btn, opt.onSelect);
    }
    gtk_box_pack_start(GTK_BOX(track), btn, TRUE, TRUE, 0);
  }
  return track;
}

GtkWidget* HudPanel::makeMonochromeSlider(double frac, std::function<void(double, bool)> onChange, bool enabled) {
  GtkWidget* da = gtk_drawing_area_new();
  gtk_widget_set_size_request(da, -1, 24);
  gtk_widget_add_events(da, GDK_BUTTON_PRESS_MASK | GDK_BUTTON_RELEASE_MASK |
                                GDK_POINTER_MOTION_MASK | GDK_ENTER_NOTIFY_MASK | GDK_LEAVE_NOTIFY_MASK);

  auto* st = new MonochromeSliderState{std::clamp(frac, 0.0, 1.0), snap_.isLightTheme, enabled, false, false, std::move(onChange)};
  g_signal_connect_data(da, "draw", G_CALLBACK(onSliderDraw), st,
                        +[](gpointer d, GClosure*) { delete static_cast<MonochromeSliderState*>(d); },
                        static_cast<GConnectFlags>(0));
  g_signal_connect(da, "button-press-event", G_CALLBACK(+[](GtkWidget* w, GdkEventButton* ev, gpointer data) -> gboolean {
    auto* s = static_cast<MonochromeSliderState*>(data);
    if (!s || !s->enabled || ev->button != 1) return FALSE;
    s->dragging = true;
    s->value = sliderFracFromX(w, ev->x);
    gtk_widget_queue_draw(w);
    if (s->onChange) s->onChange(s->value, false);
    return TRUE;
  }), st);
  g_signal_connect(da, "motion-notify-event", G_CALLBACK(+[](GtkWidget* w, GdkEventMotion* ev, gpointer data) -> gboolean {
    auto* s = static_cast<MonochromeSliderState*>(data);
    if (!s || !s->enabled || !s->dragging) return FALSE;
    s->value = sliderFracFromX(w, ev->x);
    gtk_widget_queue_draw(w);
    if (s->onChange) s->onChange(s->value, false);
    return TRUE;
  }), st);
  g_signal_connect(da, "button-release-event", G_CALLBACK(+[](GtkWidget* w, GdkEventButton* ev, gpointer data) -> gboolean {
    auto* s = static_cast<MonochromeSliderState*>(data);
    if (!s || !s->enabled || ev->button != 1 || !s->dragging) return FALSE;
    s->dragging = false;
    s->value = sliderFracFromX(w, ev->x);
    gtk_widget_queue_draw(w);
    if (s->onChange) s->onChange(s->value, true);
    return TRUE;
  }), st);
  g_signal_connect(da, "enter-notify-event", G_CALLBACK(+[](GtkWidget* w, GdkEventCrossing*, gpointer data) -> gboolean {
    auto* s = static_cast<MonochromeSliderState*>(data);
    if (s && s->enabled) { s->hovered = true; gtk_widget_queue_draw(w); }
    return FALSE;
  }), st);
  g_signal_connect(da, "leave-notify-event", G_CALLBACK(+[](GtkWidget* w, GdkEventCrossing*, gpointer data) -> gboolean {
    auto* s = static_cast<MonochromeSliderState*>(data);
    if (s && s->hovered) { s->hovered = false; gtk_widget_queue_draw(w); }
    return FALSE;
  }), st);
  return da;
}

GtkWidget* HudPanel::makeChip(const std::string& label, bool selected, bool enabled, std::function<void()> onClick) {
  GtkWidget* btn = gtk_button_new_with_label(label.c_str());
  gtk_style_context_add_class(gtk_widget_get_style_context(btn), selected ? "ldq-chip-active" : "ldq-chip");
  gtk_widget_set_sensitive(btn, enabled);
  if (enabled && onClick) connectClicked(btn, std::move(onClick));
  return btn;
}

GtkWidget* HudPanel::makeRelayChip(const std::string& label, bool selected, std::function<void()> onClick) {
  GtkWidget* btn = gtk_button_new();
  gtk_style_context_add_class(gtk_widget_get_style_context(btn), selected ? "ldq-relay-chip-active" : "ldq-relay-chip");
  GtkWidget* row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 5);
  GtkWidget* mark = gtk_label_new(selected ? "✓" : "+");
  gtk_style_context_add_class(gtk_widget_get_style_context(mark), selected ? "ldq-relay-check" : "ldq-relay-plus");
  GtkWidget* lbl = gtk_label_new(label.c_str());
  gtk_box_pack_start(GTK_BOX(row), mark, FALSE, FALSE, 0);
  gtk_box_pack_start(GTK_BOX(row), lbl, FALSE, FALSE, 0);
  gtk_container_add(GTK_CONTAINER(btn), row);
  if (onClick) connectClicked(btn, std::move(onClick));
  return btn;
}

GtkWidget* HudPanel::makeWrapChips(const std::vector<ChipItem>& chips, int maxRowWidthPx, int gapPx) {
  GtkWidget* col = gtk_box_new(GTK_ORIENTATION_VERTICAL, gapPx);
  GtkWidget* curRow = nullptr;
  int curW = 0;
  for (const auto& item : chips) {
    if (!item.widget) continue;
    int w = std::max(38, item.estWidthPx);
    if (!curRow || (curW > 0 && curW + gapPx + w > maxRowWidthPx)) {
      curRow = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, gapPx);
      gtk_widget_set_halign(curRow, GTK_ALIGN_START);
      gtk_box_pack_start(GTK_BOX(col), curRow, FALSE, FALSE, 0);
      curW = 0;
    }
    gtk_box_pack_start(GTK_BOX(curRow), item.widget, FALSE, FALSE, 0);
    curW += (curW > 0 ? gapPx : 0) + w;
  }
  return col;
}

GtkWidget* HudPanel::makeActionButton(const std::string& label, const char* cssClass, bool enabled, std::function<void()> onClick) {
  GtkWidget* btn = gtk_button_new_with_label(label.c_str());
  if (cssClass && *cssClass) {
    gtk_style_context_add_class(gtk_widget_get_style_context(btn), cssClass);
  }
  gtk_widget_set_sensitive(btn, enabled);
  if (enabled && onClick) connectClicked(btn, std::move(onClick));
  return btn;
}

GtkWidget* HudPanel::makeCard(const char* styleClass, int spacing) {
  GtkWidget* card = gtk_box_new(GTK_ORIENTATION_VERTICAL, spacing);
  gtk_style_context_add_class(gtk_widget_get_style_context(card), styleClass ? styleClass : "ldq-card");
  return card;
}

void HudPanel::addDividedRows(GtkBox* container, const std::vector<GtkWidget*>& rows) {
  for (size_t i = 0; i < rows.size(); ++i) {
    if (!rows[i]) continue;
    if (i > 0) {
      gtk_box_pack_start(container, makeDivider(), FALSE, FALSE, 0);
    }
    gtk_box_pack_start(container, rows[i], FALSE, FALSE, 0);
  }
}

void HudPanel::rebuildHeader() {
  homeDotWidget_ = nullptr;
  homeTitleLbl_ = nullptr;
  homeCodecBadgeLbl_ = nullptr;
  homeMicBadgeLbl_ = nullptr;
  homeSubtitleLbl_ = nullptr;
  clearContainer(headerContainer_);

  const bool isHome = (page_ == HudPage::Home);
  gtk_widget_set_visible(headerDivider_, !isHome);

  if (isHome) {
    GtkWidget* row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
    gtk_style_context_add_class(gtk_widget_get_style_context(row), "ldq-header-home");

    GtkWidget* leftCol = gtk_box_new(GTK_ORIENTATION_VERTICAL, 2);
    gtk_widget_set_hexpand(leftCol, TRUE);

    GtkWidget* titleRow = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 7);
    const char* okHex = snap_.isLightTheme ? "#16A34A" : "#34C759";
    homeDotWidget_ = makeDotWidget(8, okHex);
    gtk_box_pack_start(GTK_BOX(titleRow), homeDotWidget_, FALSE, FALSE, 0);

    std::string hostTitle = !snap_.cfg.profileName.empty() ? snap_.cfg.profileName
                          : (!snap_.cfg.host.empty() ? snap_.cfg.host : "LDQ远程串流");
    homeTitleLbl_ = gtk_label_new(hostTitle.c_str());
    gtk_style_context_add_class(gtk_widget_get_style_context(homeTitleLbl_), "ldq-title");
    gtk_label_set_ellipsize(GTK_LABEL(homeTitleLbl_), PANGO_ELLIPSIZE_END);
    gtk_label_set_xalign(GTK_LABEL(homeTitleLbl_), 0.0f);
    gtk_box_pack_start(GTK_BOX(titleRow), homeTitleLbl_, FALSE, FALSE, 0);

    std::string codec = snap_.streamCodecTag.empty() ? (snap_.cfg.preferHevc ? "HEVC" : "H.264") : snap_.streamCodecTag;
    if (codec == "H264") codec = "H.264";
    homeCodecBadgeLbl_ = gtk_label_new(codec.c_str());
    gtk_style_context_add_class(gtk_widget_get_style_context(homeCodecBadgeLbl_), "ldq-codec-badge");
    gtk_widget_set_valign(homeCodecBadgeLbl_, GTK_ALIGN_CENTER);
    gtk_box_pack_start(GTK_BOX(titleRow), homeCodecBadgeLbl_, FALSE, FALSE, 0);

    homeMicBadgeLbl_ = gtk_label_new("麦克风开启");
    gtk_style_context_add_class(gtk_widget_get_style_context(homeMicBadgeLbl_), "ldq-mic-badge");
    gtk_widget_set_valign(homeMicBadgeLbl_, GTK_ALIGN_CENTER);
    gtk_box_pack_start(GTK_BOX(titleRow), homeMicBadgeLbl_, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(leftCol), titleRow, FALSE, FALSE, 0);

    homeSubtitleLbl_ = gtk_label_new("");
    gtk_label_set_xalign(GTK_LABEL(homeSubtitleLbl_), 0.0f);
    gtk_label_set_ellipsize(GTK_LABEL(homeSubtitleLbl_), PANGO_ELLIPSIZE_END);
    gtk_widget_set_margin_start(homeSubtitleLbl_, 15);
    gtk_style_context_add_class(gtk_widget_get_style_context(homeSubtitleLbl_), "ldq-home-sub");
    gtk_box_pack_start(GTK_BOX(leftCol), homeSubtitleLbl_, FALSE, FALSE, 0);

    gtk_box_pack_start(GTK_BOX(row), leftCol, TRUE, TRUE, 0);

    GtkWidget* collapseBtn = makeActionButton("收起", "ldq-text-btn", true, [this]() {
      close();
      if (cb_.onClosePanel) cb_.onClosePanel();
    });
    gtk_widget_set_valign(collapseBtn, GTK_ALIGN_CENTER);
    gtk_box_pack_end(GTK_BOX(row), collapseBtn, FALSE, FALSE, 0);

    gtk_box_pack_start(GTK_BOX(headerContainer_), row, FALSE, FALSE, 0);
    gtk_widget_show_all(headerContainer_);
    updateLiveHomeHeader();
  } else {
    GtkWidget* row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 4);
    gtk_style_context_add_class(gtk_widget_get_style_context(row), "ldq-header-sub");

    // Back button with crisp Cairo left chevron
    GtkWidget* backBtn = gtk_button_new();
    gtk_style_context_add_class(gtk_widget_get_style_context(backBtn), "ldq-text-btn");
    GtkWidget* backInner = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 4);
    const std::string backHex = snap_.isLightTheme ? "#4B5563" : "#A1A1AA";
    gtk_box_pack_start(GTK_BOX(backInner), makeChevronWidget(ChevronDir::Left, 10, backHex), FALSE, FALSE, 0);
    GtkWidget* backLbl = gtk_label_new("返回");
    gtk_box_pack_start(GTK_BOX(backInner), backLbl, FALSE, FALSE, 0);
    gtk_container_add(GTK_CONTAINER(backBtn), backInner);
    connectClicked(backBtn, [this]() {
      page_ = HudPage::Home;
      rebuildCurrentPage(false);
    });
    gtk_box_pack_start(GTK_BOX(row), backBtn, FALSE, FALSE, 0);

    const char* title = "设置";
    switch (page_) {
      case HudPage::Display: title = "显示与画质"; break;
      case HudPage::Security: title = "安全与隐私"; break;
      case HudPage::Network: title = "网络与线路"; break;
      case HudPage::More: title = "更多设置"; break;
      case HudPage::Audio: title = "声音设置"; break;
      case HudPage::Input: title = "键鼠与触控"; break;
      case HudPage::P2P: title = "P2P 设置"; break;
      default: break;
    }
    GtkWidget* centerTitle = gtk_label_new(title);
    gtk_style_context_add_class(gtk_widget_get_style_context(centerTitle), "ldq-title");
    gtk_box_set_center_widget(GTK_BOX(row), centerTitle);

    GtkWidget* collapseBtn = makeActionButton("收起", "ldq-text-btn", true, [this]() {
      close();
      if (cb_.onClosePanel) cb_.onClosePanel();
    });
    gtk_box_pack_end(GTK_BOX(row), collapseBtn, FALSE, FALSE, 0);

    gtk_box_pack_start(GTK_BOX(headerContainer_), row, FALSE, FALSE, 0);
    gtk_widget_show_all(headerContainer_);
  }
}

void HudPanel::rebuildCurrentPage(bool preserveScroll) {
  cancelHeroTileReorder(true);
  double savedScrollY = 0.0;
  if (preserveScroll && scrollWin_) {
    if (GtkAdjustment* vadj = gtk_scrolled_window_get_vadjustment(GTK_SCROLLED_WINDOW(scrollWin_))) {
      savedScrollY = gtk_adjustment_get_value(vadj);
    }
  }

  netRttValLbl_ = netRttSubLbl_ = netLossValLbl_ = netLossSubLbl_ = nullptr;
  netRxValLbl_ = netRxSubLbl_ = netTxValLbl_ = netTxSubLbl_ = nullptr;
  netParamValLbl_ = netParamSubLbl_ = netInfoValLbl_ = netInfoSubLbl_ = nullptr;
  bitrateValLbl_ = nullptr;
  audioVolValLbl_ = nullptr;
  netReachCountLbl_ = nullptr;
  liveRouteRows_.clear();

  rebuildHeader();
  clearContainer(contentBox_);

  // Update subpage notice banner
  const bool isHome = (page_ == HudPage::Home);
  const auto tone = hud_fmt::classifyStatusNoticeTone(snap_.statusNotice, snap_.isAdaptingResolution, snap_.interceptPaused);
  const bool showBanner = !isHome && !snap_.statusNotice.empty() &&
                          (page_ == HudPage::Network || tone != hud_fmt::HudNoticeTone::Info || snap_.isAdaptingResolution || snap_.interceptPaused);
  if (showBanner) {
    gtk_label_set_text(GTK_LABEL(bannerLbl_), snap_.statusNotice.c_str());
    GtkStyleContext* bsc = gtk_widget_get_style_context(bannerBox_);
    gtk_style_context_remove_class(bsc, "ldq-banner-info");
    gtk_style_context_remove_class(bsc, "ldq-banner-warn");
    gtk_style_context_remove_class(bsc, "ldq-banner-danger");
    if (tone == hud_fmt::HudNoticeTone::Danger) {
      gtk_style_context_add_class(bsc, "ldq-banner-danger");
      setDotColor(bannerDot_, snap_.isLightTheme ? "#DC2626" : "#EF4444");
    } else if (tone == hud_fmt::HudNoticeTone::Warning) {
      gtk_style_context_add_class(bsc, "ldq-banner-warn");
      setDotColor(bannerDot_, snap_.isLightTheme ? "#D97706" : "#F59E0B");
    } else {
      gtk_style_context_add_class(bsc, "ldq-banner-info");
      setDotColor(bannerDot_, snap_.isLightTheme ? "#18181B" : "#FAFAFA");
    }
    gtk_widget_show_all(bannerBox_);
  } else {
    gtk_widget_hide(bannerBox_);
  }

  GtkBox* content = GTK_BOX(contentBox_);
  switch (page_) {
    case HudPage::Home: rebuildHomePage(content); break;
    case HudPage::Display: rebuildDisplayPage(content); break;
    case HudPage::Security: rebuildSecurityPage(content); break;
    case HudPage::Network: rebuildNetworkPage(content); break;
    case HudPage::More: rebuildMorePage(content); break;
    case HudPage::Audio: rebuildAudioPage(content); break;
    case HudPage::Input: rebuildInputPage(content); break;
    case HudPage::P2P: rebuildP2pPage(content); break;
  }

  gtk_widget_show_all(contentBox_);

  if (open_ && dockedOutside_ && panelPopup_ && gtk_widget_get_mapped(panelPopup_)) {
    showOrRepositionExternalPopup(false);
  }

  if (scrollWin_ && gtk_scrolled_window_get_vadjustment(GTK_SCROLLED_WINDOW(scrollWin_)) != nullptr) {
      const double targetY = preserveScroll ? savedScrollY : 0.0;
      struct RestoreScrollCtx {
        GtkWidget* scrollWin;
        double targetY;
      };
      auto* ctx = new RestoreScrollCtx{scrollWin_, targetY};
      g_object_ref(scrollWin_);
      g_idle_add(+[](gpointer data) -> gboolean {
        auto* c = static_cast<RestoreScrollCtx*>(data);
        if (c && c->scrollWin && gtk_widget_get_realized(c->scrollWin)) {
          if (GtkAdjustment* adj = gtk_scrolled_window_get_vadjustment(GTK_SCROLLED_WINDOW(c->scrollWin))) {
            double maxV = std::max(0.0, gtk_adjustment_get_upper(adj) - gtk_adjustment_get_page_size(adj));
            gtk_adjustment_set_value(adj, std::clamp(c->targetY, 0.0, maxV));
          }
        }
        if (c && c->scrollWin) g_object_unref(c->scrollWin);
        delete c;
        return G_SOURCE_REMOVE;
      }, ctx);
  }
}

void HudPanel::rebuildHomePage(GtkBox* content) {
  // 1. Horizontal scrollable hero quick tiles + custom thin pill indicator
  if (!heroTileOrderLoaded_) {
    heroTileOrderLoaded_ = true;
    heroTileOrder_ = hud_fmt::mergeHeroTileOrder(hud_fmt::parseHeroTileOrder(loadHudHeroTileOrderRaw()));
  } else {
    heroTileOrder_ = hud_fmt::mergeHeroTileOrder(heroTileOrder_);
  }
  const int tileSpacing = 6;
  const int tileW = computeQuickTileWidth(currentPanelInnerWidth(0), static_cast<int>(heroTileOrder_.size()), tileSpacing, 72);
  heroTileW_ = tileW;
  heroTileSpacing_ = tileSpacing;

  GtkWidget* heroWrap = gtk_box_new(GTK_ORIENTATION_VERTICAL, 4);
  GtkWidget* heroScroll = gtk_scrolled_window_new(nullptr, nullptr);
  heroScroll_ = heroScroll;
  gtk_style_context_add_class(gtk_widget_get_style_context(heroScroll), "ldq-hero-scroll");
  gtk_scrolled_window_set_shadow_type(GTK_SCROLLED_WINDOW(heroScroll), GTK_SHADOW_NONE);
  gtk_scrolled_window_set_policy(GTK_SCROLLED_WINDOW(heroScroll), GTK_POLICY_EXTERNAL, GTK_POLICY_NEVER);
  gtk_widget_set_size_request(heroScroll, -1, 64);
  gtk_widget_add_events(heroScroll, GDK_SCROLL_MASK | GDK_SMOOTH_SCROLL_MASK);

  GtkWidget* heroRow = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, tileSpacing);
  heroRow_ = heroRow;
  gtk_container_add(GTK_CONTAINER(heroScroll), heroRow);

  const bool portrait = (snap_.actualH > snap_.actualW);
  for (const auto& key : heroTileOrder_) {
    if (key == "disconnect") {
      gtk_box_pack_start(GTK_BOX(heroRow), makeHeroTile(key, kSvgIconPower, "退出远控", tileW, false, true, [this]() {
        if (cb_.onDisconnect) cb_.onDisconnect();
      }), FALSE, FALSE, 0);
    } else if (key == "fullscreen") {
      gtk_box_pack_start(GTK_BOX(heroRow), makeHeroTile(key, kSvgIconFullscreen, snap_.fullscreen ? "退出全屏" : "全屏模式", tileW, snap_.fullscreen, false, [this]() {
        if (cb_.onToggleFullscreen) cb_.onToggleFullscreen();
      }), FALSE, FALSE, 0);
    } else if (key == "audio") {
      gtk_box_pack_start(GTK_BOX(heroRow), makeHeroTile(key, snap_.cfg.redirectAudio ? kSvgIconAudioOn : kSvgIconAudioOff,
                                                         snap_.cfg.redirectAudio ? "声音开启" : "已静音",
                                                         tileW, snap_.cfg.redirectAudio, false, [this]() {
        if (cb_.onToggleAudio) cb_.onToggleAudio(!snap_.cfg.redirectAudio);
      }), FALSE, FALSE, 0);
    } else if (key == "view_only") {
      gtk_box_pack_start(GTK_BOX(heroRow), makeHeroTile(key, kSvgIconViewOnly, "仅观看", tileW, snap_.viewOnly, false, [this]() {
        if (cb_.onToggleViewOnly) cb_.onToggleViewOnly(!snap_.viewOnly);
      }), FALSE, FALSE, 0);
    } else if (key == "floating") {
      gtk_box_pack_start(GTK_BOX(heroRow), makeHeroTile(key, kSvgIconPip, snap_.isFloating ? "退出小窗" : "悬浮小窗", tileW, snap_.isFloating, false, [this]() {
        if (cb_.onToggleFloating) cb_.onToggleFloating();
      }), FALSE, FALSE, 0);
    } else if (key == "rotate") {
      gtk_box_pack_start(GTK_BOX(heroRow), makeHeroTile(key, kSvgIconRotateScreen, "旋转屏幕", tileW, portrait, false, [this]() {
        if (cb_.onRotateScreen) cb_.onRotateScreen();
      }), FALSE, FALSE, 0);
    }
  }

  GtkAdjustment* hadj = gtk_scrolled_window_get_hadjustment(GTK_SCROLLED_WINDOW(heroScroll));
  GtkWidget* indicator = gtk_drawing_area_new();
  gtk_widget_set_size_request(indicator, -1, 6);
  auto* indSt = new HeroIndicatorState{hadj, snap_.isLightTheme};
  g_signal_connect_data(indicator, "draw", G_CALLBACK(onHeroIndicatorDraw), indSt,
                        +[](gpointer d, GClosure*) { delete static_cast<HeroIndicatorState*>(d); },
                        static_cast<GConnectFlags>(0));

  struct HeroAdjCtx {
    HudPanel* self;
    GtkWidget* indicator;
  };
  auto* adjCtx = new HeroAdjCtx{this, indicator};
  g_signal_connect_data(hadj, "value-changed", G_CALLBACK(+[](GtkAdjustment* adj, gpointer data) {
    auto* c = static_cast<HeroAdjCtx*>(data);
    if (!c) return;
    if (c->self) c->self->heroScrollX_ = gtk_adjustment_get_value(adj);
    if (c->indicator) gtk_widget_queue_draw(c->indicator);
  }), adjCtx, +[](gpointer d, GClosure*) { delete static_cast<HeroAdjCtx*>(d); }, static_cast<GConnectFlags>(0));
  g_signal_connect(hadj, "changed", G_CALLBACK(+[](GtkAdjustment*, gpointer data) {
    gtk_widget_queue_draw(GTK_WIDGET(data));
  }), indicator);

  // Convert mouse wheel over hero tiles to smooth horizontal scroll
  g_signal_connect(heroScroll, "scroll-event", G_CALLBACK(+[](GtkWidget* w, GdkEventScroll* ev, gpointer) -> gboolean {
    GtkAdjustment* a = gtk_scrolled_window_get_hadjustment(GTK_SCROLLED_WINDOW(w));
    if (!a) return FALSE;
    double step = 0.0;
    if (ev->direction == GDK_SCROLL_UP || ev->direction == GDK_SCROLL_LEFT) step = -48.0;
    else if (ev->direction == GDK_SCROLL_DOWN || ev->direction == GDK_SCROLL_RIGHT) step = 48.0;
    else if (ev->direction == GDK_SCROLL_SMOOTH) {
      double d = (std::fabs(ev->delta_x) > std::fabs(ev->delta_y)) ? ev->delta_x : ev->delta_y;
      step = d * 42.0;
    }
    if (std::fabs(step) < 0.01) return FALSE;
    double maxV = std::max(0.0, gtk_adjustment_get_upper(a) - gtk_adjustment_get_page_size(a));
    if (maxV <= 0.5) return FALSE;
    gtk_adjustment_set_value(a, std::clamp(gtk_adjustment_get_value(a) + step, 0.0, maxV));
    return TRUE;
  }), nullptr);

  if (heroScrollX_ > 0.5) {
    struct RestoreHeroCtx { GtkWidget* scroll; double x; };
    auto* hc = new RestoreHeroCtx{heroScroll, heroScrollX_};
    g_object_ref(heroScroll);
    g_idle_add(+[](gpointer data) -> gboolean {
      auto* c = static_cast<RestoreHeroCtx*>(data);
      if (c && c->scroll && gtk_widget_get_realized(c->scroll)) {
        if (GtkAdjustment* a = gtk_scrolled_window_get_hadjustment(GTK_SCROLLED_WINDOW(c->scroll))) {
          double maxV = std::max(0.0, gtk_adjustment_get_upper(a) - gtk_adjustment_get_page_size(a));
          gtk_adjustment_set_value(a, std::clamp(c->x, 0.0, maxV));
        }
      }
      if (c && c->scroll) g_object_unref(c->scroll);
      delete c;
      return G_SOURCE_REMOVE;
    }, hc);
  }

  gtk_box_pack_start(GTK_BOX(heroWrap), heroScroll, FALSE, FALSE, 0);
  gtk_box_pack_start(GTK_BOX(heroWrap), indicator, FALSE, FALSE, 0);
  gtk_box_pack_start(content, heroWrap, FALSE, FALSE, 0);

  // 2. Host-OS-specific system shortcuts & clipboard card
  GtkWidget* shortcutCard = makeCard("ldq-card-shortcuts", 6);
  const bool allowCtrl = !snap_.viewOnly;
  if (snap_.cfg.isAndroidHost()) {
    GtkWidget* r1 = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
    gtk_box_set_homogeneous(GTK_BOX(r1), TRUE);
    gtk_box_pack_start(GTK_BOX(r1), makeActionButton("返回", "ldq-shortcut-btn", allowCtrl, [this]() {
      if (cb_.onSendSpecialAction) cb_.onSendSpecialAction(stream::SPECIAL_ANDROID_BACK);
    }), TRUE, TRUE, 0);
    gtk_box_pack_start(GTK_BOX(r1), makeActionButton("主页", "ldq-shortcut-btn", allowCtrl, [this]() {
      if (cb_.onSendSpecialAction) cb_.onSendSpecialAction(stream::SPECIAL_ANDROID_HOME);
    }), TRUE, TRUE, 0);
    gtk_box_pack_start(GTK_BOX(r1), makeActionButton("多任务", "ldq-shortcut-btn", allowCtrl, [this]() {
      if (cb_.onSendSpecialAction) cb_.onSendSpecialAction(stream::SPECIAL_ANDROID_RECENTS);
    }), TRUE, TRUE, 0);
    gtk_box_pack_start(GTK_BOX(shortcutCard), r1, FALSE, FALSE, 0);

    GtkWidget* r2 = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
    gtk_box_set_homogeneous(GTK_BOX(r2), TRUE);
    gtk_box_pack_start(GTK_BOX(r2), makeActionButton("锁屏", "ldq-shortcut-btn", allowCtrl, [this]() {
      if (cb_.onSendSpecialAction) cb_.onSendSpecialAction(stream::SPECIAL_ANDROID_LOCK_SCREEN);
    }), TRUE, TRUE, 0);
    gtk_box_pack_start(GTK_BOX(r2), makeActionButton("同步剪贴板", "ldq-shortcut-btn", true, [this]() {
      if (cb_.onSyncClipboardNow) cb_.onSyncClipboardNow();
    }), TRUE, TRUE, 0);
    gtk_box_pack_start(GTK_BOX(shortcutCard), r2, FALSE, FALSE, 0);
  } else if (snap_.cfg.isMacHost()) {
    GtkWidget* r1 = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
    gtk_box_pack_start(GTK_BOX(r1), makeActionButton("Cmd 键", "ldq-shortcut-btn", allowCtrl, [this]() {
      if (cb_.onSendMacShortcut) cb_.onSendMacShortcut("cmd");
    }), TRUE, TRUE, 0);
    gtk_box_pack_start(GTK_BOX(r1), makeActionButton("Cmd+Tab", "ldq-shortcut-btn", allowCtrl, [this]() {
      if (cb_.onSendMacShortcut) cb_.onSendMacShortcut("cmd_tab");
    }), TRUE, TRUE, 0);
    gtk_box_pack_start(GTK_BOX(r1), makeActionButton("聚焦搜索", "ldq-shortcut-btn", allowCtrl, [this]() {
      if (cb_.onSendMacShortcut) cb_.onSendMacShortcut("spotlight");
    }), TRUE, TRUE, 0);
    gtk_box_pack_start(GTK_BOX(r1), makeActionButton("同步剪贴板", "ldq-shortcut-btn", true, [this]() {
      if (cb_.onSyncClipboardNow) cb_.onSyncClipboardNow();
    }), TRUE, TRUE, 0);
    gtk_box_pack_start(GTK_BOX(shortcutCard), r1, FALSE, FALSE, 0);
  } else {
    GtkWidget* r1 = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
    const char* winBtnLabel = snap_.cfg.isLinuxHost() ? "Super 键" : "Win 键";
    GtkWidget* winBtn = makeActionButton(winBtnLabel, "ldq-shortcut-btn", allowCtrl, [this]() {
      if (cb_.onSendSpecialAction) cb_.onSendSpecialAction(stream::SPECIAL_WIN_TAP);
    });
    GtkWidget* cadBtn = makeActionButton("Ctrl+Alt+Del", "ldq-shortcut-btn", allowCtrl, [this]() {
      if (cb_.onSendSpecialAction) cb_.onSendSpecialAction(stream::SPECIAL_CTRL_ALT_DEL);
    });
    GtkWidget* clipBtn = makeActionButton("同步剪贴板", "ldq-shortcut-btn", true, [this]() {
      if (cb_.onSyncClipboardNow) cb_.onSyncClipboardNow();
    });
    gtk_box_pack_start(GTK_BOX(r1), winBtn, TRUE, TRUE, 0);
    gtk_box_pack_start(GTK_BOX(r1), cadBtn, TRUE, TRUE, 0);
    gtk_box_pack_start(GTK_BOX(r1), clipBtn, TRUE, TRUE, 0);
    gtk_box_pack_start(GTK_BOX(shortcutCard), r1, FALSE, FALSE, 0);
  }
  gtk_box_pack_start(content, shortcutCard, FALSE, FALSE, 0);

  // 3. Android-exclusive switches card
  if (snap_.cfg.isAndroidHost()) {
    GtkWidget* andCard = makeCard("ldq-card-toggle", 0);
    addDividedRows(GTK_BOX(andCard), {
        makeToggleRow("保持被控端解锁", "防止被控端自动熄屏锁定", snap_.cfg.androidKeepUnlocked, true, [this](bool v) {
          if (cb_.onToggleAndroidKeepUnlocked) cb_.onToggleAndroidKeepUnlocked(v);
        }),
        makeToggleRow("降低被控端亮度", "将被控端的屏幕显示亮度调到最低", snap_.cfg.androidDimScreen, true, [this](bool v) {
          if (cb_.onToggleAndroidDimScreen) cb_.onToggleAndroidDimScreen(v);
        }),
        makeToggleRow("底部导航按钮", "在画面底部显示安卓导航按钮", snap_.cfg.androidBottomNav, true, [this](bool v) {
          if (cb_.onToggleAndroidBottomNav) cb_.onToggleAndroidBottomNav(v);
        }),
    });
    gtk_box_pack_start(content, andCard, FALSE, FALSE, 0);
  }

  // 4. Category navigation card with crisp hairline dividers between every row
  GtkWidget* navCard = makeCard("ldq-card-flush", 0);
  std::vector<GtkWidget*> navRows;
  navRows.push_back(makeNavRow(kSvgIconNavDisplay, "显示与画质", [this]() {
    page_ = HudPage::Display;
    resSectionOpen_ = false;
    scaleSectionOpen_ = false;
    rebuildCurrentPage(false);
  }));
  navRows.push_back(makeNavRow(kSvgIconNavInput, "键鼠与触控", [this]() {
    page_ = HudPage::Input;
    rebuildCurrentPage(false);
  }));
  navRows.push_back(makeNavRow(kSvgIconNavSecurity, "安全与隐私", [this]() {
    page_ = HudPage::Security;
    rebuildCurrentPage(false);
  }));
  navRows.push_back(makeNavRow(kSvgIconNavNetwork, "网络与线路", [this]() {
    page_ = HudPage::Network;
    hasNetDraft_ = false;
    netDraftErr_.clear();
    netChannelOpen_ = false;
    portForwardOpen_ = false;
    rebuildCurrentPage(false);
  }));
  if (snap_.cfg.transportMode != "DIRECT_TCP") {
    navRows.push_back(makeNavRow(kSvgIconNavFiles, "文件传输", [this]() {
      close();
      if (cb_.onOpenFileTransfer) cb_.onOpenFileTransfer();
    }));
  }
  navRows.push_back(makeNavRow(kSvgIconNavP2P, "P2P 设置", [this]() {
    page_ = HudPage::P2P;
    rebuildCurrentPage(false);
  }));
  navRows.push_back(makeNavRow(kSvgIconNavAudio, "声音设置", [this]() {
    page_ = HudPage::Audio;
    rebuildCurrentPage(false);
  }));
  navRows.push_back(makeNavRow(kSvgIconNavMore, "更多设置", [this]() {
    page_ = HudPage::More;
    rebuildCurrentPage(false);
  }));
  addDividedRows(GTK_BOX(navCard), navRows);
  gtk_box_pack_start(content, navCard, FALSE, FALSE, 0);
}

void HudPanel::rebuildDisplayPage(GtkBox* content) {
  const bool isAndroid = snap_.cfg.isAndroidHost();
  const bool isPhysical = isActiveDisplayPhysical();

  // 1. Virtual display toggle card (non-Android)
  if (!isAndroid) {
    GtkWidget* vddCard = makeCard("ldq-card-toggle", 0);
    gtk_box_pack_start(GTK_BOX(vddCard), makeToggleRow(
        "虚拟屏模式",
        snap_.cfg.isLinuxHost() ? "通过 Mutter RecordVirtual / XRandR 匹配本机分辨率"
                                : "创建虚拟屏以 1:1 匹配本机分辨率",
        snap_.cfg.useVirtualDisplay,
        true,
        [this](bool v) {
          if (cb_.onSetVirtualDisplay) cb_.onSetVirtualDisplay(v);
        }), FALSE, FALSE, 0);
    gtk_box_pack_start(content, vddCard, FALSE, FALSE, 0);
  }

  // 2. Multi-display selector (external section title "显示器" + natural-width chips card)
  if (!isAndroid && !snap_.displays.displays.empty()) {
    gtk_box_pack_start(content, makeSectionTitle("显示器"), FALSE, FALSE, 0);
    GtkWidget* dispCard = makeCard("ldq-card", 8);
    const std::string curId = currentEffectiveDisplayId();
    std::vector<ChipItem> dispChips;
    for (const auto& d : snap_.displays.displays) {
      std::string lbl = d.name + (d.isPrimary ? " (主)" : "");
      if (d.width > 0 && d.height > 0) {
        lbl += " · " + std::to_string(d.width) + "×" + std::to_string(d.height);
      }
      bool sel = (d.id == curId) || (curId.empty() && d.id == snap_.displays.activeDisplayId);
      std::string did = d.id;
      dispChips.push_back({makeChip(lbl, sel, true, [this, did, sel]() {
                             if (!sel && cb_.onSelectDisplay) cb_.onSelectDisplay(did);
                           }),
                           estimateUtf8ChipTextWidthPx(lbl) + 24});
    }
    gtk_box_pack_start(GTK_BOX(dispCard), makeWrapChips(dispChips, currentPanelInnerWidth(12), 6), FALSE, FALSE, 0);
    if (snap_.displays.displays.size() > 1) {
      GtkWidget* hint = gtk_label_new("不同显示器的分辨率及缩放设置相互独立");
      gtk_label_set_xalign(GTK_LABEL(hint), 0.0f);
      gtk_style_context_add_class(gtk_widget_get_style_context(hint), "ldq-label-mut");
      gtk_box_pack_start(GTK_BOX(dispCard), hint, FALSE, FALSE, 0);
    }
    gtk_box_pack_start(content, dispCard, FALSE, FALSE, 0);
  }

  // 3. Resolution & Display Scale Card (split left/right rows separated by crisp hairline divider)
  GtkWidget* resCard = makeCard("ldq-card-flush", 0);
  std::vector<GtkWidget*> resRows;
  if (isAndroid) {
    const std::string effMode = stream::resolveEffectiveAndroidOptionMode(
        snap_.cfg.androidResolutionMode, snap_.cfg.hostScreenWidth, snap_.cfg.hostScreenHeight);
    std::string summary = "自动";
    if (effMode == "native") summary = "原生";
    else if (effMode != "auto") summary = effMode + "p";

    resRows.push_back(makeSplitExpandRow("分辨率", summary, resSectionOpen_, [this]() {
      resSectionOpen_ = !resSectionOpen_;
      rebuildCurrentPage(true);
    }));

    if (resSectionOpen_) {
      auto opts = stream::buildAndroidResolutionOptions(snap_.cfg.hostScreenWidth, snap_.cfg.hostScreenHeight);
      std::vector<ChipItem> chips;
      for (const auto& o : opts) {
        std::string lbl;
        if (o.mode == "auto") lbl = "自动";
        else if (o.mode == "native") lbl = o.width > 0 ? (std::to_string(o.width) + "×" + std::to_string(o.height) + " 原生") : "手机原生分辨率";
        else lbl = o.width > 0 ? (std::to_string(o.width) + "×" + std::to_string(o.height)) : ("短边×" + o.mode);
        std::string mode = o.mode;
        chips.push_back({makeChip(lbl, effMode == o.mode, true, [this, mode]() {
                           resSectionOpen_ = false;
                           if (cb_.onSetAndroidResolutionMode) cb_.onSetAndroidResolutionMode(mode);
                         }),
                         estimateUtf8ChipTextWidthPx(lbl) + 22});
      }
      GtkWidget* wrap = makeWrapChips(chips, currentPanelInnerWidth(10), 6);
      gtk_widget_set_margin_top(wrap, 6);
      gtk_widget_set_margin_bottom(wrap, 8);
      resRows.push_back(wrap);
    }
  } else {
    const std::string curId = currentEffectiveDisplayId();
    const stream::HostDisplayInfo* activeDisp = nullptr;
    for (const auto& d : snap_.displays.displays) {
      if (d.id == curId) { activeDisp = &d; break; }
    }
    int curW = snap_.cfg.width;
    int curH = snap_.cfg.height;
    int curScale = snap_.cfg.scalePercent;
    bool curFollow = false;
    if (isPhysical && !curId.empty()) {
      auto ov = snap_.cfg.overrideForDisplay(curId);
      curW = ov.width;
      curH = ov.height;
      curScale = ov.scalePercent;
      curFollow = ov.followWindow;
    }

    std::string resSummary;
    if (isPhysical && curFollow) {
      if (snap_.actualW > 0 && snap_.actualH > 0) {
        resSummary = "跟随窗口 (" + std::to_string(snap_.actualW) + "×" + std::to_string(snap_.actualH) + ")";
      } else {
        resSummary = "跟随窗口";
      }
    } else if (curW > 0 && curH > 0) {
      resSummary = std::to_string(curW) + "×" + std::to_string(curH);
    } else if (isPhysical && activeDisp && activeDisp->nativeWidth > 0) {
      resSummary = "默认 (" + std::to_string(activeDisp->nativeWidth) + "×" + std::to_string(activeDisp->nativeHeight) + ")";
    } else if (snap_.actualW > 0 && snap_.actualH > 0) {
      resSummary = "跟随窗口 (" + std::to_string(snap_.actualW) + "×" + std::to_string(snap_.actualH) + ")";
    } else {
      resSummary = "跟随窗口";
    }

    resRows.push_back(makeSplitExpandRow("分辨率", resSummary, resSectionOpen_, [this]() {
      resSectionOpen_ = !resSectionOpen_;
      rebuildCurrentPage(true);
    }));

    if (resSectionOpen_) {
      std::vector<ChipItem> chips;
      if (isPhysical) {
        chips.push_back({makeChip("跟随窗口", curFollow, true, [this]() {
                           resSectionOpen_ = false;
                           if (cb_.onSetResolution) cb_.onSetResolution(-1, -1);
                         }),
                         estimateUtf8ChipTextWidthPx("跟随窗口") + 22});
        std::string defLbl = (activeDisp && activeDisp->nativeWidth > 0)
                                 ? ("默认 (" + std::to_string(activeDisp->nativeWidth) + "×" + std::to_string(activeDisp->nativeHeight) + ")")
                                 : "默认";
        chips.push_back({makeChip(defLbl, !curFollow && curW == 0 && curH == 0, true, [this]() {
                           resSectionOpen_ = false;
                           if (cb_.onSetResolution) cb_.onSetResolution(0, 0);
                         }),
                         estimateUtf8ChipTextWidthPx(defLbl) + 22});
        if (activeDisp && !activeDisp->modes.empty()) {
          for (const auto& m : activeDisp->modes) {
            std::string ml = std::to_string(m.width) + "×" + std::to_string(m.height);
            int mw = m.width, mh = m.height;
            chips.push_back({makeChip(ml, !curFollow && curW == mw && curH == mh, true, [this, mw, mh]() {
                               resSectionOpen_ = false;
                               if (cb_.onSetResolution) cb_.onSetResolution(mw, mh);
                             }),
                             estimateUtf8ChipTextWidthPx(ml) + 22});
          }
        } else {
          const struct { const char* lbl; int w; int h; } fb[] = {
              {"4K 3840×2160", 3840, 2160}, {"2K 2560×1440", 2560, 1440},
              {"1920×1200", 1920, 1200}, {"1080p", 1920, 1080}, {"720p", 1280, 720},
          };
          for (const auto& p : fb) {
            int pw = p.w, ph = p.h;
            chips.push_back({makeChip(p.lbl, !curFollow && curW == pw && curH == ph, true, [this, pw, ph]() {
                               resSectionOpen_ = false;
                               if (cb_.onSetResolution) cb_.onSetResolution(pw, ph);
                             }),
                             estimateUtf8ChipTextWidthPx(p.lbl) + 22});
          }
        }
      } else {
        const bool portrait = (snap_.actualH > snap_.actualW);
        chips.push_back({makeChip("跟随窗口", curW == 0 && curH == 0, true, [this]() {
                           resSectionOpen_ = false;
                           if (cb_.onSetResolution) cb_.onSetResolution(0, 0);
                         }),
                         estimateUtf8ChipTextWidthPx("跟随窗口") + 22});
        const struct { int w; int h; const char* landLbl; } presets[] = {
            {3840, 2160, "4K 3840×2160"}, {2560, 1440, "2K 2560×1440"},
            {1920, 1200, "1920×1200"}, {1920, 1080, "1080p"}, {1280, 720, "720p"},
        };
        for (const auto& p : presets) {
          int pw = portrait ? p.h : p.w;
          int ph = portrait ? p.w : p.h;
          std::string lbl = portrait ? (std::to_string(pw) + "×" + std::to_string(ph)) : p.landLbl;
          chips.push_back({makeChip(lbl, curW == pw && curH == ph, true, [this, pw, ph]() {
                             resSectionOpen_ = false;
                             if (cb_.onSetResolution) cb_.onSetResolution(pw, ph);
                           }),
                           estimateUtf8ChipTextWidthPx(lbl) + 22});
        }
      }
      GtkWidget* wrap = makeWrapChips(chips, currentPanelInnerWidth(10), 6);
      gtk_widget_set_margin_top(wrap, 6);
      gtk_widget_set_margin_bottom(wrap, 8);
      resRows.push_back(wrap);
    }

    // Display Scale row
    std::string scaleSummary;
    if (curScale > 0) {
      scaleSummary = std::to_string(curScale) + "%";
    } else if (isPhysical && activeDisp && activeDisp->nativeScalePercent > 0) {
      scaleSummary = "默认 (" + std::to_string(activeDisp->nativeScalePercent) + "%)";
    } else {
      scaleSummary = "默认 (100%)";
    }
    resRows.push_back(makeSplitExpandRow("显示缩放", scaleSummary, scaleSectionOpen_, [this]() {
      scaleSectionOpen_ = !scaleSectionOpen_;
      rebuildCurrentPage(true);
    }));

    if (scaleSectionOpen_) {
      std::vector<ChipItem> chips;
      const int scales[] = {0, 100, 125, 150, 175, 200, 225, 250};
      for (int sc : scales) {
        std::string lbl = (sc == 0) ? "默认" : (std::to_string(sc) + "%");
        chips.push_back({makeChip(lbl, curScale == sc, true, [this, sc]() {
                           scaleSectionOpen_ = false;
                           if (cb_.onSetScalePercent) cb_.onSetScalePercent(sc);
                         }),
                         estimateUtf8ChipTextWidthPx(lbl) + 22});
      }
      GtkWidget* wrap = makeWrapChips(chips, currentPanelInnerWidth(10), 6);
      gtk_widget_set_margin_top(wrap, 6);
      gtk_widget_set_margin_bottom(wrap, 8);
      resRows.push_back(wrap);
    }

    if (snap_.cfg.isLinuxHost() && snap_.cfg.useVirtualDisplay && !isPhysical) {
      const std::string normLinuxMode = stream::normalizeLinuxScaleMode(snap_.cfg.linuxScaleMode);
      const std::string modeSummary = (normLinuxMode == "fractional") ? "分数缩放" : "等比放大";
      resRows.push_back(makeSplitExpandRow("缩放模式", modeSummary, linuxScaleModeOpen_, [this]() {
        linuxScaleModeOpen_ = !linuxScaleModeOpen_;
        rebuildCurrentPage(true);
      }));

      if (linuxScaleModeOpen_) {
        GtkWidget* modeBox = gtk_box_new(GTK_ORIENTATION_VERTICAL, 6);
        gtk_widget_set_margin_top(modeBox, 6);
        gtk_widget_set_margin_bottom(modeBox, 8);
        std::vector<ChipItem> modeChips;
        const struct { const char* value; const char* label; } opts[] = {
            {"proportional", "等比放大"},
            {"fractional", "分数缩放"},
        };
        for (const auto& o : opts) {
          std::string val = o.value;
          modeChips.push_back({makeChip(o.label, normLinuxMode == val, true, [this, val]() {
                                 linuxScaleModeOpen_ = false;
                                 if (cb_.onSetLinuxScaleMode) cb_.onSetLinuxScaleMode(val);
                               }),
                               estimateUtf8ChipTextWidthPx(o.label) + 22});
        }
        gtk_box_pack_start(GTK_BOX(modeBox), makeWrapChips(modeChips, currentPanelInnerWidth(10), 6), FALSE, FALSE, 0);
        const char* hintText = (normLinuxMode == "fractional")
                                   ? "保持完整目标分辨率并启用桌面高分屏缩放：适合 200% 原生高分或需要完整物理像素（非整数倍 GPU 占用较高）"
                                   : "等比降低虚拟屏渲染分辨率并放大显示：兼容所有应用、GPU 占用更低、文字不模糊";
        GtkWidget* hintLbl = gtk_label_new(hintText);
        gtk_label_set_xalign(GTK_LABEL(hintLbl), 0.0f);
        gtk_label_set_line_wrap(GTK_LABEL(hintLbl), TRUE);
        gtk_label_set_max_width_chars(GTK_LABEL(hintLbl), 36);
        gtk_style_context_add_class(gtk_widget_get_style_context(hintLbl), "ldq-label-sec");
        gtk_box_pack_start(GTK_BOX(modeBox), hintLbl, FALSE, FALSE, 0);
        resRows.push_back(modeBox);
      }
    }
  }
  addDividedRows(GTK_BOX(resCard), resRows);
  gtk_box_pack_start(content, resCard, FALSE, FALSE, 0);

  // 4. FPS & Bitrate Card (external section title "帧率与码率")
  gtk_box_pack_start(content, makeSectionTitle("帧率与码率"), FALSE, FALSE, 0);
  GtkWidget* qualCard = makeCard("ldq-card", 10);

  // Recessed Segmented Control for FPS
  std::vector<SegOption> fpsOpts;
  for (int fps : {30, 60, 90, 120}) {
    fpsOpts.push_back({std::to_string(fps) + " fps", snap_.cfg.streamFps == fps, true, [this, fps]() {
      if (cb_.onSetStreamFps) cb_.onSetStreamFps(fps);
    }});
  }
  gtk_box_pack_start(GTK_BOX(qualCard), makeSegmentedBar(fpsOpts), FALSE, FALSE, 0);

  // Target Bitrate header (left label + right value)
  GtkWidget* brHdr = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
  GtkWidget* brTitle = gtk_label_new("目标码率");
  gtk_label_set_xalign(GTK_LABEL(brTitle), 0.0f);
  gtk_style_context_add_class(gtk_widget_get_style_context(brTitle), "ldq-label-pri");
  gtk_box_pack_start(GTK_BOX(brHdr), brTitle, TRUE, TRUE, 0);

  std::string brTxt = snap_.cfg.targetBitrateMbps <= 0 ? "自动" : (std::to_string(snap_.cfg.targetBitrateMbps) + " Mbps");
  bitrateValLbl_ = gtk_label_new(brTxt.c_str());
  gtk_style_context_add_class(gtk_widget_get_style_context(bitrateValLbl_), "ldq-label-sec");
  gtk_style_context_add_class(gtk_widget_get_style_context(bitrateValLbl_), "ldq-mono");
  gtk_box_pack_end(GTK_BOX(brHdr), bitrateValLbl_, FALSE, FALSE, 0);
  gtk_box_pack_start(GTK_BOX(qualCard), brHdr, FALSE, FALSE, 0);

  // Natural-width wrapped preset chips (matches Win/macOS: 自动 2M 5M 15M 30M 60M 120M / 200M)
  std::vector<ChipItem> brChips;
  for (int mbps : {0, 2, 5, 15, 30, 60, 120, 200}) {
    std::string lbl = (mbps == 0) ? "自动" : (std::to_string(mbps) + "M");
    brChips.push_back({makeChip(lbl, snap_.cfg.targetBitrateMbps == mbps, true, [this, mbps]() {
                         if (cb_.onSetTargetBitrateMbps) cb_.onSetTargetBitrateMbps(mbps);
                       }),
                       estimateUtf8ChipTextWidthPx(lbl) + 18});
  }
  gtk_box_pack_start(GTK_BOX(qualCard), makeWrapChips(brChips, currentPanelInnerWidth(12), 6), FALSE, FALSE, 0);

  // Custom Cairo Monochrome Slider (immune to Yaru orange accent!)
  const int sliderCurMbps = snap_.cfg.targetBitrateMbps <= 0 ? 15 : snap_.cfg.targetBitrateMbps;
  GtkWidget* slider = makeMonochromeSlider(hud_fmt::bitrateMbpsToSliderFrac(sliderCurMbps), [this](double frac, bool ended) {
    int mbps = hud_fmt::sliderFracToBitrateMbps(static_cast<float>(frac));
    if (bitrateValLbl_) {
      std::string txt = std::to_string(mbps) + " Mbps";
      gtk_label_set_text(GTK_LABEL(bitrateValLbl_), txt.c_str());
    }
    if (ended && cb_.onSetTargetBitrateMbps) {
      cb_.onSetTargetBitrateMbps(mbps);
    }
  });
  gtk_box_pack_start(GTK_BOX(qualCard), slider, FALSE, FALSE, 0);
  gtk_box_pack_start(content, qualCard, FALSE, FALSE, 0);

  // 5. Codec & Encoder Device Card (external section title "串流编码设置")
  gtk_box_pack_start(content, makeSectionTitle("串流编码设置"), FALSE, FALSE, 0);
  GtkWidget* encCard = makeCard("ldq-card", 8);
  GtkWidget* codecTitle = gtk_label_new("编码格式");
  gtk_label_set_xalign(GTK_LABEL(codecTitle), 0.0f);
  gtk_style_context_add_class(gtk_widget_get_style_context(codecTitle), "ldq-card-subtitle");
  gtk_box_pack_start(GTK_BOX(encCard), codecTitle, FALSE, FALSE, 0);

  gtk_box_pack_start(GTK_BOX(encCard), makeSegmentedBar({
      {"HEVC 优先", snap_.cfg.preferHevc, true, [this]() {
        if (cb_.onSetPreferHevc) cb_.onSetPreferHevc(true);
      }},
      {"H.264", !snap_.cfg.preferHevc, true, [this]() {
        if (cb_.onSetPreferHevc) cb_.onSetPreferHevc(false);
      }},
  }), FALSE, FALSE, 0);

  // Windows / Linux host encoder device selection
  if (snap_.cfg.supportsHostVideoEncoderSelection()) {
    const auto& hwList = snap_.encoders.detected ? snap_.encoders.hardwareEncoders : std::vector<stream::HostEncoderInfo>{};
    std::vector<stream::HostEncoderInfo> effectiveHw = hwList;
    if (!snap_.encoders.detected && snap_.cfg.hostVideoEncoders.detected) {
      for (const auto& h : snap_.cfg.hostVideoEncoders.hardwareEncoders) {
        effectiveHw.push_back({h.id, h.vendor, h.adapterName, h.encoderName, h.supportsHevc, h.supportsH264});
      }
    }
    if (snap_.encoders.detected || snap_.cfg.hostVideoEncoders.detected) {
      gtk_box_pack_start(GTK_BOX(encCard), makeDivider(), FALSE, FALSE, 2);
      GtkWidget* devTitle = gtk_label_new("编码设备");
      gtk_label_set_xalign(GTK_LABEL(devTitle), 0.0f);
      gtk_style_context_add_class(gtk_widget_get_style_context(devTitle), "ldq-card-subtitle");
      gtk_box_pack_start(GTK_BOX(encCard), devTitle, FALSE, FALSE, 0);

      const std::string curPref = normalizeViewerVideoEncoder(snap_.cfg.videoEncoder);
      std::vector<ChipItem> devChips;
      if (effectiveHw.empty()) {
        devChips.push_back({makeChip("显卡优先 (未检测到)", false, false, nullptr), estimateUtf8ChipTextWidthPx("显卡优先 (未检测到)") + 22});
        devChips.push_back({makeChip("CPU 软件编码", true, true, [this]() {
                              if (cb_.onSetVideoEncoder) cb_.onSetVideoEncoder("cpu");
                            }),
                            estimateUtf8ChipTextWidthPx("CPU 软件编码") + 22});
      } else if (effectiveHw.size() == 1) {
        std::string gpuLbl = "显卡优先 (" + (effectiveHw[0].adapterName.empty() ? effectiveHw[0].vendor : effectiveHw[0].adapterName) + ")";
        devChips.push_back({makeChip(gpuLbl, curPref != "cpu", true, [this]() {
                              if (cb_.onSetVideoEncoder) cb_.onSetVideoEncoder("");
                            }),
                            estimateUtf8ChipTextWidthPx(gpuLbl) + 22});
        devChips.push_back({makeChip("CPU 软件编码", curPref == "cpu", true, [this]() {
                              if (cb_.onSetVideoEncoder) cb_.onSetVideoEncoder("cpu");
                            }),
                            estimateUtf8ChipTextWidthPx("CPU 软件编码") + 22});
      } else {
        devChips.push_back({makeChip("显卡编码优先 (自动)", curPref.empty(), true, [this]() {
                              if (cb_.onSetVideoEncoder) cb_.onSetVideoEncoder("");
                            }),
                            estimateUtf8ChipTextWidthPx("显卡编码优先 (自动)") + 22});
        for (const auto& hw : effectiveHw) {
          std::string lbl = !hw.adapterName.empty() ? hw.adapterName : hw.id;
          std::string id = hw.id;
          devChips.push_back({makeChip(lbl, curPref == id, true, [this, id]() {
                                if (cb_.onSetVideoEncoder) cb_.onSetVideoEncoder(id);
                              }),
                              estimateUtf8ChipTextWidthPx(lbl) + 22});
        }
        devChips.push_back({makeChip("CPU 软件编码", curPref == "cpu", true, [this]() {
                              if (cb_.onSetVideoEncoder) cb_.onSetVideoEncoder("cpu");
                            }),
                            estimateUtf8ChipTextWidthPx("CPU 软件编码") + 22});
      }
      gtk_box_pack_start(GTK_BOX(encCard), makeWrapChips(devChips, currentPanelInnerWidth(12), 6), FALSE, FALSE, 0);

      if (!snap_.encoders.activeEncoderName.empty()) {
        std::string activeTxt = "当前生效：" + snap_.encoders.activeEncoderName;
        if (!snap_.encoders.activeCodec.empty()) activeTxt += " · " + snap_.encoders.activeCodec;
        GtkWidget* actLbl = gtk_label_new(activeTxt.c_str());
        gtk_label_set_xalign(GTK_LABEL(actLbl), 0.0f);
        gtk_label_set_line_wrap(GTK_LABEL(actLbl), TRUE);
        gtk_style_context_add_class(gtk_widget_get_style_context(actLbl), "ldq-label-mut");
        gtk_box_pack_start(GTK_BOX(encCard), actLbl, FALSE, FALSE, 0);
      }
    }
  }
  gtk_box_pack_start(content, encCard, FALSE, FALSE, 0);
}

void HudPanel::rebuildSecurityPage(GtkBox* content) {
  gtk_box_pack_start(content, makeSectionTitle("隐私与锁屏"), FALSE, FALSE, 0);
  GtkWidget* card = makeCard("ldq-card-toggle", 0);
  std::vector<GtkWidget*> rows;
  rows.push_back(makeToggleRow(
      "连接前验证",
      "每次连接该设备前需通过本机身份验证",
      snap_.cfg.requireAuthBeforeConnect,
      true,
      [this](bool v) { if (cb_.onSetRequireAuth) cb_.onSetRequireAuth(v); }));

  if (snap_.cfg.isAndroidHost()) {
    GtkWidget* hint = gtk_label_new("Android 被控端的远程控制权限与指点模式由手机端统一控制");
    gtk_label_set_line_wrap(GTK_LABEL(hint), TRUE);
    gtk_label_set_xalign(GTK_LABEL(hint), 0.0f);
    gtk_widget_set_margin_top(hint, 6);
    gtk_widget_set_margin_bottom(hint, 6);
    gtk_style_context_add_class(gtk_widget_get_style_context(hint), "ldq-label-mut");
    rows.push_back(hint);
  } else {
    const char* privSub = !snap_.cfg.useVirtualDisplay
                              ? "需先开启「虚拟屏模式」后可用"
                              : (snap_.cfg.isMacHost() ? "连接时黑色遮罩覆盖 Mac 物理屏幕，断开自动恢复"
                                                       : (snap_.cfg.isLinuxHost() ? "Linux 隐私屏将在后续版本支持"
                                                                                  : "连接时熄灭电脑物理显示器，断开自动恢复"));
    rows.push_back(makeToggleRow(
        "隐私屏模式", privSub, snap_.cfg.privacyScreen && snap_.cfg.useVirtualDisplay, snap_.cfg.useVirtualDisplay,
        [this](bool v) { if (cb_.onSetPrivacyScreen) cb_.onSetPrivacyScreen(v); }));

    const char* lockSub = snap_.cfg.isMacHost() ? "退出远控后恢复屏幕并锁定 Mac"
                         : (snap_.cfg.isLinuxHost() ? "退出远控后恢复屏幕并锁定 Linux"
                                                    : "退出远控后恢复屏幕并锁定 Windows");
    rows.push_back(makeToggleRow(
        "断开连接后自动锁屏", lockSub, snap_.cfg.lockOnDisconnect, true,
        [this](bool v) { if (cb_.onSetLockOnDisconnect) cb_.onSetLockOnDisconnect(v); }));
  }
  addDividedRows(GTK_BOX(card), rows);
  gtk_box_pack_start(content, card, FALSE, FALSE, 0);
}

void HudPanel::rebuildNetworkPage(GtkBox* content) {
  // 1. Top quick actions: Switch P2P/Relay + Reconnect
  const auto quickSw = hud_fmt::resolveQuickTransportSwitch(snap_.cfg, snap_.telemetry);
  GtkWidget* topBtns = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
  gtk_box_set_homogeneous(GTK_BOX(topBtns), TRUE);
  gtk_box_pack_start(GTK_BOX(topBtns), makeActionButton(quickSw.label, "ldq-action-btn", true, [this, quickSw]() {
    if (cb_.onQuickSwitchTransport) cb_.onQuickSwitchTransport(quickSw.targetKind, quickSw.targetAddr, quickSw.relayDisabled);
  }), TRUE, TRUE, 0);
  gtk_box_pack_start(GTK_BOX(topBtns), makeActionButton("重新连接", "ldq-action-btn", true, [this]() {
    if (cb_.onReconnectSession) cb_.onReconnectSession();
  }), TRUE, TRUE, 0);
  gtk_box_pack_start(content, topBtns, FALSE, FALSE, 0);

  // 2. Section title + Real-time metrics 2x3 grid
  gtk_box_pack_start(content, makeSectionTitle("实时连接状态"), FALSE, FALSE, 0);

  GtkWidget* grid = gtk_grid_new();
  gtk_grid_set_row_spacing(GTK_GRID(grid), 7);
  gtk_grid_set_column_spacing(GTK_GRID(grid), 7);
  gtk_grid_set_column_homogeneous(GTK_GRID(grid), TRUE);

  auto addMetric = [&](int col, int row, const char* title, GtkWidget*& valLbl, GtkWidget*& subLbl) {
    GtkWidget* box = gtk_box_new(GTK_ORIENTATION_VERTICAL, 2);
    gtk_style_context_add_class(gtk_widget_get_style_context(box), "ldq-metric-card");
    GtkWidget* t = gtk_label_new(title);
    gtk_label_set_xalign(GTK_LABEL(t), 0.0f);
    gtk_style_context_add_class(gtk_widget_get_style_context(t), "ldq-label-mut");
    valLbl = gtk_label_new("--");
    gtk_label_set_xalign(GTK_LABEL(valLbl), 0.0f);
    gtk_label_set_ellipsize(GTK_LABEL(valLbl), PANGO_ELLIPSIZE_END);
    gtk_style_context_add_class(gtk_widget_get_style_context(valLbl), "ldq-val-big");
    subLbl = gtk_label_new("--");
    gtk_label_set_xalign(GTK_LABEL(subLbl), 0.0f);
    gtk_label_set_ellipsize(GTK_LABEL(subLbl), PANGO_ELLIPSIZE_END);
    gtk_style_context_add_class(gtk_widget_get_style_context(subLbl), "ldq-label-mut");
    gtk_box_pack_start(GTK_BOX(box), t, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(box), valLbl, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(box), subLbl, FALSE, FALSE, 0);
    gtk_grid_attach(GTK_GRID(grid), box, col, row, 1, 1);
  };

  addMetric(0, 0, "网络延迟", netRttValLbl_, netRttSubLbl_);
  addMetric(1, 0, "抖动丢包", netLossValLbl_, netLossSubLbl_);
  addMetric(0, 1, "实时下载", netRxValLbl_, netRxSubLbl_);
  addMetric(1, 1, "实时上行", netTxValLbl_, netTxSubLbl_);
  addMetric(0, 2, "远控参数", netParamValLbl_, netParamSubLbl_);
  addMetric(1, 2, "连接信息", netInfoValLbl_, netInfoSubLbl_);
  gtk_box_pack_start(content, grid, FALSE, FALSE, 0);

  // 3. Single-line Route Quality Monitor Card (matching Win/macOS)
  auto routes = hud_fmt::filterMonitorRoutesForDisplay(snap_.telemetry.routes);
  if (!routes.empty()) {
    GtkWidget* rtCard = makeCard("ldq-card-elev", 5);
    GtkWidget* hdrRow = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
    GtkWidget* rtTitle = gtk_label_new("线路质量监测");
    gtk_label_set_xalign(GTK_LABEL(rtTitle), 0.0f);
    gtk_style_context_add_class(gtk_widget_get_style_context(rtTitle), "ldq-label-mut");
    gtk_box_pack_start(GTK_BOX(hdrRow), rtTitle, TRUE, TRUE, 0);

    int reachCnt = 0;
    for (const auto& rt : routes) {
      if (rt.reachable) ++reachCnt;
    }
    netReachCountLbl_ = gtk_label_new((std::to_string(reachCnt) + " 条可达").c_str());
    gtk_style_context_add_class(gtk_widget_get_style_context(netReachCountLbl_), "ldq-label-sec");
    gtk_box_pack_end(GTK_BOX(hdrRow), netReachCountLbl_, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(rtCard), hdrRow, FALSE, FALSE, 2);

    const char* okHex = snap_.isLightTheme ? "#16A34A" : "#34C759";
    const char* mutHex = snap_.isLightTheme ? "#9CA3AF" : "#71717A";
    const char* errHex = snap_.isLightTheme ? "#DC2626" : "#EF4444";

    size_t limit = std::min<size_t>(routes.size(), 8);
    for (size_t i = 0; i < limit; ++i) {
      const auto& rt = routes[i];
      GtkWidget* btn = gtk_button_new();
      gtk_style_context_add_class(gtk_widget_get_style_context(btn), rt.current ? "ldq-route-active" : "ldq-route-row");
      gtk_widget_set_sensitive(btn, !rt.current && rt.reachable);

      GtkWidget* row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
      gtk_container_add(GTK_CONTAINER(btn), row);

      GtkWidget* dot = makeDotWidget(6, rt.current ? okHex : (rt.reachable ? mutHex : errHex));
      gtk_box_pack_start(GTK_BOX(row), dot, FALSE, FALSE, 0);

      std::string labelPart = !rt.label.empty() ? rt.label : rt.kind;
      std::string nodePart = hud_fmt::formatRouteNodeDisplay(rt);
      std::string titleTxt = nodePart.empty() ? labelPart : (labelPart + " · " + nodePart);
      GtkWidget* tLbl = gtk_label_new(titleTxt.c_str());
      gtk_label_set_xalign(GTK_LABEL(tLbl), 0.0f);
      gtk_label_set_ellipsize(GTK_LABEL(tLbl), PANGO_ELLIPSIZE_END);
      gtk_widget_set_hexpand(tLbl, TRUE);
      gtk_style_context_add_class(gtk_widget_get_style_context(tLbl),
                                  rt.current ? "ldq-route-title-act" : (rt.reachable ? "ldq-route-title-std" : "ldq-route-title-off"));
      gtk_box_pack_start(GTK_BOX(row), tLbl, TRUE, TRUE, 0);

      GtkWidget* mLbl = gtk_label_new(formatRouteRightText(rt).c_str());
      gtk_style_context_add_class(gtk_widget_get_style_context(mLbl), rt.current ? "ldq-route-met-act" : "ldq-route-met-std");
      gtk_box_pack_end(GTK_BOX(row), mLbl, FALSE, FALSE, 0);

      liveRouteRows_[routeStructuralKey(rt)] = LiveRouteWidgets{mLbl, dot, rt.current};

      if (!rt.current && rt.reachable) {
        std::string kind = rt.kind;
        std::string addr = rt.addr;
        connectClicked(btn, [this, kind, addr]() {
          if (cb_.onSwitchRoute) cb_.onSwitchRoute(kind, addr);
        });
      }
      gtk_box_pack_start(GTK_BOX(rtCard), btn, FALSE, FALSE, 0);
    }
    gtk_box_pack_start(content, rtCard, FALSE, FALSE, 0);
  }

  updateLiveTelemetryOnly(snap_);

  // 4. Accordion: Protocol & Transport Channel Config (split left/right header!)
  if (!hasNetDraft_) {
    draftTransportMode_ = snap_.cfg.transportMode == "RELAY_ONLY" ? "RELAY_ONLY" : "P2P_FIRST";
    draftRelayPoolIds_ = snap_.cfg.relayPoolIds;
  }
  GtkWidget* chCard = makeCard("ldq-card-elev-flush", 0);
  std::string chSummary = std::string("串流模式 · ") + (draftTransportMode_ == "RELAY_ONLY" ? "服务器中继" : "UDP P2P");
  gtk_box_pack_start(GTK_BOX(chCard), makeSplitExpandRow("协议与通道参数", chSummary, netChannelOpen_, [this]() {
    netChannelOpen_ = !netChannelOpen_;
    rebuildCurrentPage(true);
  }), FALSE, FALSE, 0);

  if (netChannelOpen_) {
    gtk_box_pack_start(GTK_BOX(chCard), makeDivider(), FALSE, FALSE, 4);

    GtkWidget* body = gtk_box_new(GTK_ORIENTATION_VERTICAL, 8);
    gtk_widget_set_margin_top(body, 4);
    gtk_widget_set_margin_bottom(body, 6);

    const char* protoText = snap_.cfg.isAndroidHost() ? "会话协议：低延迟视频串流（Android）"
                          : (snap_.cfg.isLinuxHost() ? "会话协议：低延迟视频串流（Linux 原生）"
                          : (snap_.cfg.isMacHost() ? "会话协议：低延迟视频串流（macOS 原生）"
                                                   : "会话协议：低延迟视频串流（Windows 原生）"));
    GtkWidget* protoLbl = gtk_label_new(protoText);
    gtk_label_set_xalign(GTK_LABEL(protoLbl), 0.0f);
    gtk_style_context_add_class(gtk_widget_get_style_context(protoLbl), "ldq-label-mut");
    gtk_box_pack_start(GTK_BOX(body), protoLbl, FALSE, FALSE, 0);

    // Transport mode pills (UDP P2P | 服务器中继)
    GtkWidget* modeBar = makeSegmentedBar({
        {"UDP P2P", draftTransportMode_ == "P2P_FIRST", true, [this]() {
          hasNetDraft_ = true;
          draftTransportMode_ = "P2P_FIRST";
          netDraftErr_.clear();
          rebuildCurrentPage(true);
        }},
        {"服务器中继", draftTransportMode_ == "RELAY_ONLY", true, [this]() {
          hasNetDraft_ = true;
          draftTransportMode_ = "RELAY_ONLY";
          netDraftErr_.clear();
          rebuildCurrentPage(true);
        }},
    });
    gtk_box_pack_start(GTK_BOX(body), modeBar, FALSE, FALSE, 0);

    if (draftTransportMode_ == "P2P_FIRST") {
      gtk_box_pack_start(GTK_BOX(body), makeToggleRow("卡顿时自动切中继", "关闭后锁定 P2P 直连",
                                                       snap_.cfg.autoSwitchRelay, true, [this](bool v) {
        DesktopControlClient::NetworkConfigUpdate u{};
        u.hasAutoSwitchRelay = true;
        u.autoSwitchRelay = v;
        u.reconnectNow = false;
        if (cb_.onApplyNetworkConfig) cb_.onApplyNetworkConfig(u);
      }), FALSE, FALSE, 0);
    }

    // Relay pool multi-select chips (matching Windows/macOS: + / ✓ with crisp border)
    if (!snap_.cfg.relayPool.empty()) {
      GtkWidget* rpHeader = gtk_box_new(GTK_ORIENTATION_VERTICAL, 1);
      GtkWidget* rpTitle = gtk_label_new("中转节点");
      gtk_label_set_xalign(GTK_LABEL(rpTitle), 0.0f);
      gtk_style_context_add_class(gtk_widget_get_style_context(rpTitle), "ldq-card-subtitle");
      GtkWidget* rpSub = gtk_label_new(draftTransportMode_ == "P2P_FIRST"
                                           ? "可全不选以仅局域网直连（需已配对）"
                                           : "中继模式需至少选择一个节点");
      gtk_label_set_xalign(GTK_LABEL(rpSub), 0.0f);
      gtk_style_context_add_class(gtk_widget_get_style_context(rpSub), "ldq-label-mut");
      gtk_box_pack_start(GTK_BOX(rpHeader), rpTitle, FALSE, FALSE, 0);
      gtk_box_pack_start(GTK_BOX(rpHeader), rpSub, FALSE, FALSE, 0);
      gtk_box_pack_start(GTK_BOX(body), rpHeader, FALSE, FALSE, 0);

      std::vector<ChipItem> rpChips;
      for (const auto& entry : snap_.cfg.relayPool) {
        bool sel = std::find(draftRelayPoolIds_.begin(), draftRelayPoolIds_.end(), entry.id) != draftRelayPoolIds_.end();
        std::string lbl = !entry.name.empty() ? entry.name : hud_fmt::formatRouteAddrForDisplay(entry.addr);
        std::string id = entry.id;
        rpChips.push_back({makeRelayChip(lbl, sel, [this, id]() {
                             hasNetDraft_ = true;
                             netDraftErr_.clear();
                             auto it = std::find(draftRelayPoolIds_.begin(), draftRelayPoolIds_.end(), id);
                             if (it != draftRelayPoolIds_.end()) draftRelayPoolIds_.erase(it);
                             else draftRelayPoolIds_.push_back(id);
                             rebuildCurrentPage(true);
                           }),
                           estimateUtf8ChipTextWidthPx(lbl) + 36});
      }
      gtk_box_pack_start(GTK_BOX(body), makeWrapChips(rpChips, currentPanelInnerWidth(10), 6), FALSE, FALSE, 0);
    }

    if (!netDraftErr_.empty()) {
      GtkWidget* errLbl = gtk_label_new(netDraftErr_.c_str());
      gtk_label_set_line_wrap(GTK_LABEL(errLbl), TRUE);
      gtk_label_set_xalign(GTK_LABEL(errLbl), 0.0f);
      gtk_style_context_add_class(gtk_widget_get_style_context(errLbl), "ldq-val-warn");
      gtk_box_pack_start(GTK_BOX(body), errLbl, FALSE, FALSE, 0);
    }

    bool dirty = (draftTransportMode_ != (snap_.cfg.transportMode == "RELAY_ONLY" ? "RELAY_ONLY" : "P2P_FIRST")) ||
                 (draftRelayPoolIds_ != snap_.cfg.relayPoolIds);
    if (dirty) {
      gtk_box_pack_start(GTK_BOX(body), makeDivider(), FALSE, FALSE, 2);
      GtkWidget* actRow = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
      GtkWidget* rstBtn = makeActionButton("还原", "ldq-action-btn", true, [this]() {
        hasNetDraft_ = false;
        netDraftErr_.clear();
        rebuildCurrentPage(true);
      });
      GtkWidget* applyBtn = makeActionButton("应用并重连", "ldq-primary-btn", true, [this]() {
        bool hasLegacy = !snap_.cfg.tunnelServer.empty();
        if (draftRelayPoolIds_.empty() && !hasLegacy) {
          if (draftTransportMode_ == "RELAY_ONLY") {
            netDraftErr_ = "当前为「中继模式」，请至少选择一个中转节点";
            rebuildCurrentPage(true);
            return;
          }
          if (!snap_.cfg.hasTunnelToken) {
            netDraftErr_ = "未配对主机请至少选择一个中转节点";
            rebuildCurrentPage(true);
            return;
          }
        }
        DesktopControlClient::NetworkConfigUpdate u{};
        u.hasTransportMode = true;
        u.transportMode = draftTransportMode_;
        u.hasRelayPoolIds = true;
        u.relayPoolIds = draftRelayPoolIds_;
        u.reconnectNow = true;
        hasNetDraft_ = false;
        netDraftErr_.clear();
        if (cb_.onApplyNetworkConfig) cb_.onApplyNetworkConfig(u);
      });
      gtk_box_pack_start(GTK_BOX(actRow), rstBtn, TRUE, TRUE, 0);
      gtk_box_pack_start(GTK_BOX(actRow), applyBtn, TRUE, TRUE, 0);
      gtk_box_pack_start(GTK_BOX(body), actRow, FALSE, FALSE, 0);
    }
    gtk_box_pack_start(GTK_BOX(chCard), body, FALSE, FALSE, 0);
  }
  gtk_box_pack_start(content, chCard, FALSE, FALSE, 0);

  // 5. Accordion: TCP Port Forwarding (split left/right header!)
  const auto& rules = snap_.telemetry.hasPortForwards ? snap_.telemetry.portForwards : snap_.cfg.portForwards;
  int enabledCnt = 0;
  for (const auto& r : rules) {
    if (r.enabled) ++enabledCnt;
  }
  int activeCnt = 0;
  for (const auto& st : snap_.telemetry.portForwardStatuses) {
    if (st.active) ++activeCnt;
  }
  std::string pfSummary;
  if (portForwardOpen_) {
    pfSummary = "已配置 " + std::to_string(rules.size()) + " 条 · 收起";
  } else if (rules.empty()) {
    pfSummary = "未配置 · 点击展开";
  } else {
    pfSummary = "运行 " + std::to_string(activeCnt) + "/" + std::to_string(enabledCnt) + " 条 · 点击展开";
  }

  GtkWidget* pfCard = makeCard("ldq-card-elev-flush", 0);
  gtk_box_pack_start(GTK_BOX(pfCard), makeSplitExpandRow("TCP 端口映射", pfSummary, portForwardOpen_, [this]() {
    portForwardOpen_ = !portForwardOpen_;
    rebuildCurrentPage(true);
  }), FALSE, FALSE, 0);

  if (portForwardOpen_) {
    gtk_box_pack_start(GTK_BOX(pfCard), makeDivider(), FALSE, FALSE, 4);
    GtkWidget* body = gtk_box_new(GTK_ORIENTATION_VERTICAL, 6);
    gtk_widget_set_margin_top(body, 4);
    gtk_widget_set_margin_bottom(body, 6);

    GtkWidget* topPf = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
    GtkWidget* pfHint = gtk_label_new("仅绑定 127.0.0.1，修改实时热生效");
    gtk_label_set_xalign(GTK_LABEL(pfHint), 0.0f);
    gtk_style_context_add_class(gtk_widget_get_style_context(pfHint), "ldq-label-mut");
    gtk_box_pack_start(GTK_BOX(topPf), pfHint, TRUE, TRUE, 0);
    gtk_box_pack_end(GTK_BOX(topPf), makeActionButton("+ 新增规则", "ldq-chip", true, [this]() {
      openPortForwardDialog(nullptr, -1);
    }), FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(body), topPf, FALSE, FALSE, 0);

    if (snap_.telemetry.reverseForwardUnsupported) {
      GtkWidget* warn = gtk_label_new("被控端版本暂不支持反向端口映射");
      gtk_label_set_xalign(GTK_LABEL(warn), 0.0f);
      gtk_style_context_add_class(gtk_widget_get_style_context(warn), "ldq-val-warn");
      gtk_box_pack_start(GTK_BOX(body), warn, FALSE, FALSE, 0);
    }

    for (size_t i = 0; i < rules.size(); ++i) {
      const auto& r = rules[i];
      const PortForwardStatus* stPtr = nullptr;
      for (const auto& st : snap_.telemetry.portForwardStatuses) {
        if (st.ruleId == r.id) { stPtr = &st; break; }
      }

      GtkWidget* item = gtk_box_new(GTK_ORIENTATION_VERTICAL, 4);
      gtk_style_context_add_class(gtk_widget_get_style_context(item), "ldq-pf-item");

      GtkWidget* headRow = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
      std::string tag = (r.direction == "reverse" ? "[反向] " : "[正向] ") +
                        (r.name.empty() ? (std::to_string(r.localPort) + "↔" + std::to_string(r.remotePort)) : r.name);
      GtkWidget* nameLbl = gtk_label_new(tag.c_str());
      gtk_label_set_xalign(GTK_LABEL(nameLbl), 0.0f);
      gtk_label_set_ellipsize(GTK_LABEL(nameLbl), PANGO_ELLIPSIZE_END);
      gtk_style_context_add_class(gtk_widget_get_style_context(nameLbl), "ldq-label-pri");
      gtk_box_pack_start(GTK_BOX(headRow), nameLbl, TRUE, TRUE, 0);

      GtkWidget* togBtn = makeActionButton(r.enabled ? "已启用" : "已停用", r.enabled ? "ldq-chip-active" : "ldq-chip", true, [this, i]() {
        auto next = snap_.telemetry.hasPortForwards ? snap_.telemetry.portForwards : snap_.cfg.portForwards;
        if (i < next.size()) {
          next[i].enabled = !next[i].enabled;
          std::string err;
          if (!validatePortForwardRules(next, err)) return;
          if (cb_.onSetPortForwards) cb_.onSetPortForwards(next);
        }
      });
      gtk_box_pack_end(GTK_BOX(headRow), togBtn, FALSE, FALSE, 0);
      gtk_box_pack_start(GTK_BOX(item), headRow, FALSE, FALSE, 0);

      std::string ep = (r.direction == "reverse")
                           ? ("被控 127.0.0.1:" + std::to_string(r.remotePort) + " → 控制 " + r.localHost + ":" + std::to_string(r.localPort))
                           : ("控制 127.0.0.1:" + std::to_string(r.localPort) + " → 被控 " + r.remoteHost + ":" + std::to_string(r.remotePort));
      GtkWidget* epLbl = gtk_label_new(ep.c_str());
      gtk_label_set_xalign(GTK_LABEL(epLbl), 0.0f);
      gtk_label_set_ellipsize(GTK_LABEL(epLbl), PANGO_ELLIPSIZE_END);
      gtk_style_context_add_class(gtk_widget_get_style_context(epLbl), "ldq-label-mut");
      gtk_box_pack_start(GTK_BOX(item), epLbl, FALSE, FALSE, 0);

      GtkWidget* footRow = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 4);
      std::string stTxt = "正在同步映射...";
      const char* stCls = "ldq-val-warn";
      if (!r.enabled) {
        stTxt = "已停用";
        stCls = "ldq-label-mut";
      } else if (stPtr) {
        if (!stPtr->error.empty()) {
          stTxt = stPtr->error;
          stCls = "ldq-val-err";
        } else if (stPtr->active) {
          stTxt = "运行中 · " + std::to_string(stPtr->activeConns) + "连接 · ↑" +
                  hud_fmt::formatBytesTotal(stPtr->bytesTx) + " ↓" + hud_fmt::formatBytesTotal(stPtr->bytesRx);
          stCls = "ldq-val-ok";
        }
      }
      GtkWidget* stLbl = gtk_label_new(stTxt.c_str());
      gtk_label_set_xalign(GTK_LABEL(stLbl), 0.0f);
      gtk_label_set_ellipsize(GTK_LABEL(stLbl), PANGO_ELLIPSIZE_END);
      gtk_style_context_add_class(gtk_widget_get_style_context(stLbl), stCls);
      gtk_box_pack_start(GTK_BOX(footRow), stLbl, TRUE, TRUE, 0);

      int idxInt = static_cast<int>(i);
      gtk_box_pack_end(GTK_BOX(footRow), makeActionButton("删除", "ldq-text-btn", true, [this, i]() {
        auto next = snap_.telemetry.hasPortForwards ? snap_.telemetry.portForwards : snap_.cfg.portForwards;
        if (i < next.size()) {
          next.erase(next.begin() + static_cast<ptrdiff_t>(i));
          if (cb_.onSetPortForwards) cb_.onSetPortForwards(next);
        }
      }), FALSE, FALSE, 0);
      gtk_box_pack_end(GTK_BOX(footRow), makeActionButton("编辑", "ldq-text-btn", true, [this, r, idxInt]() {
        openPortForwardDialog(&r, idxInt);
      }), FALSE, FALSE, 0);
      gtk_box_pack_start(GTK_BOX(item), footRow, FALSE, FALSE, 0);

      gtk_box_pack_start(GTK_BOX(body), item, FALSE, FALSE, 0);
    }
    gtk_box_pack_start(GTK_BOX(pfCard), body, FALSE, FALSE, 0);
  }
  gtk_box_pack_start(content, pfCard, FALSE, FALSE, 0);
}

void HudPanel::openPortForwardDialog(const PortForwardRule* editRule, int editIndex) {
  GtkWidget* win = gtk_window_new(GTK_WINDOW_TOPLEVEL);
  gtk_window_set_modal(GTK_WINDOW(win), TRUE);
  if (parentWin_) gtk_window_set_transient_for(GTK_WINDOW(win), parentWin_);
  gtk_window_set_position(GTK_WINDOW(win), GTK_WIN_POS_CENTER_ON_PARENT);
  gtk_window_set_decorated(GTK_WINDOW(win), FALSE);
  gtk_window_set_resizable(GTK_WINDOW(win), FALSE);
  gtk_window_set_type_hint(GTK_WINDOW(win), GDK_WINDOW_TYPE_HINT_DIALOG);
  gtk_style_context_add_class(gtk_widget_get_style_context(win), "ldq-panel-popup");
  if (GdkScreen* screen = gtk_widget_get_screen(win)) {
    if (GdkVisual* rgba = gdk_screen_get_rgba_visual(screen)) {
      gtk_widget_set_visual(win, rgba);
    }
  }
  gtk_widget_set_app_paintable(win, TRUE);

  GtkWidget* card = gtk_box_new(GTK_ORIENTATION_VERTICAL, 10);
  gtk_style_context_add_class(gtk_widget_get_style_context(card), "ldq-pf-modal-card");
  gtk_widget_set_size_request(card, 400, -1);
  gtk_widget_set_margin_start(card, 14);
  gtk_widget_set_margin_end(card, 14);
  gtk_widget_set_margin_top(card, 14);
  gtk_widget_set_margin_bottom(card, 14);
  gtk_container_add(GTK_CONTAINER(win), card);

  // Header
  GtkWidget* hdrRow = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
  GtkWidget* hdrTitle = gtk_label_new(editRule ? "编辑 TCP 端口映射规则" : "新增 TCP 端口映射规则");
  gtk_style_context_add_class(gtk_widget_get_style_context(hdrTitle), "ldq-title");
  gtk_label_set_xalign(GTK_LABEL(hdrTitle), 0.0f);
  gtk_box_pack_start(GTK_BOX(hdrRow), hdrTitle, TRUE, TRUE, 0);
  GtkWidget* hdrCancel = gtk_button_new_with_label("取消");
  gtk_style_context_add_class(gtk_widget_get_style_context(hdrCancel), "ldq-text-btn");
  gtk_box_pack_end(GTK_BOX(hdrRow), hdrCancel, FALSE, FALSE, 0);
  gtk_box_pack_start(GTK_BOX(card), hdrRow, FALSE, FALSE, 0);

  GtkWidget* hdrSub = gtk_label_new("仅绑定 127.0.0.1 回环地址 · 保存后实时热生效");
  gtk_style_context_add_class(gtk_widget_get_style_context(hdrSub), "ldq-label-mut");
  gtk_label_set_xalign(GTK_LABEL(hdrSub), 0.0f);
  gtk_box_pack_start(GTK_BOX(card), hdrSub, FALSE, FALSE, 0);
  gtk_box_pack_start(GTK_BOX(card), makeDivider(), FALSE, FALSE, 0);

  // Direction segmented bar
  struct PfDialogState {
    std::string direction = "forward";
    bool accepted = false;
    GMainLoop* loop = nullptr;
    GtkWidget* fwdBtn = nullptr;
    GtkWidget* revBtn = nullptr;
    GtkWidget* nameEnt = nullptr;
    GtkWidget* lpEnt = nullptr;
    GtkWidget* rpEnt = nullptr;
    GtkWidget* hostEnt = nullptr;
    GtkWidget* previewLbl = nullptr;
    GtkWidget* errBox = nullptr;
    GtkWidget* errLbl = nullptr;
  } st;
  st.direction = (editRule && editRule->direction == "reverse") ? "reverse" : "forward";
  st.loop = g_main_loop_new(nullptr, FALSE);

  GtkWidget* dirLbl = gtk_label_new("映射方向");
  gtk_style_context_add_class(gtk_widget_get_style_context(dirLbl), "ldq-label-sec");
  gtk_label_set_xalign(GTK_LABEL(dirLbl), 0.0f);
  gtk_box_pack_start(GTK_BOX(card), dirLbl, FALSE, FALSE, 0);

  GtkWidget* segTrack = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 3);
  gtk_box_set_homogeneous(GTK_BOX(segTrack), TRUE);
  gtk_style_context_add_class(gtk_widget_get_style_context(segTrack), "ldq-seg-track");
  st.fwdBtn = gtk_button_new_with_label("正向（本地 → 远端）");
  st.revBtn = gtk_button_new_with_label("反向（远端 → 本地）");
  gtk_box_pack_start(GTK_BOX(segTrack), st.fwdBtn, TRUE, TRUE, 0);
  gtk_box_pack_start(GTK_BOX(segTrack), st.revBtn, TRUE, TRUE, 0);
  gtk_box_pack_start(GTK_BOX(card), segTrack, FALSE, FALSE, 0);

  // Inputs
  auto makeFieldLabel = [](const char* txt) -> GtkWidget* {
    GtkWidget* l = gtk_label_new(txt);
    gtk_style_context_add_class(gtk_widget_get_style_context(l), "ldq-label-sec");
    gtk_label_set_xalign(GTK_LABEL(l), 0.0f);
    return l;
  };
  st.nameEnt = gtk_entry_new();
  gtk_style_context_add_class(gtk_widget_get_style_context(st.nameEnt), "ldq-modal-input");
  gtk_entry_set_placeholder_text(GTK_ENTRY(st.nameEnt), "例如：Web / SSH（可选）");
  if (editRule) gtk_entry_set_text(GTK_ENTRY(st.nameEnt), editRule->name.c_str());

  st.lpEnt = gtk_entry_new();
  gtk_style_context_add_class(gtk_widget_get_style_context(st.lpEnt), "ldq-modal-input");
  gtk_entry_set_placeholder_text(GTK_ENTRY(st.lpEnt), "1..65535");
  if (editRule && editRule->localPort > 0) gtk_entry_set_text(GTK_ENTRY(st.lpEnt), std::to_string(editRule->localPort).c_str());

  st.rpEnt = gtk_entry_new();
  gtk_style_context_add_class(gtk_widget_get_style_context(st.rpEnt), "ldq-modal-input");
  gtk_entry_set_placeholder_text(GTK_ENTRY(st.rpEnt), "1..65535");
  if (editRule && editRule->remotePort > 0) gtk_entry_set_text(GTK_ENTRY(st.rpEnt), std::to_string(editRule->remotePort).c_str());

  st.hostEnt = gtk_entry_new();
  gtk_style_context_add_class(gtk_widget_get_style_context(st.hostEnt), "ldq-modal-input");
  const std::string initHost = editRule ? ((editRule->direction == "reverse") ? editRule->localHost : editRule->remoteHost) : "127.0.0.1";
  gtk_entry_set_text(GTK_ENTRY(st.hostEnt), initHost.empty() ? "127.0.0.1" : initHost.c_str());

  gtk_box_pack_start(GTK_BOX(card), makeFieldLabel("规则名称"), FALSE, FALSE, 0);
  gtk_box_pack_start(GTK_BOX(card), st.nameEnt, FALSE, FALSE, 0);

  GtkWidget* portGrid = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
  GtkWidget* lpCol = gtk_box_new(GTK_ORIENTATION_VERTICAL, 4);
  gtk_box_pack_start(GTK_BOX(lpCol), makeFieldLabel("控制端端口"), FALSE, FALSE, 0);
  gtk_box_pack_start(GTK_BOX(lpCol), st.lpEnt, FALSE, FALSE, 0);
  GtkWidget* rpCol = gtk_box_new(GTK_ORIENTATION_VERTICAL, 4);
  gtk_box_pack_start(GTK_BOX(rpCol), makeFieldLabel("被控端端口"), FALSE, FALSE, 0);
  gtk_box_pack_start(GTK_BOX(rpCol), st.rpEnt, FALSE, FALSE, 0);
  gtk_box_pack_start(GTK_BOX(portGrid), lpCol, TRUE, TRUE, 0);
  gtk_box_pack_start(GTK_BOX(portGrid), rpCol, TRUE, TRUE, 0);
  gtk_box_pack_start(GTK_BOX(card), portGrid, FALSE, FALSE, 0);

  gtk_box_pack_start(GTK_BOX(card), makeFieldLabel("目标主机"), FALSE, FALSE, 0);
  gtk_box_pack_start(GTK_BOX(card), st.hostEnt, FALSE, FALSE, 0);

  // Live forwarding path preview card (aligned with Windows/macOS/Android)
  st.previewLbl = gtk_label_new("");
  gtk_style_context_add_class(gtk_widget_get_style_context(st.previewLbl), "ldq-modal-preview");
  gtk_style_context_add_class(gtk_widget_get_style_context(st.previewLbl), "ldq-mono");
  gtk_label_set_xalign(GTK_LABEL(st.previewLbl), 0.0f);
  gtk_label_set_line_wrap(GTK_LABEL(st.previewLbl), TRUE);
  gtk_box_pack_start(GTK_BOX(card), st.previewLbl, FALSE, FALSE, 0);

  // Inline validation error card
  st.errBox = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
  gtk_style_context_add_class(gtk_widget_get_style_context(st.errBox), "ldq-modal-err-box");
  st.errLbl = gtk_label_new("");
  gtk_label_set_line_wrap(GTK_LABEL(st.errLbl), TRUE);
  gtk_label_set_xalign(GTK_LABEL(st.errLbl), 0.0f);
  gtk_box_pack_start(GTK_BOX(st.errBox), st.errLbl, TRUE, TRUE, 0);
  gtk_box_pack_start(GTK_BOX(card), st.errBox, FALSE, FALSE, 0);

  // Bottom right-aligned buttons
  GtkWidget* btnRow = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
  gtk_widget_set_halign(btnRow, GTK_ALIGN_END);
  gtk_widget_set_margin_top(btnRow, 4);
  GtkWidget* cancelBtn = gtk_button_new_with_label("取消");
  gtk_style_context_add_class(gtk_widget_get_style_context(cancelBtn), "ldq-action-btn");
  gtk_widget_set_size_request(cancelBtn, 78, 34);
  GtkWidget* saveBtn = gtk_button_new_with_label("保存规则");
  gtk_style_context_add_class(gtk_widget_get_style_context(saveBtn), "ldq-primary-btn");
  gtk_widget_set_size_request(saveBtn, 96, 34);
  gtk_box_pack_start(GTK_BOX(btnRow), cancelBtn, FALSE, FALSE, 0);
  gtk_box_pack_start(GTK_BOX(btnRow), saveBtn, FALSE, FALSE, 0);
  gtk_box_pack_start(GTK_BOX(card), btnRow, FALSE, FALSE, 0);

  auto syncUi = [](PfDialogState* s) {
    const bool isRev = (s->direction == "reverse");
    GtkStyleContext* fc = gtk_widget_get_style_context(s->fwdBtn);
    GtkStyleContext* rc = gtk_widget_get_style_context(s->revBtn);
    gtk_style_context_remove_class(fc, "ldq-seg-active");
    gtk_style_context_remove_class(fc, "ldq-seg-item");
    gtk_style_context_remove_class(rc, "ldq-seg-active");
    gtk_style_context_remove_class(rc, "ldq-seg-item");
    gtk_style_context_add_class(fc, isRev ? "ldq-seg-item" : "ldq-seg-active");
    gtk_style_context_add_class(rc, isRev ? "ldq-seg-active" : "ldq-seg-item");

    const char* lpTxt = gtk_entry_get_text(GTK_ENTRY(s->lpEnt));
    const char* rpTxt = gtk_entry_get_text(GTK_ENTRY(s->rpEnt));
    const char* hTxt = gtk_entry_get_text(GTK_ENTRY(s->hostEnt));
    std::string lp = (lpTxt && *lpTxt) ? lpTxt : "本地端口";
    std::string rp = (rpTxt && *rpTxt) ? rpTxt : "远端端口";
    std::string host = (hTxt && *hTxt) ? hTxt : "127.0.0.1";
    std::string preview = isRev
        ? ("远端 127.0.0.1:" + rp + "  →  本地 " + host + ":" + lp)
        : ("本地 127.0.0.1:" + lp + "  →  远端 " + host + ":" + rp);
    gtk_label_set_text(GTK_LABEL(s->previewLbl), preview.c_str());
  };

  auto onDirFwd = +[](GtkButton*, gpointer d) {
    auto* s = static_cast<PfDialogState*>(d);
    s->direction = "forward";
    gtk_widget_hide(s->errBox);
    GtkStyleContext* fc = gtk_widget_get_style_context(s->fwdBtn);
    GtkStyleContext* rc = gtk_widget_get_style_context(s->revBtn);
    gtk_style_context_remove_class(fc, "ldq-seg-item");
    gtk_style_context_add_class(fc, "ldq-seg-active");
    gtk_style_context_remove_class(rc, "ldq-seg-active");
    gtk_style_context_add_class(rc, "ldq-seg-item");
    const char* lpTxt = gtk_entry_get_text(GTK_ENTRY(s->lpEnt));
    const char* rpTxt = gtk_entry_get_text(GTK_ENTRY(s->rpEnt));
    const char* hTxt = gtk_entry_get_text(GTK_ENTRY(s->hostEnt));
    std::string preview = "本地 127.0.0.1:" + std::string((lpTxt && *lpTxt) ? lpTxt : "本地端口") +
                          "  →  远端 " + std::string((hTxt && *hTxt) ? hTxt : "127.0.0.1") + ":" +
                          std::string((rpTxt && *rpTxt) ? rpTxt : "远端端口");
    gtk_label_set_text(GTK_LABEL(s->previewLbl), preview.c_str());
  };
  auto onDirRev = +[](GtkButton*, gpointer d) {
    auto* s = static_cast<PfDialogState*>(d);
    s->direction = "reverse";
    gtk_widget_hide(s->errBox);
    GtkStyleContext* fc = gtk_widget_get_style_context(s->fwdBtn);
    GtkStyleContext* rc = gtk_widget_get_style_context(s->revBtn);
    gtk_style_context_remove_class(fc, "ldq-seg-active");
    gtk_style_context_add_class(fc, "ldq-seg-item");
    gtk_style_context_remove_class(rc, "ldq-seg-item");
    gtk_style_context_add_class(rc, "ldq-seg-active");
    const char* lpTxt = gtk_entry_get_text(GTK_ENTRY(s->lpEnt));
    const char* rpTxt = gtk_entry_get_text(GTK_ENTRY(s->rpEnt));
    const char* hTxt = gtk_entry_get_text(GTK_ENTRY(s->hostEnt));
    std::string preview = "远端 127.0.0.1:" + std::string((rpTxt && *rpTxt) ? rpTxt : "远端端口") +
                          "  →  本地 " + std::string((hTxt && *hTxt) ? hTxt : "127.0.0.1") + ":" +
                          std::string((lpTxt && *lpTxt) ? lpTxt : "本地端口");
    gtk_label_set_text(GTK_LABEL(s->previewLbl), preview.c_str());
  };
  auto onTextChanged = +[](GtkEditable*, gpointer d) {
    auto* s = static_cast<PfDialogState*>(d);
    const char* lpTxt = gtk_entry_get_text(GTK_ENTRY(s->lpEnt));
    const char* rpTxt = gtk_entry_get_text(GTK_ENTRY(s->rpEnt));
    const char* hTxt = gtk_entry_get_text(GTK_ENTRY(s->hostEnt));
    std::string lp = (lpTxt && *lpTxt) ? lpTxt : "本地端口";
    std::string rp = (rpTxt && *rpTxt) ? rpTxt : "远端端口";
    std::string host = (hTxt && *hTxt) ? hTxt : "127.0.0.1";
    std::string preview = (s->direction == "reverse")
        ? ("远端 127.0.0.1:" + rp + "  →  本地 " + host + ":" + lp)
        : ("本地 127.0.0.1:" + lp + "  →  远端 " + host + ":" + rp);
    gtk_label_set_text(GTK_LABEL(s->previewLbl), preview.c_str());
  };

  struct SaveCtx {
    HudPanel* self;
    PfDialogState* st;
    const PortForwardRule* editRule;
    int editIndex;
  } saveCtx{this, &st, editRule, editIndex};

  auto doSubmit = +[](SaveCtx* c) {
    PortForwardRule rule = c->editRule ? *c->editRule : PortForwardRule{};
    rule.direction = c->st->direction;
    rule.name = gtk_entry_get_text(GTK_ENTRY(c->st->nameEnt));
    rule.localPort = std::atoi(gtk_entry_get_text(GTK_ENTRY(c->st->lpEnt)));
    rule.remotePort = std::atoi(gtk_entry_get_text(GTK_ENTRY(c->st->rpEnt)));
    std::string tgtHost = gtk_entry_get_text(GTK_ENTRY(c->st->hostEnt));
    if (tgtHost.empty()) tgtHost = "127.0.0.1";
    if (rule.direction == "reverse") rule.localHost = tgtHost;
    else rule.remoteHost = tgtHost;
    if (!c->editRule) rule.enabled = true;

    auto next = c->self->snap_.telemetry.hasPortForwards ? c->self->snap_.telemetry.portForwards : c->self->snap_.cfg.portForwards;
    if (c->editIndex >= 0 && static_cast<size_t>(c->editIndex) < next.size()) {
      next[static_cast<size_t>(c->editIndex)] = rule;
    } else {
      next.push_back(rule);
    }
    next = normalizePortForwardRules(std::move(next));
    std::string err;
    if (!validatePortForwardRules(next, err)) {
      gtk_label_set_text(GTK_LABEL(c->st->errLbl), err.c_str());
      gtk_widget_show_all(c->st->errBox);
      return;
    }
    c->st->accepted = true;
    if (c->self->cb_.onSetPortForwards) c->self->cb_.onSetPortForwards(next);
    g_main_loop_quit(c->st->loop);
  };

  g_signal_connect(st.fwdBtn, "clicked", G_CALLBACK(onDirFwd), &st);
  g_signal_connect(st.revBtn, "clicked", G_CALLBACK(onDirRev), &st);
  g_signal_connect(st.lpEnt, "changed", G_CALLBACK(onTextChanged), &st);
  g_signal_connect(st.rpEnt, "changed", G_CALLBACK(onTextChanged), &st);
  g_signal_connect(st.hostEnt, "changed", G_CALLBACK(onTextChanged), &st);
  g_signal_connect(hdrCancel, "clicked", G_CALLBACK(+[](GtkButton*, gpointer d) {
    g_main_loop_quit(static_cast<PfDialogState*>(d)->loop);
  }), &st);
  g_signal_connect(cancelBtn, "clicked", G_CALLBACK(+[](GtkButton*, gpointer d) {
    g_main_loop_quit(static_cast<PfDialogState*>(d)->loop);
  }), &st);
  g_signal_connect(saveBtn, "clicked", G_CALLBACK(+[](GtkButton*, gpointer d) {
    auto* c = static_cast<SaveCtx*>(d);
    PortForwardRule rule = c->editRule ? *c->editRule : PortForwardRule{};
    rule.direction = c->st->direction;
    rule.name = gtk_entry_get_text(GTK_ENTRY(c->st->nameEnt));
    rule.localPort = std::atoi(gtk_entry_get_text(GTK_ENTRY(c->st->lpEnt)));
    rule.remotePort = std::atoi(gtk_entry_get_text(GTK_ENTRY(c->st->rpEnt)));
    std::string tgtHost = gtk_entry_get_text(GTK_ENTRY(c->st->hostEnt));
    if (tgtHost.empty()) tgtHost = "127.0.0.1";
    if (rule.direction == "reverse") rule.localHost = tgtHost;
    else rule.remoteHost = tgtHost;
    if (!c->editRule) rule.enabled = true;

    auto next = c->self->snap_.telemetry.hasPortForwards ? c->self->snap_.telemetry.portForwards : c->self->snap_.cfg.portForwards;
    if (c->editIndex >= 0 && static_cast<size_t>(c->editIndex) < next.size()) {
      next[static_cast<size_t>(c->editIndex)] = rule;
    } else {
      next.push_back(rule);
    }
    next = normalizePortForwardRules(std::move(next));
    std::string err;
    if (!validatePortForwardRules(next, err)) {
      gtk_label_set_text(GTK_LABEL(c->st->errLbl), err.c_str());
      gtk_widget_show_all(c->st->errBox);
      return;
    }
    c->st->accepted = true;
    if (c->self->cb_.onSetPortForwards) c->self->cb_.onSetPortForwards(next);
    g_main_loop_quit(c->st->loop);
  }), &saveCtx);
  g_signal_connect(win, "delete-event", G_CALLBACK(+[](GtkWidget*, GdkEvent*, gpointer d) -> gboolean {
    g_main_loop_quit(static_cast<PfDialogState*>(d)->loop);
    return TRUE;
  }), &st);
  g_signal_connect(win, "key-press-event", G_CALLBACK(+[](GtkWidget*, GdkEventKey* ev, gpointer d) -> gboolean {
    auto* c = static_cast<SaveCtx*>(d);
    if (ev->keyval == GDK_KEY_Escape) {
      g_main_loop_quit(c->st->loop);
      return TRUE;
    }
    if (ev->keyval == GDK_KEY_Return || ev->keyval == GDK_KEY_KP_Enter) {
      PortForwardRule rule = c->editRule ? *c->editRule : PortForwardRule{};
      rule.direction = c->st->direction;
      rule.name = gtk_entry_get_text(GTK_ENTRY(c->st->nameEnt));
      rule.localPort = std::atoi(gtk_entry_get_text(GTK_ENTRY(c->st->lpEnt)));
      rule.remotePort = std::atoi(gtk_entry_get_text(GTK_ENTRY(c->st->rpEnt)));
      std::string tgtHost = gtk_entry_get_text(GTK_ENTRY(c->st->hostEnt));
      if (tgtHost.empty()) tgtHost = "127.0.0.1";
      if (rule.direction == "reverse") rule.localHost = tgtHost;
      else rule.remoteHost = tgtHost;
      if (!c->editRule) rule.enabled = true;

      auto next = c->self->snap_.telemetry.hasPortForwards ? c->self->snap_.telemetry.portForwards : c->self->snap_.cfg.portForwards;
      if (c->editIndex >= 0 && static_cast<size_t>(c->editIndex) < next.size()) {
        next[static_cast<size_t>(c->editIndex)] = rule;
      } else {
        next.push_back(rule);
      }
      next = normalizePortForwardRules(std::move(next));
      std::string err;
      if (!validatePortForwardRules(next, err)) {
        gtk_label_set_text(GTK_LABEL(c->st->errLbl), err.c_str());
        gtk_widget_show_all(c->st->errBox);
        return TRUE;
      }
      c->st->accepted = true;
      if (c->self->cb_.onSetPortForwards) c->self->cb_.onSetPortForwards(next);
      g_main_loop_quit(c->st->loop);
      return TRUE;
    }
    return FALSE;
  }), &saveCtx);
  (void)doSubmit;

  syncUi(&st);
  gtk_widget_show_all(win);
  gtk_widget_hide(st.errBox);
  g_main_loop_run(st.loop);
  g_main_loop_unref(st.loop);
  gtk_widget_destroy(win);
}

void HudPanel::rebuildAudioPage(GtkBox* content) {
  GtkWidget* audioCard = makeCard("ldq-card-toggle", 0);
  const int volPct = stream::clampAudioVolume(snap_.cfg.audioVolume);

  GtkWidget* volBox = gtk_box_new(GTK_ORIENTATION_VERTICAL, 6);
  gtk_widget_set_margin_top(volBox, 8);
  gtk_widget_set_margin_bottom(volBox, 8);
  gtk_widget_set_margin_start(volBox, 2);
  gtk_widget_set_margin_end(volBox, 2);

  GtkWidget* volHdr = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
  GtkWidget* volTitle = gtk_label_new("播放音量");
  gtk_label_set_xalign(GTK_LABEL(volTitle), 0.0f);
  gtk_style_context_add_class(gtk_widget_get_style_context(volTitle),
                              snap_.cfg.redirectAudio ? "ldq-label-pri" : "ldq-label-mut");
  gtk_box_pack_start(GTK_BOX(volHdr), volTitle, TRUE, TRUE, 0);

  std::string volTxt = std::to_string(volPct) + "%";
  audioVolValLbl_ = gtk_label_new(volTxt.c_str());
  gtk_style_context_add_class(gtk_widget_get_style_context(audioVolValLbl_),
                              snap_.cfg.redirectAudio ? "ldq-label-sec" : "ldq-label-mut");
  gtk_style_context_add_class(gtk_widget_get_style_context(audioVolValLbl_), "ldq-mono");
  gtk_box_pack_end(GTK_BOX(volHdr), audioVolValLbl_, FALSE, FALSE, 0);
  gtk_box_pack_start(GTK_BOX(volBox), volHdr, FALSE, FALSE, 0);

  GtkWidget* volSlider = makeMonochromeSlider(
      static_cast<double>(volPct) / 100.0,
      [this](double frac, bool ended) {
        int pct = std::clamp(static_cast<int>(std::lround(frac * 100.0)), 0, 100);
        if (audioVolValLbl_) {
          std::string txt = std::to_string(pct) + "%";
          gtk_label_set_text(GTK_LABEL(audioVolValLbl_), txt.c_str());
        }
        if (cb_.onSetAudioVolume) cb_.onSetAudioVolume(pct, ended);
      },
      snap_.cfg.redirectAudio);
  gtk_box_pack_start(GTK_BOX(volBox), volSlider, FALSE, FALSE, 0);

  addDividedRows(GTK_BOX(audioCard), {
      makeToggleRow(
          "音频重定向",
          "开启时被控端静音，音频转发到本机播放",
          snap_.cfg.redirectAudio, true,
          [this](bool v) { if (cb_.onToggleAudio) cb_.onToggleAudio(v); }),
      volBox,
      makeToggleRow(
          "失焦时静音",
          snap_.cfg.redirectAudio ? "切到其他窗口时自动静音此远控窗口" : "开启音频重定向后生效；切出窗口时自动静音",
          snap_.cfg.muteWhenUnfocused, true,
          [this](bool v) { if (cb_.onSetMuteWhenUnfocused) cb_.onSetMuteWhenUnfocused(v); }),
  });
  gtk_box_pack_start(content, audioCard, FALSE, FALSE, 0);

  if (snap_.cfg.supportsStreamMicrophone()) {
    GtkWidget* micCard = makeCard("ldq-card-toggle", 0);
    const std::string curCodec = stream::normalizeMicrophoneCodec(snap_.cfg.microphoneCodec);

    GtkWidget* codecBox = gtk_box_new(GTK_ORIENTATION_VERTICAL, 6);
    gtk_widget_set_margin_top(codecBox, 8);
    gtk_widget_set_margin_bottom(codecBox, 8);
    gtk_widget_set_margin_start(codecBox, 2);
    gtk_widget_set_margin_end(codecBox, 2);

    GtkWidget* codecTitle = gtk_label_new("麦克风编码");
    gtk_label_set_xalign(GTK_LABEL(codecTitle), 0.0f);
    gtk_style_context_add_class(gtk_widget_get_style_context(codecTitle), "ldq-card-subtitle");
    gtk_box_pack_start(GTK_BOX(codecBox), codecTitle, FALSE, FALSE, 0);

    gtk_box_pack_start(GTK_BOX(codecBox), makeSegmentedBar({
        {"PCM", curCodec != "opus", true, [this]() {
          if (cb_.onSetMicrophoneCodec) cb_.onSetMicrophoneCodec("pcm");
        }},
        {"Opus", curCodec == "opus", true, [this]() {
          if (cb_.onSetMicrophoneCodec) cb_.onSetMicrophoneCodec("opus");
        }},
    }), FALSE, FALSE, 0);

    GtkWidget* codecHint = gtk_label_new(
        "Opus 压缩 带宽占用更低，适合弱网；PCM 原声延迟更低音质更高；切换后如麦克风开启会自动重连");
    gtk_label_set_xalign(GTK_LABEL(codecHint), 0.0f);
    gtk_label_set_line_wrap(GTK_LABEL(codecHint), TRUE);
    gtk_label_set_max_width_chars(GTK_LABEL(codecHint), 36);
    gtk_style_context_add_class(gtk_widget_get_style_context(codecHint), "ldq-label-mut");
    gtk_box_pack_start(GTK_BOX(codecBox), codecHint, FALSE, FALSE, 0);

    addDividedRows(GTK_BOX(micCard), {
        makeToggleRow(
            "麦克风重定向", snap_.microphoneHint, snap_.microphoneEnabled,
            snap_.connected && !snap_.viewOnly && !snap_.isFloating,
            [this](bool v) { if (cb_.onToggleMicrophone) cb_.onToggleMicrophone(v); }),
        makeToggleRow(
            "显示麦克风悬浮按钮",
            "在界面右侧显示快捷开关与实时环形音量指示",
            snap_.cfg.showMicFloatingButton, true,
            [this](bool v) { if (cb_.onSetShowMicFloating) cb_.onSetShowMicFloating(v); }),
        codecBox,
    });
    gtk_box_pack_start(content, micCard, FALSE, FALSE, 0);
  }
}

void HudPanel::rebuildMorePage(GtkBox* content) {
  GtkWidget* card = makeCard("ldq-card-toggle", 0);
  addDividedRows(GTK_BOX(card), {
      makeToggleRow(
          "左上角状态监控",
          "显示时长、帧率、带宽与网络延迟",
          snap_.showStatsHud, true,
          [this](bool v) { if (cb_.onSetShowStatsHud) cb_.onSetShowStatsHud(v); }),
      makeToggleRow(
          "剪贴板同步",
          "允许本机与被控端双向同步剪贴板",
          snap_.cfg.redirectClipboard, true,
          [this](bool v) { if (cb_.onSetRedirectClipboard) cb_.onSetRedirectClipboard(v); }),
      makeToggleRow(
          "阻止被控端输入",
          "开启后远控时不响应被控端物理键鼠输入",
          snap_.cfg.blockHostInput, true,
          [this](bool v) { if (cb_.onSetBlockHostInput) cb_.onSetBlockHostInput(v); }),
  });
  gtk_box_pack_start(content, card, FALSE, FALSE, 0);
}

void HudPanel::rebuildInputPage(GtkBox* content) {
  gtk_box_pack_start(content, makeSectionTitle("外设与快捷键"), FALSE, FALSE, 0);
  GtkWidget* card = makeCard("ldq-card-toggle", 0);
  std::string sub;
  if (snap_.interceptPaused) {
    sub = "已按 Ctrl+Alt 暂停 · 点击画面或再按 Ctrl+Alt 恢复";
  } else if (snap_.cfg.isAndroidHost()) {
    sub = "启用本地中文输入法协同；快捷键 Ctrl+Alt+Enter 切换全屏，Ctrl+Alt+Home 打开面板";
  } else if (snap_.cfg.interceptSystemKeys) {
    sub = "获焦自动拦截全部快捷键，单按 Ctrl+Alt 可临时暂停拦截";
  } else {
    sub = "仅发送普通按键，Super / Alt+Tab / 全局快捷键留在本机";
  }

  std::vector<GtkWidget*> rows;
  rows.push_back(makeToggleRow(
      "全键盘按键拦截", sub, snap_.cfg.interceptSystemKeys, true,
      [this](bool v) { if (cb_.onSetInterceptSystemKeys) cb_.onSetInterceptSystemKeys(v); }));

  if (snap_.interceptPaused) {
    GtkWidget* wrap = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 0);
    gtk_widget_set_margin_top(wrap, 8);
    gtk_widget_set_margin_bottom(wrap, 4);
    gtk_box_pack_start(GTK_BOX(wrap), makeActionButton("恢复全键盘拦截", "ldq-primary-btn", true, [this]() {
      if (cb_.onResumeIntercept) cb_.onResumeIntercept();
    }), TRUE, TRUE, 0);
    rows.push_back(wrap);
  }
  addDividedRows(GTK_BOX(card), rows);
  gtk_box_pack_start(content, card, FALSE, FALSE, 0);
}

void HudPanel::rebuildP2pPage(GtkBox* content) {
  GtkWidget* card = makeCard("ldq-card", 8);

  if (snap_.cfg.transportMode != "P2P_FIRST") {
    GtkWidget* wl = gtk_label_new("当前传输模式非「UDP P2P」，以下 P2P 策略仅在「P2P 直连」模式下生效。");
    gtk_label_set_line_wrap(GTK_LABEL(wl), TRUE);
    gtk_label_set_xalign(GTK_LABEL(wl), 0.0f);
    gtk_style_context_add_class(gtk_widget_get_style_context(wl), "ldq-val-warn");
    gtk_box_pack_start(GTK_BOX(card), wl, FALSE, FALSE, 0);
  }

  // Idle prewarm strategy
  GtkWidget* pwTitle = gtk_label_new("预热策略");
  gtk_label_set_xalign(GTK_LABEL(pwTitle), 0.0f);
  gtk_style_context_add_class(gtk_widget_get_style_context(pwTitle), "ldq-label-pri-med");
  gtk_box_pack_start(GTK_BOX(card), pwTitle, FALSE, FALSE, 0);

  const std::string rawPrewarm = snap_.cfg.idlePrewarmMode.empty() ? "lan" : snap_.cfg.idlePrewarmMode;
  const std::string curPrewarm = (rawPrewarm == "light") ? "lan" : rawPrewarm;
  const struct { const char* val; const char* lbl; const char* desc; } pwOpts[] = {
      {"off", "关闭", "未远控时不建立后台长连接或预打洞，用到时再建立连接或打洞"},
      {"lan", "仅局域网", "在局域网或虚拟局域网内自动建立后台长连接，不在公网建立新连接或预打洞"},
      {"full", "完整", "自动建立后台长连接或预打洞"},
  };
  std::vector<SegOption> pwSegs;
  for (const auto& o : pwOpts) {
    std::string v = o.val;
    pwSegs.push_back({o.lbl, curPrewarm == v, true, [this, v]() {
      DesktopControlClient::NetworkConfigUpdate u{};
      u.hasIdlePrewarmMode = true;
      u.idlePrewarmMode = v;
      u.reconnectNow = false;
      if (cb_.onApplyNetworkConfig) cb_.onApplyNetworkConfig(u);
    }});
  }
  gtk_box_pack_start(GTK_BOX(card), makeSegmentedBar(pwSegs), FALSE, FALSE, 0);

  for (const auto& o : pwOpts) {
    std::string txt = std::string(o.lbl) + "：" + o.desc;
    GtkWidget* dl = gtk_label_new(txt.c_str());
    gtk_label_set_line_wrap(GTK_LABEL(dl), TRUE);
    gtk_label_set_xalign(GTK_LABEL(dl), 0.0f);
    gtk_style_context_add_class(gtk_widget_get_style_context(dl), curPrewarm == o.val ? "ldq-label-hint-sel" : "ldq-label-mut");
    gtk_box_pack_start(GTK_BOX(card), dl, FALSE, FALSE, 0);
  }

  gtk_box_pack_start(GTK_BOX(card), makeDivider(), FALSE, FALSE, 2);

  // Punch strength
  GtkWidget* psTitle = gtk_label_new("打洞能力");
  gtk_label_set_xalign(GTK_LABEL(psTitle), 0.0f);
  gtk_style_context_add_class(gtk_widget_get_style_context(psTitle), "ldq-label-pri-med");
  gtk_box_pack_start(GTK_BOX(card), psTitle, FALSE, FALSE, 0);

  const std::string rawPunch = snap_.cfg.punchStrength.empty() ? (snap_.cfg.aggressivePunch ? "auto" : "gentle") : snap_.cfg.punchStrength;
  const std::string curPunch = (rawPunch == "standard") ? "gentle" : rawPunch;
  const struct { const char* val; const char* lbl; const char* desc; } psOpts[] = {
      {"auto", "自动", "公网 IPv6 优先，蜂窝流量禁用强力打洞，否则自动强力打洞"},
      {"gentle", "温和", "低速率小范围发包打洞，不自动升级强力打洞"},
      {"aggressive", "强力", "先尝试温和打洞，失败后自动升级为强力打洞"},
  };
  std::vector<SegOption> psSegs;
  for (const auto& o : psOpts) {
    std::string v = o.val;
    psSegs.push_back({o.lbl, curPunch == v, true, [this, v]() {
      DesktopControlClient::NetworkConfigUpdate u{};
      u.hasPunchStrength = true;
      u.punchStrength = v;
      u.hasAggressivePunch = true;
      u.aggressivePunch = (v != "gentle");
      u.reconnectNow = false;
      if (cb_.onApplyNetworkConfig) cb_.onApplyNetworkConfig(u);
    }});
  }
  gtk_box_pack_start(GTK_BOX(card), makeSegmentedBar(psSegs), FALSE, FALSE, 0);

  for (const auto& o : psOpts) {
    std::string txt = std::string(o.lbl) + "：" + o.desc;
    GtkWidget* dl = gtk_label_new(txt.c_str());
    gtk_label_set_line_wrap(GTK_LABEL(dl), TRUE);
    gtk_label_set_xalign(GTK_LABEL(dl), 0.0f);
    gtk_style_context_add_class(gtk_widget_get_style_context(dl), curPunch == o.val ? "ldq-label-hint-sel" : "ldq-label-mut");
    gtk_box_pack_start(GTK_BOX(card), dl, FALSE, FALSE, 0);
  }

  gtk_box_pack_start(content, card, FALSE, FALSE, 0);
}

}  // namespace ldq_viewer
