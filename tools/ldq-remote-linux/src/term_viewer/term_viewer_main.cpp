#include "color_schemes.hpp"
#include "mini_json.hpp"
#include "term_tile_order.hpp"
#include "term_ui_proto.hpp"
#include "term_viewer_prefs.hpp"
#include "terminal_buffer.hpp"
#include "unix_socket_client.hpp"

#include <cairo.h>
#include <gio/gio.h>
#include <gtk/gtk.h>
#ifdef GDK_WINDOWING_X11
#include <gdk/gdkx.h>
#endif
#include <pango/pangocairo.h>
#include <pango/pangofc-fontmap.h>

#include <algorithm>
#include <atomic>
#include <cerrno>
#include <chrono>
#include <cmath>
#include <csignal>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <map>
#include <memory>
#include <mutex>
#include <queue>
#include <random>
#include <sstream>
#include <string>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/un.h>
#include <sys/wait.h>
#include <thread>
#include <tuple>
#include <unistd.h>
#include <unordered_map>
#include <vector>

namespace ldq::termui {
namespace {

void presentGtkWindow(GtkWidget* win) {
  if (!win) return;
  GtkWindow* gw = GTK_WINDOW(win);
  gtk_window_deiconify(gw);
  gtk_widget_show(win);
#ifdef GDK_WINDOWING_X11
  GdkWindow* gdkWin = gtk_widget_get_window(win);
  if (gdkWin && GDK_IS_X11_WINDOW(gdkWin)) {
    gtk_window_present_with_time(gw, gdk_x11_get_server_time(gdkWin));
    return;
  }
#endif
  gtk_window_present(gw);
}

std::string codepointToUtf8(uint32_t cp) {
  std::string out;
  if (cp == 0) return out;
  if (cp < 0x80) {
    out.push_back(static_cast<char>(cp));
  } else if (cp < 0x800) {
    out.push_back(static_cast<char>(0xC0 | (cp >> 6)));
    out.push_back(static_cast<char>(0x80 | (cp & 0x3F)));
  } else if (cp < 0x10000) {
    out.push_back(static_cast<char>(0xE0 | (cp >> 12)));
    out.push_back(static_cast<char>(0x80 | ((cp >> 6) & 0x3F)));
    out.push_back(static_cast<char>(0x80 | (cp & 0x3F)));
  } else if (cp <= 0x10FFFF) {
    out.push_back(static_cast<char>(0xF0 | (cp >> 18)));
    out.push_back(static_cast<char>(0x80 | ((cp >> 12) & 0x3F)));
    out.push_back(static_cast<char>(0x80 | ((cp >> 6) & 0x3F)));
    out.push_back(static_cast<char>(0x80 | (cp & 0x3F)));
  }
  return out;
}

bool asciiStartsWithCI(const std::string& s, const char* prefix) {
  size_t plen = std::strlen(prefix);
  if (s.size() < plen) return false;
  for (size_t i = 0; i < plen; ++i) {
    unsigned char a = static_cast<unsigned char>(s[i]);
    unsigned char b = static_cast<unsigned char>(prefix[i]);
    if (a >= 'A' && a <= 'Z') a = static_cast<unsigned char>(a - 'A' + 'a');
    if (b >= 'A' && b <= 'Z') b = static_cast<unsigned char>(b - 'A' + 'a');
    if (a != b) return false;
  }
  return true;
}

int hexValCI(char ch) {
  if (ch >= '0' && ch <= '9') return ch - '0';
  if (ch >= 'a' && ch <= 'f') return ch - 'a' + 10;
  if (ch >= 'A' && ch <= 'F') return ch - 'A' + 10;
  return -1;
}

std::string percentDecodeUtf8(const std::string& in) {
  std::string out;
  out.reserve(in.size());
  for (size_t i = 0; i < in.size(); ++i) {
    if (in[i] == '%' && i + 2 < in.size()) {
      int hi = hexValCI(in[i + 1]);
      int lo = hexValCI(in[i + 2]);
      if (hi >= 0 && lo >= 0) {
        out.push_back(static_cast<char>((hi << 4) | lo));
        i += 2;
        continue;
      }
    }
    out.push_back(in[i]);
  }
  return out;
}

std::string fileUriToPosixPath(const std::string& uri) {
  if (!asciiStartsWithCI(uri, "file://")) return {};
  std::string rest = uri.substr(7);
  size_t cut = rest.find_first_of("#?");
  if (cut != std::string::npos) rest.resize(cut);
  rest = percentDecodeUtf8(rest);
  if (asciiStartsWithCI(rest, "localhost/")) {
    rest = rest.substr(9);
  }
  if (rest.empty() || rest[0] != '/') return {};
  return rest;
}

std::string hexColor(uint32_t rgb) {
  char buf[16]{};
  std::snprintf(buf, sizeof(buf), "#%06x", rgb & 0xFFFFFFu);
  return std::string(buf);
}

void cairoSetRgb(cairo_t* cr, uint32_t rgb, double alpha = 1.0) {
  cairo_set_source_rgba(
      cr,
      static_cast<double>((rgb >> 16) & 0xFFu) / 255.0,
      static_cast<double>((rgb >> 8) & 0xFFu) / 255.0,
      static_cast<double>(rgb & 0xFFu) / 255.0,
      alpha);
}

std::string selfExeDir() {
  char buf[4096]{};
  ssize_t n = readlink("/proc/self/exe", buf, sizeof(buf) - 1);
  if (n <= 0) return {};
  std::string path(buf, static_cast<size_t>(n));
  size_t slash = path.find_last_of('/');
  return slash == std::string::npos ? std::string() : path.substr(0, slash);
}

std::string findSiblingBinary(const std::string& name) {
  std::vector<std::string> cands;
  std::string dir = selfExeDir();
  if (!dir.empty()) cands.push_back(dir + "/" + name);
  cands.push_back("/opt/ldq-remote/bin/" + name);
  cands.push_back("/opt/ldq-remote/" + name);
  cands.push_back("/usr/local/bin/" + name);
  cands.push_back("/usr/bin/" + name);
  for (const auto& p : cands) {
    if (::access(p.c_str(), X_OK) == 0) return p;
  }
  return {};
}

std::string localControlSockPath() {
  return "/tmp/ldq-term-ui-local-" + std::to_string(geteuid()) + ".sock";
}

bool tryFocusExistingLocalWindow(const std::string& focus_sid) {
  std::string path = localControlSockPath();
  if (path.size() >= sizeof(sockaddr_un::sun_path)) return false;
  int fd = ::socket(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC, 0);
  if (fd < 0) return false;
  sockaddr_un addr{};
  addr.sun_family = AF_UNIX;
  std::memcpy(addr.sun_path, path.data(), path.size() + 1);
  if (::connect(fd, reinterpret_cast<sockaddr*>(&addr), sizeof(addr)) != 0) {
    ::close(fd);
    return false;
  }
  std::string msg = focus_sid + "\n";
  (void)::send(fd, msg.data(), msg.size(), MSG_NOSIGNAL);
  ::close(fd);
  return true;
}

std::string randomHex8() {
  std::random_device rd;
  char buf[16]{};
  std::snprintf(buf, sizeof(buf), "%08x", rd());
  return std::string(buf);
}

int64_t nowMonotonicMs() {
  return std::chrono::duration_cast<std::chrono::milliseconds>(
             std::chrono::steady_clock::now().time_since_epoch())
      .count();
}

int gdkKeyToVtermKey(guint keyval) {
  switch (keyval) {
    case GDK_KEY_Return: case GDK_KEY_KP_Enter: return VTERM_KEY_ENTER;
    case GDK_KEY_Tab: case GDK_KEY_ISO_Left_Tab: case GDK_KEY_KP_Tab: return VTERM_KEY_TAB;
    case GDK_KEY_BackSpace: return VTERM_KEY_BACKSPACE;
    case GDK_KEY_Escape: return VTERM_KEY_ESCAPE;
    case GDK_KEY_Up: case GDK_KEY_KP_Up: return VTERM_KEY_UP;
    case GDK_KEY_Down: case GDK_KEY_KP_Down: return VTERM_KEY_DOWN;
    case GDK_KEY_Left: case GDK_KEY_KP_Left: return VTERM_KEY_LEFT;
    case GDK_KEY_Right: case GDK_KEY_KP_Right: return VTERM_KEY_RIGHT;
    case GDK_KEY_Insert: case GDK_KEY_KP_Insert: return VTERM_KEY_INS;
    case GDK_KEY_Delete: case GDK_KEY_KP_Delete: return VTERM_KEY_DEL;
    case GDK_KEY_Home: case GDK_KEY_KP_Home: return VTERM_KEY_HOME;
    case GDK_KEY_End: case GDK_KEY_KP_End: return VTERM_KEY_END;
    case GDK_KEY_Page_Up: case GDK_KEY_KP_Page_Up: return VTERM_KEY_PAGEUP;
    case GDK_KEY_Page_Down: case GDK_KEY_KP_Page_Down: return VTERM_KEY_PAGEDOWN;
    case GDK_KEY_F1: return VTERM_KEY_FUNCTION(1);
    case GDK_KEY_F2: return VTERM_KEY_FUNCTION(2);
    case GDK_KEY_F3: return VTERM_KEY_FUNCTION(3);
    case GDK_KEY_F4: return VTERM_KEY_FUNCTION(4);
    case GDK_KEY_F5: return VTERM_KEY_FUNCTION(5);
    case GDK_KEY_F6: return VTERM_KEY_FUNCTION(6);
    case GDK_KEY_F7: return VTERM_KEY_FUNCTION(7);
    case GDK_KEY_F8: return VTERM_KEY_FUNCTION(8);
    case GDK_KEY_F9: return VTERM_KEY_FUNCTION(9);
    case GDK_KEY_F10: return VTERM_KEY_FUNCTION(10);
    case GDK_KEY_F11: return VTERM_KEY_FUNCTION(11);
    case GDK_KEY_F12: return VTERM_KEY_FUNCTION(12);
    default: return VTERM_KEY_NONE;
  }
}

int gdkStateToVtermMod(guint state) {
  int mod = VTERM_MOD_NONE;
  if (state & GDK_SHIFT_MASK) mod |= VTERM_MOD_SHIFT;
  if (state & GDK_MOD1_MASK) mod |= VTERM_MOD_ALT;
  if (state & GDK_CONTROL_MASK) mod |= VTERM_MOD_CTRL;
  return mod;
}

bool drawBrailleGlyph(cairo_t* cr, uint32_t cp,
                      double x0, double y0, double x1, double y1,
                      uint32_t fg) {
  if (cp < 0x2800u || cp > 0x28FFu) return false;
  uint8_t bits = static_cast<uint8_t>(cp - 0x2800u);
  if (bits == 0) return true;  // U+2800 blank Braille pattern
  double w = x1 - x0;
  double h = y1 - y0;
  if (w < 2.0 || h < 4.0) return false;

  // Standard Unicode 2x4 Braille dot mapping:
  // col 0: bits 0,1,2,6 (rows 0..3)   col 1: bits 3,4,5,7 (rows 0..3)
  static constexpr uint8_t kBit[4][2] = {
      {0x01u, 0x08u},
      {0x02u, 0x10u},
      {0x04u, 0x20u},
      {0x40u, 0x80u},
  };
  // Draw uniform anti-aliased round dots centered in a 2x4 grid with subtle vertical
  // top/bottom inset so adjacent 100%-filled rows (e.g. btop per-core bars) stay distinct.
  double step_x = w * 0.5;
  double pad_y = h * 0.075;
  double step_y = (h - 2.0 * pad_y) * 0.25;
  double r = std::max(0.8, std::min(step_x, step_y) * 0.38);

  cairo_save(cr);
  cairo_set_antialias(cr, CAIRO_ANTIALIAS_DEFAULT);
  cairoSetRgb(cr, fg, 1.0);
  for (int row = 0; row < 4; ++row) {
    double cy = y0 + pad_y + (row + 0.5) * step_y;
    for (int col = 0; col < 2; ++col) {
      if ((bits & kBit[row][col]) != 0) {
        double cx = x0 + (col + 0.5) * step_x;
        cairo_new_sub_path(cr);
        cairo_arc(cr, cx, cy, r, 0.0, M_PI * 2.0);
      }
    }
  }
  cairo_fill(cr);
  cairo_restore(cr);
  return true;
}

bool drawBoxOrBlockGlyph(cairo_t* cr, uint32_t cp,
                         double x0, double y0, double x1, double y1,
                         uint32_t fg) {
  if (cp < 0x2500u || cp > 0x259Fu) return false;
  double w = x1 - x0;
  double h = y1 - y0;
  if (w <= 0.0 || h <= 0.0) return false;
  double xm = std::round(0.5 * (x0 + x1));
  double ym = std::round(0.5 * (y0 + y1));

  // Block elements U+2580..U+259F: pixel-snapped rects with antialiasing off so adjacent cells
  // (e.g. half-block logos like Antigravity CLI, progress bars, shades) have zero seams.
  if (cp >= 0x2580u && cp <= 0x259Fu) {
    auto fillSnap = [&](double rx0, double ry0, double rx1, double ry1, double alpha = 1.0) {
      cairoSetRgb(cr, fg, alpha);
      cairo_rectangle(cr, rx0, ry0, std::max(0.0, rx1 - rx0), std::max(0.0, ry1 - ry0));
      cairo_fill(cr);
    };
    cairo_save(cr);
    cairo_set_antialias(cr, CAIRO_ANTIALIAS_NONE);
    bool handled = true;
    switch (cp) {
      case 0x2580: fillSnap(x0, y0, x1, ym); break; // ▀ upper half
      case 0x2581: case 0x2582: case 0x2583: case 0x2584:
      case 0x2585: case 0x2586: case 0x2587: case 0x2588: {
        double frac = static_cast<double>(cp - 0x2580u) / 8.0;
        double top = (cp == 0x2584) ? ym : std::round(y1 - h * frac);
        fillSnap(x0, top, x1, y1);
        break;
      }
      case 0x2589: case 0x258A: case 0x258B: case 0x258C:
      case 0x258D: case 0x258E: case 0x258F: {
        double frac = static_cast<double>(0x2590u - cp) / 8.0;
        double right = (cp == 0x258C) ? xm : std::round(x0 + w * frac);
        fillSnap(x0, y0, right, y1);
        break;
      }
      case 0x2590: fillSnap(xm, y0, x1, y1); break; // ▐ right half
      case 0x2591: fillSnap(x0, y0, x1, y1, 0.25); break; // ░
      case 0x2592: fillSnap(x0, y0, x1, y1, 0.50); break; // ▒
      case 0x2593: fillSnap(x0, y0, x1, y1, 0.75); break; // ▓
      case 0x2594: fillSnap(x0, y0, x1, std::round(y0 + h / 8.0)); break; // ▔
      case 0x2595: fillSnap(std::round(x1 - w / 8.0), y0, x1, y1); break; // ▕
      // Quadrants U+2596..U+259F
      case 0x2596: fillSnap(x0, ym, xm, y1); break; // ▖
      case 0x2597: fillSnap(xm, ym, x1, y1); break; // ▗
      case 0x2598: fillSnap(x0, y0, xm, ym); break; // ▘
      case 0x2599: fillSnap(x0, y0, xm, y1); fillSnap(xm, ym, x1, y1); break; // ▙
      case 0x259A: fillSnap(x0, y0, xm, ym); fillSnap(xm, ym, x1, y1); break; // ▚
      case 0x259B: fillSnap(x0, y0, x1, ym); fillSnap(x0, ym, xm, y1); break; // ▛
      case 0x259C: fillSnap(x0, y0, x1, ym); fillSnap(xm, ym, x1, y1); break; // ▜
      case 0x259D: fillSnap(xm, y0, x1, ym); break; // ▝
      case 0x259E: fillSnap(xm, y0, x1, ym); fillSnap(x0, ym, xm, y1); break; // ▞
      case 0x259F: fillSnap(xm, y0, x1, y1); fillSnap(x0, ym, xm, y1); break; // ▟
      default: handled = false; break;
    }
    cairo_restore(cr);
    return handled;
  }

  // Common box-drawing arms (light=1, heavy=2, double=3), mirroring term_renderer.cpp.
  int l = 0, r = 0, u = 0, d = 0;
  switch (cp) {
    case 0x2500: l = r = 1; break;
    case 0x2501: l = r = 2; break;
    case 0x2502: u = d = 1; break;
    case 0x2503: u = d = 2; break;
    case 0x250C: case 0x256D: r = d = 1; break;
    case 0x250F: r = d = 2; break;
    case 0x2510: case 0x256E: l = d = 1; break;
    case 0x2513: l = d = 2; break;
    case 0x2514: case 0x2570: r = u = 1; break;
    case 0x2517: r = u = 2; break;
    case 0x2518: case 0x256F: l = u = 1; break;
    case 0x251B: l = u = 2; break;
    case 0x251C: u = d = r = 1; break;
    case 0x2523: u = d = r = 2; break;
    case 0x2524: u = d = l = 1; break;
    case 0x252B: u = d = l = 2; break;
    case 0x252C: l = r = d = 1; break;
    case 0x2533: l = r = d = 2; break;
    case 0x2534: l = r = u = 1; break;
    case 0x253B: l = r = u = 2; break;
    case 0x253C: l = r = u = d = 1; break;
    case 0x254B: l = r = u = d = 2; break;
    case 0x2550: l = r = 3; break;
    case 0x2551: u = d = 3; break;
    case 0x2554: r = d = 3; break;
    case 0x2557: l = d = 3; break;
    case 0x255A: r = u = 3; break;
    case 0x255D: l = u = 3; break;
    case 0x2560: u = d = r = 3; break;
    case 0x2563: u = d = l = 3; break;
    case 0x2566: l = r = d = 3; break;
    case 0x2569: l = r = u = 3; break;
    case 0x256C: l = r = u = d = 3; break;
    case 0x2574: l = 1; break;
    case 0x2575: u = 1; break;
    case 0x2576: r = 1; break;
    case 0x2577: d = 1; break;
    case 0x2578: l = 2; break;
    case 0x2579: u = 2; break;
    case 0x257A: r = 2; break;
    case 0x257B: d = 2; break;
    default: return false;
  }
  double stroke = std::max(1.0, std::round(w * 0.13));
  double heavy = std::max(2.0, std::round(stroke * 1.9));
  double gap = std::max(1.5, stroke * 1.4);
  auto seg = [&](double sx1, double sy1, double sx2, double sy2, double t) {
    cairo_set_line_width(cr, t);
    cairo_move_to(cr, sx1, sy1);
    cairo_line_to(cr, sx2, sy2);
    cairo_stroke(cr);
  };
  cairo_save(cr);
  cairoSetRgb(cr, fg);
  cairo_set_line_cap(cr, CAIRO_LINE_CAP_SQUARE);
  if (l == 1) seg(x0, ym, xm, ym, stroke);
  else if (l == 2) seg(x0, ym, xm, ym, heavy);
  else if (l == 3) { seg(x0, ym - gap, xm, ym - gap, stroke); seg(x0, ym + gap, xm, ym + gap, stroke); }
  if (r == 1) seg(xm, ym, x1, ym, stroke);
  else if (r == 2) seg(xm, ym, x1, ym, heavy);
  else if (r == 3) { seg(xm, ym - gap, x1, ym - gap, stroke); seg(xm, ym + gap, x1, ym + gap, stroke); }
  if (u == 1) seg(xm, y0, xm, ym, stroke);
  else if (u == 2) seg(xm, y0, xm, ym, heavy);
  else if (u == 3) { seg(xm - gap, y0, xm - gap, ym, stroke); seg(xm + gap, y0, xm + gap, ym, stroke); }
  if (d == 1) seg(xm, ym, xm, y1, stroke);
  else if (d == 2) seg(xm, ym, xm, y1, heavy);
  else if (d == 3) { seg(xm - gap, ym, xm - gap, y1, stroke); seg(xm + gap, ym, xm + gap, y1, stroke); }
  cairo_restore(cr);
  return true;
}

void drawRoundedRect(cairo_t* cr, double x, double y, double w, double h, double r) {
  double rad = std::min({r, w * 0.5, h * 0.5});
  cairo_new_sub_path(cr);
  cairo_arc(cr, x + w - rad, y + rad, rad, -M_PI * 0.5, 0.0);
  cairo_arc(cr, x + w - rad, y + h - rad, rad, 0.0, M_PI * 0.5);
  cairo_arc(cr, x + rad, y + h - rad, rad, M_PI * 0.5, M_PI);
  cairo_arc(cr, x + rad, y + rad, rad, M_PI, M_PI * 1.5);
  cairo_close_path(cr);
}

void drawBottomRoundedRect(cairo_t* cr, double x, double y, double w, double h, double r) {
  double rad = std::min({r, w * 0.5, h * 0.5});
  if (rad <= 0.1) {
    cairo_rectangle(cr, x, y, w, h);
    return;
  }
  cairo_new_sub_path(cr);
  cairo_move_to(cr, x, y);
  cairo_line_to(cr, x + w, y);
  cairo_line_to(cr, x + w, y + h - rad);
  cairo_arc(cr, x + w - rad, y + h - rad, rad, 0.0, M_PI * 0.5);
  cairo_line_to(cr, x + rad, y + h);
  cairo_arc(cr, x + rad, y + h - rad, rad, M_PI * 0.5, M_PI);
  cairo_close_path(cr);
}

void drawTopRightRoundedRect(cairo_t* cr, double x, double y, double w, double h, double r) {
  double rad = std::min({r, w * 0.5, h * 0.5});
  if (rad <= 0.1) {
    cairo_rectangle(cr, x, y, w, h);
    return;
  }
  cairo_new_sub_path(cr);
  cairo_move_to(cr, x, y);
  cairo_line_to(cr, x + w - rad, y);
  cairo_arc(cr, x + w - rad, y + rad, rad, -M_PI * 0.5, 0.0);
  cairo_line_to(cr, x + w, y + h);
  cairo_line_to(cr, x, y + h);
  cairo_close_path(cr);
}

// Vector icons matching Windows/macOS HUD design identically.
void drawIconTerminalPrompt(cairo_t* cr, double w, double h, uint32_t fg) {
  cairo_set_line_width(cr, 1.35);
  cairo_set_line_cap(cr, CAIRO_LINE_CAP_ROUND);
  cairo_set_line_join(cr, CAIRO_LINE_JOIN_ROUND);
  cairoSetRgb(cr, fg, 0.9);
  drawRoundedRect(cr, 1.5, 2.0, w - 3.0, h - 4.0, 2.2);
  cairo_stroke(cr);
  cairo_move_to(cr, 4.2, h * 0.36);
  cairo_line_to(cr, 6.6, h * 0.52);
  cairo_line_to(cr, 4.2, h * 0.68);
  cairo_stroke(cr);
  cairo_move_to(cr, 8.0, h * 0.68);
  cairo_line_to(cr, 10.6, h * 0.68);
  cairo_stroke(cr);
}

void drawIconHudSlidersMonitor(cairo_t* cr, double w, double h, uint32_t fg) {
  // Exact geometry from tools/ldq-remote-viewer/svg_icons_data.hpp (kSvgIconControlPanel on 1024x1024 grid).
  const double icon_sz = 20.0;
  const double s = icon_sz / 1024.0;
  const double ox = (w - icon_sz) * 0.5;
  const double oy = (h - icon_sz) * 0.5;
  cairo_save(cr);
  cairo_translate(cr, ox, oy);
  cairo_scale(cr, s, s);
  cairo_set_line_width(cr, 70.83);
  cairo_set_line_cap(cr, CAIRO_LINE_CAP_ROUND);
  cairo_set_line_join(cr, CAIRO_LINE_JOIN_ROUND);
  cairoSetRgb(cr, fg, 1.0);
  // Monitor frame & stand base
  drawRoundedRect(cr, 106.7, 119.5, 810.6, 614.4, 93.9);
  cairo_stroke(cr);
  cairo_move_to(cr, 320.0, 887.5);
  cairo_line_to(cr, 704.0, 887.5);
  cairo_stroke(cr);
  // Top slider track + pill knob
  cairo_move_to(cr, 247.5, 320.0);
  cairo_line_to(cr, 520.5, 320.0);
  cairo_stroke(cr);
  drawRoundedRect(cr, 520.5, 251.7, 145.1, 136.6, 38.4);
  cairo_stroke(cr);
  cairo_move_to(cr, 665.6, 320.0);
  cairo_line_to(cr, 776.5, 320.0);
  cairo_stroke(cr);
  // Bottom slider track + pill knob
  cairo_move_to(cr, 247.5, 533.3);
  cairo_line_to(cr, 358.4, 533.3);
  cairo_stroke(cr);
  drawRoundedRect(cr, 358.4, 465.1, 145.1, 136.5, 38.4);
  cairo_stroke(cr);
  cairo_move_to(cr, 503.5, 533.3);
  cairo_line_to(cr, 776.5, 533.3);
  cairo_stroke(cr);
  cairo_restore(cr);
}

void drawIconPower(cairo_t* cr, double w, double h, uint32_t fg) {
  double cx = w * 0.5, cy = h * 0.5 + 0.5, r = 6.6;
  cairo_set_line_width(cr, 1.65);
  cairo_set_line_cap(cr, CAIRO_LINE_CAP_ROUND);
  cairoSetRgb(cr, fg);
  cairo_arc(cr, cx, cy, r, -M_PI * 0.28, M_PI * 1.28);
  cairo_stroke(cr);
  cairo_move_to(cr, cx, cy - r - 1.4);
  cairo_line_to(cr, cx, cy - 0.5);
  cairo_stroke(cr);
}

void drawIconPlus(cairo_t* cr, double w, double h, uint32_t fg) {
  double cx = w * 0.5, cy = h * 0.5, r = 6.2;
  cairo_set_line_width(cr, 1.6);
  cairo_set_line_cap(cr, CAIRO_LINE_CAP_ROUND);
  cairoSetRgb(cr, fg);
  cairo_move_to(cr, cx - r, cy); cairo_line_to(cr, cx + r, cy);
  cairo_move_to(cr, cx, cy - r); cairo_line_to(cr, cx, cy + r);
  cairo_stroke(cr);
}

void drawIconRefresh(cairo_t* cr, double w, double h, uint32_t fg) {
  // Exact geometry from tools/ldq-remote-viewer/svg_icons_data.hpp (kSvgIconRefresh on 1024x1024 grid).
  double s = std::min(w, h) / 1024.0;
  double ox = (w - 1024.0 * s) * 0.5;
  double oy = (h - 1024.0 * s) * 0.5;
  cairo_save(cr);
  cairo_translate(cr, ox, oy);
  cairo_scale(cr, s, s);
  cairo_set_line_width(cr, 74.67);
  cairo_set_line_cap(cr, CAIRO_LINE_CAP_ROUND);
  cairo_set_line_join(cr, CAIRO_LINE_JOIN_ROUND);
  cairoSetRgb(cr, fg);
  const double a0 = std::atan2(588.8 - 512.0, 836.3 - 512.0);
  const double a1 = 2.0 * M_PI + std::atan2(298.7 - 512.0, 759.5 - 512.0);
  cairo_new_path(cr);
  cairo_arc(cr, 512.0, 512.0, 332.8, a0, a1);
  cairo_stroke(cr);
  cairo_new_path(cr);
  cairo_move_to(cr, 759.5, 123.7);
  cairo_line_to(cr, 759.5, 298.7);
  cairo_line_to(cr, 584.5, 298.7);
  cairo_stroke(cr);
  cairo_restore(cr);
}

void drawIconChevron(cairo_t* cr, double w, double h, uint32_t fg, bool left) {
  double cx = w * 0.5, cy = h * 0.5;
  double dir = left ? -1.0 : 1.0;
  cairo_set_line_width(cr, 1.45);
  cairo_set_line_cap(cr, CAIRO_LINE_CAP_ROUND);
  cairo_set_line_join(cr, CAIRO_LINE_JOIN_ROUND);
  cairoSetRgb(cr, fg);
  cairo_move_to(cr, cx - 2.0 * dir, cy - 4.2);
  cairo_line_to(cr, cx + 2.2 * dir, cy);
  cairo_line_to(cr, cx - 2.0 * dir, cy + 4.2);
  cairo_stroke(cr);
}

void drawIconSearch(cairo_t* cr, double w, double h, uint32_t fg) {
  double cx = w * 0.5 - 1.0, cy = h * 0.5 - 1.0;
  cairo_set_line_width(cr, 1.35);
  cairo_set_line_cap(cr, CAIRO_LINE_CAP_ROUND);
  cairoSetRgb(cr, fg);
  cairo_arc(cr, cx, cy, 4.2, 0.0, M_PI * 2.0);
  cairo_stroke(cr);
  cairo_move_to(cr, cx + 3.0, cy + 3.0);
  cairo_line_to(cr, cx + 6.0, cy + 6.0);
  cairo_stroke(cr);
}

void drawIconCloseX(cairo_t* cr, double w, double h, uint32_t fg) {
  double cx = w * 0.5, cy = h * 0.5;
  cairo_set_line_width(cr, 1.35);
  cairo_set_line_cap(cr, CAIRO_LINE_CAP_ROUND);
  cairoSetRgb(cr, fg);
  cairo_move_to(cr, cx - 3.6, cy - 3.6);
  cairo_line_to(cr, cx + 3.6, cy + 3.6);
  cairo_move_to(cr, cx + 3.6, cy - 3.6);
  cairo_line_to(cr, cx - 3.6, cy + 3.6);
  cairo_stroke(cr);
}

std::string trimUtf8Casefold(const std::string& s) {
  if (s.empty()) return {};
  gchar* dup = g_strdup(s.c_str());
  g_strstrip(dup);
  std::string out;
  if (dup[0] != '\0') {
    gchar* folded = g_utf8_casefold(dup, -1);
    if (folded) {
      out.assign(folded);
      g_free(folded);
    }
  }
  g_free(dup);
  return out;
}

void drawIconMonitor(cairo_t* cr, double w, double h, uint32_t fg) {
  cairo_set_line_width(cr, 1.35);
  cairo_set_line_cap(cr, CAIRO_LINE_CAP_ROUND);
  cairoSetRgb(cr, fg);
  drawRoundedRect(cr, 2.0, 2.5, w - 4.0, h - 7.5, 2.0);
  cairo_stroke(cr);
  cairo_move_to(cr, w * 0.5, h - 5.0); cairo_line_to(cr, w * 0.5, h - 2.4);
  cairo_move_to(cr, w * 0.30, h - 2.4); cairo_line_to(cr, w * 0.70, h - 2.4);
  cairo_stroke(cr);
}

void drawIconShield(cairo_t* cr, double w, double h, uint32_t fg) {
  double cx = w * 0.5;
  cairo_set_line_width(cr, 1.35);
  cairo_set_line_join(cr, CAIRO_LINE_JOIN_ROUND);
  cairo_set_line_cap(cr, CAIRO_LINE_CAP_ROUND);
  cairoSetRgb(cr, fg);
  cairo_move_to(cr, cx, 2.0);
  cairo_line_to(cr, w - 2.8, 4.3);
  cairo_line_to(cr, w - 2.8, h * 0.52);
  cairo_curve_to(cr, w - 2.8, h * 0.76, cx, h - 1.8, cx, h - 1.8);
  cairo_curve_to(cr, cx, h - 1.8, 2.8, h * 0.76, 2.8, h * 0.52);
  cairo_line_to(cr, 2.8, 4.3);
  cairo_close_path(cr);
  cairo_stroke(cr);
  cairo_move_to(cr, cx - 2.6, h * 0.50);
  cairo_line_to(cr, cx - 0.6, h * 0.64);
  cairo_line_to(cr, cx + 3.0, h * 0.38);
  cairo_stroke(cr);
}

void drawIconNetwork(cairo_t* cr, double w, double h, uint32_t fg) {
  double cx = w * 0.5;
  double cy = h * 0.5;
  double r = std::min(w, h) * 0.39;
  cairo_set_line_width(cr, 1.3);
  cairoSetRgb(cr, fg);
  cairo_arc(cr, cx, cy, r, 0.0, M_PI * 2.0);
  cairo_stroke(cr);
  cairo_save(cr);
  cairo_translate(cr, cx, cy);
  cairo_scale(cr, 0.48, 1.0);
  cairo_arc(cr, 0.0, 0.0, r, 0.0, M_PI * 2.0);
  cairo_restore(cr);
  cairo_stroke(cr);
  cairo_move_to(cr, cx - r, cy);
  cairo_line_to(cr, cx + r, cy);
  cairo_stroke(cr);
}

void drawIconBell(cairo_t* cr, double w, double h, uint32_t fg) {
  const double sz = std::min(w, h);
  if (sz <= 2.0) return;
  const double s = sz / 1024.0;
  const double ox = (w - sz) * 0.5;
  const double oy = (h - sz) * 0.5;
  const double min_grid_stroke = (1.28 / sz) * 1024.0;
  cairo_save(cr);
  cairo_translate(cr, ox, oy);
  cairo_scale(cr, s, s);
  cairo_set_line_width(cr, std::max(71.68, min_grid_stroke));
  cairo_set_line_cap(cr, CAIRO_LINE_CAP_ROUND);
  cairo_set_line_join(cr, CAIRO_LINE_JOIN_ROUND);
  cairoSetRgb(cr, fg);
  // Top stem
  cairo_new_path(cr);
  cairo_move_to(cr, 512.0, 110.9);
  cairo_line_to(cr, 512.0, 187.7);
  cairo_stroke(cr);
  // Bell dome + flared skirt + rounded bottom bar (harmonized from 通知.svg)
  cairo_new_path(cr);
  cairo_arc(cr, 512.0, 435.2, 247.5, M_PI, 2.0 * M_PI);
  cairo_line_to(cr, 759.5, 546.1);
  cairo_curve_to(cr, 759.5, 627.2, 793.6, 691.2, 844.8, 733.9);
  cairo_curve_to(cr, 874.7, 759.5, 857.6, 802.1, 819.2, 802.1);
  cairo_line_to(cr, 204.8, 802.1);
  cairo_curve_to(cr, 166.4, 802.1, 149.3, 759.5, 179.2, 733.9);
  cairo_curve_to(cr, 230.4, 691.2, 264.5, 627.2, 264.5, 546.1);
  cairo_close_path(cr);
  cairo_stroke(cr);
  // Bottom clapper arc
  cairo_new_path(cr);
  cairo_arc_negative(cr, 512.0, 802.1, 102.4, M_PI, 0.0);
  cairo_stroke(cr);
  cairo_restore(cr);
}

void drawIconTabNotifyDot(cairo_t* cr, double w, double h, uint32_t fg) {
  double cx = w * 0.5;
  double cy = h * 0.5;
  double r = std::min(w, h) * 0.36;
  cairoSetRgb(cr, fg, 0.96);
  cairo_arc(cr, cx, cy, r, 0.0, M_PI * 2.0);
  cairo_fill(cr);
}

void drawIconChevronDown(cairo_t* cr, double w, double h, uint32_t fg) {
  double cx = w * 0.5;
  double cy = h * 0.5;
  cairo_set_line_width(cr, 1.45);
  cairo_set_line_cap(cr, CAIRO_LINE_CAP_ROUND);
  cairo_set_line_join(cr, CAIRO_LINE_JOIN_ROUND);
  cairoSetRgb(cr, fg, 0.92);
  cairo_move_to(cr, cx - 3.8, cy - 1.8);
  cairo_line_to(cr, cx, cy + 2.2);
  cairo_line_to(cr, cx + 3.8, cy - 1.8);
  cairo_stroke(cr);
}

void drawIconTitlePlus(cairo_t* cr, double w, double h, uint32_t fg) {
  double cx = w * 0.5;
  double cy = h * 0.5;
  double r = 4.6;
  cairo_set_line_width(cr, 1.45);
  cairo_set_line_cap(cr, CAIRO_LINE_CAP_ROUND);
  cairoSetRgb(cr, fg, 0.92);
  cairo_move_to(cr, cx - r, cy);
  cairo_line_to(cr, cx + r, cy);
  cairo_move_to(cr, cx, cy - r);
  cairo_line_to(cr, cx, cy + r);
  cairo_stroke(cr);
}

std::string formatNetBytes(uint64_t b) {
  char buf[48]{};
  if (b >= 1024ULL * 1024ULL * 1024ULL) std::snprintf(buf, sizeof(buf), "%.2f GB", b / 1073741824.0);
  else if (b >= 1024ULL * 1024ULL) std::snprintf(buf, sizeof(buf), "%.2f MB", b / 1048576.0);
  else if (b >= 1024ULL) std::snprintf(buf, sizeof(buf), "%.1f KB", b / 1024.0);
  else std::snprintf(buf, sizeof(buf), "%llu B", static_cast<unsigned long long>(b));
  return buf;
}

std::string formatNetRate(uint64_t bps) {
  char buf[48]{};
  double bits = static_cast<double>(bps) * 8.0;
  if (bits >= 1e6) std::snprintf(buf, sizeof(buf), "%.2f Mbps", bits / 1e6);
  else if (bits >= 1e3) std::snprintf(buf, sizeof(buf), "%.1f Kbps", bits / 1e3);
  else std::snprintf(buf, sizeof(buf), "%.0f bps", bits);
  return buf;
}

std::string formatNetElapsed(int64_t started_ms) {
  if (started_ms <= 0) return "00:00";
  int64_t now_ms = std::chrono::duration_cast<std::chrono::milliseconds>(
                       std::chrono::system_clock::now().time_since_epoch())
                       .count();
  int64_t sec = std::max<int64_t>(0, (now_ms - started_ms) / 1000);
  char buf[32]{};
  if (sec >= 3600) {
    std::snprintf(buf, sizeof(buf), "%lld:%02lld:%02lld",
                  static_cast<long long>(sec / 3600),
                  static_cast<long long>((sec % 3600) / 60),
                  static_cast<long long>(sec % 60));
  } else {
    std::snprintf(buf, sizeof(buf), "%02lld:%02lld",
                  static_cast<long long>(sec / 60),
                  static_cast<long long>(sec % 60));
  }
  return buf;
}

int estimateNetChipWidth(const std::string& utf8) {
  double w = 32.0; // padding + "+ / ✓ "
  for (size_t i = 0; i < utf8.size();) {
    unsigned char c = static_cast<unsigned char>(utf8[i]);
    if (c < 0x80) {
      w += 6.8;
      i += 1;
    } else if ((c & 0xE0) == 0xC0) {
      w += 8.0;
      i += 2;
    } else if ((c & 0xF0) == 0xE0) {
      w += 11.8;
      i += 3;
    } else {
      w += 12.5;
      i += 4;
    }
  }
  return std::max(56, static_cast<int>(std::ceil(w)));
}

GtkWidget* makeNetDotWidget(uint32_t rgb) {
  GtkWidget* da = gtk_drawing_area_new();
  gtk_widget_set_size_request(da, 8, 8);
  gtk_widget_set_halign(da, GTK_ALIGN_CENTER);
  gtk_widget_set_valign(da, GTK_ALIGN_CENTER);
  auto* col = new uint32_t(rgb);
  g_object_set_data_full(G_OBJECT(da), "ldq-dot-col", col, +[](gpointer p) { delete static_cast<uint32_t*>(p); });
  g_signal_connect(da, "draw", G_CALLBACK(+[](GtkWidget* w, cairo_t* cr, gpointer) -> gboolean {
    auto* c = static_cast<uint32_t*>(g_object_get_data(G_OBJECT(w), "ldq-dot-col"));
    if (!c) return FALSE;
    double aw = gtk_widget_get_allocated_width(w);
    double ah = gtk_widget_get_allocated_height(w);
    cairoSetRgb(cr, *c, 1.0);
    cairo_arc(cr, aw * 0.5, ah * 0.5, 3.0, 0.0, M_PI * 2.0);
    cairo_fill(cr);
    return FALSE;
  }), nullptr);
  return da;
}

struct IconDrawCtx {
  void (*fn)(cairo_t*, double, double, uint32_t);
  uint32_t color;
};

GtkWidget* makeIconWidget(int w, int h, void (*fn)(cairo_t*, double, double, uint32_t), const uint32_t* color_ptr) {
  GtkWidget* da = gtk_drawing_area_new();
  gtk_widget_set_size_request(da, w, h);
  gtk_widget_set_halign(da, GTK_ALIGN_CENTER);
  gtk_widget_set_valign(da, GTK_ALIGN_CENTER);
  auto* ctx = new IconDrawCtx{fn, *color_ptr};
  g_object_set_data_full(G_OBJECT(da), "ldq-ico", ctx, +[](gpointer p) { delete static_cast<IconDrawCtx*>(p); });
  auto drawCb = +[](GtkWidget* widget, cairo_t* cr, gpointer) -> gboolean {
    auto* c = static_cast<IconDrawCtx*>(g_object_get_data(G_OBJECT(widget), "ldq-ico"));
    if (c && c->fn) {
      c->fn(cr, gtk_widget_get_allocated_width(widget), gtk_widget_get_allocated_height(widget), c->color);
    }
    return FALSE;
  };
  g_signal_connect(da, "draw", G_CALLBACK(drawCb), nullptr);
  return da;
}

GtkWidget* makeSchemeSwatchDots(const ColorScheme& sc) {
  struct SwatchCtx {
    uint32_t bg;
    uint32_t d1, d2, d3;
  };
  GtkWidget* da = gtk_drawing_area_new();
  gtk_widget_set_size_request(da, 24, 14);
  gtk_widget_set_valign(da, GTK_ALIGN_CENTER);
  auto* ctx = new SwatchCtx{sc.bg, sc.fg, sc.ansi[4], sc.ansi[2]};
  g_object_set_data_full(G_OBJECT(da), "ldq-sw", ctx, +[](gpointer p) { delete static_cast<SwatchCtx*>(p); });
  auto drawCb = +[](GtkWidget* widget, cairo_t* cr, gpointer) -> gboolean {
    auto* c = static_cast<SwatchCtx*>(g_object_get_data(G_OBJECT(widget), "ldq-sw"));
    if (!c) return FALSE;
    double w = gtk_widget_get_allocated_width(widget);
    double h = gtk_widget_get_allocated_height(widget);
    cairoSetRgb(cr, c->bg);
    drawRoundedRect(cr, 0.5, 0.5, w - 1.0, h - 1.0, 4.0);
    cairo_fill_preserve(cr);
    cairo_set_source_rgba(cr, 0.55, 0.55, 0.62, 0.42);
    cairo_set_line_width(cr, 0.8);
    cairo_stroke(cr);
    double cy = h * 0.5;
    double r = 2.1;
    cairoSetRgb(cr, c->d1); cairo_arc(cr, 6.0, cy, r, 0, M_PI * 2); cairo_fill(cr);
    cairoSetRgb(cr, c->d2); cairo_arc(cr, 12.0, cy, r, 0, M_PI * 2); cairo_fill(cr);
    cairoSetRgb(cr, c->d3); cairo_arc(cr, 18.0, cy, r, 0, M_PI * 2); cairo_fill(cr);
    return FALSE;
  };
  g_signal_connect(da, "draw", G_CALLBACK(drawCb), nullptr);
  return da;
}

struct ShellOption {
  std::string id;
  std::string label;
  std::string path;
};

struct RemoteSessionInfo {
  std::string session_id;
  std::string title;
  std::string shell_label;
  std::string state;
  bool elevated = false;
  bool custom_title = false;
  int attached_count = 0;
};

struct TermNetRoute {
  std::string kind;
  std::string label;
  std::string node_name;
  std::string addr;
  bool reachable = false;
  bool relay_disabled = false;
  double rtt_ms = 0.0;
  double loss_pct = 0.0;
  bool current = false;
};

struct TermNetRelayEntry {
  std::string id;
  std::string name;
  std::string addr;
};

struct TermNetState {
  bool connected = false;
  std::string transport_mode = "P2P_FIRST";
  bool auto_switch_relay = true;
  bool has_tunnel_token = false;
  std::string tunnel_server;
  std::vector<std::string> relay_pool_ids;
  std::vector<TermNetRelayEntry> relay_pool;
  std::string mode_label = "连接中";
  std::string active_route;
  std::string active_addr;
  double rtt_ms = -1.0;
  double min_rtt_ms = -1.0;
  double jitter_ms = 0.0;
  double loss_pct = 0.0;
  uint64_t rx_bytes_per_sec = 0;
  uint64_t tx_bytes_per_sec = 0;
  uint64_t total_rx_bytes = 0;
  uint64_t total_tx_bytes = 0;
  int64_t started_at_ms = 0;
  bool relay_disabled = false;
  std::string notice;
  std::string error;
  std::vector<TermNetRoute> routes;
};

std::string formatNetRouteRightText(const TermNetRoute& rt) {
  if (!rt.reachable) return "不可达";
  char mb[64]{};
  if (rt.loss_pct >= 0.1) std::snprintf(mb, sizeof(mb), "%.0fms · %.1f%%", rt.rtt_ms, rt.loss_pct);
  else std::snprintf(mb, sizeof(mb), "%.0fms", rt.rtt_ms);
  std::string out(mb);
  if (rt.current) out += "  当前";
  return out;
}

std::string formatNetRouteAddrForDisplay(const std::string& raw) {
  size_t b = 0, e = raw.size();
  while (b < e && (raw[b] == ' ' || raw[b] == '\t' || raw[b] == '\r' || raw[b] == '\n')) ++b;
  while (e > b && (raw[e - 1] == ' ' || raw[e - 1] == '\t' || raw[e - 1] == '\r' || raw[e - 1] == '\n')) --e;
  if (b >= e) return "";
  std::string s = raw.substr(b, e - b);
  if (s.front() == '[') {
    size_t close_idx = s.find(']');
    if (close_idx != std::string::npos && close_idx > 1) return s.substr(1, close_idx - 1);
  }
  size_t first_colon = s.find(':');
  size_t last_colon = s.rfind(':');
  if (first_colon != std::string::npos && first_colon == last_colon && first_colon > 0 && first_colon + 1 < s.size()) {
    bool all_digits = true;
    for (size_t i = first_colon + 1; i < s.size(); ++i) {
      if (s[i] < '0' || s[i] > '9') { all_digits = false; break; }
    }
    if (all_digits) return s.substr(0, first_colon);
  }
  return s;
}

std::string formatNetRouteNodeDisplay(const TermNetRoute& rt) {
  size_t b = 0, e = rt.node_name.size();
  while (b < e && (rt.node_name[b] == ' ' || rt.node_name[b] == '\t' || rt.node_name[b] == '\r' || rt.node_name[b] == '\n')) ++b;
  while (e > b && (rt.node_name[e - 1] == ' ' || rt.node_name[e - 1] == '\t' || rt.node_name[e - 1] == '\r' || rt.node_name[e - 1] == '\n')) --e;
  if (e > b) return rt.node_name.substr(b, e - b);
  return formatNetRouteAddrForDisplay(rt.addr);
}

enum class TabStatus { Connecting, Connected, Reconnecting, Exited, Error };

struct TabState {
  uint32_t local_id = 0;
  std::string session_id;
  std::string shell;
  std::string shell_label;
  std::string title = "新终端";
  bool custom_title = false;
  bool elevated = false;
  TabStatus status = TabStatus::Connecting;
  uint64_t last_seq = 0;
  uint64_t replay_end_seq = 0;
  bool has_notification = false;
  int64_t last_attention_ms = 0;
  int64_t last_sound_ms = 0;
  int64_t last_desktop_notify_ms = 0;
  uint32_t dbus_notif_id = 0;
  int reconnect_attempt = 0;
  std::string last_error;
  std::unique_ptr<TerminalBuffer> buffer;
};

struct InboundMsg {
  bool disconnected = false;
  uint8_t msg_type = 0;
  std::vector<uint8_t> payload;
  std::string reason;
};

class TermViewerApp {
 public:
  bool local_mode = false;
  std::string sock_path;
  std::string profile_id;
  std::string app_theme = "dark";
  std::string focus_session_id;

  bool init() {
    has_jetbrains_font_ = registerBundledJetBrainsFonts(selfExeDir());
    if (has_jetbrains_font_) {
      // gtk_init() initializes Pango's default PangoFcFontMap before app.init(), so
      // notify Pango that Fontconfig's app-font set changed; otherwise Pango ignores
      // the bundled JetBrains Mono TTFs and falls back to DejaVu Sans Mono.
      if (PangoFontMap* fm = pango_cairo_font_map_get_default(); fm && PANGO_IS_FC_FONT_MAP(fm)) {
        pango_fc_font_map_config_changed(PANGO_FC_FONT_MAP(fm));
      }
    }
    prefs_ = loadTermPrefs();
    listSystemFontLists(latin_font_items_, cjk_font_items_);
    cjk_fonts_ = listCjkFonts();
    resolveEffectiveTheme();

    if (local_mode) {
      if (tryFocusExistingLocalWindow(focus_session_id)) {
        return false;
      }
      startLocalControlListener();
      if (!spawnLocalHostBridge()) {
        std::fprintf(stderr, "[term-viewer] failed to launch ldq-term-host serve-ui\n");
        return false;
      }
    } else if (sock_path.empty()) {
      std::fprintf(stderr, "[term-viewer] missing --socket or --local\n");
      return false;
    }

    buildUI();
    applyCss();
    updateFontMetrics();
    rebuildHudPanel();

    client_.start(
        sock_path,
        [this](uint8_t mt, std::vector<uint8_t> payload) {
          InboundMsg m;
          m.msg_type = mt;
          m.payload = std::move(payload);
          enqueueInbound(std::move(m));
        },
        [this](std::string reason) {
          InboundMsg m;
          m.disconnected = true;
          m.reason = std::move(reason);
          enqueueInbound(std::move(m));
        });

    blink_timer_id_ = g_timeout_add(520, &TermViewerApp::onBlinkTimer, this);
    reconnect_timer_id_ = g_timeout_add(1200, &TermViewerApp::onReconnectTimer, this);
    return true;
  }

  static bool isWaylandSession() {
    GdkDisplay* disp = gdk_display_get_default();
    if (!disp) return false;
    return g_strcmp0(G_OBJECT_TYPE_NAME(disp), "GdkWaylandDisplay") == 0;
  }

  static bool clampPosToGdkMonitors(int savedX, int savedY, int winW, int winH, int& outX, int& outY) {
    GdkDisplay* disp = gdk_display_get_default();
    if (!disp) {
      outX = savedX;
      outY = savedY;
      return false;
    }
    const int n = gdk_display_get_n_monitors(disp);
    if (n <= 0) {
      outX = savedX;
      outY = savedY;
      return false;
    }
    const int w = std::max(1, winW);
    const int h = std::max(1, winH);
    const double cx = savedX + w * 0.5;
    const double cy = savedY + h * 0.5;
    GdkRectangle bestWork{};
    bool hasBest = false;
    double bestArea = -1.0;
    double bestDistSq = 1e30;
    for (int i = 0; i < n; ++i) {
      GdkMonitor* mon = gdk_display_get_monitor(disp, i);
      if (!mon) continue;
      GdkRectangle work{};
      gdk_monitor_get_workarea(mon, &work);
      if (work.width <= 0 || work.height <= 0) {
        gdk_monitor_get_geometry(mon, &work);
      }
      if (work.width <= 0 || work.height <= 0) continue;
      const int ix0 = std::max(savedX, work.x);
      const int iy0 = std::max(savedY, work.y);
      const int ix1 = std::min(savedX + w, work.x + work.width);
      const int iy1 = std::min(savedY + h, work.y + work.height);
      const double area = static_cast<double>(std::max(0, ix1 - ix0)) *
                          static_cast<double>(std::max(0, iy1 - iy0));
      const double clx = std::clamp(cx, static_cast<double>(work.x), static_cast<double>(work.x + work.width));
      const double cly = std::clamp(cy, static_cast<double>(work.y), static_cast<double>(work.y + work.height));
      const double dx = cx - clx;
      const double dy = cy - cly;
      const double distSq = dx * dx + dy * dy;
      if (!hasBest || area > bestArea + 0.5 || (std::fabs(area - bestArea) <= 0.5 && distSq < bestDistSq)) {
        hasBest = true;
        bestArea = area;
        bestDistSq = distSq;
        bestWork = work;
      }
    }
    if (!hasBest) {
      outX = savedX;
      outY = savedY;
      return false;
    }
    const int maxX = std::max(bestWork.x, bestWork.x + bestWork.width - w);
    const int maxY = std::max(bestWork.y, bestWork.y + bestWork.height - h);
    outX = std::clamp(savedX, bestWork.x, maxX);
    outY = std::clamp(savedY, bestWork.y, maxY);
    return true;
  }

  void captureWindowPosBeforeClose() {
    if (!window_ || isWaylandSession() || win_maximized_ || !gtk_widget_get_mapped(window_)) return;
    GdkWindow* gw = gtk_widget_get_window(window_);
    GdkWindowState st = gw ? gdk_window_get_state(gw) : static_cast<GdkWindowState>(0);
    const GdkWindowState nonNormal = static_cast<GdkWindowState>(
        GDK_WINDOW_STATE_MAXIMIZED | GDK_WINDOW_STATE_FULLSCREEN | GDK_WINDOW_STATE_ICONIFIED |
        GDK_WINDOW_STATE_TILED | GDK_WINDOW_STATE_TOP_TILED | GDK_WINDOW_STATE_BOTTOM_TILED |
        GDK_WINDOW_STATE_LEFT_TILED | GDK_WINDOW_STATE_RIGHT_TILED);
    if ((st & nonNormal) == 0) {
      int wx = 0, wy = 0;
      gtk_window_get_position(GTK_WINDOW(window_), &wx, &wy);
      prefs_.winX = wx;
      prefs_.winY = wy;
      prefs_.hasWinPos = true;
    }
  }

  void shutdown() {
    if (shutting_down_) return;
    shutting_down_ = true;
    saveTermPrefs(prefs_);
    if (blink_timer_id_ != 0) { g_source_remove(blink_timer_id_); blink_timer_id_ = 0; }
    if (temp_banner_timer_id_ != 0) { g_source_remove(temp_banner_timer_id_); temp_banner_timer_id_ = 0; }
    if (reconnect_timer_id_ != 0) { g_source_remove(reconnect_timer_id_); reconnect_timer_id_ = 0; }
    if (resize_timer_id_ != 0) { g_source_remove(resize_timer_id_); resize_timer_id_ = 0; }
    if (dpi_recheck_id_ != 0) { g_source_remove(dpi_recheck_id_); dpi_recheck_id_ = 0; }
    if (settings_xft_handler_id_ != 0) {
      if (GtkSettings* st = gtk_settings_get_default()) {
        g_signal_handler_disconnect(st, settings_xft_handler_id_);
      }
      settings_xft_handler_id_ = 0;
    }
    client_.stop();
    stopLocalControlListener();
    if (local_bridge_pid_ > 0) {
      kill(local_bridge_pid_, SIGTERM);
      int status = 0;
      for (int i = 0; i < 10; ++i) {
        if (waitpid(local_bridge_pid_, &status, WNOHANG) == local_bridge_pid_) {
          local_bridge_pid_ = -1;
          break;
        }
        std::this_thread::sleep_for(std::chrono::milliseconds(25));
      }
      if (local_bridge_pid_ > 0) {
        kill(local_bridge_pid_, SIGKILL);
        waitpid(local_bridge_pid_, &status, 0);
        local_bridge_pid_ = -1;
      }
    }
    if (!local_bridge_sock_.empty()) {
      unlink(local_bridge_sock_.c_str());
      local_bridge_sock_.clear();
    }
    if (im_ctx_) { g_object_unref(im_ctx_); im_ctx_ = nullptr; }
    if (css_provider_) { g_object_unref(css_provider_); css_provider_ = nullptr; }
    clearGlyphCache();
    if (alive_flag_) *alive_flag_ = false;
    teardownDbusNotifications();
  }

  ~TermViewerApp() {
    clearGlyphCache();
  }

 private:
  struct CachedGlyph {
    bool fast_ok = false;
    cairo_scaled_font_t* sf = nullptr;
    unsigned long glyph_id = 0;
    double x_off = 0.0;
    double y_off = 0.0;
  };
  struct GlyphCacheSig {
    std::string families;
    double font_size_pt = 0.0;
    double draw_dpi = 0.0;
    double cell_w = 0.0;
    double cell_h = 0.0;
    double baseline = 0.0;
    double dev_sx = 0.0;
    double dev_sy = 0.0;
    double ctm_xx = 0.0;
    double ctm_yy = 0.0;
    bool operator==(const GlyphCacheSig& o) const {
      return families == o.families &&
             std::abs(font_size_pt - o.font_size_pt) < 1e-4 &&
             std::abs(draw_dpi - o.draw_dpi) < 0.25 &&
             std::abs(cell_w - o.cell_w) < 1e-4 &&
             std::abs(cell_h - o.cell_h) < 1e-4 &&
             std::abs(baseline - o.baseline) < 1e-4 &&
             std::abs(dev_sx - o.dev_sx) < 1e-4 &&
             std::abs(dev_sy - o.dev_sy) < 1e-4 &&
             std::abs(ctm_xx - o.ctm_xx) < 1e-4 &&
             std::abs(ctm_yy - o.ctm_yy) < 1e-4;
    }
  };
  struct DecoLine {
    double x0 = 0.0;
    double x1 = 0.0;
    double y = 0.0;
    uint32_t fg = 0;
  };
  void clearGlyphCache() {
    for (auto& kv : glyph_cache_) {
      if (kv.second.sf) {
        cairo_scaled_font_destroy(kv.second.sf);
        kv.second.sf = nullptr;
      }
    }
    glyph_cache_.clear();
    glyph_cache_valid_ = false;
  }

  std::unordered_map<uint64_t, CachedGlyph> glyph_cache_;
  GlyphCacheSig glyph_cache_sig_{};
  bool glyph_cache_valid_ = false;
  std::vector<cairo_glyph_t> glyph_batch_;
  std::vector<DecoLine> row_decos_;
  static constexpr double kPadX = 10.0;
  static constexpr double kPadY = 6.0;
  static constexpr int kFabSize = 40;
  static constexpr int kHudWidth = 344;

  TermPrefs prefs_{};
  bool has_jetbrains_font_ = false;
  std::vector<SystemFontItem> latin_font_items_;
  std::vector<SystemFontItem> cjk_font_items_;
  std::vector<std::string> cjk_fonts_;
  const ColorScheme* scheme_ = nullptr;
  HudPalette chrome_{};
  HudPalette hud_{};
  bool is_light_ = false;
  bool hud_is_light_ = false;

  double cell_w_ = 8.0;
  double cell_h_ = 18.0;
  double baseline_ = 13.0;
  double glyph_y_offset_ = 0.0;
  double last_font_dpi_ = 0.0;
  int last_scale_factor_ = 1;
  int grid_cols_ = 100;
  int grid_rows_ = 30;

  std::string device_name_ = "远程设备";
  std::string host_os_;
  bool route_connected_ = false;
  std::string route_label_ = "连接中";
  double rtt_ms_ = 0.0;
  bool has_saved_creds_ = false;
  std::string saved_username_;
  std::string saved_domain_;
  std::string default_username_;

  std::vector<ShellOption> available_shells_;
  std::vector<RemoteSessionInfo> remote_sessions_;
  bool initial_sync_done_ = false;
  bool cred_dialog_open_ = false;
  bool shutting_down_ = false;
  bool hud_open_ = false;
  std::string hud_page_ = "main"; // "main" | "display" | "network" | "account" | "font-latin" | "font-cjk"
  TermNetState net_state_;
  bool net_proto_expanded_ = false;
  bool net_draft_dirty_ = false;
  std::string net_draft_mode_ = "P2P_FIRST";
  std::vector<std::string> net_draft_pool_ids_;
  std::string net_draft_err_;
  std::string net_struct_sig_;
  GtkWidget* net_rtt_val_ = nullptr;
  GtkWidget* net_rtt_sub_ = nullptr;
  GtkWidget* net_loss_val_ = nullptr;
  GtkWidget* net_loss_sub_ = nullptr;
  GtkWidget* net_rx_val_ = nullptr;
  GtkWidget* net_rx_sub_ = nullptr;
  GtkWidget* net_tx_val_ = nullptr;
  GtkWidget* net_tx_sub_ = nullptr;
  GtkWidget* net_param_val_ = nullptr;
  GtkWidget* net_param_sub_ = nullptr;
  GtkWidget* net_info_val_ = nullptr;
  GtkWidget* net_info_sub_ = nullptr;
  GtkWidget* net_reach_cnt_lbl_ = nullptr;
  struct LiveNetRouteRow {
    std::string key;
    GtkWidget* metric_lbl = nullptr;
    GtkWidget* dot_da = nullptr;
  };
  std::vector<LiveNetRouteRow> net_live_routes_;
  std::string hud_font_search_;
  bool hud_search_focused_ = false;
  bool win_maximized_ = false;
  bool close_hover_ = false;
  bool min_hover_ = false;
  bool max_hover_ = false;
  int win_ctrl_pressed_ = -1;
  bool fab_hover_ = false;
  bool fab_dragging_ = false;
  bool spacer_pressed_ = false;
  bool spacer_drag_started_ = false;
  double spacer_press_root_x_ = 0.0;
  double spacer_press_root_y_ = 0.0;
  guint32 spacer_press_time_ = 0;
  bool fab_moved_ = false;
  double fab_press_root_x_ = 0.0;
  double fab_press_root_y_ = 0.0;
  double fab_start_y_frac_ = 0.46;

  uint32_t next_local_id_ = 1;
  uint32_t next_stage_paste_req_id_ = 0;
  std::vector<std::unique_ptr<TabState>> tabs_;
  uint32_t active_local_id_ = 0;

  struct TabPillWidgets {
    uint32_t local_id = 0;
    GtkWidget* pill = nullptr;
    GtkWidget* icon = nullptr;
  };
  std::vector<TabPillWidgets> tab_widgets_;
  uint32_t editing_tab_id_ = 0;
  GtkWidget* rename_entry_ = nullptr;
  bool committing_rename_ = false;
  uint32_t last_tab_click_id_ = 0;
  guint32 last_tab_click_time_ = 0;
  double last_tab_click_root_x_ = 0.0;
  double last_tab_click_root_y_ = 0.0;
  uint32_t drag_candidate_id_ = 0;
  bool drag_active_ = false;
  bool drag_reordered_ = false;
  double drag_start_root_x_ = 0.0;
  double drag_anchor_root_x_ = 0.0;
  GtkWidget* drag_pill_ = nullptr;
  GtkWidget* drag_ev_widget_ = nullptr;
  std::vector<int> drag_widths_;

  bool canvas_focused_ = true;
  bool window_active_ = true;
  bool cursor_blink_on_ = true;
  std::shared_ptr<bool> alive_flag_ = std::make_shared<bool>(true);
  GDBusConnection* dbus_conn_ = nullptr;
  GCancellable* dbus_cancellable_ = nullptr;
  guint dbus_action_sub_id_ = 0;
  guint dbus_closed_sub_id_ = 0;
  std::map<uint32_t, uint32_t> dbus_notif_to_tab_;
  bool mouse_dragging_sel_ = false;
  bool right_button_forwarded_ = false;
  int hover_url_row_ = -1;
  int hover_url_start_col_ = 0;
  int hover_url_end_col_ = 0;
  bool url_cursor_hand_ = false;
  guint temp_banner_timer_id_ = 0;
  bool updating_scroll_adj_ = false;
  int64_t last_claim_ms_ = 0;
  int64_t last_scroll_ms_ = 0;
  double smooth_scroll_accum_ = 0.0;
  std::string preedit_text_;

  UnixSocketClient client_;
  pid_t local_bridge_pid_ = -1;
  bool backend_disconnected_ = false;
  int local_bridge_retry_attempt_ = 0;
  std::string local_bridge_sock_;
  int local_ctl_fd_ = -1;
  std::string local_ctl_sock_;
  std::thread local_ctl_thread_;
  std::atomic<bool> local_ctl_stop_{false};

  std::mutex inbox_mu_;
  std::queue<InboundMsg> inbox_;
  std::atomic<bool> drain_scheduled_{false};

  GtkWidget* window_ = nullptr;
  GtkWidget* title_bar_ = nullptr;
  GtkWidget* tabs_box_ = nullptr;
  GtkWidget* status_pill_ = nullptr;
  GtkWidget* status_dot_ = nullptr;
  GtkWidget* status_label_ = nullptr;
  GtkWidget* btn_min_ = nullptr;
  GtkWidget* btn_max_ = nullptr;
  GtkWidget* btn_close_ = nullptr;
  GtkWidget* banner_box_ = nullptr;
  GtkWidget* banner_label_ = nullptr;
  GtkWidget* banner_retry_btn_ = nullptr;
  GtkWidget* overlay_ = nullptr;
  GtkWidget* canvas_ = nullptr;
  GtkWidget* scrollbar_ = nullptr;
  GtkAdjustment* scroll_adj_ = nullptr;
  GtkWidget* fab_box_ = nullptr;
  GtkWidget* hud_card_ = nullptr;
  GtkWidget* hud_body_ = nullptr;
  bool term_tile_order_loaded_ = false;
  std::vector<std::string> term_tile_order_;
  std::vector<std::string> term_tile_start_order_;
  std::string term_tile_drag_key_;
  GtkWidget* term_tile_row_ = nullptr;
  GtkWidget* term_tile_drag_btn_ = nullptr;
  bool term_tile_reordering_ = false;
  bool term_tile_suppress_click_ = false;
  guint term_tile_hold_timer_ = 0;
  guint term_tile_suppress_timer_ = 0;
  double term_tile_down_x_root_ = 0.0;
  double term_tile_down_y_root_ = 0.0;
  double term_tile_last_x_root_ = 0.0;
  double term_tile_anchor_x_root_ = 0.0;
  int term_tile_w_ = 88;
  GtkWidget* hud_scroll_ = nullptr;
  GtkWidget* hud_search_box_ = nullptr;
  GtkWidget* hud_search_icon_ = nullptr;
  GtkWidget* hud_search_entry_ = nullptr;
  GtkWidget* hud_search_clear_btn_ = nullptr;
  GtkWidget* hud_font_list_box_ = nullptr;
  double hud_scroll_y_ = 0.0;
  std::string hud_last_built_page_;
  bool hud_scroll_pending_restore_ = false;
  GtkWidget* hud_summary_lbl_ = nullptr;
  GtkIMContext* im_ctx_ = nullptr;
  GtkCssProvider* css_provider_ = nullptr;
  bool updating_font_slider_ = false;

  guint blink_timer_id_ = 0;
  guint reconnect_timer_id_ = 0;
  guint resize_timer_id_ = 0;
  guint dpi_recheck_id_ = 0;
  gulong settings_xft_handler_id_ = 0;
  int pending_grid_cols_ = 0;
  int pending_grid_rows_ = 0;

  void resolveEffectiveTheme() {
    scheme_ = &resolveColorScheme(prefs_.colorSchemeId, prefs_.themeOverride, app_theme);
    is_light_ = scheme_->isLight;
    chrome_ = hudPaletteForTheme(is_light_);
    hud_is_light_ = (app_theme == "light");
    hud_ = hudPaletteForTheme(hud_is_light_);
  }

  std::string resolvedLatinFontName() const {
    if (!prefs_.termFontLatin.empty()) return prefs_.termFontLatin;
    return has_jetbrains_font_ ? "JetBrains Mono" : "DejaVu Sans Mono";
  }

  std::string resolvedCjkFontName() const {
    if (!prefs_.termFontCjk.empty()) return prefs_.termFontCjk;
    static const char* kPreferred[] = {
        "Noto Sans Mono CJK SC",
        "Noto Sans CJK SC",
        "WenQuanYi Micro Hei Mono",
        "WenQuanYi Micro Hei",
        "PingFang SC",
    };
    for (const char* pref : kPreferred) {
      for (const auto& f : cjk_fonts_) {
        if (f == pref) return f;
      }
    }
    return cjk_fonts_.empty() ? "Noto Sans Mono CJK SC" : cjk_fonts_.front();
  }

  std::string combinedFontFamilies() const {
    std::string out = resolvedLatinFontName();
    out += ", DejaVu Sans Mono, Ubuntu Mono, Liberation Mono, Monospace, ";
    out += resolvedCjkFontName();
    return out;
  }

  PangoFontDescription* createLatinOnlyFontDesc(bool bold = false, bool italic = false) const {
    PangoFontDescription* desc = pango_font_description_new();
    std::string fam = resolvedLatinFontName();
    fam += ", DejaVu Sans Mono, Ubuntu Mono, Liberation Mono, Monospace";
    pango_font_description_set_family(desc, fam.c_str());
    pango_font_description_set_size(desc, static_cast<int>(std::llround(prefs_.fontSizePt * PANGO_SCALE)));
    pango_font_description_set_weight(desc, bold ? PANGO_WEIGHT_BOLD : PANGO_WEIGHT_NORMAL);
    pango_font_description_set_style(desc, italic ? PANGO_STYLE_ITALIC : PANGO_STYLE_NORMAL);
    return desc;
  }

  PangoFontDescription* createFontDesc(bool bold = false, bool italic = false) const {
    PangoFontDescription* desc = pango_font_description_new();
    std::string fam = combinedFontFamilies();
    pango_font_description_set_family(desc, fam.c_str());
    pango_font_description_set_size(desc, static_cast<int>(std::llround(prefs_.fontSizePt * PANGO_SCALE)));
    pango_font_description_set_weight(desc, bold ? PANGO_WEIGHT_BOLD : PANGO_WEIGHT_NORMAL);
    pango_font_description_set_style(desc, italic ? PANGO_STYLE_ITALIC : PANGO_STYLE_NORMAL);
    return desc;
  }

  bool spawnLocalHostBridge() {
    std::string host_exe = findSiblingBinary("ldq-term-host");
    if (host_exe.empty()) return false;
    local_bridge_sock_ = "/tmp/ldq-tu-l-" + std::to_string(getpid()) + "-" + randomHex8() + ".sock";
    unlink(local_bridge_sock_.c_str());
    std::vector<std::string> args = {
        host_exe, "serve-ui",
        "--socket", local_bridge_sock_,
        "--theme", (app_theme == "light") ? "light" : "dark",
    };
    if (!focus_session_id.empty()) {
      args.push_back("--focus-session");
      args.push_back(focus_session_id);
    }
    pid_t pid = fork();
    if (pid < 0) return false;
    if (pid == 0) {
      std::vector<char*> argv;
      argv.reserve(args.size() + 1);
      for (auto& a : args) argv.push_back(const_cast<char*>(a.c_str()));
      argv.push_back(nullptr);
      execv(host_exe.c_str(), argv.data());
      _exit(127);
    }
    local_bridge_pid_ = pid;
    sock_path = local_bridge_sock_;
    return true;
  }

  void startLocalControlListener() {
    std::string path = localControlSockPath();
    if (path.size() >= sizeof(sockaddr_un::sun_path)) return;
    unlink(path.c_str());
    int fd = ::socket(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC, 0);
    if (fd < 0) return;
    sockaddr_un addr{};
    addr.sun_family = AF_UNIX;
    std::memcpy(addr.sun_path, path.data(), path.size() + 1);
    if (::bind(fd, reinterpret_cast<sockaddr*>(&addr), sizeof(addr)) != 0) {
      ::close(fd);
      return;
    }
    chmod(path.c_str(), 0600);
    if (::listen(fd, 8) != 0) {
      ::close(fd);
      unlink(path.c_str());
      return;
    }
    local_ctl_fd_ = fd;
    local_ctl_sock_ = path;
    local_ctl_stop_.store(false);
    local_ctl_thread_ = std::thread([this]() {
      while (!local_ctl_stop_.load()) {
        int cfd = ::accept(local_ctl_fd_, nullptr, nullptr);
        if (cfd < 0) {
          if (errno == EINTR) continue;
          break;
        }
        char buf[256]{};
        ssize_t n = ::read(cfd, buf, sizeof(buf) - 1);
        ::close(cfd);
        std::string sid;
        if (n > 0) {
          sid.assign(buf, static_cast<size_t>(n));
          while (!sid.empty() && (sid.back() == '\n' || sid.back() == '\r' || sid.back() == ' ')) {
            sid.pop_back();
          }
        }
        auto* pair = new std::pair<TermViewerApp*, std::string>(this, std::move(sid));
        g_idle_add(+[](gpointer data) -> gboolean {
          std::unique_ptr<std::pair<TermViewerApp*, std::string>> p(
              static_cast<std::pair<TermViewerApp*, std::string>*>(data));
          if (!p->first->shutting_down_) {
            if (p->first->window_) presentGtkWindow(p->first->window_);
            if (!p->second.empty()) p->first->focusOrAttachSession(p->second);
          }
          return G_SOURCE_REMOVE;
        }, pair);
      }
    });
  }

  void stopLocalControlListener() {
    local_ctl_stop_.store(true);
    if (local_ctl_fd_ >= 0) {
      ::shutdown(local_ctl_fd_, SHUT_RDWR);
      ::close(local_ctl_fd_);
      local_ctl_fd_ = -1;
    }
    if (local_ctl_thread_.joinable()) local_ctl_thread_.join();
    if (!local_ctl_sock_.empty()) {
      unlink(local_ctl_sock_.c_str());
      local_ctl_sock_.clear();
    }
  }

  void enqueueInbound(InboundMsg msg) {
    {
      std::lock_guard<std::mutex> lk(inbox_mu_);
      inbox_.push(std::move(msg));
    }
    bool expected = false;
    if (drain_scheduled_.compare_exchange_strong(expected, true)) {
      g_idle_add(+[](gpointer data) -> gboolean {
        static_cast<TermViewerApp*>(data)->drainInbox();
        return G_SOURCE_REMOVE;
      }, this);
    }
  }

  void drainInbox() {
    drain_scheduled_.store(false);
    std::queue<InboundMsg> local;
    {
      std::lock_guard<std::mutex> lk(inbox_mu_);
      std::swap(local, inbox_);
    }
    if (shutting_down_) return;
    while (!local.empty()) {
      InboundMsg m = std::move(local.front());
      local.pop();
      if (m.disconnected) handleBackendDisconnected(m.reason);
      else handleMessage(m.msg_type, m.payload);
    }
    bool has_more = false;
    {
      std::lock_guard<std::mutex> lk(inbox_mu_);
      has_more = !inbox_.empty();
    }
    if (has_more) {
      bool expected = false;
      if (drain_scheduled_.compare_exchange_strong(expected, true)) {
        g_idle_add(+[](gpointer data) -> gboolean {
          static_cast<TermViewerApp*>(data)->drainInbox();
          return G_SOURCE_REMOVE;
        }, this);
      }
    }
  }

  GtkWidget* makeWinCtrlButton(int kind) {
    GtkWidget* da = gtk_drawing_area_new();
    gtk_widget_set_size_request(da, 46, 36);
    gtk_widget_add_events(da, GDK_BUTTON_PRESS_MASK | GDK_BUTTON_RELEASE_MASK |
                              GDK_ENTER_NOTIFY_MASK | GDK_LEAVE_NOTIFY_MASK);
    auto* ctx = new std::pair<TermViewerApp*, int>(this, kind);
    g_object_set_data_full(G_OBJECT(da), "ldq-wc", ctx, +[](gpointer p) {
      delete static_cast<std::pair<TermViewerApp*, int>*>(p);
    });
    auto drawCb = +[](GtkWidget* w, cairo_t* cr, gpointer) -> gboolean {
      auto* p = static_cast<std::pair<TermViewerApp*, int>*>(g_object_get_data(G_OBJECT(w), "ldq-wc"));
      if (!p) return FALSE;
      auto* self = p->first;
      int kind = p->second;
      double bw = gtk_widget_get_allocated_width(w);
      double bh = gtk_widget_get_allocated_height(w);
      bool hover = (kind == 0 ? self->min_hover_ : kind == 1 ? self->max_hover_ : self->close_hover_);
      if (hover) {
        if (kind == 2) {
          cairoSetRgb(cr, 0xC42B1Cu, 0.96);
          drawTopRightRoundedRect(cr, 0, 0, bw, bh, self->win_maximized_ ? 0.0 : 10.0);
        } else {
          cairoSetRgb(cr, self->scheme_->tabHoverBg, 0.95);
          cairo_rectangle(cr, 0, 0, bw, bh);
        }
        cairo_fill(cr);
      }
      uint32_t fg = (hover && kind == 2) ? 0xFFFFFFu : self->scheme_->textMuted;
      if (hover && kind != 2) fg = self->scheme_->textPrimary;
      cairoSetRgb(cr, fg);
      cairo_set_line_width(cr, 1.15);
      double cx = std::floor(bw * 0.5) + 0.5;
      double cy = std::floor(bh * 0.5) + 0.5;
      if (kind == 0) {
        cairo_move_to(cr, cx - 5.0, cy);
        cairo_line_to(cr, cx + 5.0, cy);
        cairo_stroke(cr);
      } else if (kind == 1) {
        if (self->win_maximized_) {
          cairo_rectangle(cr, cx - 3.0, cy - 5.0, 8.0, 8.0);
          cairo_stroke(cr);
          cairoSetRgb(cr, hover ? self->scheme_->tabHoverBg : self->scheme_->stripBg);
          cairo_rectangle(cr, cx - 5.0, cy - 3.0, 8.0, 8.0);
          cairo_fill(cr);
          cairoSetRgb(cr, fg);
          cairo_rectangle(cr, cx - 5.0, cy - 3.0, 8.0, 8.0);
          cairo_stroke(cr);
        } else {
          cairo_rectangle(cr, cx - 5.0, cy - 5.0, 10.0, 10.0);
          cairo_stroke(cr);
        }
      } else {
        cairo_set_line_cap(cr, CAIRO_LINE_CAP_ROUND);
        cairo_move_to(cr, cx - 4.5, cy - 4.5); cairo_line_to(cr, cx + 4.5, cy + 4.5);
        cairo_move_to(cr, cx + 4.5, cy - 4.5); cairo_line_to(cr, cx - 4.5, cy + 4.5);
        cairo_stroke(cr);
      }
      return TRUE;
    };
    auto enterCb = +[](GtkWidget* w, GdkEventCrossing*, gpointer) -> gboolean {
      auto* p = static_cast<std::pair<TermViewerApp*, int>*>(g_object_get_data(G_OBJECT(w), "ldq-wc"));
      if (p) {
        if (p->second == 0) p->first->min_hover_ = true;
        else if (p->second == 1) p->first->max_hover_ = true;
        else p->first->close_hover_ = true;
        gtk_widget_queue_draw(w);
      }
      return FALSE;
    };
    auto leaveCb = +[](GtkWidget* w, GdkEventCrossing*, gpointer) -> gboolean {
      auto* p = static_cast<std::pair<TermViewerApp*, int>*>(g_object_get_data(G_OBJECT(w), "ldq-wc"));
      if (p) {
        if (p->second == 0) p->first->min_hover_ = false;
        else if (p->second == 1) p->first->max_hover_ = false;
        else p->first->close_hover_ = false;
        gtk_widget_queue_draw(w);
      }
      return FALSE;
    };
    auto pressCb = +[](GtkWidget* w, GdkEventButton* ev, gpointer) -> gboolean {
      if (ev->button != 1) return FALSE;
      auto* p = static_cast<std::pair<TermViewerApp*, int>*>(g_object_get_data(G_OBJECT(w), "ldq-wc"));
      if (!p) return FALSE;
      p->first->win_ctrl_pressed_ = p->second;
      return TRUE;
    };
    auto releaseCb = +[](GtkWidget* w, GdkEventButton* ev, gpointer) -> gboolean {
      if (ev->button != 1) return FALSE;
      auto* p = static_cast<std::pair<TermViewerApp*, int>*>(g_object_get_data(G_OBJECT(w), "ldq-wc"));
      if (!p) return FALSE;
      auto* self = p->first;
      int kind = p->second;
      int pressed = self->win_ctrl_pressed_;
      self->win_ctrl_pressed_ = -1;
      if (pressed != kind) return TRUE;
      double bw = gtk_widget_get_allocated_width(w);
      double bh = gtk_widget_get_allocated_height(w);
      if (ev->x < 0.0 || ev->y < 0.0 || ev->x >= bw || ev->y >= bh) return TRUE;
      if (kind == 0) gtk_window_iconify(GTK_WINDOW(self->window_));
      else if (kind == 1) {
        if (self->win_maximized_) gtk_window_unmaximize(GTK_WINDOW(self->window_));
        else gtk_window_maximize(GTK_WINDOW(self->window_));
      } else {
        gtk_widget_destroy(self->window_);
      }
      return TRUE;
    };
    g_signal_connect(da, "draw", G_CALLBACK(drawCb), nullptr);
    g_signal_connect(da, "enter-notify-event", G_CALLBACK(enterCb), nullptr);
    g_signal_connect(da, "leave-notify-event", G_CALLBACK(leaveCb), nullptr);
    g_signal_connect(da, "button-press-event", G_CALLBACK(pressCb), nullptr);
    g_signal_connect(da, "button-release-event", G_CALLBACK(releaseCb), nullptr);
    return da;
  }

  void buildUI() {
    gtk_window_set_default_icon_name("ldq-term-viewer");
    // Fallback to bundled PNG when the hicolor icon theme entry is not installed (portable mode).
    if (GtkIconTheme* theme = gtk_icon_theme_get_default();
        !theme || !gtk_icon_theme_has_icon(theme, "ldq-term-viewer")) {
      std::string dir = selfExeDir();
      if (!dir.empty()) {
        for (const char* name : {"ldq-term-viewer.png", "icon.png"}) {
          std::string icon_path = dir + "/" + name;
          if (::access(icon_path.c_str(), R_OK) == 0) {
            gtk_window_set_default_icon_from_file(icon_path.c_str(), nullptr);
            break;
          }
        }
      }
    }

    window_ = gtk_window_new(GTK_WINDOW_TOPLEVEL);
    gtk_widget_set_name(window_, "ldq-main-window");
    if (GdkScreen* scr = gdk_screen_get_default()) {
      if (GdkVisual* rgba = gdk_screen_get_rgba_visual(scr)) {
        gtk_widget_set_visual(window_, rgba);
      }
    }
    gtk_widget_set_app_paintable(window_, TRUE);
    gtk_window_set_title(GTK_WINDOW(window_), local_mode ? "LDQ 本机终端" : "LDQ 远程终端");
    gtk_window_set_default_size(GTK_WINDOW(window_), prefs_.winWidth, prefs_.winHeight);
    gtk_widget_set_size_request(window_, 520, 320);
    if (!isWaylandSession() && prefs_.hasWinPos) {
      int targetX = prefs_.winX;
      int targetY = prefs_.winY;
      clampPosToGdkMonitors(prefs_.winX, prefs_.winY, prefs_.winWidth, prefs_.winHeight, targetX, targetY);
      gtk_window_move(GTK_WINDOW(window_), targetX, targetY);
    }
    if (prefs_.winMaximized) gtk_window_maximize(GTK_WINDOW(window_));

    // Integrated single-strip CSD titlebar packed inside root (NOT passed to gtk_window_set_titlebar)
    // so GTK3's internal titlebar GtkGestureDrag can NEVER steal a tab drag on Wayland.
    // Swallow stray mouse events on title_ev; only spacer_ev initiates window move / maximize.
    GtkWidget* title_ev = gtk_event_box_new();
    gtk_widget_set_name(title_ev, "ldq-title-strip");
    gtk_widget_set_vexpand(title_ev, FALSE);
    gtk_widget_set_hexpand(title_ev, TRUE);
    gtk_widget_add_events(title_ev, GDK_BUTTON_PRESS_MASK | GDK_BUTTON_RELEASE_MASK |
                                    GDK_POINTER_MOTION_MASK | GDK_BUTTON1_MOTION_MASK);
    g_signal_connect(title_ev, "button-press-event", G_CALLBACK(+[](GtkWidget*, GdkEventButton* ev, gpointer) -> gboolean {
      return (ev->button == 1 || ev->button == 2) ? TRUE : FALSE;
    }), nullptr);
    g_signal_connect(title_ev, "button-release-event", G_CALLBACK(+[](GtkWidget*, GdkEventButton* ev, gpointer) -> gboolean {
      return (ev->button == 1 || ev->button == 2) ? TRUE : FALSE;
    }), nullptr);
    g_signal_connect(title_ev, "motion-notify-event", G_CALLBACK(+[](GtkWidget*, GdkEventMotion* ev, gpointer) -> gboolean {
      return (ev->state & (GDK_BUTTON1_MASK | GDK_BUTTON2_MASK)) ? TRUE : FALSE;
    }), nullptr);

    title_bar_ = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 0);
    gtk_widget_set_size_request(title_bar_, -1, 36);
    gtk_container_add(GTK_CONTAINER(title_ev), title_bar_);

    // Left: tabs + Windows-Terminal-style split "+ | v" vector button
    tabs_box_ = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 2);
    gtk_widget_set_margin_start(tabs_box_, 8);
    gtk_widget_set_hexpand(tabs_box_, FALSE);
    gtk_widget_set_halign(tabs_box_, GTK_ALIGN_START);
    gtk_widget_set_valign(tabs_box_, GTK_ALIGN_FILL);
    gtk_box_pack_start(GTK_BOX(title_bar_), tabs_box_, FALSE, FALSE, 0);

    GtkWidget* split_box = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 0);
    gtk_widget_set_name(split_box, "ldq-newtab-split");
    gtk_widget_set_margin_start(split_box, 6);
    gtk_widget_set_margin_top(split_box, 4);
    gtk_widget_set_valign(split_box, GTK_ALIGN_CENTER);

    GtkWidget* add_btn = gtk_button_new();
    gtk_widget_set_name(add_btn, "ldq-split-plus");
    gtk_widget_set_size_request(add_btn, 28, 24);
    gtk_widget_set_valign(add_btn, GTK_ALIGN_CENTER);
    gtk_widget_set_tooltip_text(add_btn, "新建终端 (Ctrl+Shift+T)");
    GtkWidget* add_ico = gtk_drawing_area_new();
    gtk_widget_set_size_request(add_ico, 14, 14);
    gtk_widget_set_halign(add_ico, GTK_ALIGN_CENTER);
    gtk_widget_set_valign(add_ico, GTK_ALIGN_CENTER);
    g_signal_connect(add_ico, "draw", G_CALLBACK(+[](GtkWidget* w, cairo_t* cr, gpointer data) -> gboolean {
      auto* self = static_cast<TermViewerApp*>(data);
      GtkWidget* parent = gtk_widget_get_parent(w);
      bool hovered = parent && ((gtk_widget_get_state_flags(parent) & GTK_STATE_FLAG_PRELIGHT) != 0);
      uint32_t fg = hovered ? self->scheme_->textPrimary : self->scheme_->textMuted;
      drawIconTitlePlus(cr, gtk_widget_get_allocated_width(w), gtk_widget_get_allocated_height(w), fg);
      return FALSE;
    }), this);
    gtk_container_add(GTK_CONTAINER(add_btn), add_ico);
    g_signal_connect(add_btn, "clicked", G_CALLBACK(+[](GtkWidget*, gpointer data) {
      static_cast<TermViewerApp*>(data)->openNewTab("");
    }), this);

    GtkWidget* sep = gtk_separator_new(GTK_ORIENTATION_VERTICAL);
    gtk_widget_set_name(sep, "ldq-split-sep");
    gtk_widget_set_valign(sep, GTK_ALIGN_CENTER);

    GtkWidget* shell_btn = gtk_button_new();
    gtk_widget_set_name(shell_btn, "ldq-split-drop");
    gtk_widget_set_size_request(shell_btn, 24, 24);
    gtk_widget_set_valign(shell_btn, GTK_ALIGN_CENTER);
    gtk_widget_set_tooltip_text(shell_btn, "选择 Shell 新建");
    GtkWidget* drop_ico = gtk_drawing_area_new();
    gtk_widget_set_size_request(drop_ico, 12, 14);
    gtk_widget_set_halign(drop_ico, GTK_ALIGN_CENTER);
    gtk_widget_set_valign(drop_ico, GTK_ALIGN_CENTER);
    g_signal_connect(drop_ico, "draw", G_CALLBACK(+[](GtkWidget* w, cairo_t* cr, gpointer data) -> gboolean {
      auto* self = static_cast<TermViewerApp*>(data);
      GtkWidget* parent = gtk_widget_get_parent(w);
      bool hovered = parent && ((gtk_widget_get_state_flags(parent) & GTK_STATE_FLAG_PRELIGHT) != 0);
      uint32_t fg = hovered ? self->scheme_->textPrimary : self->scheme_->textMuted;
      drawIconChevronDown(cr, gtk_widget_get_allocated_width(w), gtk_widget_get_allocated_height(w), fg);
      return FALSE;
    }), this);
    gtk_container_add(GTK_CONTAINER(shell_btn), drop_ico);
    g_signal_connect(shell_btn, "clicked", G_CALLBACK(&TermViewerApp::onShellMenuClicked), this);

    gtk_box_pack_start(GTK_BOX(split_box), add_btn, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(split_box), sep, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(split_box), shell_btn, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(title_bar_), split_box, FALSE, FALSE, 0);

    // Center draggable spacer (only empty titlebar area moves or maximizes the window).
    // Defer gtk_window_begin_move_drag() until pointer drags >= 4px so a double-click never
    // enters an active Wayland xdg_toplevel.move grab right before gtk_window_maximize().
    GtkWidget* spacer_ev = gtk_event_box_new();
    gtk_style_context_add_class(gtk_widget_get_style_context(spacer_ev), "ldq-tab-ev");
    gtk_event_box_set_visible_window(GTK_EVENT_BOX(spacer_ev), TRUE);
    gtk_event_box_set_above_child(GTK_EVENT_BOX(spacer_ev), TRUE);
    gtk_widget_set_hexpand(spacer_ev, TRUE);
    gtk_widget_set_vexpand(spacer_ev, FALSE);
    gtk_widget_add_events(spacer_ev, GDK_BUTTON_PRESS_MASK | GDK_BUTTON_RELEASE_MASK |
                                     GDK_POINTER_MOTION_MASK | GDK_BUTTON1_MOTION_MASK);
    auto spacerPressCb = +[](GtkWidget*, GdkEventButton* ev, gpointer data) -> gboolean {
      auto* self = static_cast<TermViewerApp*>(data);
      if (ev->button != 1) return FALSE;
      if (ev->type == GDK_2BUTTON_PRESS) {
        self->spacer_pressed_ = false;
        self->spacer_drag_started_ = false;
        GdkWindow* gw = self->window_ ? gtk_widget_get_window(self->window_) : nullptr;
        bool is_max = gw ? ((gdk_window_get_state(gw) & GDK_WINDOW_STATE_MAXIMIZED) != 0) : self->win_maximized_;
        if (is_max) gtk_window_unmaximize(GTK_WINDOW(self->window_));
        else gtk_window_maximize(GTK_WINDOW(self->window_));
        return TRUE;
      }
      if (ev->type == GDK_BUTTON_PRESS) {
        self->spacer_pressed_ = true;
        self->spacer_drag_started_ = false;
        self->spacer_press_root_x_ = ev->x_root;
        self->spacer_press_root_y_ = ev->y_root;
        self->spacer_press_time_ = ev->time;
        return TRUE;
      }
      return FALSE;
    };
    auto spacerMotionCb = +[](GtkWidget*, GdkEventMotion* ev, gpointer data) -> gboolean {
      auto* self = static_cast<TermViewerApp*>(data);
      if (!self->spacer_pressed_ || self->spacer_drag_started_) return FALSE;
      if ((ev->state & GDK_BUTTON1_MASK) == 0) {
        self->spacer_pressed_ = false;
        return FALSE;
      }
      if (std::hypot(ev->x_root - self->spacer_press_root_x_,
                     ev->y_root - self->spacer_press_root_y_) >= 4.0) {
        self->spacer_drag_started_ = true;
        self->spacer_pressed_ = false;
        gtk_window_begin_move_drag(
            GTK_WINDOW(self->window_), 1,
            static_cast<gint>(self->spacer_press_root_x_),
            static_cast<gint>(self->spacer_press_root_y_),
            self->spacer_press_time_ ? self->spacer_press_time_ : ev->time);
      }
      return TRUE;
    };
    auto spacerReleaseCb = +[](GtkWidget*, GdkEventButton* ev, gpointer data) -> gboolean {
      auto* self = static_cast<TermViewerApp*>(data);
      if (ev->button == 1) {
        self->spacer_pressed_ = false;
        self->spacer_drag_started_ = false;
        return TRUE;
      }
      return FALSE;
    };
    g_signal_connect(spacer_ev, "button-press-event", G_CALLBACK(spacerPressCb), this);
    g_signal_connect(spacer_ev, "motion-notify-event", G_CALLBACK(spacerMotionCb), this);
    g_signal_connect(spacer_ev, "button-release-event", G_CALLBACK(spacerReleaseCb), this);
    GtkWidget* spacer = gtk_label_new("");
    gtk_widget_set_hexpand(spacer, TRUE);
    gtk_container_add(GTK_CONTAINER(spacer_ev), spacer);
    gtk_box_pack_start(GTK_BOX(title_bar_), spacer_ev, TRUE, TRUE, 0);

    // Right: status pill + window controls (- □ ×)
    status_pill_ = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 5);
    gtk_widget_set_name(status_pill_, "ldq-status-pill");
    gtk_widget_set_valign(status_pill_, GTK_ALIGN_CENTER);
    gtk_widget_set_margin_end(status_pill_, 8);
    status_dot_ = gtk_label_new("●");
    gtk_widget_set_name(status_dot_, "ldq-status-dot");
    status_label_ = gtk_label_new("连接中");
    gtk_widget_set_name(status_label_, "ldq-status-label");
    gtk_box_pack_start(GTK_BOX(status_pill_), status_dot_, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(status_pill_), status_label_, FALSE, FALSE, 0);

    GtkWidget* pill_ev = gtk_event_box_new();
    gtk_container_add(GTK_CONTAINER(pill_ev), status_pill_);
    gtk_widget_add_events(pill_ev, GDK_BUTTON_PRESS_MASK);
    auto pillClick = +[](GtkWidget*, GdkEventButton* ev, gpointer data) -> gboolean {
      if (ev->button == 1) {
        auto* self = static_cast<TermViewerApp*>(data);
        self->setHudOpen(!self->hud_open_, "account");
        return TRUE;
      }
      return FALSE;
    };
    g_signal_connect(pill_ev, "button-press-event", G_CALLBACK(pillClick), this);
    gtk_box_pack_start(GTK_BOX(title_bar_), pill_ev, FALSE, FALSE, 0);

    btn_min_ = makeWinCtrlButton(0);
    btn_max_ = makeWinCtrlButton(1);
    btn_close_ = makeWinCtrlButton(2);
    gtk_box_pack_start(GTK_BOX(title_bar_), btn_min_, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(title_bar_), btn_max_, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(title_bar_), btn_close_, FALSE, FALSE, 0);

    // Hidden zero-height titlebar keeps GTK3 CSD decoration (rounded corners, shadow, resize borders)
    // while preventing GTK's built-in titlebar drag gesture from intercepting tab bar drags.
    GtkWidget* empty_tb = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 0);
    gtk_widget_set_size_request(empty_tb, -1, 0);
    gtk_widget_set_no_show_all(empty_tb, TRUE);
    gtk_widget_hide(empty_tb);
    gtk_window_set_titlebar(GTK_WINDOW(window_), empty_tb);

    // Body: titlebar strip + optional reconnect banner + overlay(canvas + scrollbar + floating HUD button + HUD card)
    GtkWidget* root = gtk_box_new(GTK_ORIENTATION_VERTICAL, 0);
    gtk_container_add(GTK_CONTAINER(window_), root);
    gtk_box_pack_start(GTK_BOX(root), title_ev, FALSE, FALSE, 0);

    banner_box_ = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
    gtk_widget_set_name(banner_box_, "ldq-banner");
    gtk_widget_set_no_show_all(banner_box_, TRUE);
    banner_label_ = gtk_label_new("");
    gtk_label_set_xalign(GTK_LABEL(banner_label_), 0.0f);
    gtk_label_set_ellipsize(GTK_LABEL(banner_label_), PANGO_ELLIPSIZE_END);
    banner_retry_btn_ = gtk_button_new_with_label("重试");
    gtk_widget_set_name(banner_retry_btn_, "ldq-banner-btn");
    g_signal_connect(banner_retry_btn_, "clicked", G_CALLBACK(+[](GtkWidget*, gpointer data) {
      static_cast<TermViewerApp*>(data)->retryActiveTab();
    }), this);
    gtk_box_pack_start(GTK_BOX(banner_box_), banner_label_, TRUE, TRUE, 0);
    gtk_box_pack_start(GTK_BOX(banner_box_), banner_retry_btn_, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(root), banner_box_, FALSE, FALSE, 0);

    overlay_ = gtk_overlay_new();
    gtk_box_pack_start(GTK_BOX(root), overlay_, TRUE, TRUE, 0);

    GtkWidget* term_row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 0);
    gtk_container_add(GTK_CONTAINER(overlay_), term_row);

    canvas_ = gtk_drawing_area_new();
    gtk_widget_set_name(canvas_, "ldq-canvas");
    gtk_widget_set_can_focus(canvas_, TRUE);
    gtk_widget_set_hexpand(canvas_, TRUE);
    gtk_widget_set_vexpand(canvas_, TRUE);
    gtk_widget_add_events(canvas_,
                          GDK_KEY_PRESS_MASK | GDK_KEY_RELEASE_MASK |
                          GDK_BUTTON_PRESS_MASK | GDK_BUTTON_RELEASE_MASK |
                          GDK_POINTER_MOTION_MASK | GDK_LEAVE_NOTIFY_MASK |
                          GDK_SCROLL_MASK | GDK_SMOOTH_SCROLL_MASK | GDK_FOCUS_CHANGE_MASK);
    gtk_box_pack_start(GTK_BOX(term_row), canvas_, TRUE, TRUE, 0);

    scroll_adj_ = gtk_adjustment_new(0, 0, 24, 1, 10, 24);
    scrollbar_ = gtk_scrollbar_new(GTK_ORIENTATION_VERTICAL, scroll_adj_);
    gtk_widget_set_name(scrollbar_, "ldq-scrollbar");
    gtk_widget_set_no_show_all(scrollbar_, TRUE);
    gtk_overlay_add_overlay(GTK_OVERLAY(overlay_), scrollbar_);

    // Floating circular HUD button (draggable vertically and left/right edge!)
    // Drawn directly with Cairo to match Windows/macOS/Linux remote viewer orb identically in all themes.
    fab_box_ = gtk_event_box_new();
    gtk_widget_set_name(fab_box_, "ldq-fab");
    gtk_widget_set_size_request(fab_box_, kFabSize, kFabSize);
    gtk_widget_add_events(fab_box_, GDK_BUTTON_PRESS_MASK | GDK_BUTTON_RELEASE_MASK |
                                    GDK_POINTER_MOTION_MASK | GDK_ENTER_NOTIFY_MASK | GDK_LEAVE_NOTIFY_MASK);
    GtkWidget* fab_icon = gtk_drawing_area_new();
    gtk_widget_set_size_request(fab_icon, kFabSize, kFabSize);
    g_signal_connect(fab_icon, "draw", G_CALLBACK(+[](GtkWidget* w, cairo_t* cr, gpointer data) -> gboolean {
      auto* self = static_cast<TermViewerApp*>(data);
      const double aw = gtk_widget_get_allocated_width(w);
      const double ah = gtk_widget_get_allocated_height(w);
      const double cx = aw * 0.5;
      const double cy = ah * 0.5;
      const double rad = std::min(aw, ah) * 0.5;
      const bool hovered = self->fab_hover_ || self->hud_open_;

      cairo_new_path(cr);
      cairo_arc(cr, cx, cy, rad, 0.0, M_PI * 2.0);
      cairoSetRgb(cr, hovered ? 0x4C4C56u : 0x3A3A42u, hovered ? 0.86 : 0.62);
      cairo_fill(cr);

      cairo_new_path(cr);
      cairo_arc(cr, cx, cy, rad - 0.5, 0.0, M_PI * 2.0);
      cairoSetRgb(cr, self->route_connected_ ? 0xFFFFFFu : 0xF59E0Bu,
                  self->route_connected_ ? (hovered ? 0.45 : 0.28) : 0.72);
      cairo_set_line_width(cr, 1.0);
      cairo_stroke(cr);

      drawIconHudSlidersMonitor(cr, aw, ah, self->route_connected_ ? 0xF4F4F5u : 0xF59E0Bu);
      return TRUE;
    }), this);
    gtk_container_add(GTK_CONTAINER(fab_box_), fab_icon);
    gtk_overlay_add_overlay(GTK_OVERLAY(overlay_), fab_box_);

    g_signal_connect(fab_box_, "enter-notify-event", G_CALLBACK(+[](GtkWidget* w, GdkEventCrossing*, gpointer data) -> gboolean {
      static_cast<TermViewerApp*>(data)->fab_hover_ = true;
      gtk_widget_queue_draw(w);
      return FALSE;
    }), this);
    g_signal_connect(fab_box_, "leave-notify-event", G_CALLBACK(+[](GtkWidget* w, GdkEventCrossing*, gpointer data) -> gboolean {
      static_cast<TermViewerApp*>(data)->fab_hover_ = false;
      gtk_widget_queue_draw(w);
      return FALSE;
    }), this);
    g_signal_connect(fab_box_, "button-press-event", G_CALLBACK(&TermViewerApp::onFabPress), this);
    g_signal_connect(fab_box_, "motion-notify-event", G_CALLBACK(&TermViewerApp::onFabMotion), this);
    g_signal_connect(fab_box_, "button-release-event", G_CALLBACK(&TermViewerApp::onFabRelease), this);

    // Floating HUD card
    hud_card_ = gtk_box_new(GTK_ORIENTATION_VERTICAL, 0);
    gtk_widget_set_name(hud_card_, "ldq-hud-card");
    gtk_widget_set_size_request(hud_card_, kHudWidth, -1);
    gtk_widget_set_no_show_all(hud_card_, TRUE);
    hud_body_ = gtk_box_new(GTK_ORIENTATION_VERTICAL, 0);
    gtk_container_add(GTK_CONTAINER(hud_card_), hud_body_);
    gtk_overlay_add_overlay(GTK_OVERLAY(overlay_), hud_card_);

    g_signal_connect(overlay_, "get-child-position", G_CALLBACK(&TermViewerApp::onOverlayPosition), this);

    g_signal_connect(scroll_adj_, "value-changed", G_CALLBACK(&TermViewerApp::onScrollChanged), this);
    g_signal_connect(canvas_, "draw", G_CALLBACK(&TermViewerApp::onCanvasDraw), this);
    g_signal_connect(canvas_, "configure-event", G_CALLBACK(&TermViewerApp::onCanvasConfigure), this);
    g_signal_connect(canvas_, "realize", G_CALLBACK(&TermViewerApp::onCanvasRealize), this);
    g_signal_connect(canvas_, "style-updated", G_CALLBACK(+[](GtkWidget*, gpointer data) {
      static_cast<TermViewerApp*>(data)->checkFontDpiChanged();
    }), this);
    g_signal_connect(canvas_, "notify::scale-factor", G_CALLBACK(+[](GObject*, GParamSpec*, gpointer data) {
      static_cast<TermViewerApp*>(data)->checkFontDpiChanged();
    }), this);
    if (GtkSettings* st = gtk_settings_get_default()) {
      settings_xft_handler_id_ = g_signal_connect(st, "notify::gtk-xft-dpi", G_CALLBACK(+[](GObject*, GParamSpec*, gpointer data) {
        static_cast<TermViewerApp*>(data)->checkFontDpiChanged();
      }), this);
    }
    g_signal_connect(canvas_, "key-press-event", G_CALLBACK(&TermViewerApp::onKeyPress), this);
    g_signal_connect(canvas_, "key-release-event", G_CALLBACK(&TermViewerApp::onKeyRelease), this);
    g_signal_connect(canvas_, "button-press-event", G_CALLBACK(&TermViewerApp::onButtonPress), this);
    g_signal_connect(canvas_, "button-release-event", G_CALLBACK(&TermViewerApp::onButtonRelease), this);
    g_signal_connect(canvas_, "motion-notify-event", G_CALLBACK(&TermViewerApp::onMotionNotify), this);
    g_signal_connect(canvas_, "leave-notify-event", G_CALLBACK(+[](GtkWidget*, GdkEventCrossing*, gpointer data) -> gboolean {
      static_cast<TermViewerApp*>(data)->updateHoverUrl(-1, 0, 0);
      return FALSE;
    }), this);
    {
      static GtkTargetEntry kDropTargets[] = {
          {const_cast<gchar*>("text/uri-list"), 0, 1},
      };
      gtk_drag_dest_set(canvas_, GTK_DEST_DEFAULT_ALL, kDropTargets, 1, GDK_ACTION_COPY);
      g_signal_connect(canvas_, "drag-data-received",
                       G_CALLBACK(+[](GtkWidget*, GdkDragContext* ctx, gint, gint,
                                      GtkSelectionData* sel_data, guint, guint time, gpointer data) {
                         auto* self = static_cast<TermViewerApp*>(data);
                         bool ok = false;
                         if (sel_data) {
                           gchar** uris = gtk_selection_data_get_uris(sel_data);
                           if (uris) {
                             auto paths = self->collectLocalPathsFromUris(uris);
                             g_strfreev(uris);
                             if (!paths.empty()) {
                               if (auto* t = self->activeTab(); t && t->status == TabStatus::Connected) {
                                 self->triggerStagePasteFiles(t, paths, isAllImagePathsLinux(paths) ? "image" : "file", false);
                                 ok = true;
                               } else {
                                 self->showTempBanner("当前终端尚未连接");
                               }
                             }
                           }
                         }
                         gtk_drag_finish(ctx, ok ? TRUE : FALSE, FALSE, time);
                       }),
                       this);
    }
    g_signal_connect(canvas_, "scroll-event", G_CALLBACK(&TermViewerApp::onScrollEvent), this);
    g_signal_connect(canvas_, "focus-in-event", G_CALLBACK(&TermViewerApp::onFocusIn), this);
    g_signal_connect(canvas_, "focus-out-event", G_CALLBACK(&TermViewerApp::onFocusOut), this);
    g_signal_connect(window_, "window-state-event", G_CALLBACK(+[](GtkWidget*, GdkEventWindowState* ev, gpointer data) -> gboolean {
      auto* self = static_cast<TermViewerApp*>(data);
      bool next_max = (ev->new_window_state & GDK_WINDOW_STATE_MAXIMIZED) != 0;
      if (next_max != self->win_maximized_) {
        self->win_maximized_ = next_max;
        self->prefs_.winMaximized = self->win_maximized_;
        if (self->btn_max_) gtk_widget_queue_draw(self->btn_max_);
        if (self->btn_close_) gtk_widget_queue_draw(self->btn_close_);
        if (self->canvas_) gtk_widget_queue_draw(self->canvas_);
      }
      return FALSE;
    }), this);
    auto winCfgCb = +[](GtkWidget* w, GdkEventConfigure*, gpointer data) -> gboolean {
      auto* self = static_cast<TermViewerApp*>(data);
      GdkWindow* gw = gtk_widget_get_window(w);
      GdkWindowState st = gw ? gdk_window_get_state(gw) : static_cast<GdkWindowState>(0);
      const GdkWindowState nonNormal = static_cast<GdkWindowState>(
          GDK_WINDOW_STATE_MAXIMIZED |
          GDK_WINDOW_STATE_FULLSCREEN |
          GDK_WINDOW_STATE_TILED |
          GDK_WINDOW_STATE_TOP_TILED |
          GDK_WINDOW_STATE_BOTTOM_TILED |
          GDK_WINDOW_STATE_LEFT_TILED |
          GDK_WINDOW_STATE_RIGHT_TILED);
      if (!self->win_maximized_ && (st & nonNormal) == 0) {
        int ww = 0, wh = 0;
        gtk_window_get_size(GTK_WINDOW(w), &ww, &wh);
        if (ww >= 520 && wh >= 320) {
          self->prefs_.winWidth = ww;
          self->prefs_.winHeight = wh;
        }
        if (!isWaylandSession() && gtk_widget_get_mapped(w)) {
          int wx = 0, wy = 0;
          gtk_window_get_position(GTK_WINDOW(w), &wx, &wy);
          self->prefs_.winX = wx;
          self->prefs_.winY = wy;
          self->prefs_.hasWinPos = true;
        }
      }
      return FALSE;
    };
    g_signal_connect(window_, "notify::is-active", G_CALLBACK(+[](GObject* obj, GParamSpec*, gpointer data) {
      auto* self = static_cast<TermViewerApp*>(data);
      bool active = gtk_window_is_active(GTK_WINDOW(obj)) != FALSE;
      self->window_active_ = active;
      if (active) {
        self->clearWindowUrgency();
        if (auto* t = self->activeTab()) {
          bool had = t->has_notification;
          t->has_notification = false;
          self->closeDbusNotificationForTab(t);
          if (had && self->editing_tab_id_ == 0 && !self->drag_active_) {
            self->rebuildTabBar();
          }
        }
      }
    }), this);
    g_signal_connect(window_, "configure-event", G_CALLBACK(winCfgCb), this);
    g_signal_connect(window_, "delete-event", G_CALLBACK(+[](GtkWidget*, GdkEvent*, gpointer data) -> gboolean {
      auto* self = static_cast<TermViewerApp*>(data);
      if (self) {
        self->captureWindowPosBeforeClose();
        saveTermPrefs(self->prefs_);
      }
      return FALSE;
    }), this);
    g_signal_connect(window_, "destroy", G_CALLBACK(+[](GtkWidget*, gpointer data) {
      static_cast<TermViewerApp*>(data)->shutdown();
      gtk_main_quit();
    }), this);

    im_ctx_ = gtk_im_multicontext_new();
    g_signal_connect(im_ctx_, "commit", G_CALLBACK(&TermViewerApp::onImCommit), this);
    g_signal_connect(im_ctx_, "preedit-changed", G_CALLBACK(&TermViewerApp::onImPreeditChanged), this);

    css_provider_ = gtk_css_provider_new();
    gtk_style_context_add_provider_for_screen(
        gdk_screen_get_default(),
        GTK_STYLE_PROVIDER(css_provider_),
        GTK_STYLE_PROVIDER_PRIORITY_APPLICATION);

    gtk_widget_show_all(window_);
    gtk_widget_hide(hud_card_);
    gtk_widget_grab_focus(canvas_);
  }

  static gboolean onOverlayPosition(GtkOverlay* ov, GtkWidget* widget, GdkRectangle* alloc, gpointer data) {
    auto* self = static_cast<TermViewerApp*>(data);
    int ow = gtk_widget_get_allocated_width(GTK_WIDGET(ov));
    int oh = gtk_widget_get_allocated_height(GTK_WIDGET(ov));
    if (ow <= 10 || oh <= 10) return FALSE;

    if (widget == self->scrollbar_) {
      alloc->x = std::max(0, ow - 8);
      alloc->y = 0;
      alloc->width = 8;
      alloc->height = oh;
      return TRUE;
    }
    if (widget == self->fab_box_) {
      int x = self->prefs_.floatOnLeft ? 10 : std::max(10, ow - kFabSize - 10);
      int y = std::clamp(static_cast<int>(std::llround(oh * self->prefs_.floatYFraction)) - kFabSize / 2,
                         10, std::max(10, oh - kFabSize - 10));
      alloc->x = x; alloc->y = y; alloc->width = kFabSize; alloc->height = kFabSize;
      return TRUE;
    }
    if (widget == self->hud_card_) {
      int nat_h = 260;
      gtk_widget_get_preferred_height_for_width(widget, kHudWidth, nullptr, &nat_h);
      int max_h = std::max(220, oh - 20);
      int h = std::min(nat_h, max_h);
      int fab_y = std::clamp(static_cast<int>(std::llround(oh * self->prefs_.floatYFraction)), 28, std::max(28, oh - 28));
      int x = self->prefs_.floatOnLeft ? (kFabSize + 20) : std::max(8, ow - kFabSize - kHudWidth - 20);
      int y = std::clamp(fab_y - h / 2, 10, std::max(10, oh - h - 10));
      alloc->x = x; alloc->y = y; alloc->width = kHudWidth; alloc->height = h;
      return TRUE;
    }
    return FALSE;
  }

  static gboolean onFabPress(GtkWidget*, GdkEventButton* ev, gpointer data) {
    if (ev->button != 1) return FALSE;
    auto* self = static_cast<TermViewerApp*>(data);
    self->fab_dragging_ = true;
    self->fab_moved_ = false;
    self->fab_press_root_x_ = ev->x_root;
    self->fab_press_root_y_ = ev->y_root;
    self->fab_start_y_frac_ = self->prefs_.floatYFraction;
    return TRUE;
  }

  static gboolean onFabMotion(GtkWidget*, GdkEventMotion* ev, gpointer data) {
    auto* self = static_cast<TermViewerApp*>(data);
    if (!self->fab_dragging_) return FALSE;
    double dy = ev->y_root - self->fab_press_root_y_;
    double dx = ev->x_root - self->fab_press_root_x_;
    if (std::hypot(dx, dy) > 4.0) self->fab_moved_ = true;
    if (self->fab_moved_ && self->overlay_) {
      int oh = std::max(100, gtk_widget_get_allocated_height(self->overlay_));
      int ow = std::max(100, gtk_widget_get_allocated_width(self->overlay_));
      self->prefs_.floatYFraction = std::clamp(self->fab_start_y_frac_ + dy / oh, 0.08, 0.90);
      int ox = 0, oy = 0;
      gdk_window_get_origin(gtk_widget_get_window(self->overlay_), &ox, &oy);
      self->prefs_.floatOnLeft = (ev->x_root - ox) < (ow * 0.5);
      gtk_widget_queue_resize(self->overlay_);
    }
    return TRUE;
  }

  static gboolean onFabRelease(GtkWidget*, GdkEventButton* ev, gpointer data) {
    if (ev->button != 1) return FALSE;
    auto* self = static_cast<TermViewerApp*>(data);
    bool was_moved = self->fab_moved_;
    self->fab_dragging_ = false;
    self->fab_moved_ = false;
    if (was_moved) {
      saveTermPrefs(self->prefs_);
    } else {
      self->setHudOpen(!self->hud_open_, "main");
    }
    return TRUE;
  }

  void ensureTermTileOrderLoaded() {
    if (term_tile_order_loaded_) return;
    term_tile_order_loaded_ = true;
    const std::string prefsPath = prefsFilePath();
    if (!prefsPath.empty()) {
      term_tile_order_ = mergeTermTileOrder(parseTermTileOrder(loadTermTileOrderRaw(termTileOrderPathFromPrefsPath(prefsPath))));
    } else {
      term_tile_order_ = defaultTermTileOrder();
    }
  }

  void beginTermTileReorder() {
    term_tile_hold_timer_ = 0;
    if (!term_tile_drag_btn_ || !term_tile_row_ || term_tile_drag_key_.empty() ||
        term_tile_order_.size() <= 1 || term_tile_reordering_) return;
    term_tile_reordering_ = true;
    term_tile_suppress_click_ = true;
    term_tile_anchor_x_root_ = term_tile_last_x_root_;
    const int allocW = gtk_widget_get_allocated_width(term_tile_drag_btn_);
    if (allocW > 10) term_tile_w_ = allocW;
    gtk_style_context_add_class(gtk_widget_get_style_context(term_tile_drag_btn_), "hud-tile-dragging");
  }

  void updateTermTileReorder(double xRoot) {
    if (!term_tile_reordering_ || !term_tile_row_ || !term_tile_drag_btn_ || term_tile_drag_key_.empty()) return;
    term_tile_last_x_root_ = xRoot;
    auto it = std::find(term_tile_order_.begin(), term_tile_order_.end(), term_tile_drag_key_);
    if (it == term_tile_order_.end()) return;
    const int curIdx = static_cast<int>(std::distance(term_tile_order_.begin(), it));
    const float dx = static_cast<float>(xRoot - term_tile_anchor_x_root_);
    const int targetIdx = computeTermTileSwapTargetIndex(
        curIdx, static_cast<float>(term_tile_w_), 8.0f, dx, static_cast<int>(term_tile_order_.size()));
    if (targetIdx != curIdx && targetIdx >= 0 && static_cast<size_t>(targetIdx) < term_tile_order_.size()) {
      const std::string targetKey = term_tile_order_[static_cast<size_t>(targetIdx)];
      term_tile_order_ = reorderTermTileOrder(term_tile_order_, term_tile_drag_key_, targetKey);
      gtk_box_reorder_child(GTK_BOX(term_tile_row_), term_tile_drag_btn_, targetIdx);
      term_tile_anchor_x_root_ += static_cast<double>((targetIdx - curIdx) * (term_tile_w_ + 8));
    }
  }

  void finishTermTileReorder() {
    if (term_tile_hold_timer_ != 0) {
      g_source_remove(term_tile_hold_timer_);
      term_tile_hold_timer_ = 0;
    }
    if (term_tile_drag_btn_) {
      gtk_style_context_remove_class(gtk_widget_get_style_context(term_tile_drag_btn_), "hud-tile-dragging");
    }
    const bool wasReordering = term_tile_reordering_;
    const bool changed = wasReordering && (term_tile_order_ != term_tile_start_order_);
    term_tile_reordering_ = false;
    term_tile_drag_btn_ = nullptr;
    term_tile_drag_key_.clear();
    term_tile_start_order_.clear();
    if (changed) {
      const std::string prefsPath = prefsFilePath();
      if (!prefsPath.empty()) {
        saveTermTileOrderRaw(termTileOrderPathFromPrefsPath(prefsPath), formatTermTileOrder(term_tile_order_));
      }
    }
    if (wasReordering) {
      if (term_tile_suppress_timer_ != 0) g_source_remove(term_tile_suppress_timer_);
      term_tile_suppress_timer_ = g_timeout_add(220, +[](gpointer d) -> gboolean {
        auto* s = static_cast<TermViewerApp*>(d);
        if (s) {
          s->term_tile_suppress_click_ = false;
          s->term_tile_suppress_timer_ = 0;
        }
        return G_SOURCE_REMOVE;
      }, this);
    }
  }

  void cancelTermTileReorder(bool restoreOrder) {
    if (term_tile_hold_timer_ != 0) {
      g_source_remove(term_tile_hold_timer_);
      term_tile_hold_timer_ = 0;
    }
    if (term_tile_drag_btn_) {
      gtk_style_context_remove_class(gtk_widget_get_style_context(term_tile_drag_btn_), "hud-tile-dragging");
    }
    if (term_tile_reordering_ && restoreOrder && !term_tile_start_order_.empty()) {
      term_tile_order_ = term_tile_start_order_;
    }
    term_tile_reordering_ = false;
    term_tile_suppress_click_ = false;
    term_tile_drag_btn_ = nullptr;
    term_tile_row_ = nullptr;
    term_tile_drag_key_.clear();
    term_tile_start_order_.clear();
  }

  void setHudOpen(bool open, const std::string& page = "") {
    if (!open) cancelTermTileReorder(true);
    if (!page.empty()) {
      if (page != "font-latin" && page != "font-cjk") hud_font_search_.clear();
      hud_page_ = page;
    }
    hud_open_ = open;
    if (!hud_card_) return;
    if (hud_open_) {
      rebuildHudPanel();
      gtk_widget_show(hud_card_);
      gtk_widget_queue_resize(overlay_);
    } else {
      hud_scroll_y_ = 0.0;
      hud_scroll_pending_restore_ = false;
      hud_last_built_page_.clear();
      hud_font_search_.clear();
      hud_search_focused_ = false;
      gtk_widget_hide(hud_card_);
      if (canvas_) gtk_widget_grab_focus(canvas_);
    }
    if (fab_box_) gtk_widget_queue_draw(fab_box_);
  }

  void applyCss() {
    if (!css_provider_ || !scheme_) return;
    if (GtkSettings* st = gtk_settings_get_default()) {
      g_object_set(st, "gtk-application-prefer-dark-theme", is_light_ ? FALSE : TRUE, nullptr);
    }
    std::string active_bg = hexColor(scheme_->bg);
    std::string strip_bg = hexColor(scheme_->stripBg);
    std::string hover_bg = hexColor(scheme_->tabHoverBg);
    std::string menu_bg = is_light_ ? "#FFFFFF" : hexColor(chrome_.surfaceElevated);
    std::string menu_hover_bg = is_light_ ? "#EBEEF3" : chrome_.chipHover;
    std::string tooltip_bg = is_light_ ? "#FFFFFF" : "#2D2D36";
    std::string tooltip_border = is_light_ ? "#CBD0D8" : "#52525B";
    std::string chrome_border = hexColor(chrome_.hairlineBorder);
    std::string chrome_border_strong = hexColor(chrome_.borderStrong);
    std::string chrome_text_fg = hexColor(chrome_.textPrimary);
    std::string chrome_sec_fg = hexColor(chrome_.textSecondary);
    std::string chrome_muted_fg = hexColor(chrome_.textMuted);
    std::string chrome_dot_col = route_connected_ ? hexColor(chrome_.statusSuccess) : hexColor(chrome_.statusWarning);
    std::string border = hexColor(hud_.hairlineBorder);
    std::string border_strong = hexColor(hud_.borderStrong);
    std::string text_fg = hexColor(hud_.textPrimary);
    std::string sec_fg = hexColor(hud_.textSecondary);
    std::string muted_fg = hexColor(hud_.textMuted);
    std::string accent_bg = hexColor(hud_.accentPrimary);
    std::string accent_fg = hexColor(hud_.accentOnPrimary);
    std::string dot_col = route_connected_ ? hexColor(hud_.statusSuccess) : hexColor(hud_.statusWarning);
    std::string danger_fg = hexColor(hud_.statusDanger);

    std::ostringstream css;
    css << "window#ldq-main-window { color: " << chrome_text_fg << "; }\n"
        << "window.popup { background-color: " << menu_bg << "; background-image: none; color: " << chrome_text_fg << "; }\n"
        << "menu { background-color: " << menu_bg << "; background-image: none; color: " << chrome_text_fg << "; border: 1px solid " << chrome_border_strong << "; padding: 4px; }\n"
        << "menu separator { background-color: " << chrome_border << "; min-height: 1px; margin: 4px 6px; }\n"
        << "menuitem { background-color: transparent; background-image: none; color: " << chrome_text_fg << "; border-radius: 5px; padding: 6px 12px; min-height: 24px; }\n"
        << "menuitem label { color: " << chrome_text_fg << "; font-size: 13px; }\n"
        << "menuitem:hover { background-color: " << menu_hover_bg << "; color: " << chrome_text_fg << "; }\n"
        << "menuitem:hover label { color: " << chrome_text_fg << "; }\n"
        << "menuitem:disabled, menuitem:disabled label { color: " << chrome_muted_fg << "; }\n"
        << "window.tooltip, window.tooltip.background { background-color: " << tooltip_bg << "; background-image: none; color: " << chrome_text_fg << "; border: 1px solid " << tooltip_border << "; border-radius: 6px; box-shadow: 0 4px 14px rgba(0,0,0," << (is_light_ ? "0.14" : "0.42") << "); }\n"
        << "window.tooltip label { color: " << chrome_text_fg << "; font-size: 12px; padding: 2px 6px; }\n"
        << "window.background.csd:not(.maximized) { background: transparent; border-radius: 10px; }\n"
        << "window.background.csd.maximized { background: " << active_bg << "; border-radius: 0; }\n"
        << "decoration { border-radius: 10px; }\n"
        << "window.maximized decoration { border-radius: 0; }\n"
        << "#ldq-canvas { background: transparent; }\n"
        << "#ldq-title-strip { background: " << strip_bg << "; border: none; border-radius: 10px 10px 0 0; min-height: 36px; padding: 0; margin: 0; }\n"
        << "window.maximized #ldq-title-strip { border-radius: 0; }\n"
        << "#ldq-title-strip button { outline: none; background-image: none; }\n"
        << ".ldq-tab { background: transparent; border: none; border-radius: 7px 7px 0 0; padding: 0; margin: 5px 0 0 0; min-width: 132px; }\n"
        << ".ldq-tab:hover { background: " << hover_bg << "; }\n"
        << ".ldq-tab-active { background: " << active_bg << "; border: none; border-radius: 7px 7px 0 0; padding: 0; margin: 5px 0 0 0; min-width: 132px; }\n"
        << ".ldq-tab-dragging { background: " << active_bg << "; border: 1px solid " << chrome_border_strong << "; border-bottom: none; border-radius: 7px 7px 0 0; padding: 0; margin: 5px 0 0 0; min-width: 132px; }\n"
        << ".ldq-tab-ev { background: transparent; }\n"
        << ".ldq-tab-label { background: transparent; padding: 0 4px; margin: 0; color: " << chrome_muted_fg << "; font-size: 13px; min-height: 28px; }\n"
        << ".ldq-tab-active .ldq-tab-label { color: " << chrome_text_fg << "; font-weight: 600; }\n"
        << ".ldq-tab-rename-entry { background: " << strip_bg << "; color: " << chrome_text_fg << "; border: 1px solid " << chrome_border_strong << "; border-radius: 5px; padding: 0 6px; margin: 3px 2px; min-height: 22px; font-size: 13px; box-shadow: none; outline: none; }\n"
        << "#ldq-title-strip button.ldq-tab-btn { background: transparent; border: none; box-shadow: none; padding: 0 4px; margin: 0; color: " << chrome_muted_fg << "; font-size: 13px; min-height: 28px; }\n"
        << ".ldq-tab-active .ldq-tab-btn { color: " << chrome_text_fg << "; font-weight: 600; }\n"
        << "#ldq-title-strip button.ldq-tab-close { background: transparent; border: none; box-shadow: none; padding: 0; margin: 0 6px 0 2px; min-height: 20px; min-width: 20px; border-radius: 4px; }\n"
        << "#ldq-title-strip button.ldq-tab-close:hover { background: " << (is_light_ ? "rgba(0,0,0,0.16)" : "rgba(255,255,255,0.16)") << "; }\n"
        << "#ldq-newtab-split { background: transparent; border-radius: 6px; padding: 0; margin: 0; }\n"
        << "#ldq-title-strip button#ldq-split-plus { background: transparent; border: none; box-shadow: none; padding: 0; margin: 0; min-width: 28px; min-height: 24px; border-radius: 6px; }\n"
        << "#ldq-title-strip button#ldq-split-drop { background: transparent; border: none; box-shadow: none; padding: 0; margin: 0; min-width: 24px; min-height: 24px; border-radius: 6px; }\n"
        << "#ldq-title-strip button#ldq-split-plus:hover, #ldq-title-strip button#ldq-split-drop:hover { background: " << hover_bg << "; }\n"
        << "#ldq-split-sep { background: " << (is_light_ ? "rgba(0,0,0,0.14)" : "rgba(255,255,255,0.14)") << "; min-width: 1px; min-height: 12px; margin: 0; }\n"
        << "#ldq-status-pill { background: " << (is_light_ ? "rgba(0,0,0,0.06)" : "rgba(255,255,255,0.08)") << "; border: none; border-radius: 12px; padding: 2px 10px; margin: 0; min-height: 22px; }\n"
        << "#ldq-status-dot { color: " << chrome_dot_col << "; font-size: 8.5px; }\n"
        << "#ldq-status-label { color: " << chrome_sec_fg << "; font-size: 12px; font-weight: 500; }\n"
        << "#ldq-banner { background: " << chrome_.bannerBg << "; color: " << chrome_.bannerFg << "; padding: 5px 10px; border-bottom: 1px solid " << chrome_border << "; }\n"
        << "#ldq-banner label { color: " << chrome_.bannerFg << "; font-size: 12px; }\n"
        << "#ldq-banner-btn { background: " << hover_bg << "; color: " << chrome_text_fg << "; border: 1px solid " << chrome_border_strong << "; border-radius: 6px; padding: 2px 9px; font-size: 11px; min-height: 22px; }\n"
        << "scrollbar#ldq-scrollbar, #ldq-scrollbar contents, #ldq-scrollbar trough { background: transparent; border: none; box-shadow: none; padding: 0; margin: 0; min-width: 6px; }\n"
        << "#ldq-scrollbar slider { background: " << (is_light_ ? "rgba(0,0,0,0.22)" : "rgba(255,255,255,0.22)") << "; border: none; box-shadow: none; border-radius: 3px; min-width: 4px; min-height: 24px; margin: 2px 1px; }\n"
        << "#ldq-scrollbar slider:hover { background: " << (is_light_ ? "rgba(0,0,0,0.38)" : "rgba(255,255,255,0.36)") << "; }\n"
        << "#ldq-fab { background: transparent; border: none; box-shadow: none; padding: 0; margin: 0; }\n"
        << "#ldq-hud-card { background: " << hud_.panelSurfaceRgba << "; border: 1px solid " << hud_.panelBorderRgba << "; border-radius: 16px; padding-bottom: 2px; color: " << text_fg << "; box-shadow: 0 14px 36px rgba(0,0,0," << (hud_is_light_ ? "0.14" : "0.52") << "); }\n"
        << "#ldq-hud-card button { background-image: none; outline: none; }\n"
        << "#ldq-hud-scroll, #ldq-hud-scroll viewport { background: transparent; border: none; box-shadow: none; border-radius: 0 0 15px 15px; }\n"
        << "#ldq-hud-scroll undershoot.top, #ldq-hud-scroll undershoot.bottom, #ldq-hud-scroll overshoot.top, #ldq-hud-scroll overshoot.bottom { background: none; background-image: none; border: none; box-shadow: none; }\n"
        << "#ldq-hud-scroll scrollbar, #ldq-hud-scroll scrollbar trough { background: transparent; border: none; box-shadow: none; min-width: 5px; margin: 4px 2px; }\n"
        << "#ldq-hud-scroll scrollbar slider { background: " << (hud_is_light_ ? "rgba(0,0,0,0.18)" : "rgba(255,255,255,0.18)") << "; border: none; border-radius: 3px; min-width: 4px; }\n"
        << ".hud-header { padding: 10px 12px 9px 12px; border-bottom: 1px solid " << border << "; }\n"
        << ".hud-title { color: " << text_fg << "; font-size: 12.5px; font-weight: 700; }\n"
        << ".hud-subtitle { color: " << sec_fg << "; font-size: 10.5px; }\n"
        << ".hud-route-chip { background: " << hexColor(hud_.surfaceElevated) << "; border: 1px solid " << border << "; border-radius: 5px; padding: 1px 6px; color: " << sec_fg << "; font-size: 10px; }\n"
        << ".hud-link-btn { background: transparent; border: 1px solid transparent; box-shadow: none; border-radius: 7px; color: " << sec_fg << "; font-size: 12px; padding: 2px 6px; min-height: 24px; min-width: 0; }\n"
        << ".hud-link-btn:hover { background: " << hexColor(hud_.surfaceElevated) << "; border-color: " << border << "; color: " << text_fg << "; }\n"
        << ".hud-dot { color: " << dot_col << "; font-size: 8.5px; }\n"
        << ".hud-action-card { background: " << hexColor(hud_.surfaceSubtle) << "; border: 1px solid " << border << "; border-radius: 11px; padding: 10px 4px; color: " << text_fg << "; box-shadow: none; }\n"
        << ".hud-action-card:hover { background: " << hud_.chipHover << "; border-color: " << border_strong << "; }\n"
        << ".hud-action-card label { color: " << text_fg << "; font-size: 11px; }\n"
        << ".hud-danger-card { background: " << hud_.dangerBgRgba << "; border: 1px solid " << hud_.dangerBorderRgba << "; border-radius: 11px; padding: 10px 4px; color: " << danger_fg << "; box-shadow: none; }\n"
        << ".hud-danger-card:hover { background: " << hud_.dangerHoverRgba << "; }\n"
        << ".hud-danger-card label { color: " << danger_fg << "; font-size: 11px; font-weight: 600; }\n"
        << ".hud-tile-dragging { border-color: #3B82F6; border-width: 2px; box-shadow: 0 6px 14px rgba(0, 0, 0, 0.28); }\n"
        << ".hud-group { background: " << hexColor(hud_.surfaceSubtle) << "; border: 1px solid " << border << "; border-radius: 12px; }\n"
        << ".hud-group-pad { padding: 10px 12px; }\n"
        << ".hud-pill-row { background: " << hexColor(hud_.surfaceSubtle) << "; border: 1px solid " << border << "; border-radius: 12px; padding: 6px; }\n"
        << ".hud-quick-btn { background: " << hexColor(hud_.surfaceElevated) << "; border: 1px solid " << border << "; border-radius: 8px; color: " << text_fg << "; font-size: 11px; padding: 4px 2px; min-height: 26px; box-shadow: none; }\n"
        << ".hud-quick-btn:hover { background: " << hud_.chipHover << "; border-color: " << border_strong << "; }\n"
        << ".hud-nav-row { background: transparent; border: none; border-radius: 8px; padding: 9px 11px; color: " << text_fg << "; box-shadow: none; }\n"
        << ".hud-nav-row:hover { background: " << hud_.rowHoverRgba << "; }\n"
        << ".hud-inline-picker { background: transparent; border: none; border-radius: 7px; padding: 5px 4px; margin: 0 -4px; color: " << text_fg << "; box-shadow: none; min-height: 24px; }\n"
        << ".hud-inline-picker:hover { background: " << hud_.rowHoverRgba << "; }\n"
        << ".hud-row-title { color: " << text_fg << "; font-size: 12px; }\n"
        << ".hud-row-val { color: " << sec_fg << "; font-size: 11px; }\n"
        << ".hud-section-lbl { color: " << sec_fg << "; font-size: 11px; font-weight: 600; }\n"
        << ".hud-hint-lbl { color: " << muted_fg << "; font-size: 10px; }\n"
        << ".hud-divider { background: " << border << "; min-height: 1px; }\n"
        << ".hud-step-btn { background: " << hexColor(hud_.surfaceElevated) << "; border: 1px solid " << border << "; border-radius: 7px; color: " << text_fg << "; font-size: 10.5px; min-width: 28px; min-height: 22px; padding: 0 5px; box-shadow: none; }\n"
        << ".hud-step-btn:hover { background: " << hud_.chipHover << "; border-color: " << border_strong << "; }\n"
        << ".hud-seg-box { background: " << hexColor(hud_.appBg) << "; border: 1px solid " << border << "; border-radius: 9px; padding: 2px; }\n"
        << ".hud-seg-btn { background: transparent; border: none; border-radius: 7px; color: " << sec_fg << "; font-size: 11px; min-height: 24px; padding: 0 4px; box-shadow: none; }\n"
        << ".hud-seg-btn:hover { background: " << hud_.segHoverRgba << "; color: " << text_fg << "; }\n"
        << ".hud-seg-active { background: " << accent_bg << "; border: none; border-radius: 7px; color: " << accent_fg << "; font-size: 11px; font-weight: 600; min-height: 24px; padding: 0 4px; box-shadow: none; }\n"
        << ".hud-scheme-btn { background: " << hexColor(hud_.appBg) << "; border: 1px solid " << border << "; border-radius: 8px; padding: 2px 6px; min-height: 24px; min-width: 0; color: " << text_fg << "; box-shadow: none; }\n"
        << ".hud-scheme-btn:hover { background: " << hud_.segHoverRgba << "; }\n"
        << ".hud-scheme-btn label { color: " << sec_fg << "; font-size: 10px; }\n"
        << ".hud-scheme-active { background: " << accent_bg << "; border: 1px solid " << accent_bg << "; border-radius: 8px; padding: 2px 6px; min-height: 24px; min-width: 0; color: " << accent_fg << "; box-shadow: none; }\n"
        << ".hud-scheme-active label { color: " << accent_fg << "; font-size: 10px; font-weight: 600; }\n"
        << "#ldq-hud-scale { padding: 6px 7px; margin: 0; }\n"
        << "#ldq-hud-scale contents { background: transparent; border: none; margin: 0; padding: 0; }\n"
        << "#ldq-hud-scale trough { background: " << border_strong << "; border: none; box-shadow: none; min-height: 4px; border-radius: 2px; margin: 0; padding: 0; }\n"
        << "#ldq-hud-scale highlight { background: " << accent_bg << "; border: none; box-shadow: none; min-height: 4px; border-radius: 2px; margin: 0; padding: 0; }\n"
        << "#ldq-hud-scale slider { background: " << accent_bg << "; border: none; box-shadow: none; background-image: none; min-width: 14px; min-height: 14px; border-radius: 7px; margin: -5px -7px; }\n"
        << "#ldq-hud-switch { background: " << hexColor(hud_.appBg) << "; border: 1px solid " << border_strong << "; border-radius: 12px; min-width: 40px; min-height: 22px; padding: 0; color: transparent; box-shadow: none; }\n"
        << "#ldq-hud-switch:checked { background: " << accent_bg << "; border-color: " << accent_bg << "; }\n"
        << "#ldq-hud-switch slider { background: " << sec_fg << "; border: none; border-radius: 8px; min-width: 16px; min-height: 16px; margin: 2px; padding: 0; box-shadow: none; background-image: none; }\n"
        << "#ldq-hud-switch:checked slider { background: " << accent_fg << "; }\n"
        << ".hud-search-box { background: " << hexColor(hud_.appBg) << "; border: 1px solid " << border << "; border-radius: 8px; padding: 0 5px 0 10px; min-height: 30px; }\n"
        << ".hud-search-box-focused { border-color: " << accent_bg << "; }\n"
        << "#ldq-hud-search-entry { background: transparent; background-image: none; border: none; box-shadow: none; outline: none; padding: 0 4px; margin: 0; min-height: 28px; color: " << text_fg << "; font-size: 12px; caret-color: " << text_fg << "; }\n"
        << "#ldq-hud-search-entry selection { background: " << accent_bg << "; color: " << accent_fg << "; }\n"
        << ".hud-search-clear { background: transparent; border: none; box-shadow: none; border-radius: 6px; min-width: 22px; min-height: 22px; padding: 0; margin: 0; }\n"
        << ".hud-search-clear:hover { background: " << hexColor(hud_.surfaceElevated) << "; }\n"
        << ".hud-font-list { padding: 4px; }\n"
        << ".hud-font-row { background: transparent; border: none; box-shadow: none; border-radius: 8px; padding: 0 10px; margin: 2px 0; min-height: 32px; color: " << text_fg << "; }\n"
        << ".hud-font-row:hover { background: " << hud_.rowHoverRgba << "; }\n"
        << ".hud-font-row label { color: " << text_fg << "; font-size: 12.5px; }\n"
        << ".hud-font-row .hud-font-tag { color: " << muted_fg << "; font-size: 10px; }\n"
        << ".hud-font-row-active { background: " << accent_bg << "; border: none; box-shadow: none; border-radius: 8px; padding: 0 10px; margin: 2px 0; min-height: 32px; color: " << accent_fg << "; }\n"
        << ".hud-font-row-active label { color: " << accent_fg << "; font-size: 12.5px; }\n"
        << ".hud-font-row-active .hud-font-check { color: " << accent_fg << "; font-size: 12.5px; font-weight: 700; }\n"
        << ".hud-font-divider { background: " << border << "; opacity: 0.7; min-height: 1px; margin: 0 8px; }\n"
        << ".hud-font-empty { color: " << muted_fg << "; font-size: 11.5px; min-height: 68px; }\n"
        << ".hud-metric-card { background: " << hexColor(hud_.surfaceSubtle) << "; border: 1px solid " << border << "; border-radius: 10px; padding: 7px 10px; min-height: 46px; }\n"
        << ".hud-metric-lbl { color: " << muted_fg << "; font-size: 11px; }\n"
        << ".hud-metric-val { color: " << text_fg << "; font-size: 14px; font-weight: 600; font-feature-settings: \"tnum\"; }\n"
        << ".hud-metric-val-danger { color: " << danger_fg << "; font-size: 14px; font-weight: 600; font-feature-settings: \"tnum\"; }\n"
        << ".hud-metric-sub { color: " << muted_fg << "; font-size: 11px; }\n"
        << ".hud-net-section-title { color: " << sec_fg << "; font-size: 12.5px; font-weight: 600; padding-left: 2px; }\n"
        << ".hud-net-action-btn { background: " << hexColor(hud_.surfaceSubtle) << "; border: 1px solid " << border << "; border-radius: 9px; padding: 0 10px; min-height: 33px; color: " << text_fg << "; font-size: 12px; font-weight: 500; box-shadow: none; }\n"
        << ".hud-net-action-btn:hover { background: " << hud_.chipHover << "; border-color: " << border_strong << "; }\n"
        << ".hud-net-card { background: " << hexColor(hud_.surfaceSubtle) << "; border: 1px solid " << border << "; border-radius: 10px; padding: 10px; }\n"
        << ".hud-net-card-flush { background: " << hexColor(hud_.surfaceSubtle) << "; border: 1px solid " << border << "; border-radius: 10px; padding: 4px 10px; }\n"
        << ".hud-notice-banner { background: " << (hud_is_light_ ? "rgba(217,119,6,0.10)" : "rgba(245,158,11,0.14)") << "; border: 1px solid " << (hud_is_light_ ? "rgba(217,119,6,0.42)" : "rgba(245,158,11,0.55)") << "; border-radius: 10px; padding: 7px 10px; color: " << hexColor(hud_.statusWarning) << "; font-size: 11.5px; font-weight: 500; }\n"
        << ".hud-route-row { background: " << hexColor(hud_.surfaceSubtle) << "; border: 1px solid " << border << "; border-radius: 8px; padding: 4px 9px; min-height: 22px; color: " << sec_fg << "; box-shadow: none; }\n"
        << ".hud-route-row:hover { background: " << (hud_is_light_ ? "#EBEEF3" : "#24242C") << "; border-color: " << border_strong << "; }\n"
        << ".hud-route-row:disabled { opacity: 0.78; }\n"
        << ".hud-route-active { background: " << (hud_is_light_ ? "rgba(22,163,74,0.10)" : "rgba(52,199,89,0.14)") << "; border: 1px solid " << (hud_is_light_ ? "rgba(22,163,74,0.45)" : "rgba(52,199,89,0.58)") << "; border-radius: 8px; padding: 4px 9px; min-height: 22px; color: " << text_fg << "; box-shadow: none; }\n"
        << ".hud-route-title-act { color: " << text_fg << "; font-size: 11.5px; font-weight: 500; }\n"
        << ".hud-route-title-std { color: " << sec_fg << "; font-size: 11.5px; font-weight: 500; }\n"
        << ".hud-route-title-off { color: " << muted_fg << "; font-size: 11.5px; font-weight: 500; }\n"
        << ".hud-route-met-act { color: " << hexColor(hud_.statusSuccess) << "; font-size: 11px; font-weight: 600; font-feature-settings: \"tnum\"; }\n"
        << ".hud-route-met-std { color: " << muted_fg << "; font-size: 11px; font-weight: 500; font-feature-settings: \"tnum\"; }\n"
        << ".hud-net-chip { background: " << hexColor(hud_.appBg) << "; border: 1px solid " << border << "; border-radius: 8px; padding: 2px 9px; min-height: 28px; color: " << sec_fg << "; font-size: 11.5px; font-weight: 500; box-shadow: none; }\n"
        << ".hud-net-chip:hover { background: " << hexColor(hud_.surfaceElevated) << "; border-color: " << border_strong << "; color: " << text_fg << "; }\n"
        << ".hud-net-chip-active { background: " << (hud_is_light_ ? "#FFFFFF" : "#1B1B20") << "; border: 1px solid " << accent_bg << "; border-radius: 8px; padding: 2px 9px; min-height: 28px; color: " << text_fg << "; font-size: 11.5px; font-weight: 600; box-shadow: none; }\n"
        << ".hud-relay-plus { color: " << muted_fg << "; font-size: 12px; font-weight: 500; }\n"
        << ".hud-relay-check { color: " << hexColor(hud_.statusSuccess) << "; font-size: 12px; font-weight: 700; }\n"
        << ".hud-primary-btn { background: " << accent_bg << "; border: 1px solid " << accent_bg << "; border-radius: 9px; color: " << accent_fg << "; font-size: 12px; font-weight: 600; min-height: 33px; padding: 0 12px; box-shadow: none; }\n"
        << ".hud-primary-btn:hover { background: " << (hud_is_light_ ? "#27272A" : "#FFFFFF") << "; }\n"
        << ".hud-warn-lbl { color: " << hexColor(hud_.statusWarning) << "; font-size: 11.5px; font-weight: 500; }\n"
        << ".hud-expand-hdr { background: transparent; border: none; border-radius: 8px; padding: 2px 4px; min-height: 38px; box-shadow: none; }\n"
        << ".hud-expand-hdr:hover { background: " << hud_.rowHoverRgba << "; }\n";

    std::string s = css.str();
    gtk_css_provider_load_from_data(css_provider_, s.c_str(), static_cast<gssize>(s.size()), nullptr);
    if (title_bar_) gtk_widget_queue_draw(title_bar_);
  }

  void clearContainer(GtkWidget* box) {
    GList* children = gtk_container_get_children(GTK_CONTAINER(box));
    for (GList* it = children; it; it = it->next) gtk_widget_destroy(GTK_WIDGET(it->data));
    g_list_free(children);
  }

  GtkWidget* makeHudHeader(const std::string& title, bool show_back) {
    GtkWidget* hdr = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
    gtk_style_context_add_class(gtk_widget_get_style_context(hdr), "hud-header");
    if (show_back) {
      GtkWidget* back = gtk_button_new();
      gtk_style_context_add_class(gtk_widget_get_style_context(back), "hud-link-btn");
      GtkWidget* bh = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 3);
      auto chevCb = +[](GtkWidget* w, cairo_t* cr, gpointer d) -> gboolean {
        drawIconChevron(cr, gtk_widget_get_allocated_width(w), gtk_widget_get_allocated_height(w),
                        static_cast<TermViewerApp*>(d)->hud_.textSecondary, true);
        return FALSE;
      };
      GtkWidget* ico = gtk_drawing_area_new();
      gtk_widget_set_size_request(ico, 10, 14);
      g_signal_connect(ico, "draw", G_CALLBACK(chevCb), this);
      gtk_box_pack_start(GTK_BOX(bh), ico, FALSE, FALSE, 0);
      gtk_box_pack_start(GTK_BOX(bh), gtk_label_new("返回"), FALSE, FALSE, 0);
      gtk_container_add(GTK_CONTAINER(back), bh);
      g_signal_connect(back, "clicked", G_CALLBACK(+[](GtkWidget*, gpointer d) {
        auto* s = static_cast<TermViewerApp*>(d);
        if (s->hud_page_ == "font-latin" || s->hud_page_ == "font-cjk") {
          s->hud_font_search_.clear();
          s->hud_page_ = "display";
        } else {
          s->hud_page_ = "main";
        }
        s->rebuildHudPanel();
        gtk_widget_queue_resize(s->overlay_);
      }), this);
      gtk_box_pack_start(GTK_BOX(hdr), back, FALSE, FALSE, 0);
    }
    GtkWidget* lbl = gtk_label_new(title.c_str());
    gtk_style_context_add_class(gtk_widget_get_style_context(lbl), "hud-title");
    gtk_widget_set_hexpand(lbl, TRUE);
    gtk_label_set_xalign(GTK_LABEL(lbl), show_back ? 0.5f : 0.0f);
    gtk_box_pack_start(GTK_BOX(hdr), lbl, TRUE, TRUE, 0);

    GtkWidget* collapse = gtk_button_new_with_label("收起");
    gtk_style_context_add_class(gtk_widget_get_style_context(collapse), "hud-link-btn");
    g_signal_connect(collapse, "clicked", G_CALLBACK(+[](GtkWidget*, gpointer d) {
      static_cast<TermViewerApp*>(d)->setHudOpen(false);
    }), this);
    gtk_box_pack_start(GTK_BOX(hdr), collapse, FALSE, FALSE, 0);
    return hdr;
  }

  void hookHudScroll(GtkWidget* scroll) {
    hud_scroll_ = scroll;
    GtkAdjustment* vadj = gtk_scrolled_window_get_vadjustment(GTK_SCROLLED_WINDOW(scroll));
    g_signal_connect(vadj, "value-changed", G_CALLBACK(+[](GtkAdjustment* adj, gpointer d) {
      auto* s = static_cast<TermViewerApp*>(d);
      if (!s->hud_scroll_pending_restore_) {
        s->hud_scroll_y_ = gtk_adjustment_get_value(adj);
      }
    }), this);
    auto allocCb = +[](GtkWidget* w, GdkRectangle*, gpointer d) {
      auto* s = static_cast<TermViewerApp*>(d);
      if (!s->hud_scroll_pending_restore_ || s->hud_scroll_ != w) return;
      GtkAdjustment* adj = gtk_scrolled_window_get_vadjustment(GTK_SCROLLED_WINDOW(w));
      double upper = gtk_adjustment_get_upper(adj);
      double page = gtk_adjustment_get_page_size(adj);
      if (upper > page + 1.0) {
        double target = std::clamp(s->hud_scroll_y_, 0.0, std::max(0.0, upper - page));
        gtk_adjustment_set_value(adj, target);
        s->hud_scroll_y_ = target;
        s->hud_scroll_pending_restore_ = false;
      }
    };
    g_signal_connect(scroll, "size-allocate", G_CALLBACK(allocCb), this);
  }

  void rebuildHudPanel() {
    if (!hud_body_) return;
    cancelTermTileReorder(true);
    if (hud_scroll_ && hud_last_built_page_ == hud_page_) {
      GtkAdjustment* vadj = gtk_scrolled_window_get_vadjustment(GTK_SCROLLED_WINDOW(hud_scroll_));
      hud_scroll_y_ = gtk_adjustment_get_value(vadj);
      hud_scroll_pending_restore_ = (hud_scroll_y_ > 0.5);
    } else {
      hud_scroll_y_ = 0.0;
      hud_scroll_pending_restore_ = false;
    }
    hud_scroll_ = nullptr;
    hud_search_box_ = nullptr;
    hud_search_icon_ = nullptr;
    hud_search_entry_ = nullptr;
    hud_search_clear_btn_ = nullptr;
    hud_font_list_box_ = nullptr;
    hud_search_focused_ = false;
    hud_last_built_page_ = hud_page_;
    clearContainer(hud_body_);
    hud_summary_lbl_ = nullptr;
    net_rtt_val_ = nullptr;
    net_rtt_sub_ = nullptr;
    net_loss_val_ = nullptr;
    net_loss_sub_ = nullptr;
    net_rx_val_ = nullptr;
    net_rx_sub_ = nullptr;
    net_tx_val_ = nullptr;
    net_tx_sub_ = nullptr;
    net_param_val_ = nullptr;
    net_param_sub_ = nullptr;
    net_info_val_ = nullptr;
    net_info_sub_ = nullptr;
    net_reach_cnt_lbl_ = nullptr;
    net_live_routes_.clear();

    if (hud_page_ == "display") {
      buildHudDisplayPage();
    } else if (hud_page_ == "notify") {
      buildHudNotifyPage();
    } else if (hud_page_ == "network") {
      buildHudNetworkPage();
    } else if (hud_page_ == "account") {
      buildHudAccountPage();
    } else if (hud_page_ == "font-latin") {
      buildHudFontPickerPage(true);
    } else if (hud_page_ == "font-cjk") {
      buildHudFontPickerPage(false);
    } else {
      buildHudMainPage();
    }
    gtk_widget_show_all(hud_body_);
    if (hud_search_clear_btn_) {
      gtk_widget_set_visible(hud_search_clear_btn_, !hud_font_search_.empty());
    }
    if (overlay_ && hud_open_) gtk_widget_queue_resize(overlay_);
  }

  void buildHudMainPage() {
    // Header with dot + device name + route chip + subtitle + collapse
    GtkWidget* hdr = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
    gtk_style_context_add_class(gtk_widget_get_style_context(hdr), "hud-header");

    GtkWidget* info_col = gtk_box_new(GTK_ORIENTATION_VERTICAL, 2);
    gtk_widget_set_hexpand(info_col, TRUE);
    GtkWidget* top_row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
    GtkWidget* dot = gtk_label_new("●");
    gtk_style_context_add_class(gtk_widget_get_style_context(dot), "hud-dot");
    GtkWidget* name_lbl = gtk_label_new((local_mode ? "本机终端" : device_name_).c_str());
    gtk_style_context_add_class(gtk_widget_get_style_context(name_lbl), "hud-title");
    gtk_label_set_ellipsize(GTK_LABEL(name_lbl), PANGO_ELLIPSIZE_END);
    gtk_box_pack_start(GTK_BOX(top_row), dot, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(top_row), name_lbl, FALSE, FALSE, 0);

    std::string chip_txt = local_mode ? "本机" : route_label_;
    if (!local_mode && rtt_ms_ > 0.0) {
      char buf[32]{};
      std::snprintf(buf, sizeof(buf), " · %.0fms", rtt_ms_);
      chip_txt += buf;
    }
    GtkWidget* chip = gtk_label_new(chip_txt.c_str());
    gtk_style_context_add_class(gtk_widget_get_style_context(chip), "hud-route-chip");
    gtk_box_pack_start(GTK_BOX(top_row), chip, FALSE, FALSE, 2);
    gtk_box_pack_start(GTK_BOX(info_col), top_row, FALSE, FALSE, 0);

    char sub[96]{};
    std::snprintf(sub, sizeof(sub), "%zu 个标签 · %d×%d", tabs_.size(), grid_cols_, grid_rows_);
    hud_summary_lbl_ = gtk_label_new(sub);
    gtk_label_set_xalign(GTK_LABEL(hud_summary_lbl_), 0.0f);
    gtk_style_context_add_class(gtk_widget_get_style_context(hud_summary_lbl_), "hud-subtitle");
    gtk_box_pack_start(GTK_BOX(info_col), hud_summary_lbl_, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(hdr), info_col, TRUE, TRUE, 0);

    GtkWidget* collapse = gtk_button_new_with_label("收起");
    gtk_style_context_add_class(gtk_widget_get_style_context(collapse), "hud-link-btn");
    gtk_widget_set_valign(collapse, GTK_ALIGN_CENTER);
    g_signal_connect(collapse, "clicked", G_CALLBACK(+[](GtkWidget*, gpointer d) {
      static_cast<TermViewerApp*>(d)->setHudOpen(false);
    }), this);
    gtk_box_pack_start(GTK_BOX(hdr), collapse, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(hud_body_), hdr, FALSE, FALSE, 0);

    GtkWidget* content = gtk_box_new(GTK_ORIENTATION_VERTICAL, 10);
    gtk_container_set_border_width(GTK_CONTAINER(content), 12);
    gtk_box_pack_start(GTK_BOX(hud_body_), content, TRUE, TRUE, 0);

    // 3 primary action cards: 后台退出 | 新建标签 | 同步会话 (long-press drag to reorder)
    ensureTermTileOrderLoaded();
    GtkWidget* act_row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
    gtk_box_set_homogeneous(GTK_BOX(act_row), TRUE);
    term_tile_row_ = act_row;

    struct TermTileDragCtx {
      TermViewerApp* self;
      GtkWidget* btn;
      std::string key;
    };
    struct TermTileClickCtx {
      TermViewerApp* self;
      void (*fn)(GtkWidget*, gpointer);
    };

    auto makeActionCard = [&](const std::string& key, const char* label,
                              void (*ico)(cairo_t*, double, double, uint32_t),
                              uint32_t ico_col, bool danger, void (*onClick)(GtkWidget*, gpointer)) {
      GtkWidget* btn = gtk_button_new();
      gtk_style_context_add_class(gtk_widget_get_style_context(btn), danger ? "hud-danger-card" : "hud-action-card");
      gtk_widget_add_events(btn, GDK_BUTTON_PRESS_MASK | GDK_BUTTON_RELEASE_MASK | GDK_POINTER_MOTION_MASK);
      GtkWidget* vbox = gtk_box_new(GTK_ORIENTATION_VERTICAL, 5);
      gtk_box_pack_start(GTK_BOX(vbox), makeIconWidget(18, 18, ico, &ico_col), FALSE, FALSE, 0);
      GtkWidget* l = gtk_label_new(label);
      gtk_box_pack_start(GTK_BOX(vbox), l, FALSE, FALSE, 0);
      gtk_container_add(GTK_CONTAINER(btn), vbox);

      auto* dctx = new TermTileDragCtx{this, btn, key};
      g_object_set_data_full(G_OBJECT(btn), "ldq-term-tile-drag-ctx", dctx, +[](gpointer p) {
        delete static_cast<TermTileDragCtx*>(p);
      });
      g_signal_connect(btn, "button-press-event", G_CALLBACK(+[](GtkWidget*, GdkEventButton* ev, gpointer d) -> gboolean {
        auto* c = static_cast<TermTileDragCtx*>(d);
        if (!c || !c->self || ev->button != 1) return FALSE;
        auto* s = c->self;
        if (s->term_tile_order_.size() <= 1) return FALSE;
        if (s->term_tile_hold_timer_ != 0) {
          g_source_remove(s->term_tile_hold_timer_);
          s->term_tile_hold_timer_ = 0;
        }
        s->term_tile_drag_btn_ = c->btn;
        s->term_tile_drag_key_ = c->key;
        s->term_tile_start_order_ = s->term_tile_order_;
        s->term_tile_down_x_root_ = ev->x_root;
        s->term_tile_down_y_root_ = ev->y_root;
        s->term_tile_last_x_root_ = ev->x_root;
        s->term_tile_reordering_ = false;
        s->term_tile_suppress_click_ = false;
        s->term_tile_hold_timer_ = g_timeout_add(300, +[](gpointer p) -> gboolean {
          auto* app = static_cast<TermViewerApp*>(p);
          if (app) app->beginTermTileReorder();
          return G_SOURCE_REMOVE;
        }, s);
        return FALSE;
      }), dctx);
      g_signal_connect(btn, "motion-notify-event", G_CALLBACK(+[](GtkWidget*, GdkEventMotion* ev, gpointer d) -> gboolean {
        auto* c = static_cast<TermTileDragCtx*>(d);
        if (!c || !c->self || c->self->term_tile_drag_btn_ != c->btn) return FALSE;
        auto* s = c->self;
        s->term_tile_last_x_root_ = ev->x_root;
        if (!s->term_tile_reordering_) {
          if (std::hypot(ev->x_root - s->term_tile_down_x_root_, ev->y_root - s->term_tile_down_y_root_) > 6.0) {
            if (s->term_tile_hold_timer_ != 0) {
              g_source_remove(s->term_tile_hold_timer_);
              s->term_tile_hold_timer_ = 0;
            }
            s->term_tile_drag_btn_ = nullptr;
            s->term_tile_drag_key_.clear();
          }
          return FALSE;
        }
        s->updateTermTileReorder(ev->x_root);
        return TRUE;
      }), dctx);
      g_signal_connect(btn, "button-release-event", G_CALLBACK(+[](GtkWidget*, GdkEventButton* ev, gpointer d) -> gboolean {
        auto* c = static_cast<TermTileDragCtx*>(d);
        if (!c || !c->self || ev->button != 1) return FALSE;
        auto* s = c->self;
        if (s->term_tile_drag_btn_ != c->btn && !s->term_tile_reordering_) return FALSE;
        if (s->term_tile_reordering_) {
          s->finishTermTileReorder();
          return TRUE;
        }
        if (s->term_tile_hold_timer_ != 0) {
          g_source_remove(s->term_tile_hold_timer_);
          s->term_tile_hold_timer_ = 0;
        }
        s->term_tile_drag_btn_ = nullptr;
        s->term_tile_drag_key_.clear();
        s->term_tile_start_order_.clear();
        return FALSE;
      }), dctx);

      auto* cctx = new TermTileClickCtx{this, onClick};
      g_signal_connect_data(btn, "clicked", G_CALLBACK(+[](GtkWidget* w, gpointer d) {
        auto* c = static_cast<TermTileClickCtx*>(d);
        if (!c || !c->self) return;
        if (c->self->term_tile_suppress_click_) {
          c->self->term_tile_suppress_click_ = false;
          return;
        }
        if (c->fn) c->fn(w, c->self);
      }), cctx, +[](gpointer p, GClosure*) { delete static_cast<TermTileClickCtx*>(p); }, static_cast<GConnectFlags>(0));
      return btn;
    };

    for (const auto& key : term_tile_order_) {
      if (key == "exit") {
        gtk_box_pack_start(GTK_BOX(act_row),
            makeActionCard(key, "后台退出", drawIconPower, hud_.statusDanger, true, +[](GtkWidget*, gpointer d) {
              gtk_widget_destroy(static_cast<TermViewerApp*>(d)->window_);
            }), TRUE, TRUE, 0);
      } else if (key == "new_tab") {
        gtk_box_pack_start(GTK_BOX(act_row),
            makeActionCard(key, "新建标签", drawIconPlus, hud_.textPrimary, false, +[](GtkWidget*, gpointer d) {
              auto* s = static_cast<TermViewerApp*>(d);
              s->setHudOpen(false);
              s->openNewTab("");
            }), TRUE, TRUE, 0);
      } else if (key == "sync") {
        gtk_box_pack_start(GTK_BOX(act_row),
            makeActionCard(key, "同步会话", drawIconRefresh, hud_.textPrimary, false, +[](GtkWidget*, gpointer d) {
              static_cast<TermViewerApp*>(d)->client_.send_json(kMsgSyncSessions, "{\"passive\":false}");
            }), TRUE, TRUE, 0);
      }
    }
    gtk_box_pack_start(GTK_BOX(content), act_row, FALSE, FALSE, 0);

    // Quick row: Ctrl+C | 复制 | 粘贴 | 全选
    GtkWidget* qbox = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 4);
    gtk_box_set_homogeneous(GTK_BOX(qbox), TRUE);
    gtk_style_context_add_class(gtk_widget_get_style_context(qbox), "hud-pill-row");
    auto addQuick = [&](const char* lbl, void (*cb)(GtkWidget*, gpointer)) {
      GtkWidget* b = gtk_button_new_with_label(lbl);
      gtk_style_context_add_class(gtk_widget_get_style_context(b), "hud-quick-btn");
      g_signal_connect(b, "clicked", G_CALLBACK(cb), this);
      gtk_box_pack_start(GTK_BOX(qbox), b, TRUE, TRUE, 0);
    };
    addQuick("Ctrl+C", +[](GtkWidget*, gpointer d) {
      auto* s = static_cast<TermViewerApp*>(d);
      if (auto* t = s->activeTab()) s->sendTabInput(t->local_id, "\x03", 1);
      s->setHudOpen(false);
    });
    addQuick("复制", +[](GtkWidget*, gpointer d) {
      auto* s = static_cast<TermViewerApp*>(d);
      s->copySelection();
      s->setHudOpen(false);
    });
    addQuick("粘贴", +[](GtkWidget*, gpointer d) {
      auto* s = static_cast<TermViewerApp*>(d);
      s->pasteClipboard();
      s->setHudOpen(false);
    });
    addQuick("全选", +[](GtkWidget*, gpointer d) {
      auto* s = static_cast<TermViewerApp*>(d);
      if (auto* t = s->activeTab(); t && t->buffer) {
        t->buffer->selectAll();
        gtk_widget_queue_draw(s->canvas_);
      }
      s->setHudOpen(false);
    });
    gtk_box_pack_start(GTK_BOX(content), qbox, FALSE, FALSE, 0);

    // Navigation card: 显示与外观 | 账户与会话
    GtkWidget* nav = gtk_box_new(GTK_ORIENTATION_VERTICAL, 0);
    gtk_style_context_add_class(gtk_widget_get_style_context(nav), "hud-group");
    auto makeNavRow = [&](const char* title, const std::string& val,
                          void (*ico)(cairo_t*, double, double, uint32_t),
                          void (*onClick)(GtkWidget*, gpointer)) {
      GtkWidget* btn = gtk_button_new();
      gtk_style_context_add_class(gtk_widget_get_style_context(btn), "hud-nav-row");
      GtkWidget* hbox = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
      gtk_box_pack_start(GTK_BOX(hbox), makeIconWidget(16, 16, ico, &hud_.textSecondary), FALSE, FALSE, 0);
      GtkWidget* tl = gtk_label_new(title);
      gtk_style_context_add_class(gtk_widget_get_style_context(tl), "hud-row-title");
      gtk_label_set_xalign(GTK_LABEL(tl), 0.0f);
      gtk_widget_set_hexpand(tl, TRUE);
      gtk_box_pack_start(GTK_BOX(hbox), tl, TRUE, TRUE, 0);
      GtkWidget* vl = gtk_label_new((val + "  ›").c_str());
      gtk_style_context_add_class(gtk_widget_get_style_context(vl), "hud-row-val");
      gtk_label_set_ellipsize(GTK_LABEL(vl), PANGO_ELLIPSIZE_END);
      gtk_box_pack_start(GTK_BOX(hbox), vl, FALSE, FALSE, 0);
      gtk_container_add(GTK_CONTAINER(btn), hbox);
      g_signal_connect(btn, "clicked", G_CALLBACK(onClick), this);
      return btn;
    };

    std::string disp_summary = formatFontSizePt(prefs_.fontSizePt) + " · " + (scheme_ ? scheme_->name : "Campbell");
    std::string acct_summary;
    if (local_mode) {
      acct_summary = std::to_string(std::max<size_t>(1, remote_sessions_.size())) + " 个会话";
    } else if (!saved_username_.empty()) {
      acct_summary = saved_username_;
    } else if (!default_username_.empty()) {
      acct_summary = default_username_;
    } else {
      acct_summary = std::to_string(std::max<size_t>(1, remote_sessions_.size())) + " 个会话";
    }
    gtk_box_pack_start(GTK_BOX(nav), makeNavRow("显示与外观", disp_summary, drawIconMonitor, +[](GtkWidget*, gpointer d) {
      auto* s = static_cast<TermViewerApp*>(d);
      s->hud_page_ = "display";
      s->rebuildHudPanel();
    }), FALSE, FALSE, 0);
    GtkWidget* div_notify = gtk_separator_new(GTK_ORIENTATION_HORIZONTAL);
    gtk_style_context_add_class(gtk_widget_get_style_context(div_notify), "hud-divider");
    gtk_widget_set_margin_start(div_notify, 10);
    gtk_widget_set_margin_end(div_notify, 10);
    gtk_box_pack_start(GTK_BOX(nav), div_notify, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(nav), makeNavRow("通知提醒", formatNotifySummary(), drawIconBell, +[](GtkWidget*, gpointer d) {
      auto* s = static_cast<TermViewerApp*>(d);
      s->hud_page_ = "notify";
      s->rebuildHudPanel();
    }), FALSE, FALSE, 0);
    if (!local_mode) {
      std::string net_summary = route_label_.empty() ? (route_connected_ ? "已连接" : "未连接") : route_label_;
      if (rtt_ms_ > 0.0) {
        char rb[24]{};
        std::snprintf(rb, sizeof(rb), " · %.0fms", rtt_ms_);
        net_summary += rb;
      }
      GtkWidget* div_net = gtk_separator_new(GTK_ORIENTATION_HORIZONTAL);
      gtk_style_context_add_class(gtk_widget_get_style_context(div_net), "hud-divider");
      gtk_widget_set_margin_start(div_net, 10);
      gtk_widget_set_margin_end(div_net, 10);
      gtk_box_pack_start(GTK_BOX(nav), div_net, FALSE, FALSE, 0);
      gtk_box_pack_start(GTK_BOX(nav), makeNavRow("网络与线路", net_summary, drawIconNetwork, +[](GtkWidget*, gpointer d) {
        auto* s = static_cast<TermViewerApp*>(d);
        s->net_draft_dirty_ = false;
        s->net_draft_err_.clear();
        s->net_draft_mode_ = s->net_state_.transport_mode == "RELAY_ONLY" ? "RELAY_ONLY" : "P2P_FIRST";
        s->net_draft_pool_ids_ = s->net_state_.relay_pool_ids;
        s->hud_page_ = "network";
        s->rebuildHudPanel();
      }), FALSE, FALSE, 0);
    }
    GtkWidget* div = gtk_separator_new(GTK_ORIENTATION_HORIZONTAL);
    gtk_style_context_add_class(gtk_widget_get_style_context(div), "hud-divider");
    gtk_widget_set_margin_start(div, 10);
    gtk_widget_set_margin_end(div, 10);
    gtk_box_pack_start(GTK_BOX(nav), div, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(nav), makeNavRow("账户与会话", acct_summary, drawIconShield, +[](GtkWidget*, gpointer d) {
      auto* s = static_cast<TermViewerApp*>(d);
      s->client_.send_json(kMsgSyncSessions, "{\"passive\":false}");
      s->hud_page_ = "account";
      s->rebuildHudPanel();
    }), FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(content), nav, FALSE, FALSE, 0);
  }

  bool isNetRelayActive() const {
    if (net_state_.active_route.find("relay") != std::string::npos ||
        net_state_.active_route.find("RELAY") != std::string::npos) {
      return true;
    }
    return net_state_.active_route.empty() && net_state_.transport_mode == "RELAY_ONLY";
  }

  std::string computeNetStructSig() const {
    std::ostringstream oss;
    oss << (isNetRelayActive() ? "R" : "P") << "|"
        << net_state_.transport_mode << "|"
        << (net_state_.auto_switch_relay ? "1" : "0") << "|"
        << net_state_.notice << "|";
    size_t limit = std::min<size_t>(net_state_.routes.size(), 8);
    oss << limit << ":";
    for (size_t i = 0; i < limit; ++i) {
      const auto& rt = net_state_.routes[i];
      oss << rt.kind << "," << rt.addr << "," << (rt.current ? "1" : "0") << "," << (rt.reachable ? "1" : "0") << ";";
    }
    oss << "|RP:";
    for (const auto& rp : net_state_.relay_pool) {
      oss << rp.id << "," << rp.name << "," << rp.addr << ";";
    }
    return oss.str();
  }

  void updateHudNetworkLiveLabels() {
    auto setLbl = [](GtkWidget* w, const std::string& txt) {
      if (w) gtk_label_set_text(GTK_LABEL(w), txt.c_str());
    };
    auto setDangerClass = [](GtkWidget* w, bool danger) {
      if (!w) return;
      GtkStyleContext* ctx = gtk_widget_get_style_context(w);
      if (danger) {
        gtk_style_context_remove_class(ctx, "hud-metric-val");
        gtk_style_context_add_class(ctx, "hud-metric-val-danger");
      } else {
        gtk_style_context_remove_class(ctx, "hud-metric-val-danger");
        gtk_style_context_add_class(ctx, "hud-metric-val");
      }
    };
    char rtt_buf[32]{};
    char min_rtt_buf[48]{};
    char jl_buf[64]{};
    if (net_state_.rtt_ms >= 0.0) std::snprintf(rtt_buf, sizeof(rtt_buf), "%.1f ms", net_state_.rtt_ms);
    else std::snprintf(rtt_buf, sizeof(rtt_buf), "--");
    if (net_state_.min_rtt_ms >= 0.0) std::snprintf(min_rtt_buf, sizeof(min_rtt_buf), "最小 %.1f ms", net_state_.min_rtt_ms);
    else std::snprintf(min_rtt_buf, sizeof(min_rtt_buf), "最小 --");
    if (net_state_.rtt_ms >= 0.0) std::snprintf(jl_buf, sizeof(jl_buf), "%.2f%% · ±%.1f ms", net_state_.loss_pct, net_state_.jitter_ms);
    else std::snprintf(jl_buf, sizeof(jl_buf), "%.2f%% · --", net_state_.loss_pct);

    bool relay_act = isNetRelayActive();
    setLbl(net_rtt_val_, rtt_buf);
    setDangerClass(net_rtt_val_, net_state_.rtt_ms > 150.0);
    setLbl(net_rtt_sub_, min_rtt_buf);
    setLbl(net_loss_val_, jl_buf);
    setDangerClass(net_loss_val_, net_state_.loss_pct > 3.0);
    setLbl(net_loss_sub_, relay_act ? "中继通道" : "直连通道");
    setLbl(net_rx_val_, formatNetRate(net_state_.rx_bytes_per_sec));
    setLbl(net_rx_sub_, "累计 " + formatNetBytes(net_state_.total_rx_bytes));
    setLbl(net_tx_val_, formatNetRate(net_state_.tx_bytes_per_sec));
    setLbl(net_tx_sub_, "累计 " + formatNetBytes(net_state_.total_tx_bytes));

    int cols = grid_cols_;
    int rows = grid_rows_;
    if (auto* t = activeTab(); t && t->buffer) {
      cols = t->buffer->cols();
      rows = t->buffer->rows();
    }
    setLbl(net_param_val_, std::to_string(cols) + "×" + std::to_string(rows));
    setLbl(net_param_sub_, std::to_string(tabs_.size()) + " 个标签");

    std::string mode_disp = net_state_.mode_label.empty() ? (route_connected_ ? "已连接" : "未连接") : net_state_.mode_label;
    std::string active_clean = formatNetRouteAddrForDisplay(net_state_.active_addr);
    std::string peer_det = active_clean.empty() ? mode_disp : active_clean;
    setLbl(net_info_val_, formatNetElapsed(net_state_.started_at_ms) + " · " + mode_disp);
    setLbl(net_info_sub_, peer_det);

    int reach_cnt = 0;
    size_t limit = std::min<size_t>(net_state_.routes.size(), 8);
    for (size_t i = 0; i < limit; ++i) {
      const auto& rt = net_state_.routes[i];
      if (rt.reachable) ++reach_cnt;
      std::string key = rt.kind + "\t" + rt.addr;
      for (const auto& lr : net_live_routes_) {
        if (lr.key == key) {
          setLbl(lr.metric_lbl, formatNetRouteRightText(rt));
          break;
        }
      }
    }
    setLbl(net_reach_cnt_lbl_, std::to_string(reach_cnt) + " 条可达");
  }

  void buildHudNetworkPage() {
    gtk_box_pack_start(GTK_BOX(hud_body_), makeHudHeader("网络与线路", true), FALSE, FALSE, 0);

    GtkWidget* scroll = gtk_scrolled_window_new(nullptr, nullptr);
    gtk_widget_set_name(scroll, "ldq-hud-scroll");
    gtk_scrolled_window_set_policy(GTK_SCROLLED_WINDOW(scroll), GTK_POLICY_NEVER, GTK_POLICY_AUTOMATIC);
    gtk_scrolled_window_set_overlay_scrolling(GTK_SCROLLED_WINDOW(scroll), TRUE);
    gtk_scrolled_window_set_shadow_type(GTK_SCROLLED_WINDOW(scroll), GTK_SHADOW_NONE);
    int ov_h = overlay_ ? gtk_widget_get_allocated_height(overlay_) : 600;
    int max_scroll_h = std::max(220, ov_h - 86);
    gtk_scrolled_window_set_max_content_height(GTK_SCROLLED_WINDOW(scroll), max_scroll_h);
    gtk_scrolled_window_set_propagate_natural_height(GTK_SCROLLED_WINDOW(scroll), TRUE);
    hookHudScroll(scroll);
    gtk_box_pack_start(GTK_BOX(hud_body_), scroll, TRUE, TRUE, 0);

    GtkWidget* content = gtk_box_new(GTK_ORIENTATION_VERTICAL, 10);
    gtk_container_set_border_width(GTK_CONTAINER(content), 11);
    gtk_container_add(GTK_CONTAINER(scroll), content);

    // 1. Top 2 quick action buttons
    const bool relay_act = isNetRelayActive();
    const char* quick_lbl = relay_act
                                ? (net_state_.transport_mode == "P2P_FIRST" ? "切回 P2P" : "切至 P2P")
                                : "切至中继";
    const std::string quick_kind = relay_act ? "p2p" : "relay-v4";
    GtkWidget* top_btns = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
    gtk_box_set_homogeneous(GTK_BOX(top_btns), TRUE);

    GtkWidget* quick_btn = gtk_button_new_with_label(quick_lbl);
    gtk_style_context_add_class(gtk_widget_get_style_context(quick_btn), "hud-net-action-btn");
    struct QuickCtx { TermViewerApp* app; std::string kind; };
    g_signal_connect_data(quick_btn, "clicked", G_CALLBACK(+[](GtkWidget*, gpointer d) {
      auto* c = static_cast<QuickCtx*>(d);
      auto obj = ldq::json::Value::object();
      obj.objVal["kind"] = ldq::json::Value::string(c->kind);
      obj.objVal["addr"] = ldq::json::Value::string("");
      c->app->client_.send_json(kMsgSwitchRoute, ldq::json::stringify(obj));
    }), new QuickCtx{this, quick_kind}, +[](gpointer p, GClosure*) { delete static_cast<QuickCtx*>(p); }, static_cast<GConnectFlags>(0));
    gtk_box_pack_start(GTK_BOX(top_btns), quick_btn, TRUE, TRUE, 0);

    GtkWidget* recon_btn = gtk_button_new_with_label("重新连接");
    gtk_style_context_add_class(gtk_widget_get_style_context(recon_btn), "hud-net-action-btn");
    g_signal_connect(recon_btn, "clicked", G_CALLBACK(+[](GtkWidget*, gpointer d) {
      static_cast<TermViewerApp*>(d)->client_.send_json(kMsgReconnect, "{}");
    }), this);
    gtk_box_pack_start(GTK_BOX(top_btns), recon_btn, TRUE, TRUE, 0);
    gtk_box_pack_start(GTK_BOX(content), top_btns, FALSE, FALSE, 0);

    // 2. Notice banner
    if (!net_state_.notice.empty()) {
      GtkWidget* banner = gtk_label_new(net_state_.notice.c_str());
      gtk_label_set_xalign(GTK_LABEL(banner), 0.0f);
      gtk_label_set_line_wrap(GTK_LABEL(banner), TRUE);
      gtk_style_context_add_class(gtk_widget_get_style_context(banner), "hud-notice-banner");
      gtk_box_pack_start(GTK_BOX(content), banner, FALSE, FALSE, 0);
    }

    // 3. Real-time metrics 2x3 grid
    GtkWidget* sec_lbl = gtk_label_new("实时连接状态");
    gtk_style_context_add_class(gtk_widget_get_style_context(sec_lbl), "hud-net-section-title");
    gtk_label_set_xalign(GTK_LABEL(sec_lbl), 0.0f);
    gtk_box_pack_start(GTK_BOX(content), sec_lbl, FALSE, FALSE, 0);

    GtkWidget* grid = gtk_grid_new();
    gtk_grid_set_row_spacing(GTK_GRID(grid), 7);
    gtk_grid_set_column_spacing(GTK_GRID(grid), 7);
    gtk_grid_set_column_homogeneous(GTK_GRID(grid), TRUE);
    auto addMetric = [&](int col, int row, const char* title, GtkWidget*& val_lbl, GtkWidget*& sub_lbl) {
      GtkWidget* box = gtk_box_new(GTK_ORIENTATION_VERTICAL, 2);
      gtk_style_context_add_class(gtk_widget_get_style_context(box), "hud-metric-card");
      GtkWidget* t = gtk_label_new(title);
      gtk_label_set_xalign(GTK_LABEL(t), 0.0f);
      gtk_style_context_add_class(gtk_widget_get_style_context(t), "hud-metric-lbl");
      val_lbl = gtk_label_new("--");
      gtk_label_set_xalign(GTK_LABEL(val_lbl), 0.0f);
      gtk_label_set_ellipsize(GTK_LABEL(val_lbl), PANGO_ELLIPSIZE_END);
      gtk_style_context_add_class(gtk_widget_get_style_context(val_lbl), "hud-metric-val");
      sub_lbl = gtk_label_new("--");
      gtk_label_set_xalign(GTK_LABEL(sub_lbl), 0.0f);
      gtk_label_set_ellipsize(GTK_LABEL(sub_lbl), PANGO_ELLIPSIZE_END);
      gtk_style_context_add_class(gtk_widget_get_style_context(sub_lbl), "hud-metric-sub");
      gtk_box_pack_start(GTK_BOX(box), t, FALSE, FALSE, 0);
      gtk_box_pack_start(GTK_BOX(box), val_lbl, FALSE, FALSE, 0);
      gtk_box_pack_start(GTK_BOX(box), sub_lbl, FALSE, FALSE, 0);
      gtk_grid_attach(GTK_GRID(grid), box, col, row, 1, 1);
    };
    addMetric(0, 0, "网络延迟", net_rtt_val_, net_rtt_sub_);
    addMetric(1, 0, "抖动丢包", net_loss_val_, net_loss_sub_);
    addMetric(0, 1, "实时下载", net_rx_val_, net_rx_sub_);
    addMetric(1, 1, "实时上行", net_tx_val_, net_tx_sub_);
    addMetric(0, 2, "终端参数", net_param_val_, net_param_sub_);
    addMetric(1, 2, "连接信息", net_info_val_, net_info_sub_);
    gtk_box_pack_start(GTK_BOX(content), grid, FALSE, FALSE, 0);

    // 4. Route Quality Monitor card
    size_t route_limit = std::min<size_t>(net_state_.routes.size(), 8);
    if (route_limit > 0) {
      GtkWidget* rt_card = gtk_box_new(GTK_ORIENTATION_VERTICAL, 5);
      gtk_style_context_add_class(gtk_widget_get_style_context(rt_card), "hud-net-card");

      GtkWidget* hdr_row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
      GtkWidget* rt_title = gtk_label_new("线路质量监测");
      gtk_label_set_xalign(GTK_LABEL(rt_title), 0.0f);
      gtk_style_context_add_class(gtk_widget_get_style_context(rt_title), "hud-metric-lbl");
      gtk_box_pack_start(GTK_BOX(hdr_row), rt_title, TRUE, TRUE, 0);
      net_reach_cnt_lbl_ = gtk_label_new("0 条可达");
      gtk_style_context_add_class(gtk_widget_get_style_context(net_reach_cnt_lbl_), "hud-metric-sub");
      gtk_box_pack_end(GTK_BOX(hdr_row), net_reach_cnt_lbl_, FALSE, FALSE, 0);
      gtk_box_pack_start(GTK_BOX(rt_card), hdr_row, FALSE, FALSE, 2);

      struct RouteClickCtx { TermViewerApp* app; std::string kind; std::string addr; };
      for (size_t i = 0; i < route_limit; ++i) {
        const auto& rt = net_state_.routes[i];
        GtkWidget* btn = gtk_button_new();
        gtk_style_context_add_class(gtk_widget_get_style_context(btn),
                                    rt.current ? "hud-route-active" : "hud-route-row");
        gtk_widget_set_sensitive(btn, (!rt.current && rt.reachable) ? TRUE : FALSE);

        GtkWidget* row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
        uint32_t dot_col = rt.current ? hud_.statusSuccess : (rt.reachable ? hud_.textMuted : hud_.statusDanger);
        GtkWidget* dot = makeNetDotWidget(dot_col);
        gtk_box_pack_start(GTK_BOX(row), dot, FALSE, FALSE, 0);

        std::string title_txt = rt.label.empty() ? rt.kind : rt.label;
        std::string display_node = formatNetRouteNodeDisplay(rt);
        if (!display_node.empty()) title_txt += " · " + display_node;
        GtkWidget* t_lbl = gtk_label_new(title_txt.c_str());
        gtk_label_set_xalign(GTK_LABEL(t_lbl), 0.0f);
        gtk_label_set_ellipsize(GTK_LABEL(t_lbl), PANGO_ELLIPSIZE_END);
        gtk_widget_set_hexpand(t_lbl, TRUE);
        gtk_style_context_add_class(gtk_widget_get_style_context(t_lbl),
                                    rt.current ? "hud-route-title-act"
                                               : (rt.reachable ? "hud-route-title-std" : "hud-route-title-off"));
        gtk_box_pack_start(GTK_BOX(row), t_lbl, TRUE, TRUE, 0);

        GtkWidget* m_lbl = gtk_label_new(formatNetRouteRightText(rt).c_str());
        gtk_style_context_add_class(gtk_widget_get_style_context(m_lbl),
                                    rt.current ? "hud-route-met-act" : "hud-route-met-std");
        gtk_box_pack_end(GTK_BOX(row), m_lbl, FALSE, FALSE, 0);
        gtk_container_add(GTK_CONTAINER(btn), row);

        net_live_routes_.push_back({rt.kind + "\t" + rt.addr, m_lbl, dot});

        if (!rt.current && rt.reachable) {
          g_signal_connect_data(btn, "clicked", G_CALLBACK(+[](GtkWidget*, gpointer d) {
            auto* c = static_cast<RouteClickCtx*>(d);
            auto obj = ldq::json::Value::object();
            obj.objVal["kind"] = ldq::json::Value::string(c->kind);
            obj.objVal["addr"] = ldq::json::Value::string(c->addr);
            c->app->client_.send_json(kMsgSwitchRoute, ldq::json::stringify(obj));
          }), new RouteClickCtx{this, rt.kind, rt.addr}, +[](gpointer p, GClosure*) { delete static_cast<RouteClickCtx*>(p); }, static_cast<GConnectFlags>(0));
        }
        gtk_box_pack_start(GTK_BOX(rt_card), btn, FALSE, FALSE, 0);
      }
      gtk_box_pack_start(GTK_BOX(content), rt_card, FALSE, FALSE, 0);
    }

    updateHudNetworkLiveLabels();
    net_struct_sig_ = computeNetStructSig();

    // 5. Collapsible Protocol & Transport card
    if (!net_draft_dirty_) {
      net_draft_mode_ = net_state_.transport_mode == "RELAY_ONLY" ? "RELAY_ONLY" : "P2P_FIRST";
      net_draft_pool_ids_ = net_state_.relay_pool_ids;
    }
    const bool is_relay_draft = (net_draft_mode_ == "RELAY_ONLY");

    GtkWidget* ch_card = gtk_box_new(GTK_ORIENTATION_VERTICAL, 0);
    gtk_style_context_add_class(gtk_widget_get_style_context(ch_card), "hud-net-card-flush");

    GtkWidget* hdr_btn = gtk_button_new();
    gtk_style_context_add_class(gtk_widget_get_style_context(hdr_btn), "hud-expand-hdr");
    GtkWidget* hdr_hbox = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
    GtkWidget* ch_title = gtk_label_new("协议与通道参数");
    gtk_label_set_xalign(GTK_LABEL(ch_title), 0.0f);
    gtk_style_context_add_class(gtk_widget_get_style_context(ch_title), "hud-row-title");
    gtk_box_pack_start(GTK_BOX(hdr_hbox), ch_title, TRUE, TRUE, 0);
    GtkWidget* ch_sum = gtk_label_new(is_relay_draft ? "终端模式 · 中继" : "终端模式 · P2P");
    gtk_style_context_add_class(gtk_widget_get_style_context(ch_sum), "hud-row-val");
    gtk_box_pack_end(GTK_BOX(hdr_hbox), makeIconWidget(12, 12, net_proto_expanded_ ? drawIconChevronDown : +[](cairo_t* cr, double w, double h, uint32_t fg) {
      drawIconChevron(cr, w, h, fg, false);
    }, &hud_.textMuted), FALSE, FALSE, 0);
    gtk_box_pack_end(GTK_BOX(hdr_hbox), ch_sum, FALSE, FALSE, 0);
    gtk_container_add(GTK_CONTAINER(hdr_btn), hdr_hbox);
    g_signal_connect(hdr_btn, "clicked", G_CALLBACK(+[](GtkWidget*, gpointer d) {
      auto* s = static_cast<TermViewerApp*>(d);
      s->net_proto_expanded_ = !s->net_proto_expanded_;
      s->rebuildHudPanel();
    }), this);
    gtk_box_pack_start(GTK_BOX(ch_card), hdr_btn, FALSE, FALSE, 0);

    if (net_proto_expanded_) {
      GtkWidget* div_p = gtk_separator_new(GTK_ORIENTATION_HORIZONTAL);
      gtk_style_context_add_class(gtk_widget_get_style_context(div_p), "hud-divider");
      gtk_widget_set_margin_start(div_p, 11);
      gtk_widget_set_margin_end(div_p, 11);
      gtk_box_pack_start(GTK_BOX(ch_card), div_p, FALSE, FALSE, 0);

      GtkWidget* body = gtk_box_new(GTK_ORIENTATION_VERTICAL, 8);
      gtk_container_set_border_width(GTK_CONTAINER(body), 11);

      // Segmented mode toggle: UDP P2P | 服务器中继
      gtk_box_pack_start(GTK_BOX(body),
          makeSegmentedControl({{"P2P_FIRST", "UDP P2P"}, {"RELAY_ONLY", "服务器中继"}}, net_draft_mode_,
              +[](TermViewerApp* s, const std::string& val) {
                s->net_draft_dirty_ = true;
                s->net_draft_mode_ = val;
                s->net_draft_err_.clear();
                s->rebuildHudPanel();
              }), FALSE, FALSE, 0);

      if (!is_relay_draft) {
        GtkWidget* as_row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
        GtkWidget* as_col = gtk_box_new(GTK_ORIENTATION_VERTICAL, 1);
        GtkWidget* as_t = gtk_label_new("卡顿时自动切中继");
        gtk_label_set_xalign(GTK_LABEL(as_t), 0.0f);
        gtk_style_context_add_class(gtk_widget_get_style_context(as_t), "hud-row-title");
        GtkWidget* as_sub = gtk_label_new("关闭后锁定 P2P 直连");
        gtk_label_set_xalign(GTK_LABEL(as_sub), 0.0f);
        gtk_style_context_add_class(gtk_widget_get_style_context(as_sub), "hud-hint-lbl");
        gtk_box_pack_start(GTK_BOX(as_col), as_t, FALSE, FALSE, 0);
        gtk_box_pack_start(GTK_BOX(as_col), as_sub, FALSE, FALSE, 0);
        gtk_box_pack_start(GTK_BOX(as_row), as_col, TRUE, TRUE, 0);

        GtkWidget* sw = gtk_switch_new();
        gtk_widget_set_name(sw, "ldq-hud-switch");
        gtk_widget_set_valign(sw, GTK_ALIGN_CENTER);
        gtk_switch_set_active(GTK_SWITCH(sw), net_state_.auto_switch_relay ? TRUE : FALSE);
        g_signal_connect(sw, "notify::active", G_CALLBACK(+[](GtkSwitch* w, GParamSpec*, gpointer d) {
          auto* s = static_cast<TermViewerApp*>(d);
          bool next_val = (gtk_switch_get_active(w) != FALSE);
          if (next_val == s->net_state_.auto_switch_relay) return;
          s->net_state_.auto_switch_relay = next_val;
          s->net_struct_sig_ = s->computeNetStructSig();
          auto obj = ldq::json::Value::object();
          obj.objVal["autoSwitchRelay"] = ldq::json::Value::boolean(next_val);
          obj.objVal["reconnectNow"] = ldq::json::Value::boolean(false);
          s->client_.send_json(kMsgApplyNetCfg, ldq::json::stringify(obj));
        }), this);
        gtk_box_pack_end(GTK_BOX(as_row), sw, FALSE, FALSE, 0);
        gtk_box_pack_start(GTK_BOX(body), as_row, FALSE, FALSE, 0);
      }

      if (!net_state_.relay_pool.empty()) {
        GtkWidget* rp_hdr = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
        GtkWidget* rp_t = gtk_label_new("中转节点");
        gtk_label_set_xalign(GTK_LABEL(rp_t), 0.0f);
        gtk_style_context_add_class(gtk_widget_get_style_context(rp_t), "hud-section-lbl");
        gtk_box_pack_start(GTK_BOX(rp_hdr), rp_t, TRUE, TRUE, 0);
        std::string cnt_str = "已选 " + std::to_string(net_draft_pool_ids_.size()) + "/" + std::to_string(net_state_.relay_pool.size());
        GtkWidget* rp_cnt = gtk_label_new(cnt_str.c_str());
        gtk_style_context_add_class(gtk_widget_get_style_context(rp_cnt), "hud-metric-sub");
        gtk_box_pack_end(GTK_BOX(rp_hdr), rp_cnt, FALSE, FALSE, 0);
        gtk_box_pack_start(GTK_BOX(body), rp_hdr, FALSE, FALSE, 0);

        GtkWidget* rp_sub = gtk_label_new(is_relay_draft
                                              ? "中继模式需至少选择一个节点"
                                              : "可全不选以仅局域网直连（需已配对）");
        gtk_label_set_xalign(GTK_LABEL(rp_sub), 0.0f);
        gtk_style_context_add_class(gtk_widget_get_style_context(rp_sub), "hud-hint-lbl");
        gtk_box_pack_start(GTK_BOX(body), rp_sub, FALSE, FALSE, 0);

        // Wrap multi-select relay chips (matching hud_panel.cpp .ldq-relay-chip: white/elev + border + green ✓)
        const int max_row_w = kHudWidth - 48;
        GtkWidget* chips_col = gtk_box_new(GTK_ORIENTATION_VERTICAL, 6);
        GtkWidget* cur_row = nullptr;
        int cur_w = 0;
        struct ChipCtx { TermViewerApp* app; std::string id; };
        for (const auto& entry : net_state_.relay_pool) {
          std::string lbl = !entry.name.empty() ? entry.name : entry.addr;
          int cw = estimateNetChipWidth(lbl);
          if (!cur_row || (cur_w > 0 && cur_w + 6 + cw > max_row_w)) {
            cur_row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
            gtk_box_pack_start(GTK_BOX(chips_col), cur_row, FALSE, FALSE, 0);
            cur_w = 0;
          }
          bool sel = std::find(net_draft_pool_ids_.begin(), net_draft_pool_ids_.end(), entry.id) != net_draft_pool_ids_.end();
          GtkWidget* cbtn = gtk_button_new();
          gtk_style_context_add_class(gtk_widget_get_style_context(cbtn),
                                      sel ? "hud-net-chip-active" : "hud-net-chip");
          GtkWidget* chbox = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 4);
          GtkWidget* mark = gtk_label_new(sel ? "✓" : "+");
          gtk_style_context_add_class(gtk_widget_get_style_context(mark),
                                      sel ? "hud-relay-check" : "hud-relay-plus");
          GtkWidget* nlbl = gtk_label_new(lbl.c_str());
          gtk_box_pack_start(GTK_BOX(chbox), mark, FALSE, FALSE, 0);
          gtk_box_pack_start(GTK_BOX(chbox), nlbl, FALSE, FALSE, 0);
          gtk_container_add(GTK_CONTAINER(cbtn), chbox);
          g_signal_connect_data(cbtn, "clicked", G_CALLBACK(+[](GtkWidget*, gpointer d) {
            auto* c = static_cast<ChipCtx*>(d);
            auto* s = c->app;
            s->net_draft_dirty_ = true;
            s->net_draft_err_.clear();
            auto it = std::find(s->net_draft_pool_ids_.begin(), s->net_draft_pool_ids_.end(), c->id);
            if (it != s->net_draft_pool_ids_.end()) s->net_draft_pool_ids_.erase(it);
            else s->net_draft_pool_ids_.push_back(c->id);
            s->rebuildHudPanel();
          }), new ChipCtx{this, entry.id}, +[](gpointer p, GClosure*) { delete static_cast<ChipCtx*>(p); }, static_cast<GConnectFlags>(0));
          gtk_box_pack_start(GTK_BOX(cur_row), cbtn, FALSE, FALSE, 0);
          cur_w += (cur_w > 0 ? 6 : 0) + cw;
        }
        gtk_box_pack_start(GTK_BOX(body), chips_col, FALSE, FALSE, 0);
      }

      if (!net_draft_err_.empty()) {
        GtkWidget* err_lbl = gtk_label_new(net_draft_err_.c_str());
        gtk_label_set_line_wrap(GTK_LABEL(err_lbl), TRUE);
        gtk_label_set_xalign(GTK_LABEL(err_lbl), 0.0f);
        gtk_style_context_add_class(gtk_widget_get_style_context(err_lbl), "hud-warn-lbl");
        gtk_box_pack_start(GTK_BOX(body), err_lbl, FALSE, FALSE, 0);
      }

      bool actually_dirty = net_draft_dirty_ &&
                            ((net_draft_mode_ != (net_state_.transport_mode == "RELAY_ONLY" ? "RELAY_ONLY" : "P2P_FIRST")) ||
                             (net_draft_pool_ids_ != net_state_.relay_pool_ids));
      if (actually_dirty) {
        GtkWidget* div_a = gtk_separator_new(GTK_ORIENTATION_HORIZONTAL);
        gtk_style_context_add_class(gtk_widget_get_style_context(div_a), "hud-divider");
        gtk_box_pack_start(GTK_BOX(body), div_a, FALSE, FALSE, 2);

        GtkWidget* act_row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
        GtkWidget* cancel_btn = gtk_button_new_with_label("还原");
        gtk_style_context_add_class(gtk_widget_get_style_context(cancel_btn), "hud-net-action-btn");
        g_signal_connect(cancel_btn, "clicked", G_CALLBACK(+[](GtkWidget*, gpointer d) {
          auto* s = static_cast<TermViewerApp*>(d);
          s->net_draft_dirty_ = false;
          s->net_draft_err_.clear();
          s->net_draft_mode_ = s->net_state_.transport_mode == "RELAY_ONLY" ? "RELAY_ONLY" : "P2P_FIRST";
          s->net_draft_pool_ids_ = s->net_state_.relay_pool_ids;
          s->rebuildHudPanel();
        }), this);
        gtk_box_pack_start(GTK_BOX(act_row), cancel_btn, TRUE, TRUE, 0);

        GtkWidget* apply_btn = gtk_button_new_with_label("应用并重连");
        gtk_style_context_add_class(gtk_widget_get_style_context(apply_btn), "hud-primary-btn");
        g_signal_connect(apply_btn, "clicked", G_CALLBACK(+[](GtkWidget*, gpointer d) {
          auto* s = static_cast<TermViewerApp*>(d);
          bool has_legacy = !s->net_state_.tunnel_server.empty();
          if (s->net_draft_pool_ids_.empty() && !has_legacy) {
            if (s->net_draft_mode_ == "RELAY_ONLY") {
              s->net_draft_err_ = "当前为「中继模式」，请至少选择一个中转节点";
              s->rebuildHudPanel();
              return;
            }
            if (!s->net_state_.has_tunnel_token) {
              s->net_draft_err_ = "未配对主机请至少选择一个中转节点";
              s->rebuildHudPanel();
              return;
            }
          }
          auto obj = ldq::json::Value::object();
          obj.objVal["transportMode"] = ldq::json::Value::string(s->net_draft_mode_);
          auto arr = ldq::json::Value::array();
          for (const auto& id : s->net_draft_pool_ids_) arr.arrVal.push_back(ldq::json::Value::string(id));
          obj.objVal["relayPoolIds"] = arr;
          obj.objVal["reconnectNow"] = ldq::json::Value::boolean(true);
          s->client_.send_json(kMsgApplyNetCfg, ldq::json::stringify(obj));
          s->net_draft_dirty_ = false;
          s->net_draft_err_.clear();
          s->rebuildHudPanel();
        }), this);
        gtk_box_pack_start(GTK_BOX(act_row), apply_btn, TRUE, TRUE, 0);
        gtk_box_pack_start(GTK_BOX(body), act_row, FALSE, FALSE, 0);
      }

      gtk_box_pack_start(GTK_BOX(ch_card), body, FALSE, FALSE, 0);
    }

    gtk_box_pack_start(GTK_BOX(content), ch_card, FALSE, FALSE, 0);
  }

  void buildHudDisplayPage() {
    gtk_box_pack_start(GTK_BOX(hud_body_), makeHudHeader("显示与外观", true), FALSE, FALSE, 0);

    GtkWidget* scroll = gtk_scrolled_window_new(nullptr, nullptr);
    gtk_widget_set_name(scroll, "ldq-hud-scroll");
    gtk_scrolled_window_set_policy(GTK_SCROLLED_WINDOW(scroll), GTK_POLICY_NEVER, GTK_POLICY_AUTOMATIC);
    gtk_scrolled_window_set_overlay_scrolling(GTK_SCROLLED_WINDOW(scroll), TRUE);
    gtk_scrolled_window_set_shadow_type(GTK_SCROLLED_WINDOW(scroll), GTK_SHADOW_NONE);
    int ov_h = overlay_ ? gtk_widget_get_allocated_height(overlay_) : 600;
    int max_scroll_h = std::max(180, ov_h - 86);
    gtk_scrolled_window_set_max_content_height(GTK_SCROLLED_WINDOW(scroll), max_scroll_h);
    gtk_scrolled_window_set_propagate_natural_height(GTK_SCROLLED_WINDOW(scroll), TRUE);
    hookHudScroll(scroll);
    gtk_box_pack_start(GTK_BOX(hud_body_), scroll, TRUE, TRUE, 0);

    GtkWidget* outer = gtk_box_new(GTK_ORIENTATION_VERTICAL, 8);
    gtk_container_set_border_width(GTK_CONTAINER(outer), 10);
    gtk_container_add(GTK_CONTAINER(scroll), outer);

    auto addHairline = [&](GtkWidget* parent) {
      GtkWidget* div = gtk_separator_new(GTK_ORIENTATION_HORIZONTAL);
      gtk_style_context_add_class(gtk_widget_get_style_context(div), "hud-divider");
      gtk_box_pack_start(GTK_BOX(parent), div, FALSE, FALSE, 0);
    };

    // Card 1: 字体与光标 (exact order matching Windows/macOS TermHudOverlay.swift)
    // NOTE: In GTK3, gtk_container_set_border_width() adds OUTER margin outside CSS borders.
    // Use .hud-group-pad CSS padding instead so children sit cleanly inside the rounded border.
    GtkWidget* card1 = gtk_box_new(GTK_ORIENTATION_VERTICAL, 7);
    gtk_style_context_add_class(gtk_widget_get_style_context(card1), "hud-group");
    gtk_style_context_add_class(gtk_widget_get_style_context(card1), "hud-group-pad");
    GtkWidget* lbl1 = gtk_label_new("字体与光标");
    gtk_style_context_add_class(gtk_widget_get_style_context(lbl1), "hud-section-lbl");
    gtk_label_set_xalign(GTK_LABEL(lbl1), 0.0f);
    gtk_box_pack_start(GTK_BOX(card1), lbl1, FALSE, FALSE, 0);

    // Font size row + slider
    GtkWidget* fs_row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 5);
    GtkWidget* fs_lbl = gtk_label_new("终端字号");
    gtk_style_context_add_class(gtk_widget_get_style_context(fs_lbl), "hud-row-title");
    gtk_label_set_xalign(GTK_LABEL(fs_lbl), 0.0f);
    gtk_widget_set_hexpand(fs_lbl, TRUE);
    GtkWidget* btn_am = gtk_button_new_with_label("A-");
    gtk_style_context_add_class(gtk_widget_get_style_context(btn_am), "hud-step-btn");
    GtkWidget* val_fs = gtk_label_new(formatFontSizePt(prefs_.fontSizePt).c_str());
    gtk_style_context_add_class(gtk_widget_get_style_context(val_fs), "hud-row-val");
    gtk_widget_set_size_request(val_fs, 44, -1);
    GtkWidget* btn_ap = gtk_button_new_with_label("A+");
    gtk_style_context_add_class(gtk_widget_get_style_context(btn_ap), "hud-step-btn");
    g_signal_connect(btn_am, "clicked", G_CALLBACK(+[](GtkWidget*, gpointer d) { static_cast<TermViewerApp*>(d)->adjustFontSize(-0.5); }), this);
    g_signal_connect(btn_ap, "clicked", G_CALLBACK(+[](GtkWidget*, gpointer d) { static_cast<TermViewerApp*>(d)->adjustFontSize(0.5); }), this);
    gtk_box_pack_start(GTK_BOX(fs_row), fs_lbl, TRUE, TRUE, 0);
    gtk_box_pack_start(GTK_BOX(fs_row), btn_am, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(fs_row), val_fs, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(fs_row), btn_ap, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(card1), fs_row, FALSE, FALSE, 0);

    GtkWidget* scale = gtk_scale_new_with_range(GTK_ORIENTATION_HORIZONTAL, 5.0, 24.0, 0.5);
    gtk_widget_set_name(scale, "ldq-hud-scale");
    gtk_scale_set_draw_value(GTK_SCALE(scale), FALSE);
    updating_font_slider_ = true;
    gtk_range_set_value(GTK_RANGE(scale), prefs_.fontSizePt);
    updating_font_slider_ = false;
    g_signal_connect(scale, "value-changed", G_CALLBACK(+[](GtkRange* r, gpointer d) {
      auto* s = static_cast<TermViewerApp*>(d);
      if (s->updating_font_slider_) return;
      double next = clampSnapFontSizePt(gtk_range_get_value(r));
      if (std::abs(next - s->prefs_.fontSizePt) > 0.01) {
        s->prefs_.fontSizePt = next;
        saveTermPrefs(s->prefs_);
        s->updateFontMetrics();
        s->rebuildHudPanel();
      }
    }), this);
    gtk_box_pack_start(GTK_BOX(card1), scale, FALSE, FALSE, 0);
    addHairline(card1);

    auto addStepperRow = [&](const char* title, const std::string& val,
                             void (*onMinus)(GtkWidget*, gpointer),
                             void (*onPlus)(GtkWidget*, gpointer)) {
      GtkWidget* r = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 5);
      GtkWidget* t = gtk_label_new(title);
      gtk_style_context_add_class(gtk_widget_get_style_context(t), "hud-row-title");
      gtk_label_set_xalign(GTK_LABEL(t), 0.0f);
      gtk_widget_set_hexpand(t, TRUE);
      GtkWidget* bm = gtk_button_new_with_label("−");
      gtk_style_context_add_class(gtk_widget_get_style_context(bm), "hud-step-btn");
      GtkWidget* vl = gtk_label_new(val.c_str());
      gtk_style_context_add_class(gtk_widget_get_style_context(vl), "hud-row-val");
      gtk_widget_set_size_request(vl, 44, -1);
      GtkWidget* bp = gtk_button_new_with_label("+");
      gtk_style_context_add_class(gtk_widget_get_style_context(bp), "hud-step-btn");
      g_signal_connect(bm, "clicked", G_CALLBACK(onMinus), this);
      g_signal_connect(bp, "clicked", G_CALLBACK(onPlus), this);
      gtk_box_pack_start(GTK_BOX(r), t, TRUE, TRUE, 0);
      gtk_box_pack_start(GTK_BOX(r), bm, FALSE, FALSE, 0);
      gtk_box_pack_start(GTK_BOX(r), vl, FALSE, FALSE, 0);
      gtk_box_pack_start(GTK_BOX(r), bp, FALSE, FALSE, 0);
      gtk_box_pack_start(GTK_BOX(card1), r, FALSE, FALSE, 0);
    };
    addStepperRow("行高", formatLineHeight(prefs_.lineHeight),
        +[](GtkWidget*, gpointer d) {
          auto* s = static_cast<TermViewerApp*>(d);
          s->prefs_.lineHeight = (s->prefs_.lineHeight <= 0.01) ? 1.15 : ((s->prefs_.lineHeight <= 0.92) ? 0.0 : clampSnapLineHeight(s->prefs_.lineHeight - 0.05));
          saveTermPrefs(s->prefs_); s->updateFontMetrics(); s->rebuildHudPanel();
        },
        +[](GtkWidget*, gpointer d) {
          auto* s = static_cast<TermViewerApp*>(d);
          s->prefs_.lineHeight = (s->prefs_.lineHeight <= 0.01) ? 1.20 : clampSnapLineHeight(s->prefs_.lineHeight + 0.05);
          saveTermPrefs(s->prefs_); s->updateFontMetrics(); s->rebuildHudPanel();
        });
    addHairline(card1);
    addStepperRow("单元格宽度", formatCellWidth(prefs_.cellWidth),
        +[](GtkWidget*, gpointer d) {
          auto* s = static_cast<TermViewerApp*>(d);
          s->prefs_.cellWidth = (s->prefs_.cellWidth <= 0.01) ? 0.58 : ((s->prefs_.cellWidth <= 0.48) ? 0.0 : clampSnapCellWidth(s->prefs_.cellWidth - 0.02));
          saveTermPrefs(s->prefs_); s->updateFontMetrics(); s->rebuildHudPanel();
        },
        +[](GtkWidget*, gpointer d) {
          auto* s = static_cast<TermViewerApp*>(d);
          s->prefs_.cellWidth = (s->prefs_.cellWidth <= 0.01) ? 0.60 : clampSnapCellWidth(s->prefs_.cellWidth + 0.02);
          saveTermPrefs(s->prefs_); s->updateFontMetrics(); s->rebuildHudPanel();
        });
    addHairline(card1);

    auto addPickerRow = [&](const char* title, const std::string& val, void (*onClick)(GtkWidget*, gpointer)) {
      GtkWidget* btn = gtk_button_new();
      gtk_style_context_add_class(gtk_widget_get_style_context(btn), "hud-inline-picker");
      GtkWidget* h = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 4);
      GtkWidget* tl = gtk_label_new(title);
      gtk_style_context_add_class(gtk_widget_get_style_context(tl), "hud-row-title");
      gtk_label_set_xalign(GTK_LABEL(tl), 0.0f);
      gtk_box_pack_start(GTK_BOX(h), tl, FALSE, FALSE, 0);
      GtkWidget* vl = gtk_label_new(val.c_str());
      gtk_style_context_add_class(gtk_widget_get_style_context(vl), "hud-row-val");
      gtk_label_set_xalign(GTK_LABEL(vl), 1.0f);
      gtk_label_set_ellipsize(GTK_LABEL(vl), PANGO_ELLIPSIZE_END);
      gtk_widget_set_hexpand(vl, TRUE);
      gtk_box_pack_start(GTK_BOX(h), vl, TRUE, TRUE, 4);
      auto chevCb = +[](GtkWidget* w, cairo_t* cr, gpointer d) -> gboolean {
        drawIconChevron(cr, gtk_widget_get_allocated_width(w), gtk_widget_get_allocated_height(w),
                        static_cast<TermViewerApp*>(d)->hud_.textMuted, false);
        return FALSE;
      };
      GtkWidget* chev = gtk_drawing_area_new();
      gtk_widget_set_size_request(chev, 10, 14);
      g_signal_connect(chev, "draw", G_CALLBACK(chevCb), this);
      gtk_box_pack_start(GTK_BOX(h), chev, FALSE, FALSE, 0);
      gtk_container_add(GTK_CONTAINER(btn), h);
      g_signal_connect(btn, "clicked", G_CALLBACK(onClick), this);
      gtk_box_pack_start(GTK_BOX(card1), btn, FALSE, FALSE, 0);
    };

    std::string latin_disp = prefs_.termFontLatin.empty()
                                 ? ("自动 (" + resolvedLatinFontName() + ")")
                                 : prefs_.termFontLatin;
    std::string cjk_disp = prefs_.termFontCjk.empty()
                               ? "自动（默认）"
                               : prefs_.termFontCjk;
    addPickerRow("英文字体", latin_disp, &TermViewerApp::onLatinFontMenuClicked);
    addHairline(card1);
    addPickerRow("中文字体", cjk_disp, &TermViewerApp::onCjkFontMenuClicked);
    addHairline(card1);

    // Cursor style 3-segment toggle: 竖线 | 方块 | 下划线
    GtkWidget* cs_lbl = gtk_label_new("光标样式");
    gtk_style_context_add_class(gtk_widget_get_style_context(cs_lbl), "hud-section-lbl");
    gtk_label_set_xalign(GTK_LABEL(cs_lbl), 0.0f);
    gtk_box_pack_start(GTK_BOX(card1), cs_lbl, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(card1),
        makeSegmentedControl({{"bar", "竖线"}, {"block", "方块"}, {"underline", "下划线"}}, prefs_.cursorStyle,
            +[](TermViewerApp* s, const std::string& val) {
              s->prefs_.cursorStyle = val;
              saveTermPrefs(s->prefs_);
              if (s->canvas_) gtk_widget_queue_draw(s->canvas_);
              s->rebuildHudPanel();
            }), FALSE, FALSE, 0);

    // Auto-copy selection switch
    GtkWidget* ac_row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
    gtk_widget_set_margin_top(ac_row, 2);
    GtkWidget* ac_lbl = gtk_label_new("选中文本时复制");
    gtk_style_context_add_class(gtk_widget_get_style_context(ac_lbl), "hud-row-title");
    gtk_label_set_xalign(GTK_LABEL(ac_lbl), 0.0f);
    gtk_widget_set_hexpand(ac_lbl, TRUE);
    GtkWidget* sw = gtk_switch_new();
    gtk_widget_set_name(sw, "ldq-hud-switch");
    gtk_widget_set_valign(sw, GTK_ALIGN_CENTER);
    gtk_switch_set_active(GTK_SWITCH(sw), prefs_.autoCopySelection ? TRUE : FALSE);
    g_signal_connect(sw, "notify::active", G_CALLBACK(+[](GtkSwitch* w, GParamSpec*, gpointer d) {
      auto* s = static_cast<TermViewerApp*>(d);
      s->prefs_.autoCopySelection = (gtk_switch_get_active(w) != FALSE);
      saveTermPrefs(s->prefs_);
    }), this);
    gtk_box_pack_start(GTK_BOX(ac_row), ac_lbl, TRUE, TRUE, 0);
    gtk_box_pack_start(GTK_BOX(ac_row), sw, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(card1), ac_row, FALSE, FALSE, 0);

    addHairline(card1);
    // Inline command history suggestion switch (Bash/Zsh/CMD, yields to pwsh/fish)
    GtkWidget* sug_row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
    gtk_widget_set_margin_top(sug_row, 2);
    GtkWidget* sug_vbox = gtk_box_new(GTK_ORIENTATION_VERTICAL, 1);
    GtkWidget* sug_lbl = gtk_label_new("命令历史预测");
    gtk_style_context_add_class(gtk_widget_get_style_context(sug_lbl), "hud-row-title");
    gtk_label_set_xalign(GTK_LABEL(sug_lbl), 0.0f);
    GtkWidget* sug_sub = gtk_label_new("→ 补全，Ctrl+→ 逐词补全");
    gtk_style_context_add_class(gtk_widget_get_style_context(sug_sub), "hud-hint-lbl");
    gtk_label_set_xalign(GTK_LABEL(sug_sub), 0.0f);
    gtk_box_pack_start(GTK_BOX(sug_vbox), sug_lbl, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(sug_vbox), sug_sub, FALSE, FALSE, 0);
    GtkWidget* sug_sw = gtk_switch_new();
    gtk_widget_set_name(sug_sw, "ldq-hud-switch");
    gtk_widget_set_valign(sug_sw, GTK_ALIGN_CENTER);
    gtk_switch_set_active(GTK_SWITCH(sug_sw), prefs_.inlineSuggestEnabled ? TRUE : FALSE);
    g_signal_connect(sug_sw, "notify::active", G_CALLBACK(+[](GtkSwitch* w, GParamSpec*, gpointer d) {
      auto* s = static_cast<TermViewerApp*>(d);
      s->prefs_.inlineSuggestEnabled = (gtk_switch_get_active(w) != FALSE);
      saveTermPrefs(s->prefs_);
      if (s->canvas_) gtk_widget_queue_draw(s->canvas_);
    }), this);
    gtk_box_pack_start(GTK_BOX(sug_row), sug_vbox, TRUE, TRUE, 0);
    gtk_box_pack_start(GTK_BOX(sug_row), sug_sw, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(card1), sug_row, FALSE, FALSE, 0);

    gtk_box_pack_start(GTK_BOX(outer), card1, FALSE, FALSE, 0);

    // Card 2: 终端外观与配色 + 对比度增强 (exact order matching TermHudOverlay.swift)
    GtkWidget* card2 = gtk_box_new(GTK_ORIENTATION_VERTICAL, 7);
    gtk_style_context_add_class(gtk_widget_get_style_context(card2), "hud-group");
    gtk_style_context_add_class(gtk_widget_get_style_context(card2), "hud-group-pad");
    GtkWidget* lbl2 = gtk_label_new("终端外观与配色");
    gtk_style_context_add_class(gtk_widget_get_style_context(lbl2), "hud-section-lbl");
    gtk_label_set_xalign(GTK_LABEL(lbl2), 0.0f);
    gtk_box_pack_start(GTK_BOX(card2), lbl2, FALSE, FALSE, 0);

    gtk_box_pack_start(GTK_BOX(card2),
        makeSegmentedControl({{"follow", "跟随应用"}, {"dark", "深色"}, {"light", "浅色"}}, prefs_.themeOverride,
            +[](TermViewerApp* s, const std::string& val) {
              const ColorScheme* cur = findColorScheme(s->prefs_.colorSchemeId);
              s->prefs_.themeOverride = val;
              if (val == "dark") {
                if (!cur || cur->isLight) s->prefs_.colorSchemeId = "auto";
              } else if (val == "light") {
                if (!cur || !cur->isLight) s->prefs_.colorSchemeId = "auto";
              } else {
                s->prefs_.colorSchemeId = "auto";
              }
              s->applyThemeAndSchemeChange();
              s->rebuildHudPanel();
            }), FALSE, FALSE, 0);

    GtkWidget* grid = gtk_grid_new();
    gtk_grid_set_column_spacing(GTK_GRID(grid), 5);
    gtk_grid_set_row_spacing(GTK_GRID(grid), 4);
    gtk_grid_set_column_homogeneous(GTK_GRID(grid), TRUE);
    const auto& schemes = allColorSchemes();
    for (size_t i = 0; i < schemes.size(); ++i) {
      const auto& sc = schemes[i];
      bool active = scheme_ && std::string(scheme_->id) == sc.id;
      GtkWidget* b = gtk_button_new();
      gtk_style_context_add_class(gtk_widget_get_style_context(b), active ? "hud-scheme-active" : "hud-scheme-btn");
      GtkWidget* hb = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 5);
      gtk_box_pack_start(GTK_BOX(hb), makeSchemeSwatchDots(sc), FALSE, FALSE, 0);
      GtkWidget* nl = gtk_label_new(sc.name);
      gtk_label_set_xalign(GTK_LABEL(nl), 0.0f);
      gtk_label_set_ellipsize(GTK_LABEL(nl), PANGO_ELLIPSIZE_END);
      gtk_box_pack_start(GTK_BOX(hb), nl, TRUE, TRUE, 0);
      gtk_container_add(GTK_CONTAINER(b), hb);

      auto* ctx = new std::pair<TermViewerApp*, std::string>(this, sc.id);
      g_object_set_data_full(G_OBJECT(b), "ldq-sc", ctx, +[](gpointer p) { delete static_cast<std::pair<TermViewerApp*, std::string>*>(p); });
      auto scCb = +[](GtkWidget* w, gpointer) {
        auto* p = static_cast<std::pair<TermViewerApp*, std::string>*>(g_object_get_data(G_OBJECT(w), "ldq-sc"));
        if (!p) return;
        if (const ColorScheme* sc = findColorScheme(p->second)) {
          p->first->prefs_.colorSchemeId = sc->id;
          p->first->prefs_.themeOverride = sc->isLight ? "light" : "dark";
        } else {
          p->first->prefs_.colorSchemeId = p->second;
        }
        p->first->applyThemeAndSchemeChange();
        p->first->rebuildHudPanel();
      };
      g_signal_connect(b, "clicked", G_CALLBACK(scCb), nullptr);
      gtk_grid_attach(GTK_GRID(grid), b, static_cast<gint>(i % 2), static_cast<gint>(i / 2), 1, 1);
    }
    gtk_box_pack_start(GTK_BOX(card2), grid, FALSE, FALSE, 0);

    addHairline(card2);
    GtkWidget* cb_lbl = gtk_label_new("对比度增强");
    gtk_style_context_add_class(gtk_widget_get_style_context(cb_lbl), "hud-section-lbl");
    gtk_label_set_xalign(GTK_LABEL(cb_lbl), 0.0f);
    gtk_box_pack_start(GTK_BOX(card2), cb_lbl, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(card2),
        makeSegmentedControl({{"off", "关闭"}, {"balanced", "适中"}, {"high", "强"}}, prefs_.contrastBoost,
            +[](TermViewerApp* s, const std::string& val) {
              s->prefs_.contrastBoost = val;
              int m = contrastBoostToMode(val);
              for (auto& t : s->tabs_) {
                if (t->buffer) t->buffer->setContrastBoostMode(m);
              }
              saveTermPrefs(s->prefs_);
              if (s->canvas_) gtk_widget_queue_draw(s->canvas_);
              s->rebuildHudPanel();
            }), FALSE, FALSE, 0);
    GtkWidget* cb_hint = gtk_label_new("适中 3.0:1，强 4.5:1");
    gtk_style_context_add_class(gtk_widget_get_style_context(cb_hint), "hud-hint-lbl");
    gtk_label_set_xalign(GTK_LABEL(cb_hint), 0.0f);
    gtk_box_pack_start(GTK_BOX(card2), cb_hint, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(outer), card2, FALSE, FALSE, 0);
  }

  std::string formatNotifySummary() const {
    if (!prefs_.notifyEnabled) return "已关闭";
    if (prefs_.notifyAttention && prefs_.notifyDesktop) return "已开启";
    if (prefs_.notifyDesktop) return "桌面通知";
    if (prefs_.notifyAttention) return "任务栏提醒";
    if (prefs_.notifyTabBadge) return "标签标记";
    if (prefs_.notifySound) return "提示音";
    return "已开启";
  }

  void buildHudNotifyPage() {
    gtk_box_pack_start(GTK_BOX(hud_body_), makeHudHeader("通知提醒", true), FALSE, FALSE, 0);

    GtkWidget* scroll = gtk_scrolled_window_new(nullptr, nullptr);
    gtk_widget_set_name(scroll, "ldq-hud-scroll");
    gtk_scrolled_window_set_policy(GTK_SCROLLED_WINDOW(scroll), GTK_POLICY_NEVER, GTK_POLICY_AUTOMATIC);
    gtk_scrolled_window_set_overlay_scrolling(GTK_SCROLLED_WINDOW(scroll), TRUE);
    gtk_scrolled_window_set_shadow_type(GTK_SCROLLED_WINDOW(scroll), GTK_SHADOW_NONE);
    int ov_h = overlay_ ? gtk_widget_get_allocated_height(overlay_) : 600;
    int max_scroll_h = std::max(180, ov_h - 86);
    gtk_scrolled_window_set_max_content_height(GTK_SCROLLED_WINDOW(scroll), max_scroll_h);
    gtk_scrolled_window_set_propagate_natural_height(GTK_SCROLLED_WINDOW(scroll), TRUE);
    hookHudScroll(scroll);
    gtk_box_pack_start(GTK_BOX(hud_body_), scroll, TRUE, TRUE, 0);

    GtkWidget* outer = gtk_box_new(GTK_ORIENTATION_VERTICAL, 8);
    gtk_container_set_border_width(GTK_CONTAINER(outer), 10);
    gtk_container_add(GTK_CONTAINER(scroll), outer);

    auto addHairline = [&](GtkWidget* parent) {
      GtkWidget* div = gtk_separator_new(GTK_ORIENTATION_HORIZONTAL);
      gtk_style_context_add_class(gtk_widget_get_style_context(div), "hud-divider");
      gtk_box_pack_start(GTK_BOX(parent), div, FALSE, FALSE, 0);
    };

    auto addSwitchRow = [&](GtkWidget* parent, const char* title, const char* subtitle,
                            bool value, void (*onToggle)(TermViewerApp*, bool)) {
      GtkWidget* row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 8);
      GtkWidget* col = gtk_box_new(GTK_ORIENTATION_VERTICAL, 1);
      gtk_widget_set_hexpand(col, TRUE);
      GtkWidget* tl = gtk_label_new(title);
      gtk_style_context_add_class(gtk_widget_get_style_context(tl), "hud-row-title");
      gtk_label_set_xalign(GTK_LABEL(tl), 0.0f);
      gtk_box_pack_start(GTK_BOX(col), tl, FALSE, FALSE, 0);
      if (subtitle && subtitle[0]) {
        GtkWidget* sl = gtk_label_new(subtitle);
        gtk_style_context_add_class(gtk_widget_get_style_context(sl), "hud-hint-lbl");
        gtk_label_set_xalign(GTK_LABEL(sl), 0.0f);
        gtk_label_set_line_wrap(GTK_LABEL(sl), TRUE);
        gtk_box_pack_start(GTK_BOX(col), sl, FALSE, FALSE, 0);
      }
      gtk_box_pack_start(GTK_BOX(row), col, TRUE, TRUE, 0);

      GtkWidget* sw = gtk_switch_new();
      gtk_widget_set_name(sw, "ldq-hud-switch");
      gtk_widget_set_valign(sw, GTK_ALIGN_CENTER);
      gtk_switch_set_active(GTK_SWITCH(sw), value ? TRUE : FALSE);
      struct SwCtx {
        TermViewerApp* app;
        void (*fn)(TermViewerApp*, bool);
      };
      g_signal_connect_data(sw, "notify::active", G_CALLBACK(+[](GtkSwitch* w, GParamSpec*, gpointer d) {
        auto* c = static_cast<SwCtx*>(d);
        if (c && c->app && c->fn) c->fn(c->app, gtk_switch_get_active(w) != FALSE);
      }), new SwCtx{this, onToggle}, +[](gpointer p, GClosure*) { delete static_cast<SwCtx*>(p); }, static_cast<GConnectFlags>(0));
      gtk_box_pack_end(GTK_BOX(row), sw, FALSE, FALSE, 0);
      gtk_box_pack_start(GTK_BOX(parent), row, FALSE, FALSE, 0);
    };

    // Card 1: Master switch
    GtkWidget* card1 = gtk_box_new(GTK_ORIENTATION_VERTICAL, 6);
    gtk_style_context_add_class(gtk_widget_get_style_context(card1), "hud-group");
    gtk_style_context_add_class(gtk_widget_get_style_context(card1), "hud-group-pad");
    addSwitchRow(card1, "终端通知提醒", "接收终端程序发送的进度与完成提醒", prefs_.notifyEnabled,
                 +[](TermViewerApp* s, bool v) {
                   if (s->prefs_.notifyEnabled == v) return;
                   s->prefs_.notifyEnabled = v;
                   saveTermPrefs(s->prefs_);
                   if (!v) s->clearWindowUrgency();
                   s->rebuildTabBar();
                   s->rebuildHudPanel();
                 });
    gtk_box_pack_start(GTK_BOX(outer), card1, FALSE, FALSE, 0);

    // Card 2: Reaction channels & triggers
    GtkWidget* card2 = gtk_box_new(GTK_ORIENTATION_VERTICAL, 7);
    gtk_style_context_add_class(gtk_widget_get_style_context(card2), "hud-group");
    gtk_style_context_add_class(gtk_widget_get_style_context(card2), "hud-group-pad");
    GtkWidget* sec1 = gtk_label_new("提醒方式");
    gtk_style_context_add_class(gtk_widget_get_style_context(sec1), "hud-section-lbl");
    gtk_label_set_xalign(GTK_LABEL(sec1), 0.0f);
    gtk_box_pack_start(GTK_BOX(card2), sec1, FALSE, FALSE, 0);

    addSwitchRow(card2, "任务栏高亮提醒", "窗口未聚焦时高亮任务栏图标", prefs_.notifyAttention,
                 +[](TermViewerApp* s, bool v) {
                   s->prefs_.notifyAttention = v;
                   if (!v) s->clearWindowUrgency();
                   saveTermPrefs(s->prefs_);
                 });
    addHairline(card2);
    addSwitchRow(card2, "系统桌面通知", "后台收到通知时弹出系统横幅，点击可直达标签", prefs_.notifyDesktop,
                 +[](TermViewerApp* s, bool v) {
                   s->prefs_.notifyDesktop = v;
                   saveTermPrefs(s->prefs_);
                 });
    addHairline(card2);
    addSwitchRow(card2, "标签页未读标记", "在非当前标签页显示未读提醒圆点", prefs_.notifyTabBadge,
                 +[](TermViewerApp* s, bool v) {
                   s->prefs_.notifyTabBadge = v;
                   saveTermPrefs(s->prefs_);
                   s->rebuildTabBar();
                 });
    addHairline(card2);
    addSwitchRow(card2, "通知提示音", "后台收到提醒时播放系统提示音", prefs_.notifySound,
                 +[](TermViewerApp* s, bool v) {
                   s->prefs_.notifySound = v;
                   saveTermPrefs(s->prefs_);
                 });
    addHairline(card2);

    GtkWidget* sec2 = gtk_label_new("触发来源");
    gtk_style_context_add_class(gtk_widget_get_style_context(sec2), "hud-section-lbl");
    gtk_label_set_xalign(GTK_LABEL(sec2), 0.0f);
    gtk_box_pack_start(GTK_BOX(card2), sec2, FALSE, FALSE, 0);

    addSwitchRow(card2, "响应 BEL 响铃", "兼容传统 \\a 响铃提醒（仅触发任务栏与标签标记）", prefs_.notifyOnBell,
                 +[](TermViewerApp* s, bool v) {
                   s->prefs_.notifyOnBell = v;
                   saveTermPrefs(s->prefs_);
                 });

    gtk_widget_set_sensitive(card2, prefs_.notifyEnabled ? TRUE : FALSE);
    gtk_box_pack_start(GTK_BOX(outer), card2, FALSE, FALSE, 0);

    GtkWidget* foot = gtk_label_new("支持 BEL、OSC 9、OSC 99、OSC 777 终端通知协议；重连回放历史输出不会误触提醒。");
    gtk_style_context_add_class(gtk_widget_get_style_context(foot), "hud-hint-lbl");
    gtk_label_set_xalign(GTK_LABEL(foot), 0.0f);
    gtk_label_set_line_wrap(GTK_LABEL(foot), TRUE);
    gtk_widget_set_margin_start(foot, 2);
    gtk_widget_set_margin_end(foot, 2);
    gtk_box_pack_start(GTK_BOX(outer), foot, FALSE, FALSE, 0);
  }

  void clearWindowUrgency() {
    if (window_) gtk_window_set_urgency_hint(GTK_WINDOW(window_), FALSE);
  }

  static void onDbusNotifySignal(GDBusConnection*,
                                 const gchar*,
                                 const gchar*,
                                 const gchar*,
                                 const gchar* signal_name,
                                 GVariant* parameters,
                                 gpointer user_data) {
    auto* self = static_cast<TermViewerApp*>(user_data);
    if (!self || self->shutting_down_ || !signal_name || !parameters) return;
    if (std::strcmp(signal_name, "ActionInvoked") == 0) {
      guint32 nid = 0;
      const gchar* action_key = nullptr;
      g_variant_get(parameters, "(u&s)", &nid, &action_key);
      auto it = self->dbus_notif_to_tab_.find(nid);
      if (it != self->dbus_notif_to_tab_.end()) {
        uint32_t lid = it->second;
        self->dbus_notif_to_tab_.erase(it);
        if (auto* t = self->findTab(lid)) {
          if (t->dbus_notif_id == nid) t->dbus_notif_id = 0;
          t->has_notification = false;
          self->switchToTab(lid);
        }
        self->clearWindowUrgency();
        if (self->window_) {
          presentGtkWindow(self->window_);
        }
      }
    } else if (std::strcmp(signal_name, "NotificationClosed") == 0) {
      guint32 nid = 0;
      guint32 reason = 0;
      g_variant_get(parameters, "(uu)", &nid, &reason);
      auto it = self->dbus_notif_to_tab_.find(nid);
      if (it != self->dbus_notif_to_tab_.end()) {
        if (auto* t = self->findTab(it->second); t && t->dbus_notif_id == nid) {
          t->dbus_notif_id = 0;
        }
        self->dbus_notif_to_tab_.erase(it);
      }
    }
  }

  bool ensureDbusNotifications() {
    if (dbus_conn_) return true;
    GError* err = nullptr;
    dbus_conn_ = g_bus_get_sync(G_BUS_TYPE_SESSION, nullptr, &err);
    if (err) {
      g_error_free(err);
    }
    if (!dbus_conn_) return false;
    dbus_cancellable_ = g_cancellable_new();
    dbus_action_sub_id_ = g_dbus_connection_signal_subscribe(
        dbus_conn_,
        "org.freedesktop.Notifications",
        "org.freedesktop.Notifications",
        "ActionInvoked",
        "/org/freedesktop/Notifications",
        nullptr,
        G_DBUS_SIGNAL_FLAGS_NONE,
        &TermViewerApp::onDbusNotifySignal,
        this,
        nullptr);
    dbus_closed_sub_id_ = g_dbus_connection_signal_subscribe(
        dbus_conn_,
        "org.freedesktop.Notifications",
        "org.freedesktop.Notifications",
        "NotificationClosed",
        "/org/freedesktop/Notifications",
        nullptr,
        G_DBUS_SIGNAL_FLAGS_NONE,
        &TermViewerApp::onDbusNotifySignal,
        this,
        nullptr);
    return true;
  }

  void closeDbusNotificationForTab(TabState* t) {
    if (!t || t->dbus_notif_id == 0) return;
    uint32_t nid = t->dbus_notif_id;
    t->dbus_notif_id = 0;
    dbus_notif_to_tab_.erase(nid);
    if (dbus_conn_) {
      g_dbus_connection_call(
          dbus_conn_,
          "org.freedesktop.Notifications",
          "/org/freedesktop/Notifications",
          "org.freedesktop.Notifications",
          "CloseNotification",
          g_variant_new("(u)", nid),
          nullptr,
          G_DBUS_CALL_FLAGS_NONE,
          1000,
          nullptr,
          nullptr,
          nullptr);
    }
  }

  void teardownDbusNotifications() {
    if (dbus_cancellable_) {
      g_cancellable_cancel(dbus_cancellable_);
      g_object_unref(dbus_cancellable_);
      dbus_cancellable_ = nullptr;
    }
    if (dbus_conn_) {
      if (dbus_action_sub_id_ != 0) {
        g_dbus_connection_signal_unsubscribe(dbus_conn_, dbus_action_sub_id_);
        dbus_action_sub_id_ = 0;
      }
      if (dbus_closed_sub_id_ != 0) {
        g_dbus_connection_signal_unsubscribe(dbus_conn_, dbus_closed_sub_id_);
        dbus_closed_sub_id_ = 0;
      }
      for (const auto& kv : dbus_notif_to_tab_) {
        g_dbus_connection_call(
            dbus_conn_,
            "org.freedesktop.Notifications",
            "/org/freedesktop/Notifications",
            "org.freedesktop.Notifications",
            "CloseNotification",
            g_variant_new("(u)", kv.first),
            nullptr,
            G_DBUS_CALL_FLAGS_NONE,
            500,
            nullptr,
            nullptr,
            nullptr);
      }
      dbus_notif_to_tab_.clear();
      g_object_unref(dbus_conn_);
      dbus_conn_ = nullptr;
    } else {
      dbus_notif_to_tab_.clear();
    }
  }

  void sendDbusDesktopNotification(TabState* t, const std::string& summary, const std::string& body) {
    if (!t || !ensureDbusNotifications()) return;
    GVariantBuilder actions_b;
    g_variant_builder_init(&actions_b, G_VARIANT_TYPE("as"));
    g_variant_builder_add(&actions_b, "s", "default");
    g_variant_builder_add(&actions_b, "s", "查看终端");

    GVariantBuilder hints_b;
    g_variant_builder_init(&hints_b, G_VARIANT_TYPE("a{sv}"));
    g_variant_builder_add(&hints_b, "{sv}", "desktop-entry", g_variant_new_string("ldq-remote"));
    g_variant_builder_add(&hints_b, "{sv}", "urgency", g_variant_new_byte(1));

    GVariant* params = g_variant_new(
        "(susssasa{sv}i)",
        "LDQ 终端",
        static_cast<guint32>(t->dbus_notif_id),
        "ldq-remote",
        summary.c_str(),
        body.c_str(),
        &actions_b,
        &hints_b,
        static_cast<gint32>(-1));

    struct NotifyReplyCtx {
      std::weak_ptr<bool> alive;
      TermViewerApp* app;
      uint32_t local_id;
    };
    auto* rctx = new NotifyReplyCtx{alive_flag_, this, t->local_id};
    g_dbus_connection_call(
        dbus_conn_,
        "org.freedesktop.Notifications",
        "/org/freedesktop/Notifications",
        "org.freedesktop.Notifications",
        "Notify",
        params,
        G_VARIANT_TYPE("(u)"),
        G_DBUS_CALL_FLAGS_NONE,
        3000,
        dbus_cancellable_,
        +[](GObject* source, GAsyncResult* res, gpointer data) {
          std::unique_ptr<NotifyReplyCtx> ctx(static_cast<NotifyReplyCtx*>(data));
          GError* err = nullptr;
          GVariant* ret = g_dbus_connection_call_finish(G_DBUS_CONNECTION(source), res, &err);
          if (err) g_error_free(err);
          if (!ret) return;
          guint32 nid = 0;
          g_variant_get(ret, "(u)", &nid);
          g_variant_unref(ret);
          auto alive = ctx->alive.lock();
          if (!alive || !*alive || !ctx->app || ctx->app->shutting_down_ || nid == 0) return;
          if (auto* tab = ctx->app->findTab(ctx->local_id)) {
            if (tab->dbus_notif_id != 0 && tab->dbus_notif_id != nid) {
              ctx->app->dbus_notif_to_tab_.erase(tab->dbus_notif_id);
            }
            tab->dbus_notif_id = nid;
            ctx->app->dbus_notif_to_tab_[nid] = ctx->local_id;
          }
        },
        rctx);
  }

  void handleTabNotification(uint32_t lid, const TermNotification& n) {
    if (shutting_down_ || !prefs_.notifyEnabled) return;
    if (n.kind == TermNotificationKind::Bell && !prefs_.notifyOnBell) return;
    auto* t = findTab(lid);
    if (!t) return;

    const bool is_active_tab = (lid == active_local_id_);
    const bool is_window_focused = window_ ? (gtk_window_is_active(GTK_WINDOW(window_)) != FALSE) : window_active_;
    const int64_t now = nowMonotonicMs();

    // 1. Inactive tab unread indicator
    if (!is_active_tab && prefs_.notifyTabBadge) {
      if (!t->has_notification) {
        t->has_notification = true;
        if (editing_tab_id_ == 0 && !drag_active_) {
          rebuildTabBar();
        }
      }
    }

    // 2. Taskbar / window attention when unfocused
    if (!is_window_focused && prefs_.notifyAttention) {
      if (now - t->last_attention_ms >= 1500) {
        t->last_attention_ms = now;
        if (window_) gtk_window_set_urgency_hint(GTK_WINDOW(window_), TRUE);
      }
    }

    // 3. System desktop notification popup for rich OSC 9/99/777 events
    if (n.kind != TermNotificationKind::Bell && prefs_.notifyDesktop && (!is_window_focused || !is_active_tab)) {
      if (now - t->last_desktop_notify_ms >= 3000) {
        t->last_desktop_notify_ms = now;
        std::string tab_label = t->title.empty() ? (local_mode ? "本机终端" : device_name_) : t->title;
        if (!local_mode && !device_name_.empty() && tab_label.find(device_name_) == std::string::npos) {
          tab_label += " · " + device_name_;
        }
        std::string summary;
        std::string body;
        if (!n.title.empty() && !n.body.empty()) {
          summary = n.title;
          body = n.body;
        } else if (!n.body.empty()) {
          summary = tab_label;
          body = n.body;
        } else if (!n.title.empty()) {
          summary = tab_label;
          body = n.title;
        } else {
          summary = tab_label;
          body = "终端有新通知";
        }
        sendDbusDesktopNotification(t, summary, body);
      }
    }

    // 4. Optional sound
    if (prefs_.notifySound && (!is_window_focused || !is_active_tab)) {
      if (now - t->last_sound_ms >= 1200) {
        t->last_sound_ms = now;
        if (window_) {
          if (GdkWindow* gw = gtk_widget_get_window(window_)) {
            gdk_window_beep(gw);
          }
        }
      }
    }
  }

  void buildHudAccountPage() {
    gtk_box_pack_start(GTK_BOX(hud_body_), makeHudHeader("账户与会话", true), FALSE, FALSE, 0);
    GtkWidget* scroll = gtk_scrolled_window_new(nullptr, nullptr);
    gtk_widget_set_name(scroll, "ldq-hud-scroll");
    gtk_scrolled_window_set_policy(GTK_SCROLLED_WINDOW(scroll), GTK_POLICY_NEVER, GTK_POLICY_AUTOMATIC);
    gtk_scrolled_window_set_overlay_scrolling(GTK_SCROLLED_WINDOW(scroll), TRUE);
    gtk_scrolled_window_set_shadow_type(GTK_SCROLLED_WINDOW(scroll), GTK_SHADOW_NONE);
    int ov_h = overlay_ ? gtk_widget_get_allocated_height(overlay_) : 600;
    int max_scroll_h = std::max(160, ov_h - 86);
    gtk_scrolled_window_set_max_content_height(GTK_SCROLLED_WINDOW(scroll), max_scroll_h);
    gtk_scrolled_window_set_propagate_natural_height(GTK_SCROLLED_WINDOW(scroll), TRUE);
    hookHudScroll(scroll);
    gtk_box_pack_start(GTK_BOX(hud_body_), scroll, TRUE, TRUE, 0);

    GtkWidget* outer = gtk_box_new(GTK_ORIENTATION_VERTICAL, 10);
    gtk_container_set_border_width(GTK_CONTAINER(outer), 11);
    gtk_container_add(GTK_CONTAINER(scroll), outer);

    // Credentials / Identity card
    GtkWidget* cred_card = gtk_box_new(GTK_ORIENTATION_VERTICAL, 7);
    gtk_style_context_add_class(gtk_widget_get_style_context(cred_card), "hud-group");
    gtk_style_context_add_class(gtk_widget_get_style_context(cred_card), "hud-group-pad");
    GtkWidget* clbl = gtk_label_new("登录身份");
    gtk_style_context_add_class(gtk_widget_get_style_context(clbl), "hud-section-lbl");
    gtk_label_set_xalign(GTK_LABEL(clbl), 0.0f);
    gtk_box_pack_start(GTK_BOX(cred_card), clbl, FALSE, FALSE, 0);

    if (local_mode) {
      const char* usr = std::getenv("USER");
      std::string txt = std::string("本机用户：") + (usr && usr[0] ? usr : "current") + "（ldq-term-host 持久托管）";
      GtkWidget* l = gtk_label_new(txt.c_str());
      gtk_style_context_add_class(gtk_widget_get_style_context(l), "hud-row-title");
      gtk_label_set_xalign(GTK_LABEL(l), 0.0f);
      gtk_label_set_line_wrap(GTK_LABEL(l), TRUE);
      gtk_box_pack_start(GTK_BOX(cred_card), l, FALSE, FALSE, 0);
    } else {
      std::string info = has_saved_creds_
                             ? ("已保存凭据：" + (saved_domain_.empty() ? "" : (saved_domain_ + "\\")) + saved_username_)
                             : ("默认用户名：" + (default_username_.empty() ? "未指定" : default_username_));
      GtkWidget* l = gtk_label_new(info.c_str());
      gtk_style_context_add_class(gtk_widget_get_style_context(l), "hud-row-title");
      gtk_label_set_xalign(GTK_LABEL(l), 0.0f);
      gtk_box_pack_start(GTK_BOX(cred_card), l, FALSE, FALSE, 0);

      GtkWidget* brow = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
      GtkWidget* mod_btn = gtk_button_new_with_label("切换/修改凭据");
      gtk_style_context_add_class(gtk_widget_get_style_context(mod_btn), "hud-quick-btn");
      g_signal_connect(mod_btn, "clicked", G_CALLBACK(+[](GtkWidget*, gpointer d) {
        auto* s = static_cast<TermViewerApp*>(d);
        if (auto* t = s->activeTab()) s->promptLogonCredentials(t->local_id, "create", s->default_username_, "");
      }), this);
      gtk_box_pack_start(GTK_BOX(brow), mod_btn, TRUE, TRUE, 0);
      if (has_saved_creds_) {
        GtkWidget* clr_btn = gtk_button_new_with_label("清除凭据");
        gtk_style_context_add_class(gtk_widget_get_style_context(clr_btn), "hud-quick-btn");
        g_signal_connect(clr_btn, "clicked", G_CALLBACK(+[](GtkWidget*, gpointer d) {
          auto* s = static_cast<TermViewerApp*>(d);
          s->client_.send_json(kMsgSaveCreds, "{\"username\":\"\",\"password\":\"\",\"domain\":\"\",\"clear\":true}");
          s->has_saved_creds_ = false;
          s->saved_username_.clear();
          s->rebuildHudPanel();
        }), this);
        gtk_box_pack_start(GTK_BOX(brow), clr_btn, FALSE, FALSE, 0);
      }
      gtk_box_pack_start(GTK_BOX(cred_card), brow, FALSE, FALSE, 0);
    }
    gtk_box_pack_start(GTK_BOX(outer), cred_card, FALSE, FALSE, 0);

    // Running sessions card
    GtkWidget* sess_card = gtk_box_new(GTK_ORIENTATION_VERTICAL, 6);
    gtk_style_context_add_class(gtk_widget_get_style_context(sess_card), "hud-group");
    gtk_style_context_add_class(gtk_widget_get_style_context(sess_card), "hud-group-pad");
    GtkWidget* shdr = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
    GtkWidget* slbl = gtk_label_new("主机上的终端会话");
    gtk_style_context_add_class(gtk_widget_get_style_context(slbl), "hud-section-lbl");
    gtk_label_set_xalign(GTK_LABEL(slbl), 0.0f);
    gtk_widget_set_hexpand(slbl, TRUE);
    GtkWidget* rbtn = gtk_button_new_with_label("刷新");
    gtk_style_context_add_class(gtk_widget_get_style_context(rbtn), "hud-link-btn");
    g_signal_connect(rbtn, "clicked", G_CALLBACK(+[](GtkWidget*, gpointer d) {
      static_cast<TermViewerApp*>(d)->client_.send_json(kMsgSyncSessions, "{\"passive\":false}");
    }), this);
    gtk_box_pack_start(GTK_BOX(shdr), slbl, TRUE, TRUE, 0);
    gtk_box_pack_start(GTK_BOX(shdr), rbtn, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(sess_card), shdr, FALSE, FALSE, 0);

    if (remote_sessions_.empty()) {
      GtkWidget* empty = gtk_label_new("暂无其他运行中的会话");
      gtk_style_context_add_class(gtk_widget_get_style_context(empty), "hud-subtitle");
      gtk_label_set_xalign(GTK_LABEL(empty), 0.0f);
      gtk_box_pack_start(GTK_BOX(sess_card), empty, FALSE, FALSE, 2);
    } else {
      for (const auto& s : remote_sessions_) {
        GtkWidget* row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
        GtkWidget* info = gtk_box_new(GTK_ORIENTATION_VERTICAL, 1);
        gtk_widget_set_hexpand(info, TRUE);
        GtkWidget* tl = gtk_label_new(s.title.c_str());
        gtk_style_context_add_class(gtk_widget_get_style_context(tl), "hud-row-title");
        gtk_label_set_xalign(GTK_LABEL(tl), 0.0f);
        gtk_label_set_ellipsize(GTK_LABEL(tl), PANGO_ELLIPSIZE_END);
        std::string meta = s.shell_label + (s.elevated ? " · root" : "");
        GtkWidget* ml = gtk_label_new(meta.c_str());
        gtk_style_context_add_class(gtk_widget_get_style_context(ml), "hud-subtitle");
        gtk_label_set_xalign(GTK_LABEL(ml), 0.0f);
        gtk_box_pack_start(GTK_BOX(info), tl, FALSE, FALSE, 0);
        gtk_box_pack_start(GTK_BOX(info), ml, FALSE, FALSE, 0);
        gtk_box_pack_start(GTK_BOX(row), info, TRUE, TRUE, 0);

        GtkWidget* open_b = gtk_button_new_with_label("切换");
        gtk_style_context_add_class(gtk_widget_get_style_context(open_b), "hud-step-btn");
        auto* octx = new std::pair<TermViewerApp*, RemoteSessionInfo>(this, s);
        g_object_set_data_full(G_OBJECT(open_b), "ldq-os", octx, +[](gpointer p) { delete static_cast<std::pair<TermViewerApp*, RemoteSessionInfo>*>(p); });
        auto openCb = +[](GtkWidget* w, gpointer) {
          auto* p = static_cast<std::pair<TermViewerApp*, RemoteSessionInfo>*>(g_object_get_data(G_OBJECT(w), "ldq-os"));
          if (p) { p->first->attachSessionTab(p->second, true); p->first->setHudOpen(false); }
        };
        g_signal_connect(open_b, "clicked", G_CALLBACK(openCb), nullptr);

        GtkWidget* kill_b = gtk_button_new_with_label("结束");
        gtk_style_context_add_class(gtk_widget_get_style_context(kill_b), "hud-step-btn");
        auto* kctx = new std::pair<TermViewerApp*, std::string>(this, s.session_id);
        g_object_set_data_full(G_OBJECT(kill_b), "ldq-ks", kctx, +[](gpointer p) { delete static_cast<std::pair<TermViewerApp*, std::string>*>(p); });
        auto killCb = +[](GtkWidget* w, gpointer) {
          auto* p = static_cast<std::pair<TermViewerApp*, std::string>*>(g_object_get_data(G_OBJECT(w), "ldq-ks"));
          if (!p) return;
          uint32_t lid = 0;
          if (auto* t = p->first->findTabBySession(p->second)) {
            lid = t->local_id;
            p->first->killTab(lid);
          } else {
            p->first->sendTabKill(0, p->second);
          }
          p->first->client_.send_json(kMsgSyncSessions, "{\"passive\":false}");
        };
        g_signal_connect(kill_b, "clicked", G_CALLBACK(killCb), nullptr);

        gtk_box_pack_start(GTK_BOX(row), open_b, FALSE, FALSE, 0);
        gtk_box_pack_start(GTK_BOX(row), kill_b, FALSE, FALSE, 0);
        gtk_box_pack_start(GTK_BOX(sess_card), row, FALSE, FALSE, 0);
      }
    }
    gtk_box_pack_start(GTK_BOX(outer), sess_card, FALSE, FALSE, 0);
  }

  GtkWidget* makeSegmentedControl(
      std::vector<std::pair<std::string, std::string>> items,
      const std::string& active_val,
      void (*onSelect)(TermViewerApp*, const std::string&)) {
    struct SegCtx {
      TermViewerApp* app;
      std::string val;
      void (*cb)(TermViewerApp*, const std::string&);
    };
    GtkWidget* box = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 2);
    gtk_box_set_homogeneous(GTK_BOX(box), TRUE);
    gtk_style_context_add_class(gtk_widget_get_style_context(box), "hud-seg-box");
    for (const auto& [val, label] : items) {
      GtkWidget* b = gtk_button_new_with_label(label.c_str());
      gtk_style_context_add_class(gtk_widget_get_style_context(b),
                                  val == active_val ? "hud-seg-active" : "hud-seg-btn");
      auto* ctx = new SegCtx{this, val, onSelect};
      g_object_set_data_full(G_OBJECT(b), "ldq-seg", ctx, +[](gpointer p) { delete static_cast<SegCtx*>(p); });
      auto cb = +[](GtkWidget* w, gpointer) {
        auto* c = static_cast<SegCtx*>(g_object_get_data(G_OBJECT(w), "ldq-seg"));
        if (c && c->cb) c->cb(c->app, c->val);
      };
      g_signal_connect(b, "clicked", G_CALLBACK(cb), nullptr);
      gtk_box_pack_start(GTK_BOX(box), b, TRUE, TRUE, 0);
    }
    return box;
  }

  void buildHudFontPickerPage(bool is_latin) {
    gtk_box_pack_start(GTK_BOX(hud_body_),
                       makeHudHeader(is_latin ? "选择英文字体" : "选择中文字体", true),
                       FALSE, FALSE, 0);

    // Search box (matches Windows/macOS: rounded input with magnifier + placeholder + clear ×)
    GtkWidget* search_wrap = gtk_box_new(GTK_ORIENTATION_VERTICAL, 0);
    gtk_widget_set_margin_start(search_wrap, 10);
    gtk_widget_set_margin_end(search_wrap, 10);
    gtk_widget_set_margin_top(search_wrap, 10);
    gtk_widget_set_margin_bottom(search_wrap, 8);

    hud_search_box_ = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 4);
    gtk_style_context_add_class(gtk_widget_get_style_context(hud_search_box_), "hud-search-box");

    hud_search_icon_ = gtk_drawing_area_new();
    gtk_widget_set_size_request(hud_search_icon_, 16, 16);
    gtk_widget_set_valign(hud_search_icon_, GTK_ALIGN_CENTER);
    auto searchIcoCb = +[](GtkWidget* w, cairo_t* cr, gpointer d) -> gboolean {
      auto* s = static_cast<TermViewerApp*>(d);
      drawIconSearch(cr, gtk_widget_get_allocated_width(w), gtk_widget_get_allocated_height(w),
                     s->hud_search_focused_ ? s->hud_.accentPrimary : s->hud_.textMuted);
      return FALSE;
    };
    g_signal_connect(hud_search_icon_, "draw", G_CALLBACK(searchIcoCb), this);
    gtk_box_pack_start(GTK_BOX(hud_search_box_), hud_search_icon_, FALSE, FALSE, 0);

    hud_search_entry_ = gtk_entry_new();
    gtk_widget_set_name(hud_search_entry_, "ldq-hud-search-entry");
    gtk_entry_set_has_frame(GTK_ENTRY(hud_search_entry_), FALSE);
    gtk_entry_set_placeholder_text(GTK_ENTRY(hud_search_entry_), "搜索字体名称...");
    gtk_widget_set_hexpand(hud_search_entry_, TRUE);
    if (!hud_font_search_.empty()) {
      gtk_entry_set_text(GTK_ENTRY(hud_search_entry_), hud_font_search_.c_str());
    }
    auto searchFocusInCb = +[](GtkWidget*, GdkEventFocus*, gpointer d) -> gboolean {
      auto* s = static_cast<TermViewerApp*>(d);
      s->hud_search_focused_ = true;
      if (s->hud_search_box_) {
        gtk_style_context_add_class(gtk_widget_get_style_context(s->hud_search_box_), "hud-search-box-focused");
      }
      if (s->hud_search_icon_) gtk_widget_queue_draw(s->hud_search_icon_);
      return FALSE;
    };
    auto searchFocusOutCb = +[](GtkWidget*, GdkEventFocus*, gpointer d) -> gboolean {
      auto* s = static_cast<TermViewerApp*>(d);
      s->hud_search_focused_ = false;
      if (s->hud_search_box_) {
        gtk_style_context_remove_class(gtk_widget_get_style_context(s->hud_search_box_), "hud-search-box-focused");
      }
      if (s->hud_search_icon_) gtk_widget_queue_draw(s->hud_search_icon_);
      return FALSE;
    };
    auto searchKeyCb = +[](GtkWidget*, GdkEventKey* ev, gpointer d) -> gboolean {
      auto* s = static_cast<TermViewerApp*>(d);
      if (ev->keyval == GDK_KEY_Escape) {
        s->setHudOpen(false);
        return TRUE;
      }
      return FALSE;
    };
    g_signal_connect(hud_search_entry_, "focus-in-event", G_CALLBACK(searchFocusInCb), this);
    g_signal_connect(hud_search_entry_, "focus-out-event", G_CALLBACK(searchFocusOutCb), this);
    g_signal_connect(hud_search_entry_, "key-press-event", G_CALLBACK(searchKeyCb), this);
    gtk_box_pack_start(GTK_BOX(hud_search_box_), hud_search_entry_, TRUE, TRUE, 0);

    hud_search_clear_btn_ = gtk_button_new();
    gtk_style_context_add_class(gtk_widget_get_style_context(hud_search_clear_btn_), "hud-search-clear");
    gtk_widget_set_valign(hud_search_clear_btn_, GTK_ALIGN_CENTER);
    gtk_widget_set_no_show_all(hud_search_clear_btn_, TRUE);
    GtkWidget* clear_ico = gtk_drawing_area_new();
    gtk_widget_set_size_request(clear_ico, 14, 14);
    auto clearIcoCb = +[](GtkWidget* w, cairo_t* cr, gpointer d) -> gboolean {
      drawIconCloseX(cr, gtk_widget_get_allocated_width(w), gtk_widget_get_allocated_height(w),
                     static_cast<TermViewerApp*>(d)->hud_.textMuted);
      return FALSE;
    };
    g_signal_connect(clear_ico, "draw", G_CALLBACK(clearIcoCb), this);
    gtk_container_add(GTK_CONTAINER(hud_search_clear_btn_), clear_ico);
    gtk_widget_show(clear_ico);
    auto clearClickCb = +[](GtkWidget*, gpointer d) {
      auto* s = static_cast<TermViewerApp*>(d);
      if (s->hud_search_entry_) {
        gtk_entry_set_text(GTK_ENTRY(s->hud_search_entry_), "");
        gtk_widget_grab_focus(s->hud_search_entry_);
      }
    };
    g_signal_connect(hud_search_clear_btn_, "clicked", G_CALLBACK(clearClickCb), this);
    gtk_box_pack_start(GTK_BOX(hud_search_box_), hud_search_clear_btn_, FALSE, FALSE, 0);

    gtk_box_pack_start(GTK_BOX(search_wrap), hud_search_box_, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(hud_body_), search_wrap, FALSE, FALSE, 0);

    // Keep panel height steady around ~440px (matching Windows/macOS) while typing search queries
    GtkWidget* scroll = gtk_scrolled_window_new(nullptr, nullptr);
    gtk_widget_set_name(scroll, "ldq-hud-scroll");
    gtk_scrolled_window_set_policy(GTK_SCROLLED_WINDOW(scroll), GTK_POLICY_NEVER, GTK_POLICY_AUTOMATIC);
    gtk_scrolled_window_set_overlay_scrolling(GTK_SCROLLED_WINDOW(scroll), TRUE);
    gtk_scrolled_window_set_shadow_type(GTK_SCROLLED_WINDOW(scroll), GTK_SHADOW_NONE);
    int ov_h = overlay_ ? gtk_widget_get_allocated_height(overlay_) : 600;
    int target_scroll_h = std::max(140, std::min(336, ov_h - 122));
    gtk_scrolled_window_set_min_content_height(GTK_SCROLLED_WINDOW(scroll), target_scroll_h);
    gtk_scrolled_window_set_max_content_height(GTK_SCROLLED_WINDOW(scroll), target_scroll_h);
    gtk_scrolled_window_set_propagate_natural_height(GTK_SCROLLED_WINDOW(scroll), TRUE);
    hookHudScroll(scroll);
    gtk_box_pack_start(GTK_BOX(hud_body_), scroll, TRUE, TRUE, 0);

    hud_font_list_box_ = gtk_box_new(GTK_ORIENTATION_VERTICAL, 0);
    gtk_widget_set_margin_start(hud_font_list_box_, 10);
    gtk_widget_set_margin_end(hud_font_list_box_, 10);
    gtk_widget_set_margin_bottom(hud_font_list_box_, 10);
    gtk_container_add(GTK_CONTAINER(scroll), hud_font_list_box_);

    auto searchChangedCb = +[](GtkEditable* ed, gpointer d) {
      auto* s = static_cast<TermViewerApp*>(d);
      const char* txt = gtk_entry_get_text(GTK_ENTRY(ed));
      s->hud_font_search_ = txt ? std::string(txt) : std::string();
      if (s->hud_search_clear_btn_) {
        gtk_widget_set_visible(s->hud_search_clear_btn_, !s->hud_font_search_.empty());
      }
      bool is_lat = (s->hud_page_ == "font-latin");
      if (s->hud_scroll_) {
        GtkAdjustment* vadj = gtk_scrolled_window_get_vadjustment(GTK_SCROLLED_WINDOW(s->hud_scroll_));
        s->hud_scroll_y_ = 0.0;
        s->hud_scroll_pending_restore_ = false;
        gtk_adjustment_set_value(vadj, 0.0);
      }
      s->populateHudFontList(is_lat);
    };
    g_signal_connect(hud_search_entry_, "changed", G_CALLBACK(searchChangedCb), this);

    populateHudFontList(is_latin);
  }

  void populateHudFontList(bool is_latin) {
    if (!hud_font_list_box_) return;
    clearContainer(hud_font_list_box_);

    const auto& src = is_latin ? latin_font_items_ : cjk_font_items_;
    const std::string& selected = is_latin ? prefs_.termFontLatin : prefs_.termFontCjk;
    const std::string needle = trimUtf8Casefold(hud_font_search_);
    const std::string monoTagFold = trimUtf8Casefold("等宽");

    std::vector<const SystemFontItem*> filtered;
    filtered.reserve(src.size());
    for (const auto& fi : src) {
      if (needle.empty()) {
        if (fi.isSecondaryRegion && fi.family != selected) continue;
        filtered.push_back(&fi);
      } else {
        std::string dLow = trimUtf8Casefold(fi.displayName);
        std::string fLow = trimUtf8Casefold(fi.family);
        bool matchMonoTag = (is_latin && fi.isMono && !fi.family.empty() && needle == monoTagFold);
        if (dLow.find(needle) != std::string::npos ||
            fLow.find(needle) != std::string::npos ||
            matchMonoTag) {
          filtered.push_back(&fi);
        }
      }
    }

    if (filtered.empty()) {
      GtkWidget* empty_card = gtk_box_new(GTK_ORIENTATION_VERTICAL, 0);
      gtk_style_context_add_class(gtk_widget_get_style_context(empty_card), "hud-group");
      GtkWidget* empty_lbl = gtk_label_new("未找到匹配的字体");
      gtk_style_context_add_class(gtk_widget_get_style_context(empty_lbl), "hud-font-empty");
      gtk_widget_set_halign(empty_lbl, GTK_ALIGN_CENTER);
      gtk_widget_set_valign(empty_lbl, GTK_ALIGN_CENTER);
      gtk_box_pack_start(GTK_BOX(empty_card), empty_lbl, TRUE, TRUE, 0);
      gtk_box_pack_start(GTK_BOX(hud_font_list_box_), empty_card, FALSE, FALSE, 0);
      gtk_widget_show_all(hud_font_list_box_);
      return;
    }

    GtkWidget* card = gtk_box_new(GTK_ORIENTATION_VERTICAL, 0);
    gtk_style_context_add_class(gtk_widget_get_style_context(card), "hud-group");
    gtk_style_context_add_class(gtk_widget_get_style_context(card), "hud-font-list");

    struct FontPickCtx {
      TermViewerApp* app;
      bool is_latin;
      std::string family;
    };

    for (size_t i = 0; i < filtered.size(); ++i) {
      const auto& fi = *filtered[i];
      bool sel = (fi.family == selected);

      GtkWidget* btn = gtk_button_new();
      gtk_style_context_add_class(gtk_widget_get_style_context(btn),
                                  sel ? "hud-font-row-active" : "hud-font-row");

      GtkWidget* hbox = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
      GtkWidget* name_lbl = gtk_label_new(fi.displayName.c_str());
      gtk_label_set_xalign(GTK_LABEL(name_lbl), 0.0f);
      gtk_label_set_ellipsize(GTK_LABEL(name_lbl), PANGO_ELLIPSIZE_END);
      gtk_widget_set_hexpand(name_lbl, TRUE);
      if (!fi.family.empty()) {
        PangoAttrList* attrs = pango_attr_list_new();
        pango_attr_list_insert(attrs, pango_attr_family_new(fi.family.c_str()));
        gtk_label_set_attributes(GTK_LABEL(name_lbl), attrs);
        pango_attr_list_unref(attrs);
      }
      gtk_box_pack_start(GTK_BOX(hbox), name_lbl, TRUE, TRUE, 0);

      if (sel) {
        GtkWidget* chk = gtk_label_new("✓");
        gtk_style_context_add_class(gtk_widget_get_style_context(chk), "hud-font-check");
        gtk_box_pack_start(GTK_BOX(hbox), chk, FALSE, FALSE, 0);
      } else if (is_latin && fi.isMono && !fi.family.empty()) {
        GtkWidget* tag = gtk_label_new("等宽");
        gtk_style_context_add_class(gtk_widget_get_style_context(tag), "hud-font-tag");
        gtk_box_pack_start(GTK_BOX(hbox), tag, FALSE, FALSE, 0);
      }

      gtk_container_add(GTK_CONTAINER(btn), hbox);

      auto* ctx = new FontPickCtx{this, is_latin, fi.family};
      g_object_set_data_full(G_OBJECT(btn), "ldq-fp", ctx, +[](gpointer p) {
        delete static_cast<FontPickCtx*>(p);
      });
      auto pickCb = +[](GtkWidget* w, gpointer) {
        auto* c = static_cast<FontPickCtx*>(g_object_get_data(G_OBJECT(w), "ldq-fp"));
        if (!c) return;
        if (c->is_latin) c->app->prefs_.termFontLatin = c->family;
        else c->app->prefs_.termFontCjk = c->family;
        saveTermPrefs(c->app->prefs_);
        c->app->updateFontMetrics();
        c->app->hud_font_search_.clear();
        c->app->hud_page_ = "display";
        c->app->rebuildHudPanel();
      };
      g_signal_connect(btn, "clicked", G_CALLBACK(pickCb), nullptr);
      gtk_box_pack_start(GTK_BOX(card), btn, FALSE, FALSE, 0);

      if (i + 1 < filtered.size() && !sel && filtered[i + 1]->family != selected) {
        GtkWidget* div = gtk_separator_new(GTK_ORIENTATION_HORIZONTAL);
        gtk_style_context_add_class(gtk_widget_get_style_context(div), "hud-font-divider");
        gtk_box_pack_start(GTK_BOX(card), div, FALSE, FALSE, 0);
      }
    }

    gtk_box_pack_start(GTK_BOX(hud_font_list_box_), card, FALSE, FALSE, 0);
    gtk_widget_show_all(hud_font_list_box_);
  }

  static void onLatinFontMenuClicked(GtkWidget*, gpointer data) {
    auto* self = static_cast<TermViewerApp*>(data);
    self->hud_font_search_.clear();
    self->hud_page_ = "font-latin";
    self->rebuildHudPanel();
  }

  static void onCjkFontMenuClicked(GtkWidget*, gpointer data) {
    auto* self = static_cast<TermViewerApp*>(data);
    self->hud_font_search_.clear();
    self->hud_page_ = "font-cjk";
    self->rebuildHudPanel();
  }

  void applyThemeAndSchemeChange(bool save_prefs = true) {
    resolveEffectiveTheme();
    if (save_prefs) saveTermPrefs(prefs_);
    applyCss();
    for (auto& t : tabs_) {
      if (t->buffer) t->buffer->applyColorScheme(*scheme_);
    }
    rebuildTabBar();
    if (btn_min_) gtk_widget_queue_draw(btn_min_);
    if (btn_max_) gtk_widget_queue_draw(btn_max_);
    if (btn_close_) gtk_widget_queue_draw(btn_close_);
    if (fab_box_) gtk_widget_queue_draw(fab_box_);
    if (canvas_) gtk_widget_queue_draw(canvas_);
  }

  double resolveCanvasDpi(PangoContext* pctx = nullptr) const {
    if (!pctx && canvas_) pctx = gtk_widget_get_pango_context(canvas_);
    double dpi = pctx ? pango_cairo_context_get_resolution(pctx) : -1.0;
    if (dpi <= 0.0) {
      gint xft_dpi = 0;
      if (GtkSettings* st = gtk_settings_get_default()) {
        g_object_get(st, "gtk-xft-dpi", &xft_dpi, nullptr);
      }
      dpi = (xft_dpi > 0) ? (static_cast<double>(xft_dpi) / 1024.0) : 96.0;
    }
    return dpi;
  }

  void checkFontDpiChanged() {
    if (shutting_down_ || !canvas_) return;
    double dpi = resolveCanvasDpi();
    int sf = gtk_widget_get_scale_factor(canvas_);
    if (last_font_dpi_ <= 0.0 || std::abs(dpi - last_font_dpi_) > 0.5 || sf != last_scale_factor_) {
      updateFontMetrics();
    }
  }

  void updateFontMetrics() {
    if (!canvas_) return;
    PangoContext* pctx = gtk_widget_get_pango_context(canvas_);
    PangoLayout* layout = pango_layout_new(pctx);
    // Measure strictly from the primary Latin monospace font so CJK fallback metrics
    // (e.g. Noto Sans Mono CJK SC) do not inflate cell_h and halve terminal row count.
    PangoFontDescription* latin_desc = createLatinOnlyFontDesc(false, false);
    pango_layout_set_font_description(layout, latin_desc);
    pango_layout_set_text(layout, "MMMMMMMMMM", 10);
    PangoRectangle ink{}, logical{};
    pango_layout_get_extents(layout, &ink, &logical);
    // Query metrics directly from the primary Latin monospace font with an explicit
    // "en" language tag. Passing nullptr on CJK locales (e.g. zh_CN) unions CJK
    // fallback fontset metrics (Noto Sans CJK), inflating ascent by +3..4px and
    // pushing the baseline and underscores down toward the next line.
    PangoLanguage* latin_lang = pango_language_from_string("en");
    PangoFont* primary_font = pango_context_load_font(pctx, latin_desc);
    PangoFontMetrics* metrics = primary_font
                                    ? pango_font_get_metrics(primary_font, latin_lang)
                                    : pango_context_get_metrics(pctx, latin_desc, latin_lang);
    double measured_w = static_cast<double>(logical.width) / (10.0 * PANGO_SCALE);
    double asc = static_cast<double>(pango_font_metrics_get_ascent(metrics)) / PANGO_SCALE;
    double des = static_cast<double>(pango_font_metrics_get_descent(metrics)) / PANGO_SCALE;
    double natural_h = std::max(10.0, std::ceil(asc + des) + 1.0);
    double dpi = resolveCanvasDpi(pctx);
    last_font_dpi_ = dpi;
    last_scale_factor_ = gtk_widget_get_scale_factor(canvas_);
    double font_px = prefs_.fontSizePt * (dpi / 72.0);

    cell_w_ = (prefs_.cellWidth > 0.01) ? std::max(4.5, font_px * prefs_.cellWidth) : std::max(5.0, measured_w);
    cell_h_ = (prefs_.lineHeight > 0.01) ? std::max(10.0, std::round(font_px * prefs_.lineHeight)) : natural_h;
    // Allow negative centering offset when explicit lineHeight is tighter than asc + des
    // (matches Windows TermRenderer::measureCellMetrics) so text and cursor stay vertically aligned.
    glyph_y_offset_ = (cell_h_ - (asc + des)) * 0.5;
    baseline_ = asc + glyph_y_offset_;

    pango_font_metrics_unref(metrics);
    if (primary_font) g_object_unref(primary_font);
    pango_font_description_free(latin_desc);
    g_object_unref(layout);
    clearGlyphCache();
    recomputeGridSize(true);
    if (canvas_) gtk_widget_queue_draw(canvas_);
  }

  void applyGridResize(int nc, int nr) {
    if (nc == grid_cols_ && nr == grid_rows_) return;
    grid_cols_ = nc;
    grid_rows_ = nr;
    for (auto& t : tabs_) {
      if (t->buffer) t->buffer->resize(grid_cols_, grid_rows_);
      if (t->status == TabStatus::Connected) {
        sendTabResize(t->local_id, static_cast<uint16_t>(grid_cols_), static_cast<uint16_t>(grid_rows_));
      }
    }
    if (hud_summary_lbl_) {
      char sub[96]{};
      std::snprintf(sub, sizeof(sub), "%zu 个标签 · %d×%d", tabs_.size(), grid_cols_, grid_rows_);
      gtk_label_set_text(GTK_LABEL(hud_summary_lbl_), sub);
    }
    syncScrollbar();
    if (canvas_) gtk_widget_queue_draw(canvas_);
  }

  static gboolean onResizeDebounceTimer(gpointer data) {
    auto* self = static_cast<TermViewerApp*>(data);
    self->resize_timer_id_ = 0;
    if (self->shutting_down_) return G_SOURCE_REMOVE;
    if (self->pending_grid_cols_ > 0 && self->pending_grid_rows_ > 0) {
      self->applyGridResize(self->pending_grid_cols_, self->pending_grid_rows_);
    }
    return G_SOURCE_REMOVE;
  }

  void recomputeGridSize(bool immediate = false) {
    if (!canvas_) return;
    int aw = gtk_widget_get_allocated_width(canvas_);
    int ah = gtk_widget_get_allocated_height(canvas_);
    if (aw <= 1 || ah <= 1) return;
    int nc = std::clamp(static_cast<int>(std::floor((aw - kPadX * 2.0) / cell_w_)), 20, 400);
    int nr = std::clamp(static_cast<int>(std::floor((ah - kPadY * 2.0) / cell_h_)), 5, 180);
    if (immediate) {
      if (resize_timer_id_ != 0) { g_source_remove(resize_timer_id_); resize_timer_id_ = 0; }
      pending_grid_cols_ = nc;
      pending_grid_rows_ = nr;
      applyGridResize(nc, nr);
      return;
    }
    if (nc == grid_cols_ && nr == grid_rows_) {
      if (resize_timer_id_ != 0) { g_source_remove(resize_timer_id_); resize_timer_id_ = 0; }
      pending_grid_cols_ = nc;
      pending_grid_rows_ = nr;
      return;
    }
    // Debounce interactive window drags (aligned with macOS TermAppController.swift) so bash/readline
    // doesn't get hit with dozens of SIGWINCH redraw storms racing libvterm reflow mid-drag.
    pending_grid_cols_ = nc;
    pending_grid_rows_ = nr;
    if (resize_timer_id_ != 0) g_source_remove(resize_timer_id_);
    resize_timer_id_ = g_timeout_add(60, &TermViewerApp::onResizeDebounceTimer, this);
  }

  TabState* findTab(uint32_t local_id) {
    for (auto& t : tabs_) if (t->local_id == local_id) return t.get();
    return nullptr;
  }

  TabState* findTabBySession(const std::string& sid) {
    if (sid.empty()) return nullptr;
    for (auto& t : tabs_) if (t->session_id == sid) return t.get();
    return nullptr;
  }

  TabState* activeTab() { return findTab(active_local_id_); }

  void sendTabInput(uint32_t local_id, const char* data, size_t len) {
    if (!data || len == 0) return;
    std::vector<uint8_t> pkt(4 + len);
    write_u32le(pkt.data(), local_id);
    std::memcpy(pkt.data() + 4, data, len);
    client_.send_frame(kMsgTabInput, pkt);
    if (auto* t = findTab(local_id); t && t->buffer) {
      t->buffer->scrollToBottom();
      if (local_id == active_local_id_) syncScrollbar();
    }
  }

  void sendTabResize(uint32_t local_id, uint16_t cols, uint16_t rows) {
    uint8_t pkt[8]{};
    write_u32le(pkt, local_id);
    write_u16le(pkt + 4, cols);
    write_u16le(pkt + 6, rows);
    client_.send_frame(kMsgTabResize, pkt, sizeof(pkt));
  }

  void sendTabDetach(uint32_t local_id) {
    uint8_t pkt[4]{};
    write_u32le(pkt, local_id);
    client_.send_frame(kMsgTabDetach, pkt, sizeof(pkt));
  }

  void sendTabKill(uint32_t local_id, const std::string& sid) {
    std::ostringstream oss;
    oss << "{\"localId\":" << local_id << ",\"sessionId\":\"" << jsonEscape(sid) << "\"}";
    client_.send_json(kMsgTabKill, oss.str());
  }

  void sendOpenTabReq(
      TabState* t,
      const std::string& action,
      bool use_saved_creds = true,
      const std::string& username = "",
      const std::string& password = "",
      const std::string& domain = "",
      bool force_logon = false) {
    if (!t) return;
    std::ostringstream oss;
    oss << "{\"localId\":" << t->local_id
        << ",\"action\":\"" << jsonEscape(action) << "\""
        << ",\"sessionId\":\"" << jsonEscape(t->session_id) << "\""
        << ",\"shell\":\"" << jsonEscape(t->shell) << "\""
        << ",\"title\":\"" << jsonEscape(t->custom_title ? t->title : "") << "\""
        << ",\"cols\":" << grid_cols_
        << ",\"rows\":" << grid_rows_
        << ",\"lastSeq\":" << t->last_seq
        << ",\"useSavedCreds\":" << (use_saved_creds ? "true" : "false");
    if (force_logon) {
      oss << ",\"forceLogon\":true"
          << ",\"username\":\"" << jsonEscape(username) << "\""
          << ",\"password\":\"" << jsonEscape(password) << "\""
          << ",\"domain\":\"" << jsonEscape(domain) << "\"";
    }
    oss << "}";
    client_.send_json(kMsgOpenTab, oss.str());
  }

  TabState* createTabObject(const std::string& shell, const std::string& session_id, const std::string& title) {
    auto tab = std::make_unique<TabState>();
    tab->local_id = next_local_id_++;
    tab->shell = shell;
    tab->session_id = session_id;
    tab->title = title.empty() ? "新终端" : title;
    tab->status = TabStatus::Connecting;
    tab->buffer = std::make_unique<TerminalBuffer>(grid_cols_, grid_rows_, *scheme_);
    tab->buffer->setContrastBoostMode(contrastBoostToMode(prefs_.contrastBoost));

    uint32_t lid = tab->local_id;
    tab->buffer->setOutputCallback([this, lid](const char* s, size_t len) { sendTabInput(lid, s, len); });
    tab->buffer->setTitleCallback([this, lid](const std::string& nt) {
      if (auto* t = findTab(lid); t && !t->custom_title && !nt.empty()) {
        t->title = nt;
        rebuildTabBar();
        updateWindowTitle();
      }
    });
    tab->buffer->setClipboardCallback([](int mask, const std::string& utf8) {
      if (utf8.empty()) return;
      if ((mask & VTERM_SELECTION_PRIMARY) != 0) {
        GtkClipboard* pri = gtk_clipboard_get(GDK_SELECTION_PRIMARY);
        gtk_clipboard_set_text(pri, utf8.c_str(), static_cast<gint>(utf8.size()));
      }
      if (mask == 0 || (mask & (VTERM_SELECTION_CLIPBOARD | VTERM_SELECTION_SELECT)) != 0) {
        GtkClipboard* cb = gtk_clipboard_get(GDK_SELECTION_CLIPBOARD);
        gtk_clipboard_set_text(cb, utf8.c_str(), static_cast<gint>(utf8.size()));
        gtk_clipboard_store(cb);
      }
    });
    tab->buffer->setNotificationCallback([this, lid](const TermNotification& n) {
      handleTabNotification(lid, n);
    });
    TabState* raw = tab.get();
    tabs_.push_back(std::move(tab));
    if (active_local_id_ == 0) active_local_id_ = raw->local_id;
    return raw;
  }

  void openNewTab(const std::string& shell) {
    auto* t = createTabObject(shell, "", "新终端");
    switchToTab(t->local_id);
    sendOpenTabReq(t, "create");
  }

  void attachSessionTab(const RemoteSessionInfo& info, bool focus) {
    if (auto* existing = findTabBySession(info.session_id)) {
      if (focus) switchToTab(existing->local_id);
      if (existing->status != TabStatus::Connected) {
        existing->status = TabStatus::Connecting;
        sendOpenTabReq(existing, "attach");
      }
      return;
    }
    auto* t = createTabObject("", info.session_id, info.title);
    t->shell_label = info.shell_label;
    t->elevated = info.elevated;
    t->custom_title = info.custom_title;
    if (focus || active_local_id_ == 0) switchToTab(t->local_id);
    else rebuildTabBar();
    sendOpenTabReq(t, "attach");
  }

  void focusOrAttachSession(const std::string& sid) {
    if (auto* existing = findTabBySession(sid)) {
      switchToTab(existing->local_id);
      return;
    }
    for (const auto& s : remote_sessions_) {
      if (s.session_id == sid) {
        attachSessionTab(s, true);
        return;
      }
    }
    RemoteSessionInfo tmp;
    tmp.session_id = sid;
    tmp.title = "终端";
    attachSessionTab(tmp, true);
  }

  void claimActiveTabSize(bool force = false) {
    auto* t = activeTab();
    if (!t || t->status != TabStatus::Connected || !t->buffer) return;
    if (grid_cols_ < 20 || grid_rows_ < 5) return;
    int64_t now = nowMonotonicMs();
    if (!force && (now - last_claim_ms_) < 400) return;
    last_claim_ms_ = now;
    if (t->buffer->cols() != grid_cols_ || t->buffer->rows() != grid_rows_) {
      t->buffer->resize(grid_cols_, grid_rows_);
    }
    sendTabResize(t->local_id, static_cast<uint16_t>(grid_cols_), static_cast<uint16_t>(grid_rows_));
  }

  void switchToTab(uint32_t local_id) {
    auto* t = findTab(local_id);
    if (!t) return;
    if (editing_tab_id_ != 0 && editing_tab_id_ != local_id) {
      commitInlineRenameTab(true);
    }
    bool had_notif = t->has_notification;
    t->has_notification = false;
    closeDbusNotificationForTab(t);
    bool changed = (active_local_id_ != local_id);
    active_local_id_ = local_id;
    if (changed && t->status == TabStatus::Connected) {
      claimActiveTabSize(true);
    }
    if (had_notif && editing_tab_id_ == 0 && !drag_active_) {
      rebuildTabBar();
    } else if (changed) {
      updateTabBarActiveStyles();
    }
    if (changed) {
      updateWindowTitle();
      updateBanner();
      syncScrollbar();
      if (canvas_) gtk_widget_queue_draw(canvas_);
    }
    if (editing_tab_id_ != local_id && canvas_) {
      gtk_widget_grab_focus(canvas_);
    }
  }

  void detachAndCloseTab(uint32_t local_id) {
    if (editing_tab_id_ == local_id) {
      editing_tab_id_ = 0;
      rename_entry_ = nullptr;
    }
    if (drag_candidate_id_ == local_id) {
      resetTabDragState();
    }
    size_t idx = tabs_.size();
    for (size_t i = 0; i < tabs_.size(); ++i) {
      if (tabs_[i]->local_id == local_id) { idx = i; break; }
    }
    if (idx >= tabs_.size()) return;
    closeDbusNotificationForTab(tabs_[idx].get());
    sendTabDetach(local_id);
    tabs_.erase(tabs_.begin() + static_cast<ptrdiff_t>(idx));
    if (tabs_.empty()) {
      captureWindowPosBeforeClose();
      gtk_widget_destroy(window_);
      return;
    }
    if (active_local_id_ == local_id) {
      active_local_id_ = tabs_[std::min(idx, tabs_.size() - 1)]->local_id;
    }
    rebuildTabBar();
    updateWindowTitle();
    updateBanner();
    syncScrollbar();
    if (canvas_) gtk_widget_queue_draw(canvas_);
  }

  void killTab(uint32_t local_id) {
    auto* t = findTab(local_id);
    if (!t) return;
    sendTabKill(local_id, t->session_id);
    detachAndCloseTab(local_id);
  }

  void retryActiveTab() {
    if (backend_disconnected_ && local_mode) {
      local_bridge_retry_attempt_ = 0;
      reconnectLocalBridge();
      return;
    }
    auto* t = activeTab();
    if (!t) return;
    t->status = TabStatus::Connecting;
    t->reconnect_attempt = 0;
    t->last_error.clear();
    updateBanner();
    sendOpenTabReq(t, t->session_id.empty() ? "create" : "attach");
  }

  void reconnectLocalBridge() {
    if (!local_mode || !backend_disconnected_ || shutting_down_) return;
    client_.stop();
    if (local_bridge_pid_ > 0) {
      kill(local_bridge_pid_, SIGTERM);
      int status = 0;
      waitpid(local_bridge_pid_, &status, WNOHANG);
      local_bridge_pid_ = -1;
    }
    if (!local_bridge_sock_.empty()) {
      unlink(local_bridge_sock_.c_str());
      local_bridge_sock_.clear();
    }
    if (!spawnLocalHostBridge()) {
      ++local_bridge_retry_attempt_;
      updateBanner();
      return;
    }
    backend_disconnected_ = false;
    local_bridge_retry_attempt_ = 0;
    client_.start(
        sock_path,
        [this](uint8_t mt, std::vector<uint8_t> payload) {
          InboundMsg m;
          m.msg_type = mt;
          m.payload = std::move(payload);
          enqueueInbound(std::move(m));
        },
        [this](std::string reason) {
          InboundMsg m;
          m.disconnected = true;
          m.reason = std::move(reason);
          enqueueInbound(std::move(m));
        });
  }

  void updateWindowTitle() {
    if (!window_) return;
    std::string dev = local_mode ? "本机" : (device_name_.empty() ? "远程设备" : device_name_);
    if (auto* t = activeTab(); t && !t->title.empty()) {
      gtk_window_set_title(GTK_WINDOW(window_), (dev + " - " + t->title).c_str());
    } else {
      std::string fallback = local_mode ? "LDQ 本机终端" : "LDQ 远程终端";
      gtk_window_set_title(GTK_WINDOW(window_), (dev + " - " + fallback).c_str());
    }
  }

  void updateStatusPill() {
    if (!status_label_) return;
    std::string text;
    if (local_mode) {
      text = route_connected_ ? "本机" : "已断开";
    } else if (!route_connected_) {
      text = route_label_.empty() ? "离线" : route_label_;
    } else {
      text = device_name_ + " " + (route_label_.empty() ? "已连接" : route_label_);
      if (rtt_ms_ > 0.0) {
        char buf[32]{};
        std::snprintf(buf, sizeof(buf), " · %.0fms", rtt_ms_);
        text += buf;
      }
    }
    gtk_label_set_text(GTK_LABEL(status_label_), text.c_str());
    applyCss();
  }

  void updateBanner() {
    if (!banner_box_ || !banner_label_) return;
    auto* t = activeTab();
    if (!t) { gtk_widget_hide(banner_box_); return; }
    if (t->status == TabStatus::Reconnecting) {
      std::string msg = "连接已断开，正在自动重连";
      if (!t->last_error.empty()) msg += "（" + t->last_error + "）";
      gtk_label_set_text(GTK_LABEL(banner_label_), msg.c_str());
      gtk_widget_show(banner_retry_btn_);
      gtk_widget_show(banner_box_);
    } else if (t->status == TabStatus::Error) {
      gtk_label_set_text(GTK_LABEL(banner_label_), t->last_error.empty() ? "打开终端失败" : t->last_error.c_str());
      gtk_widget_show(banner_retry_btn_);
      gtk_widget_show(banner_box_);
    } else {
      gtk_widget_hide(banner_box_);
    }
  }

  void resetTabDragState() {
    if (drag_pill_) {
      gtk_style_context_remove_class(gtk_widget_get_style_context(drag_pill_), "ldq-tab-dragging");
    }
    if (drag_ev_widget_) {
      if (GdkWindow* gw = gtk_widget_get_window(drag_ev_widget_)) {
        gdk_window_set_cursor(gw, nullptr);
      }
    }
    drag_candidate_id_ = 0;
    drag_active_ = false;
    drag_reordered_ = false;
    drag_pill_ = nullptr;
    drag_ev_widget_ = nullptr;
    drag_widths_.clear();
  }

  void sendTabReorder() {
    std::vector<std::string> sids;
    sids.reserve(tabs_.size());
    for (const auto& t : tabs_) {
      if (!t->session_id.empty()) sids.push_back(t->session_id);
    }
    if (sids.size() < 2) return;
    std::ostringstream oss;
    oss << "{\"sessionIds\":[";
    for (size_t i = 0; i < sids.size(); ++i) {
      if (i > 0) oss << ",";
      oss << "\"" << jsonEscape(sids[i]) << "\"";
    }
    oss << "]}";
    client_.send_json(kMsgTabReorder, oss.str());
  }

  void updateTabBarActiveStyles() {
    for (const auto& tw : tab_widgets_) {
      bool is_active = (tw.local_id == active_local_id_);
      if (tw.pill) {
        GtkStyleContext* sc = gtk_widget_get_style_context(tw.pill);
        if (is_active) {
          gtk_style_context_add_class(sc, "ldq-tab-active");
          gtk_style_context_remove_class(sc, "ldq-tab");
        } else {
          gtk_style_context_add_class(sc, "ldq-tab");
          gtk_style_context_remove_class(sc, "ldq-tab-active");
        }
      }
      if (tw.icon) {
        auto* c = static_cast<IconDrawCtx*>(g_object_get_data(G_OBJECT(tw.icon), "ldq-ico"));
        if (c) {
          c->color = is_active ? scheme_->textPrimary : scheme_->textMuted;
          gtk_widget_queue_draw(tw.icon);
        }
      }
    }
  }

  void beginInlineRenameTab(uint32_t local_id) {
    if (!findTab(local_id)) return;
    if (editing_tab_id_ == local_id && rename_entry_) {
      gtk_widget_grab_focus(rename_entry_);
      gtk_editable_select_region(GTK_EDITABLE(rename_entry_), 0, -1);
      return;
    }
    if (editing_tab_id_ != 0) {
      commitInlineRenameTab(true);
    }
    resetTabDragState();
    active_local_id_ = local_id;
    editing_tab_id_ = local_id;
    committing_rename_ = false;
    rebuildTabBar();
    updateWindowTitle();
    updateBanner();
    syncScrollbar();
    if (canvas_) gtk_widget_queue_draw(canvas_);
  }

  void commitInlineRenameTab(bool commit) {
    if (committing_rename_ || editing_tab_id_ == 0) return;
    committing_rename_ = true;
    uint32_t lid = editing_tab_id_;
    std::string next_title;
    if (commit && rename_entry_) {
      const char* raw = gtk_entry_get_text(GTK_ENTRY(rename_entry_));
      next_title = raw ? std::string(raw) : std::string();
      while (!next_title.empty() && static_cast<unsigned char>(next_title.front()) <= 0x20) {
        next_title.erase(next_title.begin());
      }
      while (!next_title.empty() && static_cast<unsigned char>(next_title.back()) <= 0x20) {
        next_title.pop_back();
      }
    }
    editing_tab_id_ = 0;
    rename_entry_ = nullptr;
    if (commit && !next_title.empty()) {
      if (auto* t = findTab(lid); t && next_title != t->title) {
        t->title = next_title;
        t->custom_title = true;
        if (!t->session_id.empty()) {
          std::ostringstream oss;
          oss << "{\"localId\":" << lid
              << ",\"sessionId\":\"" << jsonEscape(t->session_id)
              << "\",\"title\":\"" << jsonEscape(next_title) << "\"}";
          client_.send_json(kMsgTabRename, oss.str());
        }
      }
    }
    rebuildTabBar();
    updateWindowTitle();
    committing_rename_ = false;
    if (canvas_) gtk_widget_grab_focus(canvas_);
  }

  void rebuildTabBar() {
    if (!tabs_box_) return;
    resetTabDragState();
    rename_entry_ = nullptr;
    tab_widgets_.clear();
    clearContainer(tabs_box_);
    for (auto& t : tabs_) {
      uint32_t lid = t->local_id;
      bool is_active = (lid == active_local_id_);
      bool is_editing = (lid == editing_tab_id_);
      GtkWidget* pill = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 3);
      gtk_style_context_add_class(gtk_widget_get_style_context(pill), is_active ? "ldq-tab-active" : "ldq-tab");

      uint32_t ico_col = is_active ? scheme_->textPrimary : scheme_->textMuted;
      GtkWidget* icon = makeIconWidget(15, 15, drawIconTerminalPrompt, &ico_col);

      if (is_editing) {
        gtk_widget_set_margin_start(icon, 10);
        gtk_box_pack_start(GTK_BOX(pill), icon, FALSE, FALSE, 2);
        GtkWidget* entry = gtk_entry_new();
        rename_entry_ = entry;
        gtk_style_context_add_class(gtk_widget_get_style_context(entry), "ldq-tab-rename-entry");
        gtk_entry_set_has_frame(GTK_ENTRY(entry), FALSE);
        gtk_entry_set_text(GTK_ENTRY(entry), t->title.c_str());
        int wchars = std::clamp(static_cast<int>(t->title.size()) + 2, 10, 24);
        gtk_entry_set_width_chars(GTK_ENTRY(entry), wchars);
        gtk_entry_set_max_length(GTK_ENTRY(entry), 120);
        gtk_widget_set_valign(entry, GTK_ALIGN_CENTER);

        g_signal_connect(entry, "activate", G_CALLBACK(+[](GtkEntry*, gpointer data) {
          static_cast<TermViewerApp*>(data)->commitInlineRenameTab(true);
        }), this);
        g_signal_connect(entry, "key-press-event", G_CALLBACK(+[](GtkWidget*, GdkEventKey* ev, gpointer data) -> gboolean {
          if (ev->keyval == GDK_KEY_Escape) {
            static_cast<TermViewerApp*>(data)->commitInlineRenameTab(false);
            return TRUE;
          }
          return FALSE;
        }), this);
        auto* fctx = new std::tuple<TermViewerApp*, uint32_t, GtkWidget*>(this, lid, entry);
        g_object_set_data_full(G_OBJECT(entry), "ldq-rfctx", fctx, +[](gpointer d) {
          delete static_cast<std::tuple<TermViewerApp*, uint32_t, GtkWidget*>*>(d);
        });
        auto focusOutCb = +[](GtkWidget* w, GdkEventFocus*, gpointer) -> gboolean {
          auto* tp = static_cast<std::tuple<TermViewerApp*, uint32_t, GtkWidget*>*>(g_object_get_data(G_OBJECT(w), "ldq-rfctx"));
          if (!tp) return FALSE;
          auto* self = std::get<0>(*tp);
          uint32_t elid = std::get<1>(*tp);
          GtkWidget* ew = std::get<2>(*tp);
          if (self->committing_rename_ || self->editing_tab_id_ != elid || self->rename_entry_ != ew) return FALSE;
          auto* idCtx = new std::tuple<TermViewerApp*, uint32_t, GtkWidget*>(self, elid, ew);
          g_idle_add(+[](gpointer d) -> gboolean {
            auto* p = static_cast<std::tuple<TermViewerApp*, uint32_t, GtkWidget*>*>(d);
            auto* s = std::get<0>(*p);
            uint32_t id = std::get<1>(*p);
            GtkWidget* e = std::get<2>(*p);
            delete p;
            if (!s->committing_rename_ && s->editing_tab_id_ == id && s->rename_entry_ == e) {
              s->commitInlineRenameTab(true);
            }
            return G_SOURCE_REMOVE;
          }, idCtx);
          return FALSE;
        };
        g_signal_connect(entry, "focus-out-event", G_CALLBACK(focusOutCb), nullptr);

        gtk_box_pack_start(GTK_BOX(pill), entry, FALSE, FALSE, 0);

        auto* grabCtx = new std::tuple<TermViewerApp*, uint32_t, GtkWidget*>(this, lid, entry);
        g_idle_add(+[](gpointer d) -> gboolean {
          auto* p = static_cast<std::tuple<TermViewerApp*, uint32_t, GtkWidget*>*>(d);
          auto* s = std::get<0>(*p);
          uint32_t id = std::get<1>(*p);
          GtkWidget* e = std::get<2>(*p);
          delete p;
          if (s->editing_tab_id_ == id && s->rename_entry_ == e) {
            gtk_widget_grab_focus(e);
            gtk_editable_select_region(GTK_EDITABLE(e), 0, -1);
          }
          return G_SOURCE_REMOVE;
        }, grabCtx);
      } else {
        std::string label_txt = t->title;
        if (t->status == TabStatus::Connecting || t->status == TabStatus::Reconnecting) label_txt += " …";
        else if (t->status == TabStatus::Exited) label_txt += " [已退出]";
        GtkWidget* lbl = gtk_label_new(label_txt.c_str());
        gtk_style_context_add_class(gtk_widget_get_style_context(lbl), "ldq-tab-label");
        gtk_label_set_ellipsize(GTK_LABEL(lbl), PANGO_ELLIPSIZE_END);
        gtk_label_set_max_width_chars(GTK_LABEL(lbl), 22);
        gtk_label_set_xalign(GTK_LABEL(lbl), 0.0f);

        GtkWidget* inner = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
        gtk_widget_set_margin_start(inner, 10);
        gtk_widget_set_margin_end(inner, 2);
        gtk_box_pack_start(GTK_BOX(inner), icon, FALSE, FALSE, 0);
        gtk_box_pack_start(GTK_BOX(inner), lbl, TRUE, TRUE, 0);
        if (!is_active && t->has_notification && prefs_.notifyEnabled && prefs_.notifyTabBadge) {
          uint32_t dot_col = 0xF59E0Bu;
          gtk_box_pack_start(GTK_BOX(inner), makeIconWidget(8, 8, drawIconTabNotifyDot, &dot_col), FALSE, FALSE, 0);
        }

        GtkWidget* tab_ev = gtk_event_box_new();
        gtk_style_context_add_class(gtk_widget_get_style_context(tab_ev), "ldq-tab-ev");
        gtk_event_box_set_visible_window(GTK_EVENT_BOX(tab_ev), TRUE);
        gtk_event_box_set_above_child(GTK_EVENT_BOX(tab_ev), TRUE);
        gtk_widget_add_events(tab_ev, GDK_BUTTON_PRESS_MASK | GDK_BUTTON_RELEASE_MASK |
                                          GDK_POINTER_MOTION_MASK | GDK_BUTTON1_MOTION_MASK);
        gtk_widget_set_tooltip_text(tab_ev, "单击切换，双击重命名，拖动排序，中键关闭会话");
        gtk_container_add(GTK_CONTAINER(tab_ev), inner);

        auto* ctx = new std::tuple<TermViewerApp*, uint32_t, GtkWidget*>(this, lid, pill);
        g_object_set_data_full(G_OBJECT(tab_ev), "ldq-ctx", ctx, +[](gpointer d) {
          delete static_cast<std::tuple<TermViewerApp*, uint32_t, GtkWidget*>*>(d);
        });
        auto tabPressCb = +[](GtkWidget* w, GdkEventButton* ev, gpointer) -> gboolean {
          auto* p = static_cast<std::tuple<TermViewerApp*, uint32_t, GtkWidget*>*>(g_object_get_data(G_OBJECT(w), "ldq-ctx"));
          if (!p) return FALSE;
          auto* self = std::get<0>(*p);
          uint32_t id = std::get<1>(*p);
          GtkWidget* pill_w = std::get<2>(*p);
          if (ev->button == 2 && ev->type == GDK_BUTTON_PRESS) {
            self->killTab(id);
            return TRUE;
          }
          if (ev->button == 1 && (ev->type == GDK_BUTTON_PRESS || ev->type == GDK_2BUTTON_PRESS)) {
            gint dclick_ms = 400;
            if (GtkSettings* st = gtk_settings_get_default()) {
              g_object_get(st, "gtk-double-click-time", &dclick_ms, nullptr);
            }
            double dist = std::hypot(ev->x_root - self->last_tab_click_root_x_,
                                     ev->y_root - self->last_tab_click_root_y_);
            bool is_double = (ev->type == GDK_2BUTTON_PRESS) ||
                             (self->last_tab_click_id_ == id &&
                              (ev->time - self->last_tab_click_time_) <= static_cast<guint32>(std::max(150, dclick_ms)) &&
                              dist <= 8.0);
            if (is_double) {
              self->last_tab_click_id_ = 0;
              self->last_tab_click_time_ = 0;
              self->resetTabDragState();
              self->beginInlineRenameTab(id);
              return TRUE;
            }
            bool was_editing_other = (self->editing_tab_id_ != 0 && self->editing_tab_id_ != id);
            self->last_tab_click_id_ = id;
            self->last_tab_click_time_ = ev->time;
            self->last_tab_click_root_x_ = ev->x_root;
            self->last_tab_click_root_y_ = ev->y_root;
            self->switchToTab(id);
            if (!was_editing_other && self->editing_tab_id_ == 0 && self->tabs_.size() > 1) {
              self->drag_candidate_id_ = id;
              self->drag_active_ = false;
              self->drag_reordered_ = false;
              self->drag_start_root_x_ = ev->x_root;
              self->drag_anchor_root_x_ = ev->x_root;
              self->drag_pill_ = pill_w;
              self->drag_ev_widget_ = w;
            }
            return TRUE;
          }
          return FALSE;
        };
        auto tabMotionCb = +[](GtkWidget* w, GdkEventMotion* ev, gpointer) -> gboolean {
          auto* p = static_cast<std::tuple<TermViewerApp*, uint32_t, GtkWidget*>*>(g_object_get_data(G_OBJECT(w), "ldq-ctx"));
          if (!p) return FALSE;
          auto* self = std::get<0>(*p);
          uint32_t id = std::get<1>(*p);
          if (self->drag_candidate_id_ != id || self->editing_tab_id_ != 0) return FALSE;
          if ((ev->state & GDK_BUTTON1_MASK) == 0) {
            bool did = self->drag_active_ && self->drag_reordered_;
            self->resetTabDragState();
            if (did) self->sendTabReorder();
            return TRUE;
          }
          if (!self->drag_active_) {
            if (self->tabs_.size() < 2 || std::abs(ev->x_root - self->drag_start_root_x_) < 6.0) {
              return TRUE;
            }
            self->drag_active_ = true;
            self->drag_reordered_ = false;
            self->last_tab_click_id_ = 0;
            self->last_tab_click_time_ = 0;
            self->drag_widths_.clear();
            for (const auto& tw : self->tab_widgets_) {
              GtkAllocation a{};
              if (tw.pill) gtk_widget_get_allocation(tw.pill, &a);
              self->drag_widths_.push_back(std::max(40, a.width));
            }
            if (self->drag_pill_) {
              gtk_style_context_add_class(gtk_widget_get_style_context(self->drag_pill_), "ldq-tab-dragging");
            }
            if (GdkWindow* gw = gtk_widget_get_window(w)) {
              if (GdkDisplay* disp = gdk_window_get_display(gw)) {
                if (GdkCursor* cur = gdk_cursor_new_from_name(disp, "grabbing")) {
                  gdk_window_set_cursor(gw, cur);
                  g_object_unref(cur);
                }
              }
            }
          }
          size_t idx = self->tabs_.size();
          for (size_t i = 0; i < self->tabs_.size(); ++i) {
            if (self->tabs_[i]->local_id == id) { idx = i; break; }
          }
          if (idx >= self->tabs_.size() || idx >= self->drag_widths_.size()) return TRUE;
          constexpr double kTabSpacing = 2.0;
          double delta = ev->x_root - self->drag_anchor_root_x_;
          while (idx > 0 && idx - 1 < self->drag_widths_.size()) {
            double prev_w = static_cast<double>(self->drag_widths_[idx - 1]);
            if (delta < -(prev_w * 0.5 + kTabSpacing)) {
              std::swap(self->tabs_[idx], self->tabs_[idx - 1]);
              std::swap(self->tab_widgets_[idx], self->tab_widgets_[idx - 1]);
              std::swap(self->drag_widths_[idx], self->drag_widths_[idx - 1]);
              if (self->drag_pill_) {
                gtk_box_reorder_child(GTK_BOX(self->tabs_box_), self->drag_pill_, static_cast<gint>(idx - 1));
              }
              self->drag_anchor_root_x_ -= (prev_w + kTabSpacing);
              delta = ev->x_root - self->drag_anchor_root_x_;
              --idx;
              self->drag_reordered_ = true;
            } else {
              break;
            }
          }
          while (idx + 1 < self->tabs_.size() && idx + 1 < self->drag_widths_.size()) {
            double next_w = static_cast<double>(self->drag_widths_[idx + 1]);
            if (delta > (next_w * 0.5 + kTabSpacing)) {
              std::swap(self->tabs_[idx], self->tabs_[idx + 1]);
              std::swap(self->tab_widgets_[idx], self->tab_widgets_[idx + 1]);
              std::swap(self->drag_widths_[idx], self->drag_widths_[idx + 1]);
              if (self->drag_pill_) {
                gtk_box_reorder_child(GTK_BOX(self->tabs_box_), self->drag_pill_, static_cast<gint>(idx + 1));
              }
              self->drag_anchor_root_x_ += (next_w + kTabSpacing);
              delta = ev->x_root - self->drag_anchor_root_x_;
              ++idx;
              self->drag_reordered_ = true;
            } else {
              break;
            }
          }
          return TRUE;
        };
        auto tabReleaseCb = +[](GtkWidget* w, GdkEventButton* ev, gpointer) -> gboolean {
          if (ev->button != 1) return FALSE;
          auto* p = static_cast<std::tuple<TermViewerApp*, uint32_t, GtkWidget*>*>(g_object_get_data(G_OBJECT(w), "ldq-ctx"));
          if (!p) return FALSE;
          auto* self = std::get<0>(*p);
          uint32_t id = std::get<1>(*p);
          if (self->drag_candidate_id_ != id) return FALSE;
          bool did = self->drag_active_ && self->drag_reordered_;
          self->resetTabDragState();
          if (did) self->sendTabReorder();
          return TRUE;
        };
        auto tabGrabBrokenCb = +[](GtkWidget* w, GdkEventGrabBroken*, gpointer) -> gboolean {
          auto* p = static_cast<std::tuple<TermViewerApp*, uint32_t, GtkWidget*>*>(g_object_get_data(G_OBJECT(w), "ldq-ctx"));
          if (!p) return FALSE;
          auto* self = std::get<0>(*p);
          uint32_t id = std::get<1>(*p);
          if (self->drag_candidate_id_ == id) {
            bool did = self->drag_active_ && self->drag_reordered_;
            self->resetTabDragState();
            if (did) self->sendTabReorder();
          }
          return FALSE;
        };
        g_signal_connect(tab_ev, "button-press-event", G_CALLBACK(tabPressCb), nullptr);
        g_signal_connect(tab_ev, "motion-notify-event", G_CALLBACK(tabMotionCb), nullptr);
        g_signal_connect(tab_ev, "button-release-event", G_CALLBACK(tabReleaseCb), nullptr);
        g_signal_connect(tab_ev, "grab-broken-event", G_CALLBACK(tabGrabBrokenCb), nullptr);

        gtk_box_pack_start(GTK_BOX(pill), tab_ev, TRUE, TRUE, 0);
      }

      GtkWidget* close_btn = gtk_button_new();
      gtk_style_context_add_class(gtk_widget_get_style_context(close_btn), "ldq-tab-close");
      gtk_widget_set_size_request(close_btn, 20, 20);
      gtk_widget_set_valign(close_btn, GTK_ALIGN_CENTER);
      gtk_widget_set_tooltip_text(close_btn, "关闭标签页并结束会话 (Ctrl+Shift+W)");
      GtkWidget* close_ico = gtk_drawing_area_new();
      gtk_widget_set_size_request(close_ico, 10, 10);
      gtk_widget_set_halign(close_ico, GTK_ALIGN_CENTER);
      gtk_widget_set_valign(close_ico, GTK_ALIGN_CENTER);
      g_signal_connect(close_ico, "draw", G_CALLBACK(+[](GtkWidget* w, cairo_t* cr, gpointer data) -> gboolean {
        auto* self = static_cast<TermViewerApp*>(data);
        GtkWidget* btn = gtk_widget_get_parent(w);
        GtkWidget* pill_w = btn ? gtk_widget_get_parent(btn) : nullptr;
        bool hovered = btn && ((gtk_widget_get_state_flags(btn) & GTK_STATE_FLAG_PRELIGHT) != 0);
        bool active = pill_w && gtk_style_context_has_class(gtk_widget_get_style_context(pill_w), "ldq-tab-active");
        uint32_t fg = (hovered || active) ? self->scheme_->textPrimary : self->scheme_->textMuted;
        double cx = gtk_widget_get_allocated_width(w) * 0.5;
        double cy = gtk_widget_get_allocated_height(w) * 0.5;
        double r = 3.6;
        cairo_set_line_width(cr, 1.3);
        cairo_set_line_cap(cr, CAIRO_LINE_CAP_ROUND);
        cairoSetRgb(cr, fg, hovered ? 1.0 : 0.72);
        cairo_move_to(cr, cx - r, cy - r);
        cairo_line_to(cr, cx + r, cy + r);
        cairo_move_to(cr, cx + r, cy - r);
        cairo_line_to(cr, cx - r, cy + r);
        cairo_stroke(cr);
        return FALSE;
      }), this);
      gtk_container_add(GTK_CONTAINER(close_btn), close_ico);
      auto* cctx = new std::pair<TermViewerApp*, uint32_t>(this, lid);
      g_object_set_data_full(G_OBJECT(close_btn), "ldq-cctx", cctx, +[](gpointer d) {
        delete static_cast<std::pair<TermViewerApp*, uint32_t>*>(d);
      });
      auto closeClickCb = +[](GtkWidget* w, gpointer) {
        auto* p = static_cast<std::pair<TermViewerApp*, uint32_t>*>(g_object_get_data(G_OBJECT(w), "ldq-cctx"));
        if (p) p->first->killTab(p->second);
      };
      g_signal_connect(close_btn, "clicked", G_CALLBACK(closeClickCb), nullptr);

      gtk_box_pack_start(GTK_BOX(pill), close_btn, FALSE, FALSE, 0);
      gtk_box_pack_start(GTK_BOX(tabs_box_), pill, FALSE, FALSE, 0);
      tab_widgets_.push_back(TabPillWidgets{lid, pill, icon});
    }
    gtk_widget_show_all(tabs_box_);
    if (hud_summary_lbl_) {
      char sub[96]{};
      std::snprintf(sub, sizeof(sub), "%zu 个标签 · %d×%d", tabs_.size(), grid_cols_, grid_rows_);
      gtk_label_set_text(GTK_LABEL(hud_summary_lbl_), sub);
    }
  }

  void syncScrollbar() {
    if (!scroll_adj_) return;
    auto* t = activeTab();
    if (!t || !t->buffer) return;
    updating_scroll_adj_ = true;
    int sb = t->buffer->scrollbackSize();
    int rows = t->buffer->rows();
    int off = t->buffer->scrollOffset();
    gtk_adjustment_set_lower(scroll_adj_, 0.0);
    gtk_adjustment_set_upper(scroll_adj_, static_cast<double>(sb + rows));
    gtk_adjustment_set_page_size(scroll_adj_, static_cast<double>(rows));
    gtk_adjustment_set_page_increment(scroll_adj_, static_cast<double>(std::max(1, rows - 2)));
    gtk_adjustment_set_step_increment(scroll_adj_, 1.0);
    gtk_adjustment_set_value(scroll_adj_, static_cast<double>(std::clamp(sb - off, 0, sb)));
    updating_scroll_adj_ = false;
    if (scrollbar_) {
      if (sb > 0) gtk_widget_show(scrollbar_);
      else gtk_widget_hide(scrollbar_);
    }
  }

  void handleBackendDisconnected(const std::string& reason) {
    backend_disconnected_ = true;
    route_connected_ = false;
    route_label_ = "已断开";
    updateStatusPill();
    for (auto& t : tabs_) {
      if (t->status == TabStatus::Connected || t->status == TabStatus::Connecting) {
        if (local_mode) {
          t->status = TabStatus::Reconnecting;
          t->last_error = "本机终端宿主通道已断开";
        } else {
          t->status = TabStatus::Error;
          t->last_error = reason.empty() ? "终端后端已断开" : reason;
        }
      }
    }
    updateBanner();
  }

  void parseShellsArray(const ldq::json::Value* arr) {
    if (!arr || !arr->isArray()) return;
    available_shells_.clear();
    for (const auto& it : arr->arrVal) {
      if (!it.isObject()) continue;
      ShellOption sh;
      sh.id = it.getString("id");
      sh.label = it.getString("label", sh.id);
      sh.path = it.getString("path");
      if (!sh.id.empty()) available_shells_.push_back(std::move(sh));
    }
  }

  void parseSessionsArray(const ldq::json::Value* arr) {
    if (!arr || !arr->isArray()) return;
    remote_sessions_.clear();
    for (const auto& it : arr->arrVal) {
      if (!it.isObject()) continue;
      RemoteSessionInfo info;
      info.session_id = it.getString("sessionId");
      info.title = it.getString("title", "终端");
      info.shell_label = it.getString("shellLabel");
      info.state = it.getString("state", "running");
      info.elevated = it.getBool("elevated", false);
      info.custom_title = it.getBool("customTitle", false);
      info.attached_count = static_cast<int>(it.getNumber("attachedCount", 0));
      if (!info.session_id.empty()) remote_sessions_.push_back(std::move(info));
    }
    if (hud_open_ && hud_page_ == "account") rebuildHudPanel();
  }

  void handleMessage(uint8_t msg_type, const std::vector<uint8_t>& payload) {
    if (msg_type == kMsgTabData) {
      if (payload.size() <= 12) return;
      uint32_t lid = read_u32le(payload.data());
      uint64_t seq = read_u64le(payload.data() + 4);
      auto* t = findTab(lid);
      if (!t || !t->buffer) return;
      if (seq > t->last_seq) t->last_seq = seq;
      bool is_replay = (t->replay_end_seq > 0 && seq <= t->replay_end_seq);
      t->buffer->setNotificationsSuppressed(is_replay);
      t->buffer->writeBytes(payload.data() + 12, payload.size() - 12);
      t->buffer->setNotificationsSuppressed(false);
      if (lid == active_local_id_) {
        syncScrollbar();
        cursor_blink_on_ = true;
        if (canvas_) gtk_widget_queue_draw(canvas_);
      }
      return;
    }
    if (msg_type == kMsgFocus) {
      if (window_) presentGtkWindow(window_);
      return;
    }
    if (msg_type == kMsgClose) {
      captureWindowPosBeforeClose();
      if (window_) gtk_widget_destroy(window_);
      return;
    }

    std::string text(reinterpret_cast<const char*>(payload.data()), payload.size());
    ldq::json::Value root;
    if (!ldq::json::parse(text, root) || !root.isObject()) return;

    switch (msg_type) {
      case kMsgInit: {
        device_name_ = root.getString("deviceName", local_mode ? "本机" : "远程设备");
        host_os_ = root.getString("hostOs");
        route_connected_ = root.getBool("connected", local_mode);
        route_label_ = root.getString("routeLabel", local_mode ? "本机" : "已连接");
        rtt_ms_ = root.getNumber("rttMs", 0.0);
        has_saved_creds_ = root.getBool("hasSavedCreds", false);
        saved_username_ = root.getString("savedUsername");
        saved_domain_ = root.getString("savedDomain");
        default_username_ = root.getString("defaultUsername");
        if (auto th = root.getString("theme"); !th.empty()) {
          app_theme = (th == "light") ? "light" : "dark";
          applyThemeAndSchemeChange(false);
          rebuildHudPanel();
        }
        updateWindowTitle();
        updateStatusPill();
        client_.send_json(kMsgSyncSessions, tabs_.empty() ? "{\"passive\":false}" : "{\"passive\":true}");
        if (!tabs_.empty()) {
          for (auto& t : tabs_) {
            if (!t->session_id.empty() && t->status == TabStatus::Reconnecting) {
              t->status = TabStatus::Connecting;
              t->last_error.clear();
              sendOpenTabReq(t.get(), "attach");
            }
          }
          updateBanner();
        }
        break;
      }

      case kMsgRouteStatus: {
        route_connected_ = root.getBool("connected", route_connected_);
        if (auto rl = root.getString("routeLabel"); !rl.empty()) route_label_ = rl;
        rtt_ms_ = root.getNumber("rttMs", rtt_ms_);
        if (auto th = root.getString("theme"); !th.empty()) {
          std::string norm = (th == "light") ? "light" : "dark";
          if (norm != app_theme) {
            app_theme = norm;
            applyThemeAndSchemeChange(false);
            if (hud_open_) rebuildHudPanel();
          }
        }
        updateStatusPill();
        break;
      }

      case kMsgNetworkStatus: {
        net_state_.connected = root.getBool("connected", false);
        net_state_.transport_mode = root.getString("transportMode", "P2P_FIRST");
        net_state_.auto_switch_relay = root.getBool("autoSwitchRelay", true);
        net_state_.has_tunnel_token = root.getBool("hasTunnelToken", false);
        net_state_.tunnel_server = root.getString("tunnelServer");
        net_state_.mode_label = root.getString("modeLabel", "未连接");
        net_state_.active_route = root.getString("activeRoute");
        net_state_.active_addr = root.getString("activeAddr");
        net_state_.rtt_ms = root.getNumber("rttMs", -1.0);
        net_state_.min_rtt_ms = root.getNumber("minRttMs", -1.0);
        net_state_.jitter_ms = root.getNumber("jitterMs", 0.0);
        net_state_.loss_pct = root.getNumber("lossPct", 0.0);
        net_state_.rx_bytes_per_sec = static_cast<uint64_t>(std::max(0.0, root.getNumber("rxBytesPerSec", 0.0)));
        net_state_.tx_bytes_per_sec = static_cast<uint64_t>(std::max(0.0, root.getNumber("txBytesPerSec", 0.0)));
        net_state_.total_rx_bytes = static_cast<uint64_t>(std::max(0.0, root.getNumber("totalRxBytes", 0.0)));
        net_state_.total_tx_bytes = static_cast<uint64_t>(std::max(0.0, root.getNumber("totalTxBytes", 0.0)));
        net_state_.started_at_ms = static_cast<int64_t>(root.getNumber("startedAtMs", 0.0));
        net_state_.relay_disabled = root.getBool("relayDisabled", false);
        net_state_.notice = root.getString("notice");
        net_state_.error = root.getString("error");
        net_state_.relay_pool_ids.clear();
        if (const auto* arr = root.get("relayPoolIds"); arr && arr->isArray()) {
          for (const auto& item : arr->arrVal) {
            if (item.isString() && !item.strVal.empty()) net_state_.relay_pool_ids.push_back(item.strVal);
          }
        }
        net_state_.relay_pool.clear();
        if (const auto* arr = root.get("relayPool"); arr && arr->isArray()) {
          for (const auto& item : arr->arrVal) {
            net_state_.relay_pool.push_back({item.getString("id"), item.getString("name"), item.getString("addr")});
          }
        }
        net_state_.routes.clear();
        if (const auto* arr = root.get("routes"); arr && arr->isArray()) {
          for (const auto& item : arr->arrVal) {
            TermNetRoute rt;
            rt.kind = item.getString("kind");
            rt.label = item.getString("label");
            rt.node_name = item.getString("nodeName");
            rt.addr = item.getString("addr");
            rt.reachable = item.getBool("reachable", false);
            rt.relay_disabled = item.getBool("relayDisabled", false);
            rt.rtt_ms = item.getNumber("rttMs", 0.0);
            rt.loss_pct = item.getNumber("lossPct", 0.0);
            rt.current = item.getBool("current", false);
            net_state_.routes.push_back(std::move(rt));
          }
        }
        if (!net_draft_dirty_) {
          net_draft_mode_ = net_state_.transport_mode == "RELAY_ONLY" ? "RELAY_ONLY" : "P2P_FIRST";
          net_draft_pool_ids_ = net_state_.relay_pool_ids;
        }
        if (hud_open_ && hud_page_ == "network") {
          std::string sig = computeNetStructSig();
          if (sig == net_struct_sig_ && net_rtt_val_) {
            updateHudNetworkLiveLabels();
          } else {
            rebuildHudPanel();
          }
        }
        break;
      }

      case kMsgSessions: {
        if (root.getBool("ok", false)) {
          route_connected_ = root.getBool("connected", route_connected_);
          if (auto rl = root.getString("routeLabel"); !rl.empty()) route_label_ = rl;
          rtt_ms_ = root.getNumber("rttMs", rtt_ms_);
          if (auto hos = root.getString("hostOs"); !hos.empty()) host_os_ = hos;
          parseShellsArray(root.get("shells"));
          parseSessionsArray(root.get("sessions"));
          updateStatusPill();
        }
        if (!initial_sync_done_) {
          initial_sync_done_ = true;
          if (!focus_session_id.empty()) {
            std::string want = focus_session_id;
            focus_session_id.clear();
            focusOrAttachSession(want);
          } else {
            int opened = 0;
            for (const auto& s : remote_sessions_) {
              if (s.state == "running" && opened < 12) {
                attachSessionTab(s, opened == 0);
                opened++;
              }
            }
            if (opened == 0) openNewTab("");
          }
        }
        break;
      }

      case kMsgTabOpened: {
        uint32_t lid = static_cast<uint32_t>(root.getNumber("localId", 0));
        auto* t = findTab(lid);
        if (!t) break;
        parseShellsArray(root.get("availableShells"));
        uint64_t current_seq = static_cast<uint64_t>(std::max(0.0, root.getNumber("currentSeq", 0.0)));
        uint64_t replay_base = static_cast<uint64_t>(std::max(0.0, root.getNumber("replayBaseSeq", 0.0)));
        uint64_t sess_seq = 0;
        if (const auto* s = root.get("session"); s && s->isObject()) {
          t->session_id = s->getString("sessionId", t->session_id);
          t->shell_label = s->getString("shellLabel", t->shell_label);
          t->elevated = s->getBool("elevated", t->elevated);
          t->custom_title = s->getBool("customTitle", t->custom_title);
          t->title = s->getString("title", t->title);
          sess_seq = static_cast<uint64_t>(std::max(0.0, s->getNumber("seq", 0.0)));
        }
        t->replay_end_seq = std::max({t->replay_end_seq, current_seq, sess_seq, replay_base});
        t->status = TabStatus::Connected;
        t->reconnect_attempt = 0;
        t->last_error.clear();
        route_connected_ = root.getBool("connected", route_connected_);
        if (auto rl = root.getString("routeLabel"); !rl.empty()) route_label_ = rl;
        rtt_ms_ = root.getNumber("rttMs", rtt_ms_);
        sendTabResize(lid, static_cast<uint16_t>(grid_cols_), static_cast<uint16_t>(grid_rows_));
        rebuildTabBar();
        updateWindowTitle();
        updateStatusPill();
        updateBanner();
        if (canvas_) gtk_widget_queue_draw(canvas_);
        break;
      }

      case kMsgTabTitle: {
        uint32_t lid = static_cast<uint32_t>(root.getNumber("localId", 0));
        auto* t = findTab(lid);
        if (!t) break;
        std::string nt = root.getString("title");
        if (const auto* ct = root.get("customTitle"); ct && ct->isBool()) t->custom_title = ct->boolVal;
        if (!nt.empty()) t->title = nt;
        if (editing_tab_id_ == 0 && !drag_active_) {
          rebuildTabBar();
        }
        updateWindowTitle();
        break;
      }

      case kMsgTabExit: {
        uint32_t lid = static_cast<uint32_t>(root.getNumber("localId", 0));
        int code = static_cast<int>(root.getNumber("exitCode", 0));
        auto* t = findTab(lid);
        if (!t) break;
        t->status = TabStatus::Exited;
        if (t->buffer) {
          char msg[96]{};
          std::snprintf(msg, sizeof(msg), "\r\n\x1b[90m[进程已退出，exitCode=%d]\x1b[0m\r\n", code);
          t->buffer->appendLocalText(msg);
        }
        rebuildTabBar();
        if (lid == active_local_id_) {
          updateBanner();
          syncScrollbar();
          if (canvas_) gtk_widget_queue_draw(canvas_);
        }
        break;
      }

      case kMsgTabClosed: {
        uint32_t lid = static_cast<uint32_t>(root.getNumber("localId", 0));
        auto* t = findTab(lid);
        if (!t || t->status == TabStatus::Exited) break;
        t->last_error = root.getString("error", "连接中断");
        t->status = TabStatus::Reconnecting;
        t->reconnect_attempt = std::min(t->reconnect_attempt + 1, 5);
        rebuildTabBar();
        if (lid == active_local_id_) updateBanner();
        break;
      }

      case kMsgTabError: {
        uint32_t lid = static_cast<uint32_t>(root.getNumber("localId", 0));
        auto* t = findTab(lid);
        if (!t) break;
        std::string err = root.getString("error", "打开终端失败");
        bool needs_logon = root.getBool("needsLogon", false);
        std::string def_user = root.getString("defaultUser", default_username_);
        if (needs_logon && !cred_dialog_open_) {
          t->status = TabStatus::Error;
          t->last_error = err;
          promptLogonCredentials(lid, root.getString("action", "create"), def_user, err);
        } else {
          t->status = TabStatus::Error;
          t->last_error = err;
          if (t->buffer) {
            std::string line = "\r\n\x1b[31m[错误] " + err + "\x1b[0m\r\n";
            t->buffer->appendLocalText(line.c_str());
          }
        }
        rebuildTabBar();
        if (lid == active_local_id_) {
          updateBanner();
          if (canvas_) gtk_widget_queue_draw(canvas_);
        }
        break;
      }

      case kMsgCredsResult: {
        if (root.getBool("ok", false)) {
          has_saved_creds_ = root.getBool("hasSavedCreds", has_saved_creds_);
          saved_username_ = root.getString("savedUsername", saved_username_);
          saved_domain_ = root.getString("savedDomain", saved_domain_);
          if (hud_open_ && hud_page_ == "account") rebuildHudPanel();
        }
        break;
      }

      case kMsgStagePasteResult: {
        uint32_t lid = static_cast<uint32_t>(root.getInt("localId", 0));
        if (root.getBool("ok", false)) {
          std::string paste_text = root.getString("pasteText");
          if (auto* t = findTab(lid); t && t->buffer && t->status == TabStatus::Connected && !paste_text.empty()) {
            t->buffer->clearGhostSuggestion();
            t->buffer->scrollToBottom();
            t->buffer->sendPaste(paste_text);
            if (!local_mode_) {
              int cnt = static_cast<int>(root.getInt("count", 1));
              showTempBanner(cnt > 1 ? ("已上传并粘贴 " + std::to_string(cnt) + " 个文件路径") : "已上传并粘贴路径");
            }
            if (canvas_) gtk_widget_queue_draw(canvas_);
          }
        } else {
          showTempBanner(root.getString("error", "粘贴图片/文件失败"));
        }
        break;
      }

      default:
        break;
    }
  }

  void promptRenameTab(uint32_t local_id) {
    beginInlineRenameTab(local_id);
  }

  void promptLogonCredentials(uint32_t local_id, const std::string& action, const std::string& def_user, const std::string& err_msg) {
    cred_dialog_open_ = true;
    GtkWidget* dlg = gtk_dialog_new_with_buttons(
        "需要系统登录凭据", GTK_WINDOW(window_),
        static_cast<GtkDialogFlags>(GTK_DIALOG_MODAL | GTK_DIALOG_DESTROY_WITH_PARENT),
        "取消", GTK_RESPONSE_CANCEL, "登录并打开", GTK_RESPONSE_ACCEPT, nullptr);
    GtkWidget* area = gtk_dialog_get_content_area(GTK_DIALOG(dlg));
    gtk_container_set_border_width(GTK_CONTAINER(area), 12);
    GtkWidget* box = gtk_box_new(GTK_ORIENTATION_VERTICAL, 6);
    gtk_box_pack_start(GTK_BOX(area), box, TRUE, TRUE, 0);

    GtkWidget* tip = gtk_label_new(err_msg.empty() ? "请输入被控端登录用户名与密码：" : err_msg.c_str());
    gtk_label_set_xalign(GTK_LABEL(tip), 0.0f);
    gtk_label_set_line_wrap(GTK_LABEL(tip), TRUE);
    gtk_box_pack_start(GTK_BOX(box), tip, FALSE, FALSE, 2);

    GtkWidget* user_entry = gtk_entry_new();
    gtk_entry_set_placeholder_text(GTK_ENTRY(user_entry), "用户名");
    if (!def_user.empty()) gtk_entry_set_text(GTK_ENTRY(user_entry), def_user.c_str());
    gtk_box_pack_start(GTK_BOX(box), user_entry, FALSE, FALSE, 0);

    GtkWidget* pass_entry = gtk_entry_new();
    gtk_entry_set_placeholder_text(GTK_ENTRY(pass_entry), "密码 / PIN");
    gtk_entry_set_visibility(GTK_ENTRY(pass_entry), FALSE);
    gtk_entry_set_activates_default(GTK_ENTRY(pass_entry), TRUE);
    gtk_box_pack_start(GTK_BOX(box), pass_entry, FALSE, FALSE, 0);

    GtkWidget* domain_entry = gtk_entry_new();
    gtk_entry_set_placeholder_text(GTK_ENTRY(domain_entry), "域（可选）");
    if (!saved_domain_.empty()) gtk_entry_set_text(GTK_ENTRY(domain_entry), saved_domain_.c_str());
    gtk_box_pack_start(GTK_BOX(box), domain_entry, FALSE, FALSE, 0);

    GtkWidget* save_chk = gtk_check_button_new_with_label("保存凭据到此设备配置");
    gtk_toggle_button_set_active(GTK_TOGGLE_BUTTON(save_chk), TRUE);
    gtk_box_pack_start(GTK_BOX(box), save_chk, FALSE, FALSE, 2);

    gtk_dialog_set_default_response(GTK_DIALOG(dlg), GTK_RESPONSE_ACCEPT);
    gtk_widget_show_all(dlg);
    int rc = gtk_dialog_run(GTK_DIALOG(dlg));
    std::string u = gtk_entry_get_text(GTK_ENTRY(user_entry));
    std::string p = gtk_entry_get_text(GTK_ENTRY(pass_entry));
    std::string d = gtk_entry_get_text(GTK_ENTRY(domain_entry));
    bool save = gtk_toggle_button_get_active(GTK_TOGGLE_BUTTON(save_chk)) != FALSE;
    gtk_widget_destroy(dlg);
    cred_dialog_open_ = false;

    if (rc == GTK_RESPONSE_ACCEPT && !u.empty() && !p.empty()) {
      if (save) {
        std::ostringstream oss;
        oss << "{\"username\":\"" << jsonEscape(u)
            << "\",\"password\":\"" << jsonEscape(p)
            << "\",\"domain\":\"" << jsonEscape(d) << "\",\"clear\":false}";
        client_.send_json(kMsgSaveCreds, oss.str());
      }
      if (auto* t = findTab(local_id)) {
        t->status = TabStatus::Connecting;
        t->last_error.clear();
        sendOpenTabReq(t, action, false, u, p, d, true);
        updateBanner();
      }
    }
  }

  void copySelection(bool single_line = false) {
    auto* t = activeTab();
    if (!t || !t->buffer || !t->buffer->hasSelection()) return;
    std::string text = t->buffer->getSelectedTextUtf8(single_line);
    if (text.empty()) return;
    GtkClipboard* cb = gtk_clipboard_get(GDK_SELECTION_CLIPBOARD);
    gtk_clipboard_set_text(cb, text.c_str(), static_cast<gint>(text.size()));
    gtk_clipboard_store(cb);
    if (single_line) {
      t->buffer->clearSelection();
      showTempBanner("已单行复制到剪贴板");
      gtk_widget_queue_draw(canvas_);
    }
  }

  static bool hasPasteLineBreakLinux(const std::string& s) {
    return s.find('\n') != std::string::npos || s.find('\r') != std::string::npos;
  }

  static std::string collapseMultilineToSingleLineLinux(const std::string& raw) {
    std::string norm;
    norm.reserve(raw.size());
    for (size_t i = 0; i < raw.size(); ++i) {
      if (raw[i] == '\r') {
        norm.push_back('\n');
        if (i + 1 < raw.size() && raw[i + 1] == '\n') ++i;
      } else {
        norm.push_back(raw[i]);
      }
    }
    while (!norm.empty() && norm.back() == '\n') norm.pop_back();
    std::string out;
    out.reserve(norm.size());
    size_t pos = 0;
    while (pos < norm.size()) {
      size_t nl = norm.find('\n', pos);
      std::string seg = (nl == std::string::npos) ? norm.substr(pos) : norm.substr(pos, nl - pos);
      bool has_more = (nl != std::string::npos);
      if (!out.empty()) {
        size_t lead = 0;
        while (lead < seg.size() && (seg[lead] == ' ' || seg[lead] == '\t')) ++lead;
        seg.erase(0, lead);
      }
      if (has_more && !seg.empty() && seg.back() == '\\') {
        seg.pop_back();
        while (!seg.empty() && (seg.back() == ' ' || seg.back() == '\t')) seg.pop_back();
      }
      if (!seg.empty()) {
        if (!out.empty() && out.back() != ' ' && out.back() != '\t') {
          out.push_back(' ');
        }
        out += seg;
      }
      if (!has_more) break;
      pos = nl + 1;
    }
    return out;
  }

  bool confirmUnsafeMultilinePasteLinux(std::string& utf8) {
    int breaks = 0;
    for (size_t i = 0; i < utf8.size(); ++i) {
      if (utf8[i] == '\r') {
        ++breaks;
        if (i + 1 < utf8.size() && utf8[i + 1] == '\n') ++i;
      } else if (utf8[i] == '\n') {
        ++breaks;
      }
    }
    std::string preview = utf8;
    if (preview.size() > 160) {
      size_t cut = 160;
      while (cut > 0 && (static_cast<unsigned char>(preview[cut]) & 0xC0u) == 0x80u) --cut;
      preview.resize(cut);
      preview += "...";
    }
    std::string msg = "剪贴板文本包含 " + std::to_string(breaks) +
                      " 处换行，当前终端未开启括号粘贴模式，直接粘贴可能导致命令立即自动执行。\n\n预览：\n" +
                      preview;
    GtkWidget* dlg = gtk_message_dialog_new(
        GTK_WINDOW(window_),
        static_cast<GtkDialogFlags>(GTK_DIALOG_MODAL | GTK_DIALOG_DESTROY_WITH_PARENT),
        GTK_MESSAGE_WARNING,
        GTK_BUTTONS_NONE,
        "多行粘贴确认");
    gtk_message_dialog_format_secondary_text(GTK_MESSAGE_DIALOG(dlg), "%s", msg.c_str());
    constexpr gint kRespSingleLine = 101;
    constexpr gint kRespRaw = 102;
    gtk_dialog_add_button(GTK_DIALOG(dlg), "取消", GTK_RESPONSE_CANCEL);
    gtk_dialog_add_button(GTK_DIALOG(dlg), "原样粘贴", kRespRaw);
    gtk_dialog_add_button(GTK_DIALOG(dlg), "合并为单行粘贴", kRespSingleLine);
    gtk_dialog_set_default_response(GTK_DIALOG(dlg), kRespSingleLine);
    gint resp = gtk_dialog_run(GTK_DIALOG(dlg));
    gtk_widget_destroy(dlg);
    if (resp == kRespSingleLine) {
      utf8 = collapseMultilineToSingleLineLinux(utf8);
      return !utf8.empty();
    }
    return resp == kRespRaw;
  }

  std::string readClipboardText(GdkAtom selection = GDK_SELECTION_CLIPBOARD) {
    GtkClipboard* cb = gtk_clipboard_get(selection);
    gchar* txt = gtk_clipboard_wait_for_text(cb);
    if (!txt) return {};
    std::string utf8(txt);
    g_free(txt);
    return utf8;
  }

  static bool isAllImagePathsLinux(const std::vector<std::string>& paths) {
    if (paths.empty()) return false;
    for (const auto& p : paths) {
      size_t dot = p.find_last_of('.');
      if (dot == std::string::npos || dot + 1 >= p.size()) return false;
      std::string ext = p.substr(dot);
      for (char& ch : ext) {
        if (ch >= 'A' && ch <= 'Z') ch = static_cast<char>(ch - 'A' + 'a');
      }
      bool img = (ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".webp" ||
                  ext == ".gif" || ext == ".bmp" || ext == ".svg" || ext == ".avif" ||
                  ext == ".heic" || ext == ".tif" || ext == ".tiff" || ext == ".ico");
      if (!img) return false;
    }
    return true;
  }

  static std::string formatBytesLinux(uint64_t bytes) {
    char buf[64]{};
    if (bytes >= 1024u * 1024u) {
      std::snprintf(buf, sizeof(buf), "%.1f MB", static_cast<double>(bytes) / (1024.0 * 1024.0));
    } else if (bytes >= 1024u) {
      std::snprintf(buf, sizeof(buf), "%.0f KB", static_cast<double>(bytes) / 1024.0);
    } else {
      std::snprintf(buf, sizeof(buf), "%llu B", static_cast<unsigned long long>(bytes));
    }
    return buf;
  }

  std::vector<std::string> collectLocalPathsFromUris(gchar** uris) {
    std::vector<std::string> out;
    if (!uris) return out;
    for (int i = 0; uris[i] != nullptr && out.size() < 16; ++i) {
      gchar* path = g_filename_from_uri(uris[i], nullptr, nullptr);
      if (!path) continue;
      struct stat st{};
      if (stat(path, &st) == 0) {
        if (S_ISREG(st.st_mode) || (local_mode_ && S_ISDIR(st.st_mode))) {
          out.emplace_back(path);
        }
      }
      g_free(path);
    }
    return out;
  }

  void triggerStagePasteFiles(TabState* t, const std::vector<std::string>& paths,
                              const std::string& kind, bool delete_after_send) {
    if (!t || t->status != TabStatus::Connected || paths.empty()) {
      if (delete_after_send) {
        for (const auto& p : paths) unlink(p.c_str());
      }
      return;
    }
    constexpr uint64_t kMaxPasteBytes = 20ull * 1024ull * 1024ull;
    uint64_t total_bytes = 0;
    std::vector<std::string> valid;
    for (const auto& p : paths) {
      struct stat st{};
      if (stat(p.c_str(), &st) != 0) continue;
      if (S_ISDIR(st.st_mode)) {
        if (local_mode_) valid.push_back(p);
        continue;
      }
      if (!S_ISREG(st.st_mode)) continue;
      uint64_t sz = static_cast<uint64_t>(st.st_size);
      if (!local_mode_ && (sz == 0 || sz > kMaxPasteBytes)) {
        if (delete_after_send) unlink(p.c_str());
        showTempBanner(sz == 0 ? "粘贴文件为空" : "单个文件超过 20 MB 上限");
        return;
      }
      total_bytes += sz;
      valid.push_back(p);
      if (valid.size() >= 16) break;
    }
    if (valid.empty()) {
      if (delete_after_send) {
        for (const auto& p : paths) unlink(p.c_str());
      }
      showTempBanner("仅支持粘贴/拖入本地文件");
      return;
    }
    auto req = ldq::json::Value::object();
    req.objVal["reqId"] = ldq::json::Value::number(++next_stage_paste_req_id_);
    req.objVal["localId"] = ldq::json::Value::number(t->local_id);
    req.objVal["kind"] = ldq::json::Value::string(kind);
    req.objVal["deleteAfterSend"] = ldq::json::Value::boolean(delete_after_send);
    auto arr = ldq::json::Value::array();
    for (const auto& p : valid) arr.arrVal.push_back(ldq::json::Value::string(p));
    req.objVal["paths"] = std::move(arr);
    if (!local_mode_) {
      std::string label = (kind == "image") ? "图片" : "文件";
      if (valid.size() > 1) {
        showTempBanner("正在上传 " + std::to_string(valid.size()) + " 个" + label + " (" + formatBytesLinux(total_bytes) + ")...");
      } else {
        showTempBanner("正在上传" + label + " (" + formatBytesLinux(total_bytes) + ")...");
      }
    }
    client_.send_json(kMsgStagePaste, ldq::json::stringify(req));
  }

  bool pasteClipboard(GdkAtom selection = GDK_SELECTION_CLIPBOARD, bool allow_raw_ctrl_v_fallback = false) {
    auto* t = activeTab();
    if (!t || !t->buffer || t->status != TabStatus::Connected) return false;
    if (selection == GDK_SELECTION_CLIPBOARD) {
      GtkClipboard* cb = gtk_clipboard_get(selection);
      if (gchar** uris = gtk_clipboard_wait_for_uris(cb)) {
        auto files = collectLocalPathsFromUris(uris);
        g_strfreev(uris);
        if (!files.empty()) {
          triggerStagePasteFiles(t, files, isAllImagePathsLinux(files) ? "image" : "file", false);
          return true;
        }
      }
    }
    std::string utf8 = readClipboardText(selection);
    if (!utf8.empty()) {
      if (!t->buffer->bracketedPaste() && hasPasteLineBreakLinux(utf8)) {
        if (!confirmUnsafeMultilinePasteLinux(utf8)) {
          return true;
        }
      }
      t->buffer->clearGhostSuggestion();
      t->buffer->scrollToBottom();
      t->buffer->sendPaste(utf8);
      return true;
    }
    if (selection == GDK_SELECTION_CLIPBOARD) {
      GtkClipboard* cb = gtk_clipboard_get(selection);
      if (GdkPixbuf* pb = gtk_clipboard_wait_for_image(cb)) {
        static uint32_t s_clip_seq = 0;
        const char* tmp_dir = g_get_tmp_dir();
        std::string tmp_path = std::string(tmp_dir ? tmp_dir : "/tmp") + "/ldq-term-clip-" +
                               std::to_string(static_cast<long>(getpid())) + "-" +
                               std::to_string(++s_clip_seq) + ".png";
        GError* gerr = nullptr;
        gboolean saved = gdk_pixbuf_save(pb, tmp_path.c_str(), "png", &gerr, nullptr);
        if (gerr) g_error_free(gerr);
        g_object_unref(pb);
        if (saved) {
          chmod(tmp_path.c_str(), 0600);
          triggerStagePasteFiles(t, {tmp_path}, "image", true);
          return true;
        }
        unlink(tmp_path.c_str());
      }
    }
    return !allow_raw_ctrl_v_fallback;
  }

  void setCanvasCursorHand(bool hand) {
    if (url_cursor_hand_ == hand || !canvas_) return;
    url_cursor_hand_ = hand;
    GdkWindow* gw = gtk_widget_get_window(canvas_);
    if (!gw) return;
    if (hand) {
      GdkCursor* cur = gdk_cursor_new_from_name(gtk_widget_get_display(canvas_), "pointer");
      gdk_window_set_cursor(gw, cur);
      if (cur) g_object_unref(cur);
    } else {
      gdk_window_set_cursor(gw, nullptr);
    }
  }

  void updateHoverUrl(int row, int start_col, int end_col) {
    bool hand = (row >= 0 && end_col > start_col);
    setCanvasCursorHand(hand);
    if (hover_url_row_ == row && hover_url_start_col_ == start_col && hover_url_end_col_ == end_col) return;
    hover_url_row_ = row;
    hover_url_start_col_ = start_col;
    hover_url_end_col_ = end_col;
    if (canvas_) gtk_widget_queue_draw(canvas_);
  }

  void showTempBanner(const std::string& msg) {
    if (!banner_box_ || !banner_label_ || msg.empty()) return;
    // Do not overwrite an active disconnect/reconnect banner.
    if (gtk_widget_get_visible(banner_box_) && temp_banner_timer_id_ == 0) return;
    if (temp_banner_timer_id_ != 0) {
      g_source_remove(temp_banner_timer_id_);
      temp_banner_timer_id_ = 0;
    }
    gtk_label_set_text(GTK_LABEL(banner_label_), msg.c_str());
    if (banner_retry_btn_) gtk_widget_hide(banner_retry_btn_);
    gtk_widget_show(banner_box_);
    auto alive = alive_flag_;
    temp_banner_timer_id_ = g_timeout_add(3200, +[](gpointer data) -> gboolean {
      auto* self = static_cast<TermViewerApp*>(data);
      self->temp_banner_timer_id_ = 0;
      self->updateBanner();
      return G_SOURCE_REMOVE;
    }, this);
    (void)alive;
  }

  void openTerminalUrl(const std::string& url) {
    if (url.empty()) return;
    std::string target = url;
    if (asciiStartsWithCI(url, "file://")) {
      std::string posixPath = fileUriToPosixPath(url);
      if (posixPath.empty()) return;
      struct stat st{};
      if (stat(posixPath.c_str(), &st) != 0) {
        showTempBanner((local_mode ? "文件不存在: " : "该文件不在本机: ") + posixPath);
        return;
      }
      gchar* cleanUri = g_filename_to_uri(posixPath.c_str(), nullptr, nullptr);
      if (!cleanUri) return;
      target = cleanUri;
      g_free(cleanUri);
    } else if (!asciiStartsWithCI(url, "http://") && !asciiStartsWithCI(url, "https://")) {
      return;
    }
    GError* gerr = nullptr;
    if (window_) {
      if (!gtk_show_uri_on_window(GTK_WINDOW(window_), target.c_str(), GDK_CURRENT_TIME, &gerr)) {
        if (gerr) { g_error_free(gerr); gerr = nullptr; }
        g_app_info_launch_default_for_uri(target.c_str(), nullptr, &gerr);
        if (gerr) g_error_free(gerr);
      }
    } else {
      g_app_info_launch_default_for_uri(target.c_str(), nullptr, &gerr);
      if (gerr) g_error_free(gerr);
    }
  }

  void drawCanvas(cairo_t* cr) {
    auto* t = activeTab();
    int w = gtk_widget_get_allocated_width(canvas_);
    int h = gtk_widget_get_allocated_height(canvas_);
    cairo_save(cr);
    if (!win_maximized_) {
      drawBottomRoundedRect(cr, 0.0, 0.0, w, h, 10.0);
      cairo_clip(cr);
    }
    cairoSetRgb(cr, scheme_->bg);
    cairo_rectangle(cr, 0, 0, w, h);
    cairo_fill(cr);
    if (!t || !t->buffer) {
      cairo_restore(cr);
      return;
    }

    TerminalBuffer& buf = *t->buffer;
    int rows = buf.rows();
    int cols = buf.cols();

    double draw_dpi = resolveCanvasDpi();
    bool dpi_mismatch = (last_font_dpi_ > 0.0 && draw_dpi > 0.0 && std::abs(draw_dpi - last_font_dpi_) > 0.5);
    if (dpi_mismatch && dpi_recheck_id_ == 0 && !shutting_down_) {
      dpi_recheck_id_ = g_idle_add(+[](gpointer data) -> gboolean {
        auto* self = static_cast<TermViewerApp*>(data);
        self->dpi_recheck_id_ = 0;
        self->checkFontDpiChanged();
        return G_SOURCE_REMOVE;
      }, this);
    }

    GlyphCacheSig cache_sig{};
    if (!dpi_mismatch) {
      double dev_sx = 1.0, dev_sy = 1.0;
      if (cairo_surface_t* target = cairo_get_target(cr)) {
        cairo_surface_get_device_scale(target, &dev_sx, &dev_sy);
      }
      cairo_matrix_t ctm{};
      cairo_get_matrix(cr, &ctm);
      cache_sig.families = combinedFontFamilies();
      cache_sig.font_size_pt = prefs_.fontSizePt;
      cache_sig.draw_dpi = draw_dpi;
      cache_sig.cell_w = cell_w_;
      cache_sig.cell_h = cell_h_;
      cache_sig.baseline = baseline_;
      cache_sig.dev_sx = dev_sx;
      cache_sig.dev_sy = dev_sy;
      cache_sig.ctm_xx = ctm.xx;
      cache_sig.ctm_yy = ctm.yy;
      if (!glyph_cache_valid_ || !(cache_sig == glyph_cache_sig_)) {
        clearGlyphCache();
        glyph_cache_sig_ = cache_sig;
        glyph_cache_valid_ = true;
      }
    }

    PangoLayout* layout = nullptr;
    PangoFontDescription* descs[4] = {nullptr, nullptr, nullptr, nullptr};
    int last_desc_idx = -1;
    auto ensurePango = [&]() {
      if (layout) return;
      layout = gtk_widget_create_pango_layout(canvas_, nullptr);
      pango_cairo_update_layout(cr, layout);
      descs[0] = createFontDesc(false, false);
      descs[1] = createFontDesc(true, false);
      descs[2] = createFontDesc(false, true);
      descs[3] = createFontDesc(true, true);
      if (dpi_mismatch) {
        // Keep this single transitional frame locked to last_font_dpi_ so glyphs never overlap cells
        // before the idle callback recomputes cell_w_/cell_h_ and grid dimensions for draw_dpi.
        int abs_sz = static_cast<int>(std::llround(prefs_.fontSizePt * (last_font_dpi_ / 72.0) * PANGO_SCALE));
        for (auto* fd : descs) pango_font_description_set_absolute_size(fd, abs_sz);
      }
    };
    auto setLayoutDesc = [&](int style_idx) {
      ensurePango();
      if (last_desc_idx != style_idx) {
        pango_layout_set_font_description(layout, descs[style_idx]);
        last_desc_idx = style_idx;
      }
    };

    std::vector<RenderCell> row_cells(static_cast<size_t>(cols));
    glyph_batch_.reserve(static_cast<size_t>(cols));
    for (int r = 0; r < rows; ++r) {
      double y = kPadY + r * cell_h_;
      double y0 = std::round(y);
      double y1 = std::round(kPadY + (r + 1) * cell_h_);
      for (int c = 0; c < cols; ++c) buf.getViewportCell(r, c, row_cells[static_cast<size_t>(c)]);

      int c = 0;
      while (c < cols) {
        const auto& cell = row_cells[static_cast<size_t>(c)];
        uint32_t bg = cell.bg;
        if (cell.selected) bg = is_light_ ? 0xBFDBFE : 0x2563EB;
        int end = c + 1;
        while (end < cols) {
          const auto& nxt = row_cells[static_cast<size_t>(end)];
          uint32_t nbg = nxt.bg;
          if (nxt.selected) nbg = is_light_ ? 0xBFDBFE : 0x2563EB;
          if (nbg != bg) break;
          end++;
        }
        if (bg != scheme_->bg) {
          double bx0 = std::round(kPadX + c * cell_w_);
          double bx1 = std::round(kPadX + end * cell_w_);
          cairo_save(cr);
          cairo_set_antialias(cr, CAIRO_ANTIALIAS_NONE);
          cairoSetRgb(cr, bg);
          cairo_rectangle(cr, bx0, y0, std::max(0.0, bx1 - bx0), std::max(0.0, y1 - y0));
          cairo_fill(cr);
          cairo_restore(cr);
        }
        c = end;
      }

      glyph_batch_.clear();
      row_decos_.clear();
      cairo_scaled_font_t* batch_sf = nullptr;
      uint32_t batch_fg = 0;
      bool batch_has_fg = false;
      auto flushGlyphBatch = [&]() {
        if (!glyph_batch_.empty() && batch_sf) {
          cairoSetRgb(cr, batch_fg);
          cairo_set_scaled_font(cr, batch_sf);
          cairo_show_glyphs(cr, glyph_batch_.data(), static_cast<int>(glyph_batch_.size()));
          glyph_batch_.clear();
        }
      };

      c = 0;
      while (c < cols) {
        const auto& cell = row_cells[static_cast<size_t>(c)];
        if (cell.width == 0 || cell.charCount == 0 || cell.chars[0] == 0 || cell.chars[0] == ' ' || cell.conceal) {
          c++;
          continue;
        }
        uint32_t fg = cell.fg;
        if (cell.selected) fg = is_light_ ? 0x0F172A : 0xFFFFFF;
        const int cell_span = std::max<int>(1, cell.width);
        if (cell.charCount == 1 &&
            ((cell.chars[0] >= 0x2500u && cell.chars[0] <= 0x259Fu) ||
             (cell.chars[0] >= 0x2800u && cell.chars[0] <= 0x28FFu))) {
          flushGlyphBatch();
          double gx0 = std::round(kPadX + c * cell_w_);
          double gx1 = std::round(kPadX + (c + cell_span) * cell_w_);
          if (drawBoxOrBlockGlyph(cr, cell.chars[0], gx0, y0, gx1, y1, fg) ||
              drawBrailleGlyph(cr, cell.chars[0], gx0, y0, gx1, y1, fg)) {
            c += cell_span;
            continue;
          }
        }
        const bool is_narrow_ascii =
            (cell.width == 1 && cell.charCount == 1 && cell.chars[0] >= 0x21 && cell.chars[0] <= 0x7E);
        const int style_idx = (cell.bold ? 1 : 0) | (cell.italic ? 2 : 0);
        const double x = kPadX + c * cell_w_;
        const double run_w = cell_span * cell_w_;

        // Fast cached cairo_scaled_font_t + batched cairo_show_glyphs path (pixel-exact to Pango,
        // avoiding per-cell HarfBuzz shaping & Fontconfig fallback lookups on every scroll frame).
        if (!dpi_mismatch && cell.charCount == 1 && (cell_span == 1 || cell_span == 2) &&
            cell.chars[0] < 0x1F000u) {
          const uint64_t gkey =
              (static_cast<uint64_t>(style_idx | ((cell_span == 2 ? 1 : 0) << 2)) << 32) |
              static_cast<uint64_t>(cell.chars[0]);
          auto it = glyph_cache_.find(gkey);
          if (it == glyph_cache_.end()) {
            if (glyph_cache_.size() >= 4096) {
              flushGlyphBatch();
              batch_sf = nullptr;
              batch_has_fg = false;
              clearGlyphCache();
              glyph_cache_sig_ = cache_sig;
              glyph_cache_valid_ = true;
            }
            std::string gtxt;
            if (is_narrow_ascii) gtxt.push_back(static_cast<char>(cell.chars[0]));
            else gtxt = codepointToUtf8(cell.chars[0]);
            setLayoutDesc(style_idx);
            pango_layout_set_text(layout, gtxt.data(), static_cast<gint>(gtxt.size()));
            double x_off = 0.0;
            double g_scale = 1.0;
            if (is_narrow_ascii) {
              PangoRectangle logical{};
              pango_layout_get_extents(layout, nullptr, &logical);
              double adv = static_cast<double>(logical.width) / PANGO_SCALE;
              if (adv > 0.0) x_off = (cell_w_ - adv) * 0.5;
            } else if (!cell.italic) {
              PangoRectangle ink{};
              pango_layout_get_extents(layout, &ink, nullptr);
              double ink_x = static_cast<double>(ink.x) / PANGO_SCALE;
              double ink_w = static_cast<double>(ink.width) / PANGO_SCALE;
              if (ink_w > 0.0 && (ink_x < -0.5 || ink_x + ink_w > run_w + 0.5)) {
                g_scale = std::min(1.0, run_w / ink_w);
              }
            }
            CachedGlyph cg{};
            if (g_scale >= 0.999) {
              PangoLayoutLine* line = pango_layout_get_line_readonly(layout, 0);
              if (line && line->runs && !line->runs->next) {
                auto* run = static_cast<PangoGlyphItem*>(line->runs->data);
                if (run && run->glyphs && run->glyphs->num_glyphs == 1 &&
                    run->item && run->item->analysis.font) {
                  const PangoGlyphInfo& gi = run->glyphs->glyphs[0];
                  if ((gi.glyph & PANGO_GLYPH_UNKNOWN_FLAG) == 0) {
                    cairo_scaled_font_t* sf =
                        pango_cairo_font_get_scaled_font(PANGO_CAIRO_FONT(run->item->analysis.font));
                    if (sf) {
                      cg.fast_ok = true;
                      cg.sf = cairo_scaled_font_reference(sf);
                      cg.glyph_id = gi.glyph;
                      cg.x_off = x_off + static_cast<double>(gi.geometry.x_offset) / PANGO_SCALE;
                      cg.y_off = baseline_ + static_cast<double>(gi.geometry.y_offset) / PANGO_SCALE;
                    }
                  }
                }
              }
            }
            it = glyph_cache_.emplace(gkey, cg).first;
          }
          if (it->second.fast_ok) {
            if (!batch_has_fg || fg != batch_fg || it->second.sf != batch_sf) {
              flushGlyphBatch();
              batch_sf = it->second.sf;
              batch_fg = fg;
              batch_has_fg = true;
            }
            glyph_batch_.push_back(cairo_glyph_t{
                it->second.glyph_id, x + it->second.x_off, y + it->second.y_off});
            if (cell.underline > 0 ||
                (r == hover_url_row_ && c >= hover_url_start_col_ && c < hover_url_end_col_)) {
              row_decos_.push_back(DecoLine{x, x + run_w, y + std::min(cell_h_ - 1.5, baseline_ + 2.0), fg});
            }
            if (cell.strike) {
              row_decos_.push_back(DecoLine{x, x + run_w, y + cell_h_ * 0.52, fg});
            }
            c += cell_span;
            continue;
          }
        }

        flushGlyphBatch();

        // Fallback Pango path for multi-codepoint clusters, color emoji, overflowing scaled glyphs,
        // unknown glyph hexboxes, or transitional DPI-mismatch frames.
        std::string text;
        if (is_narrow_ascii) {
          text.push_back(static_cast<char>(cell.chars[0]));
        } else {
          for (uint8_t k = 0; k < cell.charCount; ++k) text += codepointToUtf8(cell.chars[k]);
        }

        setLayoutDesc(style_idx);
        pango_layout_set_text(layout, text.data(), static_cast<gint>(text.size()));

        double x_off = 0.0;
        double g_scale = 1.0;
        double layout_baseline = static_cast<double>(pango_layout_get_baseline(layout)) / PANGO_SCALE;
        if (is_narrow_ascii) {
          PangoRectangle logical{};
          pango_layout_get_extents(layout, nullptr, &logical);
          double adv = static_cast<double>(logical.width) / PANGO_SCALE;
          if (adv > 0.0) x_off = (cell_w_ - adv) * 0.5;
        } else if (!cell.italic) {
          // Fit overflowing non-ASCII glyphs (e.g., regional-indicator flags KR, wide fallback
          // symbols, emoji) inside their cell span so they never spill onto the next cell or cursor.
          PangoRectangle ink{};
          pango_layout_get_extents(layout, &ink, nullptr);
          double ink_x = static_cast<double>(ink.x) / PANGO_SCALE;
          double ink_w = static_cast<double>(ink.width) / PANGO_SCALE;
          if (ink_w > 0.0 && (ink_x < -0.5 || ink_x + ink_w > run_w + 0.5)) {
            g_scale = std::min(1.0, run_w / ink_w);
            x_off = (run_w - ink_w * g_scale) * 0.5 - ink_x * g_scale;
          }
        }

        cairoSetRgb(cr, fg);
        if (g_scale < 0.999) {
          cairo_save(cr);
          cairo_translate(cr, x + x_off, y + baseline_ - layout_baseline * g_scale);
          cairo_scale(cr, g_scale, g_scale);
          cairo_move_to(cr, 0.0, 0.0);
          pango_cairo_show_layout(cr, layout);
          cairo_restore(cr);
        } else {
          cairo_move_to(cr, x + x_off, y + baseline_ - layout_baseline);
          pango_cairo_show_layout(cr, layout);
        }

        if (cell.underline > 0 ||
            (r == hover_url_row_ && c >= hover_url_start_col_ && c < hover_url_end_col_)) {
          cairo_set_line_width(cr, 1.0);
          double uy = y + std::min(cell_h_ - 1.5, baseline_ + 2.0);
          cairo_move_to(cr, x, uy); cairo_line_to(cr, x + run_w, uy);
          cairo_stroke(cr);
        }
        if (cell.strike) {
          cairo_set_line_width(cr, 1.0);
          double sy = y + cell_h_ * 0.52;
          cairo_move_to(cr, x, sy); cairo_line_to(cr, x + run_w, sy);
          cairo_stroke(cr);
        }
        c += cell_span;
      }

      flushGlyphBatch();
      if (!row_decos_.empty()) {
        cairo_set_line_width(cr, 1.0);
        for (const auto& dl : row_decos_) {
          cairoSetRgb(cr, dl.fg);
          cairo_move_to(cr, dl.x0, dl.y);
          cairo_line_to(cr, dl.x1, dl.y);
          cairo_stroke(cr);
        }
      }
    }

    // Inline ghost command suggestion overlay (pure visual layer, never mutates TerminalBuffer)
    if (prefs_.inlineSuggestEnabled && preedit_text_.empty() && buf.canRenderGhost()) {
      const auto& ghost = buf.ghostSuggestion();
      if (ghost.active && !ghost.suffix.empty() && ghost.row >= 0 && ghost.row < rows && ghost.col >= 0 && ghost.col < cols) {
        setLayoutDesc(2);
        cairoSetRgb(cr, scheme_->fg, is_light_ ? 0.44 : 0.42);
        int gr = ghost.row;
        int gc = ghost.col;
        const std::string& suf = ghost.suffix;
        for (size_t i = 0; i < suf.size(); ) {
          unsigned char b0 = static_cast<unsigned char>(suf[i]);
          uint32_t cp = b0;
          size_t clen = 1;
          if (b0 >= 0x80u) {
            if ((b0 & 0xE0u) == 0xC0u && i + 1 < suf.size()) {
              cp = ((b0 & 0x1Fu) << 6) | (static_cast<unsigned char>(suf[i + 1]) & 0x3Fu);
              clen = 2;
            } else if ((b0 & 0xF0u) == 0xE0u && i + 2 < suf.size()) {
              cp = ((b0 & 0x0Fu) << 12) | ((static_cast<unsigned char>(suf[i + 1]) & 0x3Fu) << 6) |
                   (static_cast<unsigned char>(suf[i + 2]) & 0x3Fu);
              clen = 3;
            } else if ((b0 & 0xF8u) == 0xF0u && i + 3 < suf.size()) {
              cp = ((b0 & 0x07u) << 18) | ((static_cast<unsigned char>(suf[i + 1]) & 0x3Fu) << 12) |
                   ((static_cast<unsigned char>(suf[i + 2]) & 0x3Fu) << 6) |
                   (static_cast<unsigned char>(suf[i + 3]) & 0x3Fu);
              clen = 4;
            }
          }
          int span = std::max(1, TerminalBuffer::codepointDisplayWidth(cp));
          if (gc + span > cols) {
            gr++;
            gc = 0;
          }
          if (gr >= rows) break;

          // Never paint ghost text over existing non-blank or selected terminal cells.
          RenderCell underCell{};
          buf.getViewportCell(gr, gc, underCell);
          bool cellFree = !underCell.selected &&
                          (underCell.charCount == 0 || underCell.chars[0] == 0 || underCell.chars[0] == ' ');
          if (cellFree && span == 2 && gc + 1 < cols) {
            RenderCell underCell2{};
            buf.getViewportCell(gr, gc + 1, underCell2);
            cellFree = !underCell2.selected &&
                       (underCell2.charCount == 0 || underCell2.chars[0] == 0 || underCell2.chars[0] == ' ');
          }
          if (!cellFree) break;

          if (cp != ' ') {
            double gx = kPadX + gc * cell_w_;
            double gy = kPadY + gr * cell_h_;
            pango_layout_set_text(layout, suf.data() + i, static_cast<gint>(clen));
            double gbl = static_cast<double>(pango_layout_get_baseline(layout)) / PANGO_SCALE;
            double x_off = 0.0;
            if (span == 1 && cp >= 0x21u && cp <= 0x7Eu) {
              PangoRectangle logical{};
              pango_layout_get_extents(layout, nullptr, &logical);
              double adv = static_cast<double>(logical.width) / PANGO_SCALE;
              if (adv > 0.0) x_off = (cell_w_ - adv) * 0.5;
            }
            cairo_move_to(cr, gx + x_off, gy + baseline_ - gbl);
            pango_cairo_show_layout(cr, layout);
          }
          gc += span;
          i += clen;
        }
      }
    }

    // Cursor ("bar" | "block" | "underline") + IME preedit (exact match to Windows TermRenderer)
    if (buf.scrollOffset() == 0 && buf.cursorVisible()) {
      VTermPos cp = buf.cursorPos();
      if (cp.row >= 0 && cp.row < rows && cp.col >= 0 && cp.col < cols) {
        RenderCell under{};
        buf.getViewportCell(cp.row, cp.col, under);
        double cx = kPadX + cp.col * cell_w_;
        double cy = kPadY + cp.row * cell_h_;
        double cur_w = cell_w_ * static_cast<double>(std::max<uint8_t>(1, under.width));
        double cur_x0 = std::round(cx);
        double cur_y0 = std::round(cy);
        double cur_y1 = std::round(cy + cell_h_);
        double cur_h = std::max(4.0, cur_y1 - cur_y0);

        bool draw_solid = canvas_focused_ ? cursor_blink_on_ : true;
        if (draw_solid || !preedit_text_.empty()) {
          cairo_save(cr);
          cairo_set_antialias(cr, CAIRO_ANTIALIAS_NONE);
          cairoSetRgb(cr, scheme_->cursor, 1.0);
          if (prefs_.cursorStyle == "block") {
            if (canvas_focused_ || hud_open_) {
              cairo_rectangle(cr, cur_x0, cur_y0, cur_w, cur_h);
              cairo_fill(cr);
              if (under.charCount > 0 && under.chars[0] != 0 && under.chars[0] != ' ' &&
                  under.chars[0] != TerminalBuffer::kWideTailSentinel) {
                cairo_restore(cr);
                cairo_save(cr);
                cairo_rectangle(cr, cur_x0, cur_y0, cur_w, cur_h);
                cairo_clip(cr);
                std::string gtxt;
                bool narrow = (under.width == 1 && under.charCount == 1 && under.chars[0] >= 0x21 && under.chars[0] <= 0x7E);
                if (narrow) gtxt.push_back(static_cast<char>(under.chars[0]));
                else for (uint8_t k = 0; k < under.charCount; ++k) gtxt += codepointToUtf8(under.chars[k]);
                setLayoutDesc(0);
                pango_layout_set_text(layout, gtxt.data(), static_cast<gint>(gtxt.size()));
                double x_off = 0.0;
                if (narrow) {
                  PangoRectangle logical{};
                  pango_layout_get_extents(layout, nullptr, &logical);
                  double adv = static_cast<double>(logical.width) / PANGO_SCALE;
                  if (adv > 0.0) x_off = (cell_w_ - adv) * 0.5;
                }
                cairoSetRgb(cr, scheme_->cursorAccent, 1.0);
                double gbl = static_cast<double>(pango_layout_get_baseline(layout)) / PANGO_SCALE;
                cairo_move_to(cr, cx + x_off, cy + baseline_ - gbl);
                pango_cairo_show_layout(cr, layout);
              }
            } else {
              cairo_set_line_width(cr, 1.0);
              cairo_rectangle(cr, cur_x0 + 0.5, cur_y0 + 0.5, cur_w - 1.0, cur_h - 1.0);
              cairo_stroke(cr);
            }
          } else if (prefs_.cursorStyle == "underline") {
            cairo_rectangle(cr, cur_x0, cur_y1 - 2.5, cur_w, 2.5);
            cairo_fill(cr);
          } else {
            cairo_rectangle(cr, cur_x0, cur_y0, 2.0, cur_h);
            cairo_fill(cr);
          }
          cairo_restore(cr);
        }
        if (im_ctx_) {
          GdkRectangle rect{static_cast<int>(cx), static_cast<int>(cy),
                            static_cast<int>(cell_w_), static_cast<int>(cell_h_)};
          gtk_im_context_set_cursor_location(im_ctx_, &rect);
        }
        if (!preedit_text_.empty()) {
          setLayoutDesc(0);
          pango_layout_set_text(layout, preedit_text_.data(), static_cast<gint>(preedit_text_.size()));
          int pw = 0, ph = 0;
          pango_layout_get_pixel_size(layout, &pw, &ph);
          cairoSetRgb(cr, is_light_ ? 0xFFFFFF : 0x1E293B, 0.96);
          cairo_rectangle(cr, cx, cy, std::max<double>(pw + 4, cell_w_), cell_h_);
          cairo_fill(cr);
          cairoSetRgb(cr, scheme_->fg);
          double pre_baseline = static_cast<double>(pango_layout_get_baseline(layout)) / PANGO_SCALE;
          cairo_move_to(cr, cx + 2, cy + baseline_ - pre_baseline);
          pango_cairo_show_layout(cr, layout);
          cairo_set_line_width(cr, 1.2);
          cairo_move_to(cr, cx + 2, cy + cell_h_ - 1.5);
          cairo_line_to(cr, cx + pw + 2, cy + cell_h_ - 1.5);
          cairo_stroke(cr);
        }
      }
    }

    if (layout) {
      for (auto* fd : descs) {
        if (fd) pango_font_description_free(fd);
      }
      g_object_unref(layout);
    }
    cairo_restore(cr);
  }

  void pointToCell(double x, double y, int& row, int& col) const {
    row = std::clamp(static_cast<int>(std::floor((y - kPadY) / cell_h_)), 0, std::max(0, grid_rows_ - 1));
    col = std::clamp(static_cast<int>(std::floor((x - kPadX) / cell_w_)), 0, std::max(0, grid_cols_ - 1));
  }

  void adjustFontSize(double delta, bool reset = false) {
    prefs_.fontSizePt = reset ? 10.5 : clampSnapFontSizePt(prefs_.fontSizePt + delta);
    saveTermPrefs(prefs_);
    updateFontMetrics();
    if (hud_open_ && hud_page_ == "display") rebuildHudPanel();
  }

  static void onShellMenuClicked(GtkWidget* btn, gpointer data) {
    auto* self = static_cast<TermViewerApp*>(data);
    GtkWidget* menu = gtk_menu_new();
    if (self->available_shells_.empty()) {
      GtkWidget* mi = gtk_menu_item_new_with_label("默认 Shell");
      g_signal_connect(mi, "activate", G_CALLBACK(+[](GtkMenuItem*, gpointer d) {
        static_cast<TermViewerApp*>(d)->openNewTab("");
      }), self);
      gtk_menu_shell_append(GTK_MENU_SHELL(menu), mi);
    } else {
      for (const auto& sh : self->available_shells_) {
        GtkWidget* mi = gtk_menu_item_new_with_label(sh.label.c_str());
        auto* ctx = new std::pair<TermViewerApp*, std::string>(self, sh.id);
        g_object_set_data_full(G_OBJECT(mi), "ldq-sh", ctx, +[](gpointer p) {
          delete static_cast<std::pair<TermViewerApp*, std::string>*>(p);
        });
        auto shCb = +[](GtkMenuItem* w, gpointer) {
          auto* p = static_cast<std::pair<TermViewerApp*, std::string>*>(g_object_get_data(G_OBJECT(w), "ldq-sh"));
          if (p) p->first->openNewTab(p->second);
        };
        g_signal_connect(mi, "activate", G_CALLBACK(shCb), nullptr);
        gtk_menu_shell_append(GTK_MENU_SHELL(menu), mi);
      }
    }
    gtk_widget_show_all(menu);
    gtk_menu_popup_at_widget(GTK_MENU(menu), btn, GDK_GRAVITY_SOUTH_WEST, GDK_GRAVITY_NORTH_WEST, nullptr);
  }

  void showContextMenu(GdkEventButton* ev) {
    GtkWidget* menu = gtk_menu_new();
    auto addItem = [&](const char* label, void (*cb)(GtkMenuItem*, gpointer)) {
      GtkWidget* mi = gtk_menu_item_new_with_label(label);
      g_signal_connect(mi, "activate", G_CALLBACK(cb), this);
      gtk_menu_shell_append(GTK_MENU_SHELL(menu), mi);
    };
    addItem("复制 (Ctrl+C)", +[](GtkMenuItem*, gpointer d) { static_cast<TermViewerApp*>(d)->copySelection(); });
    addItem("粘贴 (Ctrl+V)", +[](GtkMenuItem*, gpointer d) { static_cast<TermViewerApp*>(d)->pasteClipboard(); });
    addItem("全选 (Ctrl+Shift+A)", +[](GtkMenuItem*, gpointer d) {
      auto* s = static_cast<TermViewerApp*>(d);
      if (auto* t = s->activeTab(); t && t->buffer) { t->buffer->selectAll(); gtk_widget_queue_draw(s->canvas_); }
    });
    gtk_menu_shell_append(GTK_MENU_SHELL(menu), gtk_separator_menu_item_new());
    addItem("新建终端 (Ctrl+Shift+T)", +[](GtkMenuItem*, gpointer d) { static_cast<TermViewerApp*>(d)->openNewTab(""); });
    addItem("重命名当前标签", +[](GtkMenuItem*, gpointer d) {
      auto* s = static_cast<TermViewerApp*>(d);
      if (auto* t = s->activeTab()) s->promptRenameTab(t->local_id);
    });
    addItem("显示与外观…", +[](GtkMenuItem*, gpointer d) { static_cast<TermViewerApp*>(d)->setHudOpen(true, "display"); });
    gtk_menu_shell_append(GTK_MENU_SHELL(menu), gtk_separator_menu_item_new());
    addItem("结束当前会话 (Kill)", +[](GtkMenuItem*, gpointer d) {
      auto* s = static_cast<TermViewerApp*>(d);
      if (auto* t = s->activeTab()) s->killTab(t->local_id);
    });
    gtk_widget_show_all(menu);
    gtk_menu_popup_at_pointer(GTK_MENU(menu), reinterpret_cast<GdkEvent*>(ev));
  }

  static gboolean onBlinkTimer(gpointer data) {
    auto* self = static_cast<TermViewerApp*>(data);
    if (self->shutting_down_) return G_SOURCE_REMOVE;
    if (self->canvas_focused_ && self->canvas_) {
      self->cursor_blink_on_ = !self->cursor_blink_on_;
      gtk_widget_queue_draw(self->canvas_);
    }
    return G_SOURCE_CONTINUE;
  }

  static gboolean onReconnectTimer(gpointer data) {
    auto* self = static_cast<TermViewerApp*>(data);
    if (self->shutting_down_) return G_SOURCE_REMOVE;
    if (self->backend_disconnected_ && self->local_mode && self->local_bridge_retry_attempt_ < 8) {
      self->reconnectLocalBridge();
      return G_SOURCE_CONTINUE;
    }
    if (self->client_.is_connected()) {
      for (auto& t : self->tabs_) {
        if (t->status == TabStatus::Reconnecting) {
          t->status = TabStatus::Connecting;
          self->sendOpenTabReq(t.get(), t->session_id.empty() ? "create" : "attach");
        }
      }
    }
    return G_SOURCE_CONTINUE;
  }

  static void onScrollChanged(GtkAdjustment* adj, gpointer data) {
    auto* self = static_cast<TermViewerApp*>(data);
    if (self->updating_scroll_adj_) return;
    auto* t = self->activeTab();
    if (!t || !t->buffer) return;
    int sb = t->buffer->scrollbackSize();
    int val = static_cast<int>(std::llround(gtk_adjustment_get_value(adj)));
    t->buffer->scrollToOffset(std::clamp(sb - val, 0, sb));
    if (self->canvas_) gtk_widget_queue_draw(self->canvas_);
  }

  static gboolean onCanvasDraw(GtkWidget*, cairo_t* cr, gpointer data) {
    static_cast<TermViewerApp*>(data)->drawCanvas(cr);
    return TRUE;
  }

  static gboolean onCanvasConfigure(GtkWidget*, GdkEventConfigure*, gpointer data) {
    static_cast<TermViewerApp*>(data)->recomputeGridSize();
    return FALSE;
  }

  static void onCanvasRealize(GtkWidget* w, gpointer data) {
    auto* self = static_cast<TermViewerApp*>(data);
    if (self->im_ctx_) gtk_im_context_set_client_window(self->im_ctx_, gtk_widget_get_window(w));
  }

  static gboolean onFocusIn(GtkWidget*, GdkEventFocus*, gpointer data) {
    auto* self = static_cast<TermViewerApp*>(data);
    self->canvas_focused_ = true;
    self->cursor_blink_on_ = true;
    if (self->im_ctx_) gtk_im_context_focus_in(self->im_ctx_);
    if (auto* t = self->activeTab(); t && t->buffer) t->buffer->setFocus(true);
    if (self->canvas_) gtk_widget_queue_draw(self->canvas_);
    return FALSE;
  }

  static gboolean onFocusOut(GtkWidget*, GdkEventFocus*, gpointer data) {
    auto* self = static_cast<TermViewerApp*>(data);
    self->canvas_focused_ = false;
    self->updateHoverUrl(-1, 0, 0);
    if (self->im_ctx_) gtk_im_context_focus_out(self->im_ctx_);
    if (auto* t = self->activeTab(); t && t->buffer) t->buffer->setFocus(false);
    if (self->canvas_) gtk_widget_queue_draw(self->canvas_);
    return FALSE;
  }

  static void onImCommit(GtkIMContext*, gchar* str, gpointer data) {
    auto* self = static_cast<TermViewerApp*>(data);
    if (!str || str[0] == '\0') return;
    if (auto* t = self->activeTab()) {
      size_t slen = std::strlen(str);
      if (self->prefs_.inlineSuggestEnabled && t->buffer) {
        std::string s(str, slen);
        for (size_t i = 0; i < s.size(); ) {
          unsigned char b0 = static_cast<unsigned char>(s[i]);
          uint32_t cp = b0;
          size_t clen = 1;
          if (b0 >= 0x80u) {
            if ((b0 & 0xE0u) == 0xC0u && i + 1 < s.size()) {
              cp = ((b0 & 0x1Fu) << 6) | (static_cast<unsigned char>(s[i + 1]) & 0x3Fu);
              clen = 2;
            } else if ((b0 & 0xF0u) == 0xE0u && i + 2 < s.size()) {
              cp = ((b0 & 0x0Fu) << 12) | ((static_cast<unsigned char>(s[i + 1]) & 0x3Fu) << 6) |
                   (static_cast<unsigned char>(s[i + 2]) & 0x3Fu);
              clen = 3;
            } else if ((b0 & 0xF8u) == 0xF0u && i + 3 < s.size()) {
              cp = ((b0 & 0x07u) << 18) | ((static_cast<unsigned char>(s[i + 1]) & 0x3Fu) << 12) |
                   ((static_cast<unsigned char>(s[i + 2]) & 0x3Fu) << 6) |
                   (static_cast<unsigned char>(s[i + 3]) & 0x3Fu);
              clen = 4;
            }
          }
          t->buffer->onLocalTypedChar(cp);
          i += clen;
        }
      }
      self->sendTabInput(t->local_id, str, slen);
      self->cursor_blink_on_ = true;
      if (self->canvas_) gtk_widget_queue_draw(self->canvas_);
    }
  }

  static void onImPreeditChanged(GtkIMContext* ctx, gpointer data) {
    auto* self = static_cast<TermViewerApp*>(data);
    gchar* pre = nullptr;
    gint pos = 0;
    gtk_im_context_get_preedit_string(ctx, &pre, nullptr, &pos);
    self->preedit_text_ = pre ? std::string(pre) : std::string();
    g_free(pre);
    if (self->canvas_) gtk_widget_queue_draw(self->canvas_);
  }

  static gboolean onKeyPress(GtkWidget*, GdkEventKey* ev, gpointer data) {
    auto* self = static_cast<TermViewerApp*>(data);
    bool ctrl = (ev->state & GDK_CONTROL_MASK) != 0;
    bool shift = (ev->state & GDK_SHIFT_MASK) != 0;
    bool alt = (ev->state & GDK_MOD1_MASK) != 0;
    guint kv = ev->keyval;

    if (self->hud_open_ && kv == GDK_KEY_Escape && !ctrl && !alt) {
      self->setHudOpen(false);
      return TRUE;
    }
    if (ctrl && shift) {
      if (kv == GDK_KEY_C || kv == GDK_KEY_c) { self->copySelection(); return TRUE; }
      if (kv == GDK_KEY_V || kv == GDK_KEY_v) { self->pasteClipboard(); return TRUE; }
      if (kv == GDK_KEY_T || kv == GDK_KEY_t) { self->openNewTab(""); return TRUE; }
      if (kv == GDK_KEY_W || kv == GDK_KEY_w) {
        if (auto* t = self->activeTab()) self->killTab(t->local_id);
        return TRUE;
      }
      if (kv == GDK_KEY_A || kv == GDK_KEY_a) {
        if (auto* t = self->activeTab(); t && t->buffer) { t->buffer->selectAll(); gtk_widget_queue_draw(self->canvas_); }
        return TRUE;
      }
      if ((kv == GDK_KEY_ISO_Left_Tab || kv == GDK_KEY_Tab) && self->tabs_.size() > 1) { self->cycleTab(-1); return TRUE; }
    }
    if (ctrl && !shift && !alt && kv == GDK_KEY_Tab && self->tabs_.size() > 1) { self->cycleTab(1); return TRUE; }
    if (ctrl && !alt && (kv == GDK_KEY_equal || kv == GDK_KEY_plus || kv == GDK_KEY_KP_Add)) {
      self->adjustFontSize(0.5);
      return TRUE;
    }
    if (ctrl && !alt && !shift && (kv == GDK_KEY_minus || kv == GDK_KEY_KP_Subtract)) {
      self->adjustFontSize(-0.5);
      return TRUE;
    }
    if (ctrl && !alt && !shift && (kv == GDK_KEY_0 || kv == GDK_KEY_KP_0)) {
      self->adjustFontSize(0.0, true);
      return TRUE;
    }

    auto* t = self->activeTab();
    if (!t || !t->buffer) return TRUE;
    self->cursor_blink_on_ = true;

    // Match Windows Terminal: Alt+Shift+C collapses selection to single line;
    // Ctrl+C copies selection (else sends SIGINT 0x03);
    // Ctrl+V pastes clipboard text if non-empty (else passes raw 0x16 /^V through).
    if (alt && shift && !ctrl && (kv == GDK_KEY_c || kv == GDK_KEY_C)) {
      if (t->buffer->hasSelection()) {
        self->copySelection(true);
        return TRUE;
      }
    }
    if (ctrl && !shift && !alt && (kv == GDK_KEY_c || kv == GDK_KEY_C)) {
      if (t->buffer->hasSelection()) {
        self->copySelection();
        t->buffer->clearSelection();
        gtk_widget_queue_draw(self->canvas_);
        return TRUE;
      }
    }
    if (ctrl && !shift && !alt && (kv == GDK_KEY_v || kv == GDK_KEY_V)) {
      if (t->status == TabStatus::Connected) {
        if (self->pasteClipboard(GDK_SELECTION_CLIPBOARD, true)) {
          gtk_widget_queue_draw(self->canvas_);
          return TRUE;
        }
      }
    }

    bool is_ime_toggle = ctrl && !alt && (kv == GDK_KEY_space);
    if ((!ctrl && !alt) || is_ime_toggle) {
      if (self->im_ctx_ && gtk_im_context_filter_keypress(self->im_ctx_, ev)) return TRUE;
    }
    auto isPureModifierKey = [](guint keyval) {
      switch (keyval) {
        case GDK_KEY_Shift_L:
        case GDK_KEY_Shift_R:
        case GDK_KEY_Control_L:
        case GDK_KEY_Control_R:
        case GDK_KEY_Alt_L:
        case GDK_KEY_Alt_R:
        case GDK_KEY_Meta_L:
        case GDK_KEY_Meta_R:
        case GDK_KEY_Super_L:
        case GDK_KEY_Super_R:
        case GDK_KEY_Hyper_L:
        case GDK_KEY_Hyper_R:
        case GDK_KEY_ISO_Level3_Shift:
        case GDK_KEY_ISO_Level5_Shift:
        case GDK_KEY_Caps_Lock:
        case GDK_KEY_Num_Lock:
        case GDK_KEY_Scroll_Lock:
          return true;
        default:
          return false;
      }
    };
    // In GTK/X11, ev->state holds modifiers *before* the current key event, so pressing Ctrl/Shift/Alt
    // alone arrives with ctrl=shift=alt=false and would wipe selection before Ctrl+Shift+C fires.
    if (t->buffer->hasSelection() && !shift && !ctrl && !alt && !isPureModifierKey(kv)) {
      t->buffer->clearSelection();
    }

    int vmod = gdkStateToVtermMod(ev->state);
    if (kv == GDK_KEY_BackSpace) {
      t->buffer->scrollToBottom();
      if ((shift || alt) && t->buffer->win32InputMode()) {
        t->buffer->sendKey(VTERM_KEY_BACKSPACE, vmod);
      } else if (ctrl && alt) {
        self->sendTabInput(t->local_id, "\x1b\x08", 2);
      } else if (ctrl) {
        self->sendTabInput(t->local_id, "\x08", 1);
      } else if (alt) {
        self->sendTabInput(t->local_id, "\x1b\x7f", 2);
      } else {
        self->sendTabInput(t->local_id, "\x7f", 1);
      }
      gtk_widget_queue_draw(self->canvas_);
      return TRUE;
    }
    if (ctrl && !alt && kv == GDK_KEY_bracketleft) {
      t->buffer->clearGhostSuggestion();
      t->buffer->scrollToBottom();
      t->buffer->sendKey(VTERM_KEY_ESCAPE, VTERM_MOD_NONE);
      gtk_widget_queue_draw(self->canvas_);
      return TRUE;
    }
    int vkey = gdkKeyToVtermKey(kv);
    if (self->prefs_.inlineSuggestEnabled && vkey == VTERM_KEY_RIGHT && !shift && !alt &&
        t->buffer->canAcceptGhostAtCursor()) {
      std::string accepted = ctrl ? t->buffer->consumeGhostNextWord() : t->buffer->consumeGhostAll();
      if (!accepted.empty()) {
        self->sendTabInput(t->local_id, accepted.data(), accepted.size());
        gtk_widget_queue_draw(self->canvas_);
        return TRUE;
      }
    }
    if (vkey != VTERM_KEY_NONE) {
      if (vkey == VTERM_KEY_ENTER || vkey == VTERM_KEY_ESCAPE || vkey == VTERM_KEY_TAB) {
        t->buffer->clearGhostSuggestion();
      }
      t->buffer->sendKey(vkey, vmod);
      gtk_widget_queue_draw(self->canvas_);
      return TRUE;
    }
    guint32 uc = gdk_keyval_to_unicode(kv);
    if (uc != 0) {
      if (self->prefs_.inlineSuggestEnabled && !ctrl && !alt) {
        t->buffer->onLocalTypedChar(uc);
      } else if (ctrl) {
        t->buffer->clearGhostSuggestion();
      }
      t->buffer->sendUnichar(uc, vmod);
      gtk_widget_queue_draw(self->canvas_);
      return TRUE;
    }
    return FALSE;
  }

  static gboolean onKeyRelease(GtkWidget*, GdkEventKey* ev, gpointer data) {
    auto* self = static_cast<TermViewerApp*>(data);
    if (ev->keyval == GDK_KEY_Control_L || ev->keyval == GDK_KEY_Control_R) {
      self->updateHoverUrl(-1, 0, 0);
    }
    return self->im_ctx_ ? gtk_im_context_filter_keypress(self->im_ctx_, ev) : FALSE;
  }

  void cycleTab(int dir) {
    if (tabs_.size() < 2) return;
    size_t cur = 0;
    for (size_t i = 0; i < tabs_.size(); ++i) if (tabs_[i]->local_id == active_local_id_) { cur = i; break; }
    switchToTab(tabs_[(cur + tabs_.size() + static_cast<size_t>(dir)) % tabs_.size()]->local_id);
  }

  static gboolean onButtonPress(GtkWidget* w, GdkEventButton* ev, gpointer data) {
    auto* self = static_cast<TermViewerApp*>(data);
    if (self->hud_open_) self->setHudOpen(false);
    gtk_widget_grab_focus(w);
    if (ev->button == 2 && ev->type == GDK_BUTTON_PRESS) { self->pasteClipboard(GDK_SELECTION_PRIMARY); return TRUE; }
    auto* t = self->activeTab();
    if (!t || !t->buffer) return TRUE;
    int r = 0, c = 0;
    self->pointToCell(ev->x, ev->y, r, c);
    bool shift = (ev->state & GDK_SHIFT_MASK) != 0;
    bool ctrl = (ev->state & GDK_CONTROL_MASK) != 0;
    if (ev->button == 3 && ev->type == GDK_BUTTON_PRESS) {
      self->right_button_forwarded_ = false;
      if (ctrl) {
        self->showContextMenu(ev);
        return TRUE;
      }
      // Match Windows Terminal / Windows ldq-term-viewer: right-click copies active terminal selection
      // (even in mouse-tracking TUIs after Shift+drag), otherwise pastes from CLIPBOARD.
      if (t->buffer->hasSelection()) {
        self->copySelection();
        t->buffer->clearSelection();
        gtk_widget_queue_draw(self->canvas_);
        return TRUE;
      }
      if (t->buffer->mouseMode() != VTERM_PROP_MOUSE_NONE && !shift) {
        self->right_button_forwarded_ = true;
        t->buffer->sendMouseMove(r, c, gdkStateToVtermMod(ev->state));
        t->buffer->sendMouseButton(3, true, gdkStateToVtermMod(ev->state));
        return TRUE;
      }
      if (t->status == TabStatus::Connected) {
        t->buffer->scrollToBottom();
        self->pasteClipboard(GDK_SELECTION_CLIPBOARD);
      }
      return TRUE;
    }
    if (ev->button == 1 && ev->type == GDK_BUTTON_PRESS && ctrl) {
      std::string url = t->buffer->urlAtViewportCell(r, c);
      if (!url.empty()) {
        self->openTerminalUrl(url);
        return TRUE;
      }
    }
    if (t->buffer->mouseMode() != VTERM_PROP_MOUSE_NONE && !shift) {
      self->claimActiveTabSize(false);
      t->buffer->sendMouseMove(r, c, gdkStateToVtermMod(ev->state));
      t->buffer->sendMouseButton(static_cast<int>(ev->button), true, gdkStateToVtermMod(ev->state));
      return TRUE;
    }
    if (ev->button == 1) {
      self->claimActiveTabSize(false);
      TermPos pos = t->buffer->viewportToAbs(r, c);
      if (ev->type == GDK_2BUTTON_PRESS) { t->buffer->selectWordAt(pos); self->mouse_dragging_sel_ = false; }
      else if (ev->type == GDK_3BUTTON_PRESS) { t->buffer->selectLineAt(pos.line); self->mouse_dragging_sel_ = false; }
      else if (ev->type == GDK_BUTTON_PRESS) { t->buffer->startSelection(pos); self->mouse_dragging_sel_ = true; }
      gtk_widget_queue_draw(self->canvas_);
    }
    return TRUE;
  }

  static gboolean onButtonRelease(GtkWidget*, GdkEventButton* ev, gpointer data) {
    auto* self = static_cast<TermViewerApp*>(data);
    auto* t = self->activeTab();
    if (!t || !t->buffer) return TRUE;
    int r = 0, c = 0;
    self->pointToCell(ev->x, ev->y, r, c);
    bool shift = (ev->state & GDK_SHIFT_MASK) != 0;
    if (ev->button == 3) {
      if (self->right_button_forwarded_) {
        self->right_button_forwarded_ = false;
        t->buffer->sendMouseMove(r, c, gdkStateToVtermMod(ev->state));
        t->buffer->sendMouseButton(3, false, gdkStateToVtermMod(ev->state));
      }
      return TRUE;
    }
    if (t->buffer->mouseMode() != VTERM_PROP_MOUSE_NONE && !shift && !self->mouse_dragging_sel_) {
      t->buffer->sendMouseMove(r, c, gdkStateToVtermMod(ev->state));
      t->buffer->sendMouseButton(static_cast<int>(ev->button), false, gdkStateToVtermMod(ev->state));
      return TRUE;
    }
    if (ev->button == 1) {
      self->mouse_dragging_sel_ = false;
      if (t->buffer->hasSelection()) {
        std::string txt = t->buffer->getSelectedTextUtf8();
        if (!txt.empty()) {
          gtk_clipboard_set_text(gtk_clipboard_get(GDK_SELECTION_PRIMARY), txt.c_str(), static_cast<gint>(txt.size()));
          if (self->prefs_.autoCopySelection) {
            GtkClipboard* cb = gtk_clipboard_get(GDK_SELECTION_CLIPBOARD);
            gtk_clipboard_set_text(cb, txt.c_str(), static_cast<gint>(txt.size()));
            gtk_clipboard_store(cb);
          }
        }
      }
    }
    return TRUE;
  }

  static gboolean onMotionNotify(GtkWidget*, GdkEventMotion* ev, gpointer data) {
    auto* self = static_cast<TermViewerApp*>(data);
    auto* t = self->activeTab();
    if (!t || !t->buffer) return TRUE;
    int r = 0, c = 0;
    self->pointToCell(ev->x, ev->y, r, c);
    bool shift = (ev->state & GDK_SHIFT_MASK) != 0;
    bool ctrl = (ev->state & GDK_CONTROL_MASK) != 0;
    if (!self->mouse_dragging_sel_ && !self->hud_open_ && ctrl) {
      std::string url;
      int usc = 0, uec = 0;
      if (t->buffer->urlSpanAtViewportCell(r, c, url, usc, uec)) {
        self->updateHoverUrl(r, usc, uec);
      } else {
        self->updateHoverUrl(-1, 0, 0);
      }
    } else {
      self->updateHoverUrl(-1, 0, 0);
    }
    if (self->mouse_dragging_sel_) {
      t->buffer->updateSelection(t->buffer->viewportToAbs(r, c));
      gtk_widget_queue_draw(self->canvas_);
    } else if (t->buffer->mouseMode() != VTERM_PROP_MOUSE_NONE && !shift) {
      t->buffer->sendMouseMove(r, c, gdkStateToVtermMod(ev->state));
    }
    return TRUE;
  }

  static gboolean onScrollEvent(GtkWidget*, GdkEventScroll* ev, gpointer data) {
    auto* self = static_cast<TermViewerApp*>(data);
    auto* t = self->activeTab();
    if (!t || !t->buffer) return TRUE;
    self->claimActiveTabSize(false);
    double raw_delta = 0.0;
    if (ev->direction == GDK_SCROLL_UP) raw_delta = -1.0;
    else if (ev->direction == GDK_SCROLL_DOWN) raw_delta = 1.0;
    else if (ev->direction == GDK_SCROLL_SMOOTH) raw_delta = ev->delta_y;
    if (std::abs(raw_delta) < 1e-4) return TRUE;

    int64_t now = nowMonotonicMs();
    if ((now - self->last_scroll_ms_) > 300 ||
        (self->smooth_scroll_accum_ != 0.0 && ((raw_delta > 0.0) != (self->smooth_scroll_accum_ > 0.0)))) {
      self->smooth_scroll_accum_ = 0.0;
    }
    self->last_scroll_ms_ = now;
    // Scale 1 discrete wheel notch (±1.0) to 3 lines while accumulating fractional touchpad deltas smoothly.
    self->smooth_scroll_accum_ += raw_delta * 3.0;
    int delta_down = static_cast<int>(self->smooth_scroll_accum_);
    if (delta_down == 0) return TRUE;
    self->smooth_scroll_accum_ -= static_cast<double>(delta_down);
    int delta_lines = -delta_down; // positive = scroll up

    bool shift = (ev->state & GDK_SHIFT_MASK) != 0;
    if (t->buffer->mouseMode() != VTERM_PROP_MOUSE_NONE && !shift) {
      int r = 0, c = 0;
      self->pointToCell(ev->x, ev->y, r, c);
      int mod = gdkStateToVtermMod(ev->state);
      t->buffer->sendMouseMove(r, c, mod);
      int btn = delta_lines > 0 ? 4 : 5;
      int steps = std::clamp(std::abs(delta_lines), 1, 10);
      if (ev->direction != GDK_SCROLL_SMOOTH) {
        steps = 1;
      }
      for (int i = 0; i < steps; ++i) {
        t->buffer->sendMouseButton(btn, true, mod);
      }
      return TRUE;
    }
    if (t->buffer->altScreen() && !shift) {
      if (!t->buffer->framedMode() && t->status == TabStatus::Connected) {
        int key = delta_lines > 0 ? VTERM_KEY_UP : VTERM_KEY_DOWN;
        int steps = std::clamp(std::abs(delta_lines), 1, 9);
        for (int i = 0; i < steps; ++i) {
          t->buffer->sendKey(key, VTERM_MOD_NONE);
        }
      }
      return TRUE;
    }
    t->buffer->scrollBy(delta_lines);
    self->syncScrollbar();
    gtk_widget_queue_draw(self->canvas_);
    return TRUE;
  }
};

}  // namespace
}  // namespace ldq::termui

int main(int argc, char** argv) {
  std::signal(SIGPIPE, SIG_IGN);
  g_set_prgname("ldq-term-viewer");
  g_set_application_name("LDQ远程终端");
  gtk_init(&argc, &argv);

  ldq::termui::TermViewerApp app;
  for (int i = 1; i < argc; ++i) {
    std::string arg = argv[i];
    if (arg == "--local") app.local_mode = true;
    else if (arg == "--socket" && i + 1 < argc) app.sock_path = argv[++i];
    else if (arg == "--profile" && i + 1 < argc) app.profile_id = argv[++i];
    else if (arg == "--theme" && i + 1 < argc) {
      app.app_theme = (std::string(argv[++i]) == "light") ? "light" : "dark";
    }
    else if (arg == "--focus-session" && i + 1 < argc) app.focus_session_id = argv[++i];
    else if (arg == "--version" || arg == "-v") { std::puts("ldq-term-viewer linux"); return 0; }
  }
  if (!app.local_mode && app.sock_path.empty()) {
    app.local_mode = true;
  }

  if (!app.init()) { app.shutdown(); return 0; }
  gtk_main();
  app.shutdown();
  return 0;
}
