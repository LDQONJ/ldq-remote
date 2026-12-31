#include "direct_stream_client.hpp"
#include "hud_format.hpp"
#include "hud_panel.hpp"
#include "microphone_capture.hpp"
#include "keymap_linux_to_win.hpp"
#include "remote_cursor.hpp"
#include "stream_protocol.hpp"
#include "svg_icons_cairo.hpp"
#include "viewer_protocol.hpp"
#include "window_prefs.hpp"

#include <cairo.h>
#include <gtk/gtk.h>
#ifdef GDK_WINDOWING_X11
#include <gdk/gdkx.h>
#endif
#include <pango/pangocairo.h>

#ifdef GDK_WINDOWING_WAYLAND
#include <gdk/gdkwayland.h>
#endif
#ifdef LDQ_HAVE_WAYLAND_SHORTCUTS_INHIBIT
#include "keyboard-shortcuts-inhibit-unstable-v1-client-protocol.h"
#endif
#ifdef LDQ_HAVE_WAYLAND_LAYER_SHELL
#include "wlr-layer-shell-unstable-v1-client-protocol.h"
#include "xdg-output-unstable-v1-client-protocol.h"
#include "relative-pointer-unstable-v1-client-protocol.h"
#endif

#include <dirent.h>
#include <sys/stat.h>
#include <unistd.h>

#include <algorithm>
#include <atomic>
#include <chrono>
#include <cmath>
#include <csignal>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <fstream>
#include <iostream>
#include <memory>
#include <mutex>
#include <set>
#include <string>
#include <vector>

namespace ldq_viewer {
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

int64_t nowMs() {
  using namespace std::chrono;
  return duration_cast<milliseconds>(steady_clock::now().time_since_epoch()).count();
}

std::string selfExeDir() {
  char buf[4096]{};
  ssize_t n = ::readlink("/proc/self/exe", buf, sizeof(buf) - 1);
  if (n <= 0) return {};
  std::string path(buf, static_cast<size_t>(n));
  size_t slash = path.find_last_of('/');
  return slash == std::string::npos ? std::string() : path.substr(0, slash);
}

std::string detectLocalNetworkLabel() {
  DIR* dir = ::opendir("/sys/class/net");
  if (!dir) return "Network";
  bool hasWifi = false;
  bool hasEth = false;
  bool hasAny = false;
  while (dirent* ent = ::readdir(dir)) {
    std::string name = ent->d_name;
    if (name == "." || name == ".." || name == "lo") continue;
    std::string statePath = "/sys/class/net/" + name + "/operstate";
    std::ifstream ifs(statePath);
    std::string st;
    if (!ifs || !(ifs >> st) || st != "up") continue;
    hasAny = true;
    struct stat sb{};
    std::string wifiDir = "/sys/class/net/" + name + "/wireless";
    if (::stat(wifiDir.c_str(), &sb) == 0) {
      hasWifi = true;
    } else if (name.rfind("en", 0) == 0 || name.rfind("eth", 0) == 0) {
      hasEth = true;
    }
  }
  ::closedir(dir);
  if (hasEth) return "Ethernet";
  if (hasWifi) return "Wi-Fi";
  return hasAny ? "Network" : "Offline";
}

constexpr double kViewerCornerRadius = 10.0;

void drawRoundedRectPath(cairo_t* cr, double x, double y, double w, double h, double r) {
  const double rad = std::min(r, std::min(w, h) * 0.5);
  constexpr double kPi = 3.14159265358979323846;
  cairo_new_sub_path(cr);
  cairo_arc(cr, x + w - rad, y + rad, rad, -kPi * 0.5, 0.0);
  cairo_arc(cr, x + w - rad, y + h - rad, rad, 0.0, kPi * 0.5);
  cairo_arc(cr, x + rad, y + h - rad, rad, kPi * 0.5, kPi);
  cairo_arc(cr, x + rad, y + rad, rad, kPi, kPi * 1.5);
  cairo_close_path(cr);
}

void drawBottomRoundedRectPath(cairo_t* cr, double x, double y, double w, double h, double r) {
  const double rad = std::min(r, std::min(w, h) * 0.5);
  if (rad <= 0.1) {
    cairo_rectangle(cr, x, y, w, h);
    return;
  }
  constexpr double kPi = 3.14159265358979323846;
  cairo_new_path(cr);
  cairo_move_to(cr, x, y);
  cairo_line_to(cr, x + w, y);
  cairo_line_to(cr, x + w, y + h - rad);
  cairo_arc(cr, x + w - rad, y + h - rad, rad, 0.0, kPi * 0.5);
  cairo_line_to(cr, x + rad, y + h);
  cairo_arc(cr, x + rad, y + h - rad, rad, kPi * 0.5, kPi);
  cairo_close_path(cr);
}

struct RectD {
  double x = 0, y = 0, w = 0, h = 0;
  bool contains(double px, double py) const {
    return w > 0 && h > 0 && px >= x && px <= x + w && py >= y && py <= y + h;
  }
};

// Marshal arbitrary callable safely onto GTK main thread.
void runOnMainThread(std::function<void()> fn) {
  auto* box = new std::function<void()>(std::move(fn));
  g_idle_add(+[](gpointer data) -> gboolean {
    auto* f = static_cast<std::function<void()>*>(data);
    if (f && *f) (*f)();
    delete f;
    return G_SOURCE_REMOVE;
  }, box);
}

#ifdef LDQ_HAVE_WAYLAND_SHORTCUTS_INHIBIT
class WaylandShortcutsInhibitor {
 public:
  ~WaylandShortcutsInhibitor() { release(); }

  void setActive(GtkWidget* window, bool active) {
    if (active) {
      acquire(window);
    } else {
      release();
    }
  }

 private:
  static void registryGlobal(void* data, wl_registry* reg, uint32_t name, const char* iface, uint32_t ver) {
    auto* self = static_cast<WaylandShortcutsInhibitor*>(data);
    if (std::strcmp(iface, zwp_keyboard_shortcuts_inhibit_manager_v1_interface.name) == 0) {
      self->mgr_ = static_cast<zwp_keyboard_shortcuts_inhibit_manager_v1*>(
          wl_registry_bind(reg, name, &zwp_keyboard_shortcuts_inhibit_manager_v1_interface, std::min<uint32_t>(ver, 1)));
    }
  }
  static void registryGlobalRemove(void*, wl_registry*, uint32_t) {}

  void ensureManager(GdkDisplay* disp) {
    if (mgr_ || probed_ || !disp || !GDK_IS_WAYLAND_DISPLAY(disp)) return;
    probed_ = true;
    wl_display* wlDisp = gdk_wayland_display_get_wl_display(disp);
    if (!wlDisp) return;
    wl_registry* reg = wl_display_get_registry(wlDisp);
    if (!reg) return;
    static const wl_registry_listener listener = {registryGlobal, registryGlobalRemove};
    wl_registry_add_listener(reg, &listener, this);
    wl_display_roundtrip(wlDisp);
    wl_registry_destroy(reg);
  }

  void acquire(GtkWidget* window) {
    if (inhibitor_ || !window) return;
    GdkWindow* gwin = gtk_widget_get_window(window);
    if (!gwin) return;
    GdkDisplay* disp = gdk_window_get_display(gwin);
    if (!disp || !GDK_IS_WAYLAND_DISPLAY(disp)) return;
    ensureManager(disp);
    if (!mgr_) return;
    wl_surface* surf = gdk_wayland_window_get_wl_surface(gwin);
    GdkSeat* seat = gdk_display_get_default_seat(disp);
    GdkDevice* kbd = seat ? gdk_seat_get_keyboard(seat) : nullptr;
    wl_seat* wlSeat = kbd ? gdk_wayland_device_get_wl_seat(kbd) : nullptr;
    if (!surf || !wlSeat) return;
    inhibitor_ = zwp_keyboard_shortcuts_inhibit_manager_v1_inhibit_shortcuts(mgr_, surf, wlSeat);
  }

  void release() {
    if (inhibitor_) {
      zwp_keyboard_shortcuts_inhibitor_v1_destroy(inhibitor_);
      inhibitor_ = nullptr;
    }
  }

  bool probed_ = false;
  zwp_keyboard_shortcuts_inhibit_manager_v1* mgr_ = nullptr;
  zwp_keyboard_shortcuts_inhibitor_v1* inhibitor_ = nullptr;
};
#endif

#if defined(GDK_WINDOWING_WAYLAND) && defined(LDQ_HAVE_WAYLAND_LAYER_SHELL)
// Native Wayland zwlr_layer_shell_v1 controller for the floating PiP window.
// Uses zxdg_output_v1 for exact compositor logical output dimensions (fixing GTK3's
// integer wl_output.scale division under fractional scaling such as 1.25x -> 960x540)
// and zwp_relative_pointer_v1 for jitter-free dragging/resizing with zero surface-origin feedback.
class WaylandLayerPip {
 public:
  ~WaylandLayerPip() {
    detach();
    if (relPtrMgr_) {
      zwp_relative_pointer_manager_v1_destroy(relPtrMgr_);
      relPtrMgr_ = nullptr;
    }
    if (xdgOutMgr_) {
      zxdg_output_manager_v1_destroy(xdgOutMgr_);
      xdgOutMgr_ = nullptr;
    }
    if (layerShell_) {
      if (layerShellVer_ >= 3) {
        zwlr_layer_shell_v1_destroy(layerShell_);
      }
      layerShell_ = nullptr;
    }
  }

  bool isSupported(GdkDisplay* disp) {
    ensureGlobal(disp);
    return layerShell_ != nullptr;
  }

  bool isActive() const { return layerSurface_ != nullptr; }

  bool queryOutputLogicalSize(GdkDisplay* disp, GdkMonitor* mon, int& outW, int& outH) {
    outW = 0;
    outH = 0;
    if (!disp || !mon || !GDK_IS_WAYLAND_DISPLAY(disp)) return false;
    ensureGlobal(disp);
    if (!xdgOutMgr_) return false;
    wl_display* wlDisp = gdk_wayland_display_get_wl_display(disp);
    wl_output* wlOut = gdk_wayland_monitor_get_wl_output(mon);
    if (!wlDisp || !wlOut) return false;
    struct Probe {
      int w = 0;
      int h = 0;
    } probe{};
    zxdg_output_v1* xo = zxdg_output_manager_v1_get_xdg_output(xdgOutMgr_, wlOut);
    if (!xo) return false;
    static const zxdg_output_v1_listener kProbeListener = {
        +[](void*, zxdg_output_v1*, int32_t, int32_t) {},
        +[](void* d, zxdg_output_v1*, int32_t w, int32_t h) {
          auto* p = static_cast<Probe*>(d);
          if (w > 0 && h > 0) {
            p->w = w;
            p->h = h;
          }
        },
        +[](void*, zxdg_output_v1*) {},
        +[](void*, zxdg_output_v1*, const char*) {},
        +[](void*, zxdg_output_v1*, const char*) {},
    };
    zxdg_output_v1_add_listener(xo, &kProbeListener, &probe);
    wl_display_roundtrip(wlDisp);
    zxdg_output_v1_destroy(xo);
    if (probe.w > 0 && probe.h > 0) {
      outW = probe.w;
      outH = probe.h;
      return true;
    }
    return false;
  }

  bool attach(GtkWidget* win, GdkMonitor* mon, int initX, int initY, int initW, int initH,
              int monW, int monH,
              std::function<void()> onClosed,
              std::function<void(int, int)> onMonitorResized = nullptr) {
    detach();
    if (!win) return false;
    GdkDisplay* disp = gtk_widget_get_display(win);
    if (!disp || !GDK_IS_WAYLAND_DISPLAY(disp)) return false;
    ensureGlobal(disp);
    if (!layerShell_) return false;

    gtk_widget_realize(win);
    GdkWindow* gwin = gtk_widget_get_window(win);
    if (!gwin) return false;
    gdk_wayland_window_set_use_custom_surface(gwin);
    wl_surface* surf = gdk_wayland_window_get_wl_surface(gwin);
    wl_display* wlDisp = gdk_wayland_display_get_wl_display(disp);
    if (!surf || !wlDisp) return false;

    wl_output* wlOut = mon ? gdk_wayland_monitor_get_wl_output(mon) : nullptr;
    zwlr_layer_surface_v1* ls = zwlr_layer_shell_v1_get_layer_surface(
        layerShell_, surf, wlOut, ZWLR_LAYER_SHELL_V1_LAYER_TOP, "ldq-pip");
    if (!ls) return false;

    win_ = win;
    wlDisp_ = wlDisp;
    wlSurf_ = surf;
    layerSurface_ = ls;
    monW_ = std::max(320, monW);
    monH_ = std::max(240, monH);
    width_ = std::max(1, initW);
    height_ = std::max(1, initH);
    targetX_ = initX;
    targetY_ = initY;
    dockRight_ = false;
    hasCommitted_ = false;
    committedX_ = initX;
    committedY_ = initY;
    committedW_ = width_;
    committedH_ = height_;
    committedDockRight_ = false;
    configured_ = false;
    onClosed_ = std::move(onClosed);
    onMonitorResized_ = std::move(onMonitorResized);

    // Track live compositor logical output size so runtime scale/mode switches update bounds immediately.
    if (xdgOutMgr_ && wlOut) {
      xdgOutput_ = zxdg_output_manager_v1_get_xdg_output(xdgOutMgr_, wlOut);
      if (xdgOutput_) {
        static const zxdg_output_v1_listener kXdgOutListener = {
            onXdgLogicalPos,
            onXdgLogicalSize,
            onXdgDone,
            onXdgName,
            onXdgDescription,
        };
        zxdg_output_v1_add_listener(xdgOutput_, &kXdgOutListener, this);
      }
    }

    // Attach relative pointer once onto GDK's own wl_pointer for zero-jitter drag/resize deltas.
    if (relPtrMgr_) {
      GdkSeat* seat = gdk_display_get_default_seat(disp);
      GdkDevice* ptrDev = seat ? gdk_seat_get_pointer(seat) : nullptr;
      wl_pointer* wlPtr = ptrDev ? gdk_wayland_device_get_wl_pointer(ptrDev) : nullptr;
      if (wlPtr) {
        relPtr_ = zwp_relative_pointer_manager_v1_get_relative_pointer(relPtrMgr_, wlPtr);
        if (relPtr_) {
          static const zwp_relative_pointer_v1_listener kRelPtrListener = {onRelativeMotion};
          zwp_relative_pointer_v1_add_listener(relPtr_, &kRelPtrListener, this);
        }
      }
    }

    static const zwlr_layer_surface_v1_listener kListener = {onConfigure, onClosedEvent};
    zwlr_layer_surface_v1_add_listener(layerSurface_, &kListener, this);

    zwlr_layer_surface_v1_set_anchor(
        layerSurface_, ZWLR_LAYER_SURFACE_V1_ANCHOR_TOP | ZWLR_LAYER_SURFACE_V1_ANCHOR_LEFT);
    zwlr_layer_surface_v1_set_exclusive_zone(layerSurface_, -1);
    zwlr_layer_surface_v1_set_keyboard_interactivity(
        layerSurface_, ZWLR_LAYER_SURFACE_V1_KEYBOARD_INTERACTIVITY_NONE);
    zwlr_layer_surface_v1_set_size(layerSurface_, static_cast<uint32_t>(width_), static_cast<uint32_t>(height_));
    zwlr_layer_surface_v1_set_margin(layerSurface_, targetY_, 0, 0, targetX_);
    hasCommitted_ = true;
    committedX_ = targetX_;
    committedY_ = targetY_;
    committedW_ = width_;
    committedH_ = height_;
    committedDockRight_ = false;
    wl_surface_commit(wlSurf_);
    wl_display_roundtrip(wlDisp_);

    if (!layerSurface_) {
      return false;
    }
    gtk_widget_set_size_request(win_, width_, height_);
    gtk_window_resize(GTK_WINDOW(win_), width_, height_);
    return true;
  }

  void detach() {
    relMotionCb_ = nullptr;
    if (fallbackSyncCb_) {
      wl_callback_destroy(fallbackSyncCb_);
      fallbackSyncCb_ = nullptr;
    }
    if (relPtr_) {
      zwp_relative_pointer_v1_destroy(relPtr_);
      relPtr_ = nullptr;
    }
    if (xdgOutput_) {
      zxdg_output_v1_destroy(xdgOutput_);
      xdgOutput_ = nullptr;
    }
    if (layerSurface_) {
      zwlr_layer_surface_v1_destroy(layerSurface_);
      layerSurface_ = nullptr;
    }
    if (wlDisp_) {
      wl_display_flush(wlDisp_);
    }
    win_ = nullptr;
    wlSurf_ = nullptr;
    hasCommitted_ = false;
    configured_ = false;
    onClosed_ = nullptr;
    onMonitorResized_ = nullptr;
  }

  bool hasRelativePointer() const { return relPtr_ != nullptr; }

  void beginRelativeDrag(std::function<void(double, double)> cb) {
    relMotionCb_ = std::move(cb);
  }

  void endRelativeDrag() {
    relMotionCb_ = nullptr;
  }

  bool isFallbackSyncPending() const { return fallbackSyncCb_ != nullptr; }

  void requestFallbackSync() {
    if (!wlDisp_ || fallbackSyncCb_) return;
    fallbackSyncCb_ = wl_display_sync(wlDisp_);
    if (!fallbackSyncCb_) return;
    static const wl_callback_listener kSyncListener = {onFallbackSyncDone};
    wl_callback_add_listener(fallbackSyncCb_, &kSyncListener, this);
    wl_display_flush(wlDisp_);
  }

  void setGeometry(int x, int y, int w, int h, bool dockRight, bool /*coalesceSync*/ = false) {
    if (!layerSurface_ || !wlSurf_ || !wlDisp_) return;
    w = std::max(1, w);
    h = std::max(1, h);
    const bool anchorChanged = !hasCommitted_ || (dockRight != committedDockRight_);
    const bool sizeChanged = !hasCommitted_ || (w != committedW_ || h != committedH_);
    const bool posChanged = !hasCommitted_ || (x != committedX_ || y != committedY_);
    targetX_ = x;
    targetY_ = y;
    width_ = w;
    height_ = h;
    dockRight_ = dockRight;
    if (!anchorChanged && !sizeChanged && !posChanged) {
      return;
    }

    if (anchorChanged) {
      zwlr_layer_surface_v1_set_anchor(
          layerSurface_,
          ZWLR_LAYER_SURFACE_V1_ANCHOR_TOP |
              (dockRight ? ZWLR_LAYER_SURFACE_V1_ANCHOR_RIGHT : ZWLR_LAYER_SURFACE_V1_ANCHOR_LEFT));
    }
    if (dockRight) {
      const int marginRight = std::max(0, monW_ - (x + w));
      zwlr_layer_surface_v1_set_margin(layerSurface_, y, marginRight, 0, 0);
    } else {
      zwlr_layer_surface_v1_set_margin(layerSurface_, y, 0, 0, x);
    }
    if (sizeChanged) {
      zwlr_layer_surface_v1_set_size(layerSurface_, static_cast<uint32_t>(w), static_cast<uint32_t>(h));
      if (win_) {
        gtk_widget_set_size_request(win_, w, h);
        gtk_window_resize(GTK_WINDOW(win_), w, h);
      }
    }
    hasCommitted_ = true;
    committedX_ = x;
    committedY_ = y;
    committedW_ = w;
    committedH_ = h;
    committedDockRight_ = dockRight;
    wl_surface_commit(wlSurf_);
    wl_display_flush(wlDisp_);
  }

  int targetX() const { return targetX_; }
  int targetY() const { return targetY_; }
  int width() const { return width_; }
  int height() const { return height_; }
  int monitorW() const { return monW_; }
  int monitorH() const { return monH_; }

 private:
  static void onXdgLogicalPos(void*, zxdg_output_v1*, int32_t, int32_t) {}
  static void onXdgLogicalSize(void* data, zxdg_output_v1*, int32_t w, int32_t h) {
    auto* self = static_cast<WaylandLayerPip*>(data);
    if (w <= 0 || h <= 0) return;
    if (w == self->monW_ && h == self->monH_) return;
    self->monW_ = w;
    self->monH_ = h;
    if (self->onMonitorResized_) {
      auto cb = self->onMonitorResized_;
      runOnMainThread([cb, w, h]() { cb(w, h); });
    }
  }
  static void onXdgDone(void*, zxdg_output_v1*) {}
  static void onXdgName(void*, zxdg_output_v1*, const char*) {}
  static void onXdgDescription(void*, zxdg_output_v1*, const char*) {}

  static void onRelativeMotion(void* data, zwp_relative_pointer_v1*,
                               uint32_t, uint32_t,
                               wl_fixed_t dx, wl_fixed_t dy,
                               wl_fixed_t, wl_fixed_t) {
    auto* self = static_cast<WaylandLayerPip*>(data);
    if (!self->relMotionCb_) return;
    const double fx = wl_fixed_to_double(dx);
    const double fy = wl_fixed_to_double(dy);
    if (fx == 0.0 && fy == 0.0) return;
    self->relMotionCb_(fx, fy);
  }

  static void onFallbackSyncDone(void* data, wl_callback* cb, uint32_t) {
    auto* self = static_cast<WaylandLayerPip*>(data);
    if (self->fallbackSyncCb_ == cb) {
      self->fallbackSyncCb_ = nullptr;
    }
    wl_callback_destroy(cb);
  }

  static void onConfigure(void* data, zwlr_layer_surface_v1* ls, uint32_t serial, uint32_t w, uint32_t h) {
    auto* self = static_cast<WaylandLayerPip*>(data);
    zwlr_layer_surface_v1_ack_configure(ls, serial);
    if (!self->configured_ && w > 0 && h > 0) {
      self->width_ = static_cast<int>(w);
      self->height_ = static_cast<int>(h);
      self->committedW_ = self->width_;
      self->committedH_ = self->height_;
    }
    self->configured_ = true;
  }

  static void onClosedEvent(void* data, zwlr_layer_surface_v1*) {
    auto* self = static_cast<WaylandLayerPip*>(data);
    auto cb = std::move(self->onClosed_);
    self->detach();
    if (cb) {
      runOnMainThread(std::move(cb));
    }
  }

  static void registryGlobal(void* data, wl_registry* reg, uint32_t name, const char* iface, uint32_t ver) {
    auto* self = static_cast<WaylandLayerPip*>(data);
    if (std::strcmp(iface, zwlr_layer_shell_v1_interface.name) == 0) {
      const uint32_t bindVer = std::min<uint32_t>(ver, 4);
      self->layerShell_ = static_cast<zwlr_layer_shell_v1*>(
          wl_registry_bind(reg, name, &zwlr_layer_shell_v1_interface, bindVer));
      self->layerShellVer_ = bindVer;
    } else if (std::strcmp(iface, zxdg_output_manager_v1_interface.name) == 0) {
      const uint32_t bindVer = std::min<uint32_t>(ver, 3);
      self->xdgOutMgr_ = static_cast<zxdg_output_manager_v1*>(
          wl_registry_bind(reg, name, &zxdg_output_manager_v1_interface, bindVer));
    } else if (std::strcmp(iface, zwp_relative_pointer_manager_v1_interface.name) == 0) {
      self->relPtrMgr_ = static_cast<zwp_relative_pointer_manager_v1*>(
          wl_registry_bind(reg, name, &zwp_relative_pointer_manager_v1_interface, 1));
    }
  }
  static void registryGlobalRemove(void*, wl_registry*, uint32_t) {}

  void ensureGlobal(GdkDisplay* disp) {
    if (probed_ || !disp || !GDK_IS_WAYLAND_DISPLAY(disp)) return;
    probed_ = true;
    wl_display* wlDisp = gdk_wayland_display_get_wl_display(disp);
    if (!wlDisp) return;
    wl_registry* reg = wl_display_get_registry(wlDisp);
    if (!reg) return;
    static const wl_registry_listener kRegListener = {registryGlobal, registryGlobalRemove};
    wl_registry_add_listener(reg, &kRegListener, this);
    wl_display_roundtrip(wlDisp);
    wl_registry_destroy(reg);
  }

  bool probed_ = false;
  uint32_t layerShellVer_ = 0;
  zwlr_layer_shell_v1* layerShell_ = nullptr;
  zxdg_output_manager_v1* xdgOutMgr_ = nullptr;
  zwp_relative_pointer_manager_v1* relPtrMgr_ = nullptr;
  zwlr_layer_surface_v1* layerSurface_ = nullptr;
  zxdg_output_v1* xdgOutput_ = nullptr;
  zwp_relative_pointer_v1* relPtr_ = nullptr;
  wl_callback* fallbackSyncCb_ = nullptr;
  wl_display* wlDisp_ = nullptr;
  wl_surface* wlSurf_ = nullptr;
  GtkWidget* win_ = nullptr;
  int monW_ = 1920;
  int monH_ = 1080;
  int width_ = 480;
  int height_ = 270;
  int targetX_ = 0;
  int targetY_ = 0;
  bool dockRight_ = false;
  bool hasCommitted_ = false;
  int committedX_ = 0;
  int committedY_ = 0;
  int committedW_ = 480;
  int committedH_ = 270;
  bool committedDockRight_ = false;
  bool configured_ = false;
  std::function<void()> onClosed_;
  std::function<void(int, int)> onMonitorResized_;
  std::function<void(double, double)> relMotionCb_;
};
#endif

}  // namespace

class RemoteViewerApp {
 public:
  explicit RemoteViewerApp(ViewerConfig cfg, bool testOpenPanel = false)
      : cfg_(std::move(cfg)), testOpenPanelOnReady_(testOpenPanel) {
    if (cfg_.sessionProtocol.empty()) cfg_.sessionProtocol = "DIRECT_STREAM";
    if (cfg_.port <= 0) cfg_.port = 34890;
    if (cfg_.streamFps < 15 || cfg_.streamFps > 120) cfg_.streamFps = 60;
    sessionStartMs_ = nowMs();
    waitStartMs_ = sessionStartMs_;
    networkLabel_ = detectLocalNetworkLabel();
  }

  ~RemoteViewerApp() {
    shutdownInternal(false);
  }

  void run() {
    createMainWindow();
    connectControlBridge();
    startStreamConnection();
    tickTimerId_ = g_timeout_add(500, onTickTimer, this);
    gtk_main();
  }

 private:
  // ---------- Geometry, Display & Scaling Helpers ----------

  bool isActiveDisplayPhysical() const {
    if (cfg_.isAndroidHost()) return false;
    std::string curId = !cfg_.selectedDisplayId.empty() ? cfg_.selectedDisplayId : displays_.activeDisplayId;
    if (curId == "vdd") return false;
    if (!curId.empty()) {
      for (const auto& d : displays_.displays) {
        if (d.id == curId) return !d.isVirtual;
      }
      return true;
    }
    return !cfg_.useVirtualDisplay;
  }

  bool isActivePhysicalDisplayFollowWindow() const {
    if (!isActiveDisplayPhysical()) return false;
    std::string curId = !cfg_.selectedDisplayId.empty() ? cfg_.selectedDisplayId : displays_.activeDisplayId;
    if (curId.empty() || curId == "vdd") return false;
    return cfg_.overrideForDisplay(curId).followWindow;
  }

  bool isDynamicViewportSyncEnabled() const {
    if (isFloating_) return false;
    if (cfg_.isAndroidHost()) {
      return stream::normalizeAndroidResolutionMode(cfg_.androidResolutionMode) == "auto";
    }
    if (isActivePhysicalDisplayFollowWindow()) {
      return true;
    }
    return cfg_.width == 0 && cfg_.height == 0 && cfg_.dynamicResolution && !isActiveDisplayPhysical();
  }

  int androidBottomNavHeightPx() const {
    if (cfg_.isAndroidHost() && cfg_.androidBottomNav && !isFloating_ && !hudPanel_.isWaitModalVisible()) {
      return 40;
    }
    return 0;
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

  void queryMonitorWorkArea(int& outW, int& outH) const {
    outW = 1920;
    outH = 1080;
    GdkDisplay* disp = gdk_display_get_default();
    if (!disp) return;
    GdkMonitor* mon = nullptr;
    if (mainWin_ && gtk_widget_get_window(mainWin_)) {
      mon = gdk_display_get_monitor_at_window(disp, gtk_widget_get_window(mainWin_));
    }
    if (!mon) mon = gdk_display_get_primary_monitor(disp);
    if (!mon && gdk_display_get_n_monitors(disp) > 0) mon = gdk_display_get_monitor(disp, 0);
    if (mon) {
      GdkRectangle work{};
      GdkRectangle geom{};
      gdk_monitor_get_workarea(mon, &work);
      gdk_monitor_get_geometry(mon, &geom);
      if (work.width > 0 && work.height > 0) {
        outW = work.width;
        outH = work.height;
      } else if (geom.width > 0 && geom.height > 0) {
        outW = geom.width;
        outH = geom.height;
      }
    }
  }

  void queryMonitorMaxWindowArea(int& outW, int& outH) const {
    queryMonitorWorkArea(outW, outH);
    GdkDisplay* disp = gdk_display_get_default();
    if (!disp) return;
    GdkMonitor* mon = nullptr;
    if (mainWin_ && gtk_widget_get_window(mainWin_)) {
      mon = gdk_display_get_monitor_at_window(disp, gtk_widget_get_window(mainWin_));
    }
    if (!mon) mon = gdk_display_get_primary_monitor(disp);
    if (!mon && gdk_display_get_n_monitors(disp) > 0) mon = gdk_display_get_monitor(disp, 0);
    if (mon) {
      GdkRectangle geom{};
      gdk_monitor_get_geometry(mon, &geom);
      // On KDE XWayland with fractional scaling (e.g. Scale=1.25), _NET_WORKAREA is reported
      // in logical units (1638x878) while window sizes live in physical X11 pixels (2048x1152).
      if (geom.width > 0 && geom.height > 0 && outH < static_cast<int>(geom.height * 0.85)) {
        outW = geom.width;
        outH = std::max(outH, static_cast<int>(std::lround(geom.height * 0.94)));
      }
    }
  }

  void computeDesiredStreamDims(uint32_t& outW, uint32_t& outH) const {
    int cw = canvasW_ > 0 ? canvasW_ : normalW_;
    int ch = std::max(1, (canvasH_ > 0 ? canvasH_ : normalH_) - androidBottomNavHeightPx());
    int monW = 1920, monH = 1080;
    queryMonitorWorkArea(monW, monH);
    const int scale = mainWin_ ? std::max(1, gtk_widget_get_scale_factor(mainWin_)) : 1;

    if (cfg_.isAndroidHost()) {
      const std::string mode = stream::normalizeAndroidResolutionMode(cfg_.androidResolutionMode);
      if (mode != "auto") {
        auto dims = stream::computeAndroidTierDimensions(cfg_.hostScreenWidth, cfg_.hostScreenHeight, mode);
        outW = static_cast<uint32_t>(dims.first);
        outH = static_cast<uint32_t>(dims.second);
        return;
      }
      int pxW = std::clamp((cw * scale) & ~1, 256, 3840);
      int pxH = std::clamp((ch * scale) & ~1, 256, 3840);
      outW = static_cast<uint32_t>(pxW);
      outH = static_cast<uint32_t>(pxH);
      return;
    }

    int fbW = 1920, fbH = 1080;
    stream::resolveWindowFallbackDimensions(fullscreen_, monW * scale, monH * scale, cw * scale, ch * scale, fbW, fbH);
    stream::resolveStreamDimensions(cfg_.width, cfg_.height, fbW, fbH, outW, outH);
  }

  void computeCurrentViewportDims(uint32_t& outW, uint32_t& outH) const {
    int cw = canvasW_ > 0 ? canvasW_ : normalW_;
    int ch = std::max(1, (canvasH_ > 0 ? canvasH_ : normalH_) - androidBottomNavHeightPx());
    int monW = 1920, monH = 1080;
    queryMonitorWorkArea(monW, monH);
    const int scale = mainWin_ ? std::max(1, gtk_widget_get_scale_factor(mainWin_)) : 1;
    int fbW = 1920, fbH = 1080;
    stream::resolveWindowFallbackDimensions(fullscreen_, monW * scale, monH * scale, cw * scale, ch * scale, fbW, fbH);
    stream::resolveStreamDimensions(0, 0, fbW, fbH, outW, outH);
  }

  stream::AspectFitRect computeVideoFitRect(int areaW, int areaH) const {
    const int navH = androidBottomNavHeightPx();
    const int availH = std::max(1, areaH - navH);
    const int sw = lastVideoW_ > 0 ? lastVideoW_ : static_cast<int>(videoInfo_.streamWidth);
    const int sh = lastVideoH_ > 0 ? lastVideoH_ : static_cast<int>(videoInfo_.streamHeight);
    return stream::computeAspectFitRect(areaW, availH, sw, sh);
  }

  int minClientWidthDip() const {
    int minW = cfg_.isAndroidHost() ? 140 : 320;
    if (headerBar_) {
      int hbMinW = 0;
      gtk_widget_get_preferred_width(headerBar_, &hbMinW, nullptr);
      if (hbMinW > minW) minW = hbMinW;
    }
    return minW;
  }

  void computeMaxClientBoundsDip(int& outMaxW, int& outMaxH) const {
    int workW = 1920, workH = 1080;
    queryMonitorMaxWindowArea(workW, workH);
    int headerH = 34;
    if (headerBar_ && gtk_widget_get_visible(headerBar_)) {
      const int ah = gtk_widget_get_allocated_height(headerBar_);
      if (ah > 0) headerH = ah;
    }
    const int minW = minClientWidthDip();
    outMaxW = std::max(minW, workW - 24);
    outMaxH = std::max(240, workH - headerH - 12 - androidBottomNavHeightPx());
  }

  bool resolveLockedAndroidAspect(int& outAspectW, int& outAspectH) const {
    if (!cfg_.isAndroidHost()) return false;
    if (hasVideoInfo_) {
      if (isAdaptingResolution_ && videoInfo_.captureWidth > 0 && videoInfo_.captureHeight > 0) {
        outAspectW = static_cast<int>(videoInfo_.captureWidth);
        outAspectH = static_cast<int>(videoInfo_.captureHeight);
        return true;
      }
      if (lastVideoW_ > 0 && lastVideoH_ > 0) {
        outAspectW = lastVideoW_;
        outAspectH = lastVideoH_;
        return true;
      }
      if (videoInfo_.captureWidth > 0 && videoInfo_.captureHeight > 0) {
        outAspectW = static_cast<int>(videoInfo_.captureWidth);
        outAspectH = static_cast<int>(videoInfo_.captureHeight);
        return true;
      }
    }
    if (cfg_.hostScreenWidth > 0 && cfg_.hostScreenHeight > 0) {
      outAspectW = cfg_.hostScreenWidth;
      outAspectH = cfg_.hostScreenHeight;
      return true;
    }
    return false;
  }

  bool isWaylandDisplay() const {
#ifdef GDK_WINDOWING_WAYLAND
    if (GdkDisplay* disp = gdk_display_get_default()) {
      return GDK_IS_WAYLAND_DISPLAY(disp);
    }
#endif
    return false;
  }

  void syncAndroidBottomNavWindowLayout(int prevNavH, bool forceAspectSnap = false) {
    const int nextNavH = androidBottomNavHeightPx();
    if (!fullscreen_ && !isMaximized_ && !isFloating_ && mainWin_ &&
        (nextNavH != prevNavH || forceAspectSnap)) {
      const int curVideoW = canvasW_ > 0 ? canvasW_ : normalW_;
      const int curVideoH = std::max(1, (canvasH_ > 0 ? canvasH_ : normalH_) - prevNavH);
      int maxClientW = 1880, maxClientH = 1000;
      computeMaxClientBoundsDip(maxClientW, maxClientH);
      int nextVideoW = curVideoW;
      int nextVideoH = curVideoH;
      int aw = curVideoW, ah = curVideoH;
      const bool hasAspect = resolveLockedAndroidAspect(aw, ah);
      if (hasAspect && (forceAspectSnap || curVideoW > maxClientW || curVideoH > maxClientH)) {
        if (stream::shouldSnapWindowToHostAspect(curVideoW, curVideoH, aw, ah) ||
            curVideoW > maxClientW || curVideoH > maxClientH) {
          stream::computeProportionalDragClientSize(
              curVideoW, curVideoH, lastStableCanvasW_, lastStableCanvasH_,
              aw, ah, maxClientW, maxClientH, nextVideoW, nextVideoH,
              minClientWidthDip(), 240);
        }
      } else if (curVideoW > maxClientW || curVideoH > maxClientH) {
        stream::fitClientSizeToAspectInBounds(
            curVideoW, curVideoH, aw, ah, maxClientW, maxClientH,
            nextVideoW, nextVideoH, minClientWidthDip(), 240);
      }
      const int targetW = nextVideoW;
      const int targetH = nextVideoH + nextNavH;
      lastStableCanvasW_ = nextVideoW;
      lastStableCanvasH_ = nextVideoH;
      if (targetW != canvasW_ || targetH != canvasH_) {
        pendingSnapW_ = targetW;
        pendingSnapH_ = targetH;
        syncX11AspectHints(true);
        gtk_window_resize(GTK_WINDOW(mainWin_), targetW, targetH);
        return;
      }
    }
    syncX11AspectHints(true);
  }

  // ---------- Client-Side X11 Aspect-Locked 8-Edge Resize (matches Win32 WM_SIZING) ----------

  static void onRawGdkEvent(GdkEvent* ev, gpointer data) {
    auto* self = static_cast<RemoteViewerApp*>(data);
    if (self && self->handleRawGdkEventForAspectResize(ev)) {
      return;
    }
    gtk_main_do_event(ev);
  }

  bool isEventOnMainWindowTree(GdkEvent* ev) const {
    if (!ev || !ev->any.window || !mainWin_) return false;
    GdkWindow* mainGdk = gtk_widget_get_window(mainWin_);
    if (!mainGdk) return false;
    return gdk_window_get_toplevel(ev->any.window) == mainGdk;
  }

  int hitTestAndroidResizeEdgeRoot(double xRoot, double yRoot) const {
    if (!cfg_.isAndroidHost() || isWaylandDisplay() || fullscreen_ || isMaximized_ || isFloating_ ||
        !mainWin_ || !canvasArea_ || !gtk_widget_get_realized(mainWin_)) {
      return 0;
    }
    int aw = 0, ah = 0;
    if (!resolveLockedAndroidAspect(aw, ah) || aw <= 0 || ah <= 0) return 0;

    int winX = 0, winY = 0;
    gtk_window_get_position(GTK_WINDOW(mainWin_), &winX, &winY);
    const int headerH = (headerBar_ && gtk_widget_get_visible(headerBar_) && gtk_widget_get_allocated_height(headerBar_) > 0)
                            ? gtk_widget_get_allocated_height(headerBar_)
                            : 32;
    const int visW = canvasW_ > 0 ? canvasW_ : normalW_;
    const int visH = headerH + (canvasH_ > 0 ? canvasH_ : normalH_);
    if (visW <= 0 || visH <= 0) return 0;

    const double rx = xRoot - static_cast<double>(winX);
    const double ry = yRoot - static_cast<double>(winY);

    constexpr double kOuter = 14.0;
    constexpr double kInner = 6.0;
    constexpr double kInnerTop = 4.0;
    constexpr double kCorner = 16.0;

    if (rx < -kOuter || rx > visW + kOuter || ry < -kOuter || ry > visH + kOuter) return 0;

    const bool nearL = (rx <= kInner);
    const bool nearR = (rx >= visW - kInner);
    const bool nearT = (ry <= kInnerTop);
    const bool nearB = (ry >= visH - kInner);
    const bool inCornerL = (rx <= kCorner);
    const bool inCornerR = (rx >= visW - kCorner);
    const bool inCornerT = (ry <= kCorner);
    const bool inCornerB = (ry >= visH - kCorner);

    if ((nearL && inCornerT) || (nearT && inCornerL)) return 4;  // TL
    if ((nearR && inCornerT) || (nearT && inCornerR)) return 5;  // TR
    if ((nearL && inCornerB) || (nearB && inCornerL)) return 7;  // BL
    if ((nearR && inCornerB) || (nearB && inCornerR)) return 8;  // BR
    if (nearL) return 1;  // LEFT
    if (nearR) return 2;  // RIGHT
    if (nearT) return 3;  // TOP
    if (nearB) return 6;  // BOTTOM
    return 0;
  }

  bool handleRawGdkEventForAspectResize(GdkEvent* ev) {
    if (!ev || shuttingDown_ || !cfg_.isAndroidHost() || isWaylandDisplay()) return false;
    if (sizingEdge_ != 0) {
      if (ev->type == GDK_MOTION_NOTIFY) {
        handleActiveAspectResizeMotion(&ev->motion);
        return true;
      }
      if (ev->type == GDK_BUTTON_RELEASE && ev->button.button == 1) {
        finishActiveAspectResize();
        return true;
      }
      return false;
    }
    if (!isEventOnMainWindowTree(ev)) return false;

    if (ev->type == GDK_MOTION_NOTIFY) {
      const int edge = hitTestAndroidResizeEdgeRoot(ev->motion.x_root, ev->motion.y_root);
      if (edge != 0 || hoverResizeEdge_ != 0) {
        updateResizeHoverCursor(ev->motion.window, edge);
      }
      return edge != 0;
    }
    if (ev->type == GDK_BUTTON_PRESS && ev->button.button == 1) {
      return tryBeginAspectResizeRoot(&ev->button);
    }
    return false;
  }

  static const char* cursorNameForResizeEdge(int edge) {
    switch (edge) {
      case 1: return "w-resize";
      case 2: return "e-resize";
      case 3: return "n-resize";
      case 4: return "nw-resize";
      case 5: return "ne-resize";
      case 6: return "s-resize";
      case 7: return "sw-resize";
      case 8: return "se-resize";
      default: return nullptr;
    }
  }

  void updateResizeHoverCursor(GdkWindow* targetWin, int edge) {
    if (edge == hoverResizeEdge_ && targetWin == hoverResizeWin_) return;
    if (hoverResizeWin_ && hoverResizeWin_ != targetWin && hoverResizeEdge_ != 0) {
      gdk_window_set_cursor(hoverResizeWin_, nullptr);
    }
    hoverResizeEdge_ = edge;
    hoverResizeWin_ = targetWin;
    if (!targetWin) return;
    if (edge == 0) {
      gdk_window_set_cursor(targetWin, nullptr);
      return;
    }
    GdkDisplay* disp = gdk_window_get_display(targetWin);
    if (!disp) return;
    if (GdkCursor* cur = gdk_cursor_new_from_name(disp, cursorNameForResizeEdge(edge))) {
      gdk_window_set_cursor(targetWin, cur);
      g_object_unref(cur);
    }
  }

  bool tryBeginAspectResizeRoot(GdkEventButton* ev) {
    if (!ev || ev->button != 1) return false;
    const int edge = hitTestAndroidResizeEdgeRoot(ev->x_root, ev->y_root);
    if (edge == 0) return false;
    GdkWindow* gw = gtk_widget_get_window(mainWin_);
    if (!gw) return false;
    int aw = 0, ah = 0;
    if (!resolveLockedAndroidAspect(aw, ah)) return false;

    int winX = 0, winY = 0, winW = 0, winH = 0;
    gtk_window_get_position(GTK_WINDOW(mainWin_), &winX, &winY);
    gtk_window_get_size(GTK_WINDOW(mainWin_), &winW, &winH);
    const int headerH = (headerBar_ && gtk_widget_get_visible(headerBar_) && gtk_widget_get_allocated_height(headerBar_) > 0)
                            ? gtk_widget_get_allocated_height(headerBar_)
                            : 32;
    const int navH = androidBottomNavHeightPx();
    const int caW = canvasW_ > 0 ? canvasW_ : winW;
    const int caH = canvasH_ > 0 ? canvasH_ : winH;

    sizingEdge_ = edge;
    sizingCornerAxis_ = -1;
    sizingStartRootX_ = ev->x_root;
    sizingStartRootY_ = ev->y_root;
    sizingStartL_ = winX;
    sizingStartT_ = winY;
    sizingStartR_ = winX + caW;
    sizingStartB_ = winY + headerH + caH;
    sizingFW_ = 0;
    sizingFH_ = headerH + navH;
    sizingNavH_ = navH;
    sizingStartCW_ = caW;
    sizingStartCH_ = std::max(1, caH - navH);
    sizingAW_ = aw;
    sizingAH_ = ah;
    lastAppliedMoveL_ = winX;
    lastAppliedMoveT_ = winY;

    if (resizeTimerId_ != 0) {
      g_source_remove(resizeTimerId_);
      resizeTimerId_ = 0;
    }

    if (GdkDisplay* disp = gdk_window_get_display(gw)) {
      if (GdkSeat* seat = gdk_display_get_default_seat(disp)) {
        GdkCursor* cur = gdk_cursor_new_from_name(disp, cursorNameForResizeEdge(edge));
        gdk_seat_grab(seat, gw, GDK_SEAT_CAPABILITY_POINTER, FALSE, cur,
                      reinterpret_cast<GdkEvent*>(ev), nullptr, nullptr);
        if (cur) g_object_unref(cur);
      }
    }
    return true;
  }

  void handleActiveAspectResizeMotion(GdkEventMotion* ev) {
    const long dx = static_cast<long>(std::lround(ev->x_root - sizingStartRootX_));
    const long dy = static_cast<long>(std::lround(ev->y_root - sizingStartRootY_));
    long l = sizingStartL_;
    long t = sizingStartT_;
    long r = sizingStartR_;
    long b = sizingStartB_;
    if (sizingEdge_ == 1 || sizingEdge_ == 4 || sizingEdge_ == 7) l += dx;
    if (sizingEdge_ == 2 || sizingEdge_ == 5 || sizingEdge_ == 8) r += dx;
    if (sizingEdge_ == 3 || sizingEdge_ == 4 || sizingEdge_ == 5) t += dy;
    if (sizingEdge_ == 6 || sizingEdge_ == 7 || sizingEdge_ == 8) b += dy;

    int maxWorkW = 1920, maxWorkH = 1080;
    queryMonitorMaxWindowArea(maxWorkW, maxWorkH);
    stream::adjustWindowRectForAspectRatio(
        sizingEdge_, l, t, r, b,
        sizingAW_, sizingAH_,
        sizingFW_, sizingFH_,
        sizingStartCW_, sizingStartCH_,
        sizingCornerAxis_,
        maxWorkW, maxWorkH,
        minClientWidthDip(), 240);

    const int newCW = std::max(1, static_cast<int>((r - l) - sizingFW_));
    const int newCH = std::max(1, static_cast<int>((b - t) - sizingFH_));
    const int newWinH = newCH + sizingNavH_;
    pendingSnapW_ = newCW;
    pendingSnapH_ = newWinH;
    lastStableCanvasW_ = newCW;
    lastStableCanvasH_ = newCH;
    if (l != lastAppliedMoveL_ || t != lastAppliedMoveT_) {
      gtk_window_move(GTK_WINDOW(mainWin_), static_cast<gint>(l), static_cast<gint>(t));
      lastAppliedMoveL_ = static_cast<int>(l);
      lastAppliedMoveT_ = static_cast<int>(t);
    }
    gtk_window_resize(GTK_WINDOW(mainWin_), newCW, newWinH);
  }

  void finishActiveAspectResize() {
    if (sizingEdge_ == 0) return;
    sizingEdge_ = 0;
    sizingCornerAxis_ = -1;
    if (mainWin_ && gtk_widget_get_window(mainWin_)) {
      if (GdkDisplay* disp = gdk_window_get_display(gtk_widget_get_window(mainWin_))) {
        if (GdkSeat* seat = gdk_display_get_default_seat(disp)) {
          gdk_seat_ungrab(seat);
          x11KbdGrabbed_ = false;
        }
      }
    }
    updateShortcutInterceptState();
    updateResizeHoverCursor(hoverResizeWin_, 0);
    if (!shuttingDown_) {
      scheduleDynamicResize(true);
    }
  }

  void syncX11AspectHints(bool force = false) {
    if (!mainWin_ || !canvasArea_) return;
    const bool isWayland = isWaylandDisplay();
    const int minW = minClientWidthDip();
    const int navH = androidBottomNavHeightPx();
    // Never replace WM_NORMAL_HINTS via gdk_window_set_geometry_hints() before the window is
    // mapped (or while initial saved position restore is pending): gdk_window_set_geometry_hints
    // overwrites the entire XSizeHints struct and wipes GDK_HINT_USER_POS | GDK_HINT_POS |
    // GDK_HINT_WIN_GRAVITY set by gtk_window_move() / gtk_window_set_position(), causing Mutter
    // to ignore the saved position and drop the window at the top-left workarea corner.
    if (!isWayland && (!gtk_widget_get_mapped(mainWin_) || restorePosPending_)) {
      return;
    }
    int aw = 0, ah = 0;
    const bool lockAspect = !isWayland && !fullscreen_ && !isMaximized_ && !isFloating_ &&
                            resolveLockedAndroidAspect(aw, ah) && aw > 0 && ah > 0;
    GdkWindow* gw = gtk_widget_get_window(mainWin_);
    if (!isWayland && gw && gtk_widget_get_realized(canvasArea_)) {
      const int caW = gtk_widget_get_allocated_width(canvasArea_);
      const int caH = gtk_widget_get_allocated_height(canvasArea_);
      const int gwW = gdk_window_get_width(gw);
      const int gwH = gdk_window_get_height(gw);
      if (caW > 16 && caH > 16 && gwW >= caW && gwH >= caH) {
        const int fw = gwW - caW;
        const int fh = gwH - caH;
        if (!force &&
            lastHintLocked_ == lockAspect &&
            lastHintFW_ == fw && lastHintFH_ == fh &&
            lastHintNavH_ == navH && lastHintAW_ == aw &&
            lastHintAH_ == ah && lastHintMinW_ == minW) {
          return;
        }
        lastHintLocked_ = lockAspect;
        lastHintFW_ = fw;
        lastHintFH_ = fh;
        lastHintNavH_ = navH;
        lastHintAW_ = aw;
        lastHintAH_ = ah;
        lastHintMinW_ = minW;

        GdkGeometry geom{};
        geom.min_width = fw + minW;
        geom.min_height = fh + 240 + navH;
        geom.win_gravity = GDK_GRAVITY_NORTH_WEST;
        GdkWindowHints hints = static_cast<GdkWindowHints>(GDK_HINT_MIN_SIZE | GDK_HINT_WIN_GRAVITY);
        if (lockAspect) {
          const double ratio = static_cast<double>(aw) / static_cast<double>(ah);
          geom.base_width = fw;
          geom.base_height = fh + navH;
          geom.min_aspect = ratio;
          geom.max_aspect = ratio;
          geom.min_height = fh + navH + std::max(240, static_cast<int>(std::ceil(static_cast<double>(minW) / ratio)));
          hints = static_cast<GdkWindowHints>(hints | GDK_HINT_BASE_SIZE | GDK_HINT_ASPECT);
        }
        gdk_window_set_geometry_hints(gw, &geom, hints);
        return;
      }
      return;
    }
    GdkGeometry geom{};
    geom.min_width = minW;
    geom.min_height = 240 + navH;
    geom.win_gravity = GDK_GRAVITY_NORTH_WEST;
    gtk_window_set_geometry_hints(
        GTK_WINDOW(mainWin_),
        canvasArea_,
        &geom,
        static_cast<GdkWindowHints>(GDK_HINT_MIN_SIZE | GDK_HINT_WIN_GRAVITY));
  }

  // ---------- Window Construction & Lifecycle ----------

  void createMainWindow() {
    gtk_window_set_default_icon_name("ldq-remote-viewer");
    // Fallback to bundled PNG when the hicolor icon theme entry is not installed (portable mode).
    if (GtkIconTheme* theme = gtk_icon_theme_get_default();
        !theme || !gtk_icon_theme_has_icon(theme, "ldq-remote-viewer")) {
      std::string dir = selfExeDir();
      if (!dir.empty()) {
        for (const char* name : {"ldq-remote-viewer.png", "icon.png"}) {
          std::string iconPath = dir + "/" + name;
          if (::access(iconPath.c_str(), R_OK) == 0) {
            gtk_window_set_default_icon_from_file(iconPath.c_str(), nullptr);
            break;
          }
        }
      }
    }

    mainWin_ = gtk_window_new(GTK_WINDOW_TOPLEVEL);
    if (GdkScreen* scr = gtk_widget_get_screen(mainWin_)) {
      if (GdkVisual* rgba = gdk_screen_get_rgba_visual(scr)) {
        gtk_widget_set_visual(mainWin_, rgba);
      }
      installWindowRoundedCss(scr);
    }
    std::string title = (!cfg_.profileName.empty() ? cfg_.profileName : (!cfg_.host.empty() ? cfg_.host : "远端设备")) +
                        " · LDQ远程串流";
    gtk_window_set_title(GTK_WINDOW(mainWin_), title.c_str());

    headerBar_ = gtk_header_bar_new();
    gtk_header_bar_set_title(GTK_HEADER_BAR(headerBar_), title.c_str());
    gtk_header_bar_set_has_subtitle(GTK_HEADER_BAR(headerBar_), FALSE);
    gtk_header_bar_set_show_close_button(GTK_HEADER_BAR(headerBar_), TRUE);
    gtk_header_bar_set_decoration_layout(GTK_HEADER_BAR(headerBar_), ":minimize,maximize,close");
    gtk_style_context_add_class(gtk_widget_get_style_context(headerBar_), "default-decoration");
    gtk_window_set_titlebar(GTK_WINDOW(mainWin_), headerBar_);
    syncGtkWindowTheme();

    int workW = 1920, workH = 1080;
    queryMonitorWorkArea(workW, workH);
    const int minClientW = minClientWidthDip();
    const int maxClientW = std::max(minClientW, workW - 40);
    const int maxClientH = std::max(240, workH - 56);

    SavedWindowGeom saved{};
    const std::string prefKey = makeWindowPrefsKey(cfg_.profileId, cfg_.isAndroidHost());
    if (loadViewerWindowGeom(prefKey, saved)) {
      normalW_ = std::clamp(saved.widthDip, minClientW, maxClientW);
      normalH_ = std::clamp(saved.heightDip, 240, maxClientH);
      initialMaximized_ = saved.maximized;
    } else {
      stream::computeInitialViewerClientSize(
          cfg_.width, cfg_.height,
          cfg_.hostScreenWidth, cfg_.hostScreenHeight,
          cfg_.isAndroidHost(),
          maxClientW, maxClientH - androidBottomNavHeightPx(), workH,
          normalW_, normalH_);
      normalH_ += androidBottomNavHeightPx();
    }
    lastStableCanvasW_ = normalW_;
    lastStableCanvasH_ = std::max(1, normalH_ - androidBottomNavHeightPx());

    gtk_window_set_default_size(GTK_WINDOW(mainWin_), normalW_, normalH_);
    SavedWindowPos savedPos{};
    if (!isWaylandDisplay() && loadViewerLastWindowPos(savedPos) && savedPos.valid) {
      int targetX = savedPos.x;
      int targetY = savedPos.y;
      clampPosToGdkMonitors(savedPos.x, savedPos.y, normalW_, normalH_ + 36, targetX, targetY);
      gtk_window_move(GTK_WINDOW(mainWin_), targetX, targetY);
      normalX_ = targetX;
      normalY_ = targetY;
      hasNormalPos_ = true;
      restoreTargetX_ = targetX;
      restoreTargetY_ = targetY;
      restorePosPending_ = true;
    } else {
      gtk_window_set_position(GTK_WINDOW(mainWin_), GTK_WIN_POS_CENTER);
    }
    gtk_widget_set_size_request(mainWin_, minClientW, 240);

    overlay_ = gtk_overlay_new();
    gtk_container_add(GTK_CONTAINER(mainWin_), overlay_);

    canvasArea_ = gtk_drawing_area_new();
    gtk_widget_set_can_focus(canvasArea_, TRUE);
    gtk_widget_add_events(canvasArea_,
                          GDK_EXPOSURE_MASK |
                          GDK_POINTER_MOTION_MASK |
                          GDK_BUTTON_PRESS_MASK |
                          GDK_BUTTON_RELEASE_MASK |
                          GDK_SCROLL_MASK |
                          GDK_SMOOTH_SCROLL_MASK |
                          GDK_ENTER_NOTIFY_MASK |
                          GDK_LEAVE_NOTIFY_MASK |
                          GDK_KEY_PRESS_MASK |
                          GDK_KEY_RELEASE_MASK |
                          GDK_FOCUS_CHANGE_MASK);
    gtk_container_add(GTK_CONTAINER(overlay_), canvasArea_);

    // Setup Drag-and-Drop for local file upload when not DIRECT_TCP
    if (cfg_.transportMode != "DIRECT_TCP") {
      static GtkTargetEntry dndTargets[] = {
          {const_cast<gchar*>("text/uri-list"), 0, 1},
      };
      gtk_drag_dest_set(canvasArea_, GTK_DEST_DEFAULT_ALL, dndTargets, 1, GDK_ACTION_COPY);
      g_signal_connect(canvasArea_, "drag-data-received", G_CALLBACK(onDragDataReceived), this);
    }

    // Attach HUD Control Panel & Wait Modal onto overlay
    capsuleFraction_ = loadHudCapsuleFraction(0.5);
    hudPanel_.attachToOverlay(GTK_OVERLAY(overlay_), GTK_WINDOW(mainWin_), canvasArea_, buildHudCallbacks());
    hudPanel_.applyTheme(cfg_.lightTheme, cfg_.uiFont);

    // Top-most click-through Toast overlay (floats above panel & wait modal, matching Android/Windows/macOS).
    // IMPORTANT: Must use a windowless widget (GtkBox, has_window=FALSE) rather than GtkDrawingArea!
    // GtkOverlay's pass_through only sets gdk_window_set_pass_through on the overlay wrapper window,
    // NOT on a GtkDrawingArea's own child GdkWindow — which would otherwise swallow all clicks on canvasArea_.
    toastArea_ = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 0);
    gtk_widget_set_app_paintable(toastArea_, TRUE);
    gtk_widget_set_can_focus(toastArea_, FALSE);
    gtk_widget_set_sensitive(toastArea_, FALSE);
    gtk_widget_set_no_show_all(toastArea_, TRUE);
    gtk_widget_set_halign(toastArea_, GTK_ALIGN_FILL);
    gtk_widget_set_valign(toastArea_, GTK_ALIGN_FILL);
    auto applyToastPassThrough = +[](GtkWidget* w, gpointer data) {
      auto* self = static_cast<RemoteViewerApp*>(data);
      if (!self || !w) return;
      GdkWindow* win = gtk_widget_get_window(w);
      GdkWindow* ovWin = self->overlay_ ? gtk_widget_get_window(self->overlay_) : nullptr;
      GdkWindow* cvWin = self->canvasArea_ ? gtk_widget_get_window(self->canvasArea_) : nullptr;
      if (win && win != ovWin && win != cvWin) {
        gdk_window_set_pass_through(win, TRUE);
        cairo_region_t* empty = cairo_region_create();
        gdk_window_input_shape_combine_region(win, empty, 0, 0);
        cairo_region_destroy(empty);
      }
    };
    g_signal_connect(toastArea_, "realize", G_CALLBACK(applyToastPassThrough), this);
    g_signal_connect(toastArea_, "map", G_CALLBACK(applyToastPassThrough), this);
    g_signal_connect(toastArea_, "draw", G_CALLBACK(+[](GtkWidget* w, cairo_t* cr, gpointer data) -> gboolean {
      auto* self = static_cast<RemoteViewerApp*>(data);
      if (self && !self->toastText_.empty() && self->toastAlpha_ > 0.004) {
        self->drawToast(cr, gtk_widget_get_allocated_width(w), gtk_widget_get_allocated_height(w));
      }
      return TRUE;
    }), this);
    gtk_overlay_add_overlay(GTK_OVERLAY(overlay_), toastArea_);
    gtk_overlay_set_overlay_pass_through(GTK_OVERLAY(overlay_), toastArea_, TRUE);
    gtk_widget_hide(toastArea_);

    // Local GTK IMContext (active when controlling Android hosts)
    imCtx_ = gtk_im_multicontext_new();
    g_signal_connect(imCtx_, "commit", G_CALLBACK(onImCommit), this);
    g_signal_connect(imCtx_, "preedit-start", G_CALLBACK(onImPreeditStart), this);
    g_signal_connect(imCtx_, "preedit-changed", G_CALLBACK(onImPreeditChanged), this);
    g_signal_connect(imCtx_, "preedit-end", G_CALLBACK(onImPreeditEnd), this);

    // Clipboard sync monitor
    clipboard_ = gtk_clipboard_get(GDK_SELECTION_CLIPBOARD);
    if (clipboard_) {
      // Seed baseline so initial connect doesn't overwrite remote clipboard
      if (gchar* initTxt = gtk_clipboard_wait_for_text(clipboard_)) {
        lastSyncedLocalClipKey_ = stream::normalizeClipboardLf(initTxt);
        g_free(initTxt);
      }
      clipSignalId_ = g_signal_connect(clipboard_, "owner-change", G_CALLBACK(onLocalClipboardOwnerChange), this);
    }

    // Window & canvas signals
    gtk_widget_add_events(mainWin_, GDK_BUTTON_PRESS_MASK | GDK_BUTTON_RELEASE_MASK | GDK_POINTER_MOTION_MASK);
    g_signal_connect(mainWin_, "delete-event", G_CALLBACK(onMainDeleteEvent), this);
    g_signal_connect(mainWin_, "window-state-event", G_CALLBACK(onWindowStateEvent), this);
    g_signal_connect(mainWin_, "composited-changed", G_CALLBACK(onCompositedChanged), this);
    g_signal_connect(mainWin_, "focus-in-event", G_CALLBACK(onFocusIn), this);
    g_signal_connect(mainWin_, "focus-out-event", G_CALLBACK(onFocusOut), this);
    g_signal_connect(mainWin_, "map-event", G_CALLBACK(onMainMapEvent), this);
    g_signal_connect(mainWin_, "configure-event", G_CALLBACK(onMainConfigure), this);
    g_signal_connect(mainWin_, "key-press-event", G_CALLBACK(onKeyPress), this);
    g_signal_connect(mainWin_, "key-release-event", G_CALLBACK(onKeyRelease), this);
    if (cfg_.isAndroidHost() && !isWaylandDisplay()) {
      // Intercept resize-edge clicks before GtkWindow's capture-phase GtkGesture sends _NET_WM_MOVERESIZE.
      gdk_event_handler_set(onRawGdkEvent, this, nullptr);
    }

    g_signal_connect(canvasArea_, "draw", G_CALLBACK(onCanvasDraw), this);
    g_signal_connect(canvasArea_, "size-allocate", G_CALLBACK(onCanvasSizeAllocate), this);
    g_signal_connect(canvasArea_, "motion-notify-event", G_CALLBACK(onCanvasMotion), this);
    g_signal_connect(canvasArea_, "button-press-event", G_CALLBACK(onCanvasButtonPress), this);
    g_signal_connect(canvasArea_, "button-release-event", G_CALLBACK(onCanvasButtonRelease), this);
    g_signal_connect(canvasArea_, "scroll-event", G_CALLBACK(onCanvasScroll), this);
    g_signal_connect(canvasArea_, "leave-notify-event", G_CALLBACK(onCanvasLeave), this);

    syncWindowRoundedState();
    gtk_widget_show_all(mainWin_);
    hudPanel_.close();
    hudPanel_.hideWaitModal();
    gtk_widget_grab_focus(canvasArea_);

    if (imCtx_ && gtk_widget_get_window(canvasArea_)) {
      gtk_im_context_set_client_window(imCtx_, gtk_widget_get_window(canvasArea_));
    }

    if (cfg_.fullscreen) {
      applyFullscreen(true, false);
    } else if (initialMaximized_) {
      isMaximized_ = true;
      gtk_window_maximize(GTK_WINDOW(mainWin_));
    }
    syncWindowRoundedState();
    syncX11AspectHints();

    showConnectingModal();
  }

  void persistWindowGeometry() {
    if (normalW_ < 200 || normalH_ < 200) return;
    if (!isWaylandDisplay() && !fullscreen_ && !isMaximized_ && !isFloating_ &&
        mainWin_ && gtk_widget_get_mapped(mainWin_)) {
      GdkWindow* gw = gtk_widget_get_window(mainWin_);
      GdkWindowState st = gw ? gdk_window_get_state(gw) : static_cast<GdkWindowState>(0);
      const GdkWindowState nonNormal = static_cast<GdkWindowState>(
          GDK_WINDOW_STATE_MAXIMIZED | GDK_WINDOW_STATE_FULLSCREEN | GDK_WINDOW_STATE_ICONIFIED |
          GDK_WINDOW_STATE_TILED | GDK_WINDOW_STATE_TOP_TILED | GDK_WINDOW_STATE_BOTTOM_TILED |
          GDK_WINDOW_STATE_LEFT_TILED | GDK_WINDOW_STATE_RIGHT_TILED);
      if ((st & nonNormal) == 0) {
        int wx = 0, wy = 0;
        gtk_window_get_position(GTK_WINDOW(mainWin_), &wx, &wy);
        normalX_ = wx;
        normalY_ = wy;
        hasNormalPos_ = true;
      }
    }
    SavedWindowGeom g{};
    g.widthDip = normalW_;
    g.heightDip = normalH_;
    g.maximized = isMaximized_;
    SavedWindowPos pos{};
    if (!isWaylandDisplay() && hasNormalPos_) {
      pos.x = normalX_;
      pos.y = normalY_;
      pos.valid = true;
    }
    saveViewerWindowGeomAndPos(makeWindowPrefsKey(cfg_.profileId, cfg_.isAndroidHost()), g, pos);
  }

  void installWindowRoundedCss(GdkScreen* screen) {
    if (!screen || windowRoundedCss_) return;
    static const char* kRoundedCss =
        "window.csd > headerbar.titlebar,"
        "window.csd > headerbar.titlebar:backdrop,"
        "window.csd > headerbar.titlebar.default-decoration,"
        "window.csd > headerbar.titlebar.default-decoration:backdrop,"
        "window.csd > .titlebar,"
        "window.csd > .titlebar:backdrop {"
        "  min-height: 30px;"
        "  padding: 0 6px;"
        "  margin: 0;"
        "}"
        "window.csd > headerbar.titlebar .title,"
        "window.csd > headerbar.titlebar .title:backdrop {"
        "  padding: 0 8px;"
        "  margin: 0;"
        "  font-size: 12px;"
        "}"
        "window.csd > headerbar.titlebar button.titlebutton,"
        "window.csd > headerbar.titlebar button.titlebutton:backdrop,"
        "window.csd > headerbar.titlebar.default-decoration button.titlebutton,"
        "window.csd > headerbar.titlebar.default-decoration button.titlebutton:backdrop {"
        "  min-height: 22px;"
        "  min-width: 22px;"
        "  padding: 0 2px;"
        "  margin: 0 1px;"
        "}"
        "window.csd.ldq-rounded decoration,"
        "window.csd.ldq-rounded decoration:backdrop {"
        "  border-top-left-radius: 10px;"
        "  border-top-right-radius: 10px;"
        "  border-bottom-left-radius: 10px;"
        "  border-bottom-right-radius: 10px;"
        "}"
        "window.csd.ldq-rounded > headerbar.titlebar,"
        "window.csd.ldq-rounded > headerbar.titlebar:backdrop,"
        "window.csd.ldq-rounded > .titlebar,"
        "window.csd.ldq-rounded > .titlebar:backdrop {"
        "  border-top-left-radius: 10px;"
        "  border-top-right-radius: 10px;"
        "}"
        "window.background.csd.ldq-rounded,"
        "window.background.csd.ldq-rounded:backdrop,"
        "window.background.csd.ldq-rounded > overlay,"
        "window.background.csd.ldq-rounded > overlay:backdrop {"
        "  background-color: transparent;"
        "  background-image: none;"
        "  border-radius: 10px;"
        "}"
        "window.csd.ldq-rounded .ldq-wait-scrim {"
        "  border-bottom-left-radius: 10px;"
        "  border-bottom-right-radius: 10px;"
        "}"
        "window.ldq-pip-window,"
        "window.ldq-pip-window:backdrop {"
        "  background-color: transparent;"
        "  background-image: none;"
        "  border: none;"
        "  box-shadow: none;"
        "}";
    windowRoundedCss_ = gtk_css_provider_new();
    gtk_css_provider_load_from_data(windowRoundedCss_, kRoundedCss, -1, nullptr);
    gtk_style_context_add_provider_for_screen(
        screen,
        GTK_STYLE_PROVIDER(windowRoundedCss_),
        GTK_STYLE_PROVIDER_PRIORITY_USER + 1);
  }

  bool isWindowRoundedState() const {
    if (!mainWin_) return false;
    if (fullscreen_ || isMaximized_ || isTiled_) return false;
    GdkScreen* screen = gtk_widget_get_screen(mainWin_);
    if (!screen || !gdk_screen_is_composited(screen)) return false;
    GdkVisual* visual = gtk_widget_get_visual(mainWin_);
    GdkVisual* rgba = gdk_screen_get_rgba_visual(screen);
    if (!visual || !rgba || visual != rgba) return false;
    if (GdkWindow* gw = gtk_widget_get_window(mainWin_)) {
      const GdkWindowState st = gdk_window_get_state(gw);
      const GdkWindowState flatMask = static_cast<GdkWindowState>(
          GDK_WINDOW_STATE_MAXIMIZED |
          GDK_WINDOW_STATE_FULLSCREEN |
          GDK_WINDOW_STATE_TILED |
          GDK_WINDOW_STATE_TOP_TILED |
          GDK_WINDOW_STATE_BOTTOM_TILED |
          GDK_WINDOW_STATE_LEFT_TILED |
          GDK_WINDOW_STATE_RIGHT_TILED);
      if ((st & flatMask) != 0) return false;
    }
    return true;
  }

  void syncWindowRoundedState() {
    if (!mainWin_) return;
    const bool rounded = isWindowRoundedState();
    const bool changed = (rounded != roundedCorners_);
    roundedCorners_ = rounded;
    GtkStyleContext* ctx = gtk_widget_get_style_context(mainWin_);
    if (rounded) {
      gtk_style_context_add_class(ctx, "ldq-rounded");
    } else {
      gtk_style_context_remove_class(ctx, "ldq-rounded");
    }
    if (changed) {
      gtk_widget_queue_draw(mainWin_);
      if (canvasArea_) gtk_widget_queue_draw(canvasArea_);
    }
  }

  void syncGtkWindowTheme() {
    if (GtkSettings* settings = gtk_settings_get_default()) {
      g_object_set(settings, "gtk-application-prefer-dark-theme", cfg_.lightTheme ? FALSE : TRUE, nullptr);
    }
  }

  void applyFullscreen(bool fs, bool persist) {
    if (isFloating_) exitFloatingMode();
    fullscreen_ = fs;
    cfg_.fullscreen = fs;
    if (mainWin_) {
      if (headerBar_) {
        gtk_widget_set_visible(headerBar_, !fs);
      }
      if (fs) {
        gtk_window_fullscreen(GTK_WINDOW(mainWin_));
      } else {
        gtk_window_unfullscreen(GTK_WINDOW(mainWin_));
      }
      syncWindowRoundedState();
    }
    if (persist) {
      ctrlClient_.sendSaveStreamDisplay(cfg_, fullscreen_);
    }
    scheduleDynamicResize(true);
    refreshHudSnapshot();
  }

  // ---------- Floating PiP Window ----------

  void enterFloatingMode() {
    if (isFloating_) return;
    releaseAllHeldKeys();
    updateShortcutInterceptState();
    hudPanel_.close();
    preFloatingFullscreen_ = fullscreen_;
    if (fullscreen_) {
      gtk_window_unfullscreen(GTK_WINDOW(mainWin_));
      fullscreen_ = false;
      cfg_.fullscreen = false;
      if (headerBar_) gtk_widget_set_visible(headerBar_, TRUE);
      syncWindowRoundedState();
    }

    stopMicrophone();
    if (toastArea_) gtk_widget_hide(toastArea_);
    isFloating_ = true;
    pipDockEdge_ = stream::FloatingDockEdge::NONE;
    pipDragDockHint_ = stream::FloatingDockEdge::NONE;
    pipTabCollapsed_ = false;
    pipTabHover_ = false;
    pipDragging_ = false;
    pipResizing_ = false;
    pipMoved_ = false;
    pipVelCount_ = 0;

    GdkDisplay* disp = gdk_display_get_default();
    GdkMonitor* pipMon = nullptr;
    if (disp) {
      if (mainWin_ && gtk_widget_get_window(mainWin_)) {
        pipMon = gdk_display_get_monitor_at_window(disp, gtk_widget_get_window(mainWin_));
      }
      if (!pipMon) pipMon = gdk_display_get_primary_monitor(disp);
      if (!pipMon) pipMon = gdk_display_get_monitor(disp, 0);
    }

    GdkRectangle work{0, 0, 1920, 1080};
    GdkRectangle monGeom{0, 0, 1920, 1080};
    if (pipMon) {
      gdk_monitor_get_workarea(pipMon, &work);
      gdk_monitor_get_geometry(pipMon, &monGeom);
    } else {
      queryPipWorkArea(work);
      monGeom = work;
    }

#if defined(GDK_WINDOWING_WAYLAND) && defined(LDQ_HAVE_WAYLAND_LAYER_SHELL)
    const bool wantWaylandLayer = isWaylandDisplay() && waylandLayerPip_.isSupported(disp);
    if (wantWaylandLayer && pipMon) {
      int lw = 0, lh = 0;
      if (waylandLayerPip_.queryOutputLogicalSize(disp, pipMon, lw, lh)) {
        monGeom = {0, 0, lw, lh};
        work = monGeom;
      }
    }
#else
    const bool wantWaylandLayer = false;
#endif

    // zxdg_output_v1 logical dimensions are already scaled; GTK3's integer scale_factor
    // rounds fractional scales (e.g. 1.25 -> 2) and would double-size the mini-window.
    const double scale = wantWaylandLayer
        ? 1.0
        : (mainWin_ ? std::max(1.0, static_cast<double>(gtk_widget_get_scale_factor(mainWin_))) : 1.0);
    int rw = lastVideoW_ > 0 ? lastVideoW_ : (cfg_.hostScreenWidth > 0 ? cfg_.hostScreenWidth : 1920);
    int rh = lastVideoH_ > 0 ? lastVideoH_ : (cfg_.hostScreenHeight > 0 ? cfg_.hostScreenHeight : 1080);
    int pipW = 480, pipH = 270;
    const int sizeRefW = wantWaylandLayer ? monGeom.width : work.width;
    const int sizeRefH = wantWaylandLayer ? monGeom.height : work.height;
    stream::computeFloatingWindowSize(sizeRefW, sizeRefH, scale, rw, rh, pipLarge_, pipW, pipH);
    pipUndockedW_ = pipW;
    pipUndockedH_ = pipH;

    pipWin_ = gtk_window_new(GTK_WINDOW_TOPLEVEL);
    gtk_style_context_add_class(gtk_widget_get_style_context(pipWin_), "ldq-pip-window");
    gtk_window_set_title(GTK_WINDOW(pipWin_), "LDQ 悬浮小窗");
    gtk_window_set_decorated(GTK_WINDOW(pipWin_), FALSE);
    if (!wantWaylandLayer) {
      gtk_window_set_keep_above(GTK_WINDOW(pipWin_), TRUE);
      gtk_window_set_skip_taskbar_hint(GTK_WINDOW(pipWin_), TRUE);
      gtk_window_set_skip_pager_hint(GTK_WINDOW(pipWin_), TRUE);
    }
    gtk_window_set_resizable(GTK_WINDOW(pipWin_), TRUE);
    gtk_window_set_default_size(GTK_WINDOW(pipWin_), pipW, pipH);
    if (!wantWaylandLayer) {
      applyPipAspectHints(pipWin_, rw, rh, true);
      if (isWaylandDisplay()) {
        // On Wayland compositors without wlr-layer-shell (e.g. Mutter or SSD-defaulting KWin),
        // attaching a zero-height hidden titlebar forces GTK3 CSD negotiation so KWin does not
        // wrap the undecorated xdg_toplevel in a server-side titlebar.
        GtkWidget* hiddenTitle = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 0);
        gtk_widget_set_size_request(hiddenTitle, 0, 0);
        gtk_widget_set_no_show_all(hiddenTitle, TRUE);
        gtk_widget_hide(hiddenTitle);
        gtk_window_set_titlebar(GTK_WINDOW(pipWin_), hiddenTitle);
      }
    }

    GdkScreen* scr = gtk_widget_get_screen(pipWin_);
    if (scr && gdk_screen_is_composited(scr)) {
      if (GdkVisual* rgbaVis = gdk_screen_get_rgba_visual(scr)) {
        gtk_widget_set_visual(pipWin_, rgbaVis);
      }
    }
    gtk_widget_set_app_paintable(pipWin_, TRUE);

    pipCanvas_ = gtk_drawing_area_new();
    gtk_widget_add_events(pipCanvas_,
                          GDK_EXPOSURE_MASK | GDK_POINTER_MOTION_MASK |
                          GDK_BUTTON_PRESS_MASK | GDK_BUTTON_RELEASE_MASK |
                          GDK_ENTER_NOTIFY_MASK | GDK_LEAVE_NOTIFY_MASK);
    gtk_container_add(GTK_CONTAINER(pipWin_), pipCanvas_);

    g_signal_connect(pipWin_, "delete-event", G_CALLBACK(+[](GtkWidget*, GdkEvent*, gpointer d) -> gboolean {
      static_cast<RemoteViewerApp*>(d)->exitFloatingMode();
      return TRUE;
    }), this);
    g_signal_connect(pipCanvas_, "draw", G_CALLBACK(onPipDraw), this);
    g_signal_connect(pipCanvas_, "motion-notify-event", G_CALLBACK(onPipMotion), this);
    g_signal_connect(pipCanvas_, "button-press-event", G_CALLBACK(onPipButtonPress), this);
    g_signal_connect(pipCanvas_, "button-release-event", G_CALLBACK(onPipButtonRelease), this);
    g_signal_connect(pipCanvas_, "leave-notify-event", G_CALLBACK(onPipLeave), this);

    const int margin = 12;
    bool layerAttached = false;
#if defined(GDK_WINDOWING_WAYLAND) && defined(LDQ_HAVE_WAYLAND_LAYER_SHELL)
    if (wantWaylandLayer) {
      const int initX = std::max(margin, monGeom.width - pipW - margin);
      // Leave room above typical bottom taskbar/panel on Wayland (workarea lacks panel height).
      const int initY = std::max(margin, monGeom.height - pipH - 60);
      pipUndockedCenterY_ = initY + pipH / 2;
      layerAttached = waylandLayerPip_.attach(
          pipWin_, pipMon, initX, initY, pipW, pipH,
          monGeom.width, monGeom.height,
          [this]() { exitFloatingMode(); },
          [this](int newW, int newH) { onWaylandPipMonitorResized(newW, newH); });
    }
#endif
    if (!layerAttached) {
      const int initX = work.x + work.width - pipW - margin;
      const int initY = work.y + work.height - pipH - margin;
      pipUndockedCenterY_ = initY + pipH / 2;
      gtk_window_move(GTK_WINDOW(pipWin_), initX, initY);
    }
    gtk_widget_show_all(pipWin_);
    if (!layerAttached && !isWaylandDisplay()) {
      const int initX = work.x + work.width - pipW - margin;
      const int initY = work.y + work.height - pipH - margin;
      gtk_window_move(GTK_WINDOW(pipWin_), initX, initY);
    }
    gtk_widget_hide(mainWin_);
    syncLocalAudioMuteState();
  }

  void exitFloatingMode() {
    if (!isFloating_) return;
    const bool restoreFs = preFloatingFullscreen_;
    preFloatingFullscreen_ = false;
    isFloating_ = false;
    pipHover_ = false;
    pipHoverBtn_ = -1;
    pipDockEdge_ = stream::FloatingDockEdge::NONE;
    pipDragDockHint_ = stream::FloatingDockEdge::NONE;
    pipTabCollapsed_ = false;
    pipTabHover_ = false;
    pipDragging_ = false;
    pipResizing_ = false;
    pipMoved_ = false;
    pipRelSawEvent_ = false;
    if (pipAutoHideTimerId_ != 0) {
      g_source_remove(pipAutoHideTimerId_);
      pipAutoHideTimerId_ = 0;
    }
    if (pipDockSettleTimerId_ != 0) {
      g_source_remove(pipDockSettleTimerId_);
      pipDockSettleTimerId_ = 0;
    }
    if (pipAnimTimerId_ != 0) {
      g_source_remove(pipAnimTimerId_);
      pipAnimTimerId_ = 0;
    }
#if defined(GDK_WINDOWING_WAYLAND) && defined(LDQ_HAVE_WAYLAND_LAYER_SHELL)
    waylandLayerPip_.detach();
#endif
    if (pipWin_) {
      gtk_widget_destroy(pipWin_);
      pipWin_ = nullptr;
      pipCanvas_ = nullptr;
    }
    if (mainWin_) {
      gtk_widget_show(mainWin_);
      if (restoreFs) {
        applyFullscreen(true, false);
      } else {
        if (headerBar_) gtk_widget_set_visible(headerBar_, TRUE);
        syncWindowRoundedState();
      }
      gtk_window_present(GTK_WINDOW(mainWin_));
      gtk_widget_grab_focus(canvasArea_);
    }
    syncLocalAudioMuteState();
    scheduleDynamicResize(true);
    refreshHudSnapshot();
    updateShortcutInterceptState();
  }

  // ---------- Control Channel & DirectStream Wiring ----------

  void connectControlBridge() {
    if (cfg_.ctrlAddr.empty()) return;
    ctrlClient_.start(cfg_.ctrlAddr, cfg_.ctrlToken, +[](const ControlMessage& msg, void* user) {
      auto* self = static_cast<RemoteViewerApp*>(user);
      ControlMessage copy = msg;
      runOnMainThread([self, copy = std::move(copy)]() {
        self->handleControlMessage(copy);
      });
    }, this);
  }

  void startStreamConnection() {
    stopMicrophone();
    const uint64_t gen = ++streamGen_;
    hasVideoInfo_ = false;
    uint32_t initW = 1920, initH = 1080;
    if (isActivePhysicalDisplayFollowWindow()) {
      computeCurrentViewportDims(initW, initH);
    } else {
      computeDesiredStreamDims(initW, initH);
    }
    lastRequestedDynW_ = initW;
    lastRequestedDynH_ = initH;

    StreamClientCallbacks cb{};
    cb.onMicrophoneStatus = [this, gen](uint32_t request, uint8_t status) {
      runOnMainThread([this, gen, request, status]() {
        if (gen == streamGen_) onMicrophoneStatus(request, status);
      });
    };
    cb.onFrameReady = [this, gen]() {
      if (!redrawQueued_.exchange(true)) {
        runOnMainThread([this, gen]() {
          redrawQueued_.store(false);
          if (gen != streamGen_) return;
          onNewFrameOnMain();
        });
      }
    };
    cb.onVideoInfo = [this, gen](const stream::VideoInfo& info) {
      runOnMainThread([this, gen, info]() {
        if (gen != streamGen_) return;
        onVideoInfoOnMain(info);
      });
    };
    cb.onCursorState = [this, gen](const stream::CursorPacket& cp, std::vector<uint8_t>&& rgba) {
      auto rgbaPtr = std::make_shared<std::vector<uint8_t>>(std::move(rgba));
      runOnMainThread([this, gen, cp, rgbaPtr]() {
        if (gen != streamGen_) return;
        onCursorStateOnMain(cp, *rgbaPtr);
      });
    };
    cb.onCursorMetrics = [this, gen](const stream::CursorMetricsPacket& cm) {
      runOnMainThread([this, gen, cm]() {
        if (gen != streamGen_) return;
        remoteCursorRefHeightPx_ = cm.cursorRefHeightPx;
        remoteHostScalePercent_ = cm.hostScalePercent;
        cursorCache_.clear();
        reapplyCurrentCursor();
      });
    };
    cb.onClipboardText = [this, gen](const std::string& utf8) {
      runOnMainThread([this, gen, utf8]() {
        if (gen != streamGen_) return;
        onRemoteClipboardOnMain(utf8);
      });
    };
    cb.onCaretPos = [this, gen](const stream::CaretPosPacket& caret) {
      runOnMainThread([this, gen, caret]() {
        if (gen != streamGen_) return;
        onRemoteCaretOnMain(caret);
      });
    };
    cb.onDisplayList = [this, gen](const stream::HostDisplayList& dl) {
      runOnMainThread([this, gen, dl]() {
        if (gen != streamGen_) return;
        displays_ = dl;
        if (!dl.activeDisplayId.empty() && cfg_.selectedDisplayId.empty()) {
          cfg_.selectedDisplayId = dl.activeDisplayId;
        }
        refreshHudSnapshot();
      });
    };
    cb.onEncoderList = [this, gen](const stream::HostEncoderList& el) {
      runOnMainThread([this, gen, el]() {
        if (gen != streamGen_) return;
        encoders_ = el;
        if (el.detected && cfg_.supportsHostVideoEncoderSelection()) {
          HostVideoEncoderCapabilities nextCaps{};
          nextCaps.supported = true;
          nextCaps.detected = true;
          nextCaps.cpuAvailable = el.cpuAvailable;
          for (const auto& hw : el.hardwareEncoders) {
            nextCaps.hardwareEncoders.push_back(
                {hw.id, hw.vendor, hw.adapterName, hw.encoderName, hw.supportsHevc, hw.supportsH264});
          }
          if (!(cfg_.hostVideoEncoders == nextCaps)) {
            cfg_.hostVideoEncoders = std::move(nextCaps);
            ctrlClient_.sendSaveStreamDisplay(cfg_, fullscreen_);
          }
        }
        refreshHudSnapshot();
      });
    };
    cb.onTunnelMetrics = [this, gen](const stream::TunnelMetrics& tm) {
      runOnMainThread([this, gen, tm]() {
        if (gen != streamGen_) return;
        if (tm.hostRetransTotal >= 0) streamRetransTotal_ = tm.hostRetransTotal;
        if (tm.rttMs > 0) streamClient_.setRttMs(static_cast<double>(tm.rttMs));
      });
    };
    cb.onAwaitingConsent = [this, gen](const stream::HostAwaitingConsentInfo& ci) {
      runOnMainThread([this, gen, ci]() {
        if (gen != streamGen_) return;
        if (isFloating_) exitFloatingMode();
        awaitingConsent_ = true;
        reconnecting_ = false;
        autoRetryPaused_ = true;
        if (waitStartMs_ == 0) waitStartMs_ = nowMs();
        std::string hostName = !ci.hostName.empty() ? ci.hostName : (!cfg_.profileName.empty() ? cfg_.profileName : "对方设备");
        hudPanel_.showWaitModal(
            WaitModalMode::AwaitingConsent,
            "等待确认",
            "等待被控端确认授权",
            "等待 " + hostName + " 确认屏幕共享…",
            "立即重试",
            "已等待 " + hud_fmt::formatElapsedMmSs((nowMs() - waitStartMs_) / 1000),
            false, true);
        queueCanvasRedraw();
      });
    };
    cb.onHostUpdating = [this, gen]() {
      runOnMainThread([this, gen]() {
        if (gen != streamGen_) return;
        enterHostUpdatingState("更新完成后将自动重连");
      });
    };
    cb.onSessionEnded = [this, gen](const stream::SessionEndedInfo& sei) {
      runOnMainThread([this, gen, sei]() {
        if (gen != streamGen_) return;
        enterSessionEndedState(sei.reason, sei.by, stream::formatSessionEndedMessage(sei.reason, sei.by));
      });
    };
    cb.onImeToggle = [this, gen](uint8_t reqMode) {
      runOnMainThread([this, gen, reqMode]() {
        if (gen != streamGen_) return;
        showToast(reqMode == stream::IME_MODE_CHINESE ? "远端请求切换中文输入"
                 : (reqMode == stream::IME_MODE_ENGLISH ? "远端请求切换英文输入" : "远端请求切换输入法"));
      });
    };
    cb.onStreamStats = [this, gen](double fps, double rxMbps, const std::string& codecTag) {
      runOnMainThread([this, gen, fps, rxMbps, codecTag]() {
        if (gen != streamGen_) return;
        streamFpsNow_ = fps;
        streamRxMbps_ = rxMbps;
        streamCodecTag_ = codecTag;
        hudPanel_.updateLiveTelemetryOnly(buildHudSnapshot());
        queueCanvasRedraw();
      });
    };
    cb.onHevcFallbackToH264 = [this, gen]() {
      runOnMainThread([this, gen]() {
        if (gen != streamGen_) return;
        if (!cfg_.preferHevc) return;
        cfg_.preferHevc = false;
        pushVideoConfigToRemote(true);
        showToast("HEVC 解码异常，已自动回退至 H.264");
      });
    };
    cb.onDisconnected = [this, gen](const std::string& reason) {
      runOnMainThread([this, gen, reason]() {
        if (gen != streamGen_) return;
        if (shuttingDown_ || sessionEnded_ || hostUpdating_) return;
        releaseAllHeldKeys();
        enterReconnectingState(reason.empty() ? "网络波动导致连接中断，正在尝试恢复…" : reason);
      });
    };

    streamClient_.setCallbacks(std::move(cb));
    streamClient_.start(cfg_, initW, initH);
    syncLocalAudioMuteState();
  }

  void handleControlMessage(const ControlMessage& msg) {
    if (msg.cmd == "stats") {
      telemetry_ = msg.telemetry;
      if (telemetry_.rttMs > 0.0) streamClient_.setRttMs(telemetry_.rttMs);
      if (telemetry_.hasTheme) {
        cfg_.lightTheme = telemetry_.lightTheme;
        if (!telemetry_.themeMode.empty()) cfg_.themeMode = telemetry_.themeMode;
        syncGtkWindowTheme();
        hudPanel_.applyTheme(cfg_.lightTheme, cfg_.uiFont);
      }
      if (telemetry_.hasUiFont) {
        cfg_.uiFont = telemetry_.uiFont;
        hudPanel_.applyTheme(cfg_.lightTheme, cfg_.uiFont);
      }
      if (telemetry_.hasNetworkConfig) {
        if (!telemetry_.transportMode.empty()) cfg_.transportMode = telemetry_.transportMode;
        if (telemetry_.hasAutoSwitchRelay) cfg_.autoSwitchRelay = telemetry_.autoSwitchRelay;
        if (telemetry_.hasAggressivePunch) cfg_.aggressivePunch = telemetry_.aggressivePunch;
        if (telemetry_.hasIdlePrewarmMode) cfg_.idlePrewarmMode = telemetry_.idlePrewarmMode;
        if (telemetry_.hasPunchStrength) cfg_.punchStrength = telemetry_.punchStrength;
        if (telemetry_.hasRelayPool) cfg_.relayPool = telemetry_.relayPool;
        if (telemetry_.hasRelayPoolIds) cfg_.relayPoolIds = telemetry_.relayPoolIds;
      }
      if (telemetry_.hasPortForwards) {
        cfg_.portForwards = telemetry_.portForwards;
      }
      if (!telemetry_.notice.empty()) statusNotice_ = telemetry_.notice;
      if (hudPanel_.isOpen() && (hudPanel_.currentPage() == HudPage::Network || hudPanel_.currentPage() == HudPage::Home)) {
        hudPanel_.updateLiveTelemetryOnly(buildHudSnapshot());
      }
      queueCanvasRedraw();
    } else if (msg.cmd == "reconnect") {
      const bool wasDisrupted = !hasVideoInfo_ || hostUpdating_ || reconnecting_ || sessionEnded_ || hudPanel_.isWaitModalVisible();
      if (!msg.reconnectHost.empty()) cfg_.host = msg.reconnectHost;
      if (msg.reconnectPort > 0) cfg_.port = msg.reconnectPort;
      sessionEnded_ = false;
      hostUpdating_ = false;
      awaitingConsent_ = false;
      autoRetryPaused_ = false;
      const int64_t now = nowMs();
      lastAutoRetryMs_ = now;
      // Match Windows viewer's 8-10s grace window after tunnel reconnect so host VDD + encoder
      // initialization (~4-9s) completes cleanly without triggering premature tunnel rebuild loops.
      autoRetryIntervalMs_ = 10000;
      if (wasDisrupted) {
        reconnecting_ = true;
        if (waitStartMs_ == 0) waitStartMs_ = now;
        hudPanel_.showWaitModal(WaitModalMode::Reconnecting, "自动重连中", "被控端已重新上线，正在恢复画面",
                                "正在连接 " + cfg_.host + ":" + std::to_string(cfg_.port) + "…",
                                "立即重试", "已等待 " + hud_fmt::formatElapsedMmSs((now - waitStartMs_) / 1000), false, true);
      } else {
        reconnecting_ = false;
        showToast("线路已切换，正在恢复画面");
      }
      startStreamConnection();
    } else if (msg.cmd == "host_updating") {
      enterHostUpdatingState(!msg.message.empty() ? msg.message : "被控端正在更新，完成后将自动重连");
    } else if (msg.cmd == "session_ended") {
      std::string text = !msg.message.empty() ? msg.message : stream::formatSessionEndedMessage(msg.sessionEndedReason, msg.sessionEndedBy);
      enterSessionEndedState(msg.sessionEndedReason, msg.sessionEndedBy, text);
    } else if (msg.cmd == "stream_config") {
      cfg_.width = msg.width;
      cfg_.height = msg.height;
      if (msg.hostScreenWidth > 0) cfg_.hostScreenWidth = msg.hostScreenWidth;
      if (msg.hostScreenHeight > 0) cfg_.hostScreenHeight = msg.hostScreenHeight;
      if (!msg.androidResolutionMode.empty()) cfg_.androidResolutionMode = msg.androidResolutionMode;
      if (!msg.linuxScaleMode.empty()) cfg_.linuxScaleMode = stream::normalizeLinuxScaleMode(msg.linuxScaleMode);
      cfg_.scalePercent = msg.scalePercent;
      if (msg.streamFps >= 15 && msg.streamFps <= 120) cfg_.streamFps = msg.streamFps;
      cfg_.targetBitrateMbps = msg.targetBitrateMbps;
      cfg_.preferHevc = msg.preferHevc;
      if (msg.hasVideoEncoder) cfg_.videoEncoder = msg.videoEncoder;
      if (msg.hasHostVideoEncoders) cfg_.hostVideoEncoders = msg.hostVideoEncoders;
      cfg_.useVirtualDisplay = msg.useVirtualDisplay;
      cfg_.privacyScreen = msg.privacyScreen;
      cfg_.redirectAudio = msg.redirectAudio;
      if (msg.hasAudioVolume) {
        cfg_.audioVolume = stream::clampAudioVolume(msg.audioVolume);
        streamClient_.setAudioVolume(cfg_.audioVolume);
      }
      if (msg.hasMicrophoneCodec) {
        const std::string nextCodec = stream::normalizeMicrophoneCodec(msg.microphoneCodec);
        const bool codecChanged = (nextCodec != stream::normalizeMicrophoneCodec(cfg_.microphoneCodec));
        cfg_.microphoneCodec = nextCodec;
        if (codecChanged && micTimerId_ != 0) {
          stopMicrophone();
          startMicrophone();
        }
      }
      if (msg.hasShowMicFloatingButton) {
        cfg_.showMicFloatingButton = msg.showMicFloatingButton;
        queueCanvasRedraw();
      }
      if (msg.hasMuteWhenUnfocused) cfg_.muteWhenUnfocused = msg.muteWhenUnfocused;
      if (msg.hasRedirectClipboard) {
        const bool prevClip = cfg_.redirectClipboard;
        cfg_.redirectClipboard = msg.redirectClipboard;
        if (cfg_.redirectClipboard && !prevClip && clipboard_) {
          if (gchar* txt = gtk_clipboard_wait_for_text(clipboard_)) {
            lastSyncedLocalClipKey_ = stream::normalizeClipboardLf(txt);
            g_free(txt);
          }
        }
      }
      cfg_.lockOnDisconnect = msg.lockOnDisconnect;
      if (msg.hasRequireAuthBeforeConnect) cfg_.requireAuthBeforeConnect = msg.requireAuthBeforeConnect;
      cfg_.blockHostInput = msg.blockHostInput;
      if (msg.hasAndroidKeepUnlocked) cfg_.androidKeepUnlocked = msg.androidKeepUnlocked;
      if (msg.hasAndroidDimScreen) cfg_.androidDimScreen = msg.androidDimScreen;
      if (msg.hasAndroidBottomNav) cfg_.androidBottomNav = msg.androidBottomNav;
      if (msg.hasSelectedDisplayId) cfg_.selectedDisplayId = msg.selectedDisplayId;
      if (msg.hasDisplayOverrides) cfg_.displayOverrides = msg.displayOverrides;
      syncLocalAudioMuteState();
      pushVideoConfigToRemote(false);
      refreshHudSnapshot();
      queueCanvasRedraw();
    } else if (msg.cmd == "set_intercept" && msg.hasInterceptEnabled) {
      cfg_.interceptSystemKeys = msg.interceptEnabled;
      interceptPaused_ = false;
      updateShortcutInterceptState();
      refreshHudSnapshot();
    } else if (msg.cmd == "set_theme" && msg.hasTheme) {
      cfg_.lightTheme = msg.lightTheme;
      if (!msg.themeMode.empty()) cfg_.themeMode = msg.themeMode;
      syncGtkWindowTheme();
      hudPanel_.applyTheme(cfg_.lightTheme, cfg_.uiFont);
    } else if (msg.cmd == "set_font" && msg.hasUiFont) {
      cfg_.uiFont = msg.uiFont;
      hudPanel_.applyTheme(cfg_.lightTheme, cfg_.uiFont);
    } else if (msg.cmd == "route_switch_failed" || msg.cmd == "port_forwards_failed" || msg.cmd == "file_transfer_notice") {
      if (!msg.message.empty()) {
        statusNotice_ = msg.message;
        showToast(msg.message);
        refreshHudSnapshot();
      }
    } else if (msg.cmd == "focus") {
      if (isFloating_ && pipWin_) {
        if (pipTabCollapsed_) {
          expandPipFromDockTab(true);
        }
        presentGtkWindow(pipWin_);
      } else if (mainWin_) {
        presentGtkWindow(mainWin_);
        gtk_widget_grab_focus(canvasArea_);
      }
    } else if (msg.cmd == "close") {
      shutdownInternal(false);
    }
  }

  // ---------- Modal States ----------

  void showConnectingModal() {
    waitStartMs_ = nowMs();
    sessionEnded_ = false;
    hostUpdating_ = false;
    awaitingConsent_ = false;
    autoRetryPaused_ = false;
    hudPanel_.showWaitModal(
        WaitModalMode::Connecting, "连接中",
        "正在连接 " + (!cfg_.profileName.empty() ? cfg_.profileName : cfg_.host),
        "正在建立加密串流通道并等待首帧画面…",
        "立即重试", "已等待 00:00", false, false);
  }

  void enterHostUpdatingState(const std::string& subtitle) {
    if (isFloating_) exitFloatingMode();
    releaseAllHeldKeys();
    stopMicrophone();
    hostUpdating_ = true;
    reconnecting_ = false;
    autoRetryPaused_ = true;
    const int64_t now = nowMs();
    if (waitStartMs_ == 0) waitStartMs_ = now;
    hudPanel_.showWaitModal(
        WaitModalMode::HostUpdating, "更新维护中",
        "被控端更新中", subtitle,
        "立即重试", "已等待 " + hud_fmt::formatElapsedMmSs((now - waitStartMs_) / 1000), false, true);
    queueCanvasRedraw();
  }

  void enterReconnectingState(const std::string& subtitle) {
    if (isFloating_) exitFloatingMode();
    stopMicrophone();
    reconnecting_ = true;
    autoRetryPaused_ = false;
    const int64_t now = nowMs();
    if (waitStartMs_ == 0) waitStartMs_ = now;
    lastAutoRetryMs_ = now;
    autoRetryIntervalMs_ = 2500;
    hudPanel_.showWaitModal(
        WaitModalMode::Reconnecting, "自动重连中",
        "连接中断，正在重连", subtitle,
        "立即重试", "已等待 " + hud_fmt::formatElapsedMmSs((now - waitStartMs_) / 1000), false, true);
    queueCanvasRedraw();
  }

  void enterSessionEndedState(const std::string& reason, const std::string& by, const std::string& msg) {
    if (isFloating_) exitFloatingMode();
    releaseAllHeldKeys();
    stopMicrophone();
    sessionEnded_ = true;
    autoRetryPaused_ = true;
    const std::string norm = stream::normalizeSessionEndedReason(reason);
    std::string badge = "已被断开";
    std::string title = "远控连接已断开";
    std::string btn = "重新接管";
    std::string statusPill = "自动重连已暂停，可手动重新接管";
    if (norm == "taken_over") { badge = "已被接管"; title = "当前远控已被接管"; }
    else if (norm == "consent_rejected") { badge = "未获授权"; title = "未开启屏幕共享"; }
    else if (norm == "consent_timeout") { badge = "请求超时"; title = "等待确认超时"; }
    else if (norm == "host_locked") { badge = "设备锁屏"; title = "被控端已锁屏"; }
    else if (norm == "control_denied") {
      badge = "未允许控制";
      title = "对方未允许控制";
      btn = "";
      statusPill = "请在对方设备开启「允许控制本机」后重试";
    } else if (norm == "peer_unpaired") {
      badge = "配对已解除";
      title = "对方已解除配对";
      btn = "";
      statusPill = "如需继续控制请重新添加并配对设备";
    }
    (void)by;
    hudPanel_.showWaitModal(WaitModalMode::SessionEnded, badge, title, msg, btn, statusPill, true, false);
    queueCanvasRedraw();
  }

  // ---------- Stream Events on Main Thread ----------

  void onVideoInfoOnMain(const stream::VideoInfo& info) {
    videoInfo_ = info;
    hasVideoInfo_ = true;
    reconnecting_ = false;
    hostUpdating_ = false;
    awaitingConsent_ = false;
    clearAdaptingResolution();
    lastVideoW_ = static_cast<int>(info.streamWidth);
    lastVideoH_ = static_cast<int>(info.streamHeight);
    if (info.cursorRefHeightPx > 0) remoteCursorRefHeightPx_ = info.cursorRefHeightPx;
    if (info.hostScalePercent > 0) remoteHostScalePercent_ = info.hostScalePercent;
    cursorCache_.resetSeq();

    // Aspect snap for discrete resolutions / physical display / Android when windowed.
    // On Android with bottom nav enabled, defer snapping while the connecting wait modal hides
    // the nav bar so we never shrink by 40px and trigger left/right black bars on the first frame.
    const bool deferAndroidSnapForWaitModal =
        cfg_.isAndroidHost() && cfg_.androidBottomNav && hudPanel_.isWaitModalVisible();
    if (!fullscreen_ && !isMaximized_ && !isFloating_ && mainWin_ && !deferAndroidSnapForWaitModal &&
        (info.discreteResolution || cfg_.isAndroidHost() || isActiveDisplayPhysical() || (cfg_.width > 0 && cfg_.height > 0))) {
      const int aw = static_cast<int>(info.captureWidth > 0 ? info.captureWidth : info.streamWidth);
      const int ah = static_cast<int>(info.captureHeight > 0 ? info.captureHeight : info.streamHeight);
      const int navH = androidBottomNavHeightPx();
      const int availH = std::max(1, canvasH_ - navH);
      if (canvasW_ > 0 && availH > 0 && stream::shouldSnapWindowToHostAspect(canvasW_, availH, aw, ah)) {
        int maxClientW = 1880, maxClientH = 1000;
        computeMaxClientBoundsDip(maxClientW, maxClientH);
        int snapW = canvasW_, snapH = availH;
        if (cfg_.isAndroidHost()) {
          // On Android, info.streamWidth/Height are physical pixels (often HiDPI or min-clamped),
          // so never snap back to raw streamW x streamH; scale proportionally from the current window size.
          stream::computeProportionalDragClientSize(
              canvasW_, availH, lastStableCanvasW_, lastStableCanvasH_,
              aw, ah, maxClientW, maxClientH, snapW, snapH,
              minClientWidthDip(), 240);
        } else {
          stream::computeSnapClientSizeForHostStream(
              canvasW_, availH,
              static_cast<int>(info.streamWidth), static_cast<int>(info.streamHeight),
              aw, ah, maxClientW, maxClientH, snapW, snapH);
        }
        lastStableCanvasW_ = snapW;
        lastStableCanvasH_ = snapH;
        if (snapW != canvasW_ || snapH != availH) {
          pendingSnapW_ = snapW;
          pendingSnapH_ = snapH + navH;
          if (!cfg_.isAndroidHost()) {
            const int scale = std::max(1, gtk_widget_get_scale_factor(mainWin_));
            lastRequestedDynW_ = static_cast<uint32_t>(snapW * scale);
            lastRequestedDynH_ = static_cast<uint32_t>(snapH * scale);
          }
          gtk_window_resize(GTK_WINDOW(mainWin_), snapW, snapH + navH);
        }
      }
    }
    syncX11AspectHints();

    refreshHudSnapshot();
    queueCanvasRedraw();
  }

  void onNewFrameOnMain() {
    if (streamClient_.copyLatestFrame(uiFrame_, uiFrameSerial_)) {
      lastVideoW_ = uiFrame_.width;
      lastVideoH_ = uiFrame_.height;
      if (hudPanel_.isWaitModalVisible() && !sessionEnded_) {
        const int prevNavH = androidBottomNavHeightPx();
        reconnecting_ = false;
        hostUpdating_ = false;
        awaitingConsent_ = false;
        waitStartMs_ = 0;
        hudPanel_.hideWaitModal();
        updateShortcutInterceptState();
        if (cfg_.isAndroidHost()) {
          syncAndroidBottomNavWindowLayout(prevNavH, true);
        }
        if (testOpenPanelOnReady_) {
          testOpenPanelOnReady_ = false;
          hudPanel_.open(HudPage::Home, buildHudSnapshot(), canvasW_, canvasH_, capsuleFraction_);
          reapplyCurrentCursor();
        }
      }
      queueCanvasRedraw();
    }
  }

  void onCursorStateOnMain(const stream::CursorPacket& pkt, const std::vector<uint8_t>& rgba) {
    if (stream::shouldIgnoreIdleOriginCursor(pkt, hadCursorUpdate_, !curCursorRgba_.empty(), curCursorX_, curCursorY_)) {
      return;
    }
    hadCursorUpdate_ = true;
    if (pkt.hasPosition) {
      curCursorX_ = pkt.x;
      curCursorY_ = pkt.y;
    }
    curCursorVisible_ = pkt.visible;

    if (pkt.cacheStore && pkt.hasShape && !rgba.empty()) {
      cursorCache_.storeShape(pkt.shapeHash, pkt.shapeWidth, pkt.shapeHeight, pkt.hotX, pkt.hotY, rgba.data(), rgba.size());
    }

    bool shapeChanged = false;
    if (pkt.hasShape && !rgba.empty()) {
      if (!pkt.cacheStore || stream::seqDiffU8(pkt.shapeSeq, cursorCache_.latestSeq()) >= 0) {
        if (pkt.cacheStore) cursorCache_.setLatestSeq(pkt.shapeSeq);
        curCursorRgba_ = rgba;
        curCursorW_ = pkt.shapeWidth;
        curCursorH_ = pkt.shapeHeight;
        curCursorHotX_ = pkt.hotX;
        curCursorHotY_ = pkt.hotY;
        shapeChanged = true;
      }
    } else if (pkt.shapeRef) {
      if (stream::seqDiffU8(pkt.shapeSeq, cursorCache_.latestSeq()) >= 0) {
        if (const auto* s = cursorCache_.lookupShape(pkt.shapeHash)) {
          cursorCache_.setLatestSeq(pkt.shapeSeq);
          curCursorRgba_ = s->rgba;
          curCursorW_ = s->width;
          curCursorH_ = s->height;
          curCursorHotX_ = s->hotX;
          curCursorHotY_ = s->hotY;
          shapeChanged = true;
        }
      }
    }

    if (shapeChanged || curCursorVisible_ != lastAppliedCursorVisible_) {
      reapplyCurrentCursor();
    }
    if (!nativeCursorApplied_) {
      queueCanvasRedraw();
    }
  }

  void reapplyCurrentCursor() {
    if (!canvasArea_ || !gtk_widget_get_window(canvasArea_)) return;
    GdkWindow* gwin = gtk_widget_get_window(canvasArea_);
    GdkDisplay* disp = gdk_window_get_display(gwin);
    if (!disp) return;

    if (hoveringHudChrome_ || hudPanel_.isOpen() || hudPanel_.isWaitModalVisible() || cfg_.isAndroidHost()) {
      if (hoverResizeEdge_ != 0) return;
      gdk_window_set_cursor(gwin, nullptr);
      nativeCursorApplied_ = true;
      return;
    }

    lastAppliedCursorVisible_ = curCursorVisible_;
    if (!curCursorVisible_) {
      if (!blankCursor_) blankCursor_ = gdk_cursor_new_for_display(disp, GDK_BLANK_CURSOR);
      gdk_window_set_cursor(gwin, blankCursor_);
      nativeCursorApplied_ = true;
      return;
    }

    if (curCursorRgba_.empty() || curCursorW_ == 0 || curCursorH_ == 0) {
      gdk_window_set_cursor(gwin, nullptr);
      nativeCursorApplied_ = true;
      return;
    }

    const int intScale = std::max(1, gtk_widget_get_scale_factor(canvasArea_));
    const double scale = static_cast<double>(intScale);
    if (localArrowRefHeightPx_ == 0 || localArrowRefScale_ != intScale) {
      localArrowRefHeightPx_ = measureLocalDefaultArrowHeightPx(disp, scale);
      localArrowRefScale_ = intScale;
    }
    GdkCursor* cur = cursorCache_.getOrCreateGdkCursor(
        disp, curCursorRgba_, curCursorW_, curCursorH_, curCursorHotX_, curCursorHotY_,
        remoteHostScalePercent_, scale, remoteCursorRefHeightPx_, localArrowRefHeightPx_);
    if (cur) {
      gdk_window_set_cursor(gwin, cur);
      nativeCursorApplied_ = true;
    } else {
      nativeCursorApplied_ = false;
    }
  }

  // ---------- Clipboard Sync (Loop-Safe) ----------

  void onRemoteClipboardOnMain(const std::string& utf8) {
    if (!cfg_.redirectClipboard || !clipboard_) return;
    std::string key = stream::normalizeClipboardLf(utf8);
    if (key == lastRemoteClipKey_) return;
    lastRemoteClipKey_ = key;
    lastSyncedLocalClipKey_ = key;
    suppressLocalClipUntilMs_ = nowMs() + 450;
    gtk_clipboard_set_text(clipboard_, utf8.c_str(), static_cast<gint>(utf8.size()));
  }

  void pushLocalClipboard(bool force) {
    if (!clipboard_ || !streamClient_.isConnected()) return;
    if (!force && (!cfg_.redirectClipboard || nowMs() < suppressLocalClipUntilMs_)) return;
    gchar* txt = gtk_clipboard_wait_for_text(clipboard_);
    if (!txt) return;
    std::string raw(txt);
    g_free(txt);
    if (raw.size() > stream::kMaxClipboardUtf8Bytes) raw.resize(stream::kMaxClipboardUtf8Bytes);
    std::string key = stream::normalizeClipboardLf(raw);
    if (!force && (key == lastRemoteClipKey_ || key == lastSyncedLocalClipKey_)) return;
    lastSyncedLocalClipKey_ = key;
    streamClient_.sendClipboardText(raw);
    if (force) showToast("已同步本地剪贴板到远端");
  }

  static void onLocalClipboardOwnerChange(GtkClipboard*, GdkEvent*, gpointer data) {
    static_cast<RemoteViewerApp*>(data)->pushLocalClipboard(false);
  }

  // ---------- Remote Caret & Android Local IME ----------

  void onRemoteCaretOnMain(const stream::CaretPosPacket& caret) {
    remoteCaret_ = caret;
    if (cfg_.isAndroidHost() && imCtx_ && caret.valid && lastVideoW_ > 0 && lastVideoH_ > 0) {
      auto fit = computeVideoFitRect(canvasW_, canvasH_);
      int cx = 0, topY = 0, botY = 0;
      stream::mapStreamCaretToClient(caret.x, caret.y, caret.height, fit,
                                     static_cast<uint32_t>(lastVideoW_), static_cast<uint32_t>(lastVideoH_),
                                     cx, topY, botY);
      GdkRectangle loc{cx, topY, 2, std::max(16, botY - topY)};
      gtk_im_context_set_cursor_location(imCtx_, &loc);
    }
    queueCanvasRedraw();
  }

  static void onImCommit(GtkIMContext*, const gchar* str, gpointer data) {
    auto* self = static_cast<RemoteViewerApp*>(data);
    if (!self || !str || !*str) return;
    if (!self->viewOnly_ && self->streamClient_.isConnected()) {
      self->streamClient_.sendTextInput(str);
    }
    self->imePreedit_.clear();
    self->imePreeditCursor_ = 0;
    self->queueCanvasRedraw();
  }

  static void onImPreeditStart(GtkIMContext*, gpointer data) {
    auto* self = static_cast<RemoteViewerApp*>(data);
    if (self) self->imeComposing_ = true;
  }

  static void onImPreeditChanged(GtkIMContext* ctx, gpointer data) {
    auto* self = static_cast<RemoteViewerApp*>(data);
    if (!self) return;
    gchar* str = nullptr;
    PangoAttrList* attrs = nullptr;
    gint curPos = 0;
    gtk_im_context_get_preedit_string(ctx, &str, &attrs, &curPos);
    self->imePreedit_ = str ? str : "";
    self->imePreeditCursor_ = curPos;
    self->imeComposing_ = !self->imePreedit_.empty();
    if (str) g_free(str);
    if (attrs) pango_attr_list_unref(attrs);
    self->queueCanvasRedraw();
  }

  static void onImPreeditEnd(GtkIMContext*, gpointer data) {
    auto* self = static_cast<RemoteViewerApp*>(data);
    if (!self) return;
    self->imeComposing_ = false;
    self->imePreedit_.clear();
    self->imePreeditCursor_ = 0;
    self->queueCanvasRedraw();
  }

  // ---------- Dynamic Resize & Video Config Sync ----------

  void scheduleDynamicResize(bool immediate) {
    const bool androidSnapNeeded = cfg_.isAndroidHost() && !fullscreen_ && !isMaximized_ && !isFloating_;
    if (!isDynamicViewportSyncEnabled() && !androidSnapNeeded) return;
    if (resizeTimerId_ != 0) {
      g_source_remove(resizeTimerId_);
      resizeTimerId_ = 0;
    }
    if (immediate) {
      applyDynamicResizeNow();
    } else {
      resizeTimerId_ = g_timeout_add(250, +[](gpointer data) -> gboolean {
        auto* self = static_cast<RemoteViewerApp*>(data);
        self->resizeTimerId_ = 0;
        self->applyDynamicResizeNow();
        return G_SOURCE_REMOVE;
      }, this);
    }
  }

  void applyDynamicResizeNow() {
    if (sizingEdge_ != 0) return;
    int snappedAndroidW = 0;
    int snappedAndroidH = 0;
    if (cfg_.isAndroidHost() && !fullscreen_ && !isMaximized_ && !isFloating_ && mainWin_) {
      int aw = 0, ah = 0;
      const int navH = androidBottomNavHeightPx();
      const int curCW = canvasW_ > 0 ? canvasW_ : normalW_;
      const int curCH = std::max(1, (canvasH_ > 0 ? canvasH_ : normalH_) - navH);
      if (resolveLockedAndroidAspect(aw, ah) && stream::shouldSnapWindowToHostAspect(curCW, curCH, aw, ah)) {
        int maxClientW = 1880, maxClientH = 1000;
        computeMaxClientBoundsDip(maxClientW, maxClientH);
        int snapW = curCW, snapH = curCH;
        stream::computeProportionalDragClientSize(
            curCW, curCH, lastStableCanvasW_, lastStableCanvasH_,
            aw, ah, maxClientW, maxClientH, snapW, snapH,
            minClientWidthDip(), 240);
        snappedAndroidW = snapW;
        snappedAndroidH = snapH;
        lastStableCanvasW_ = snapW;
        lastStableCanvasH_ = snapH;
        if (snapW != curCW || snapH != curCH) {
          pendingSnapW_ = snapW;
          pendingSnapH_ = snapH + navH;
          gtk_window_resize(GTK_WINDOW(mainWin_), snapW, snapH + navH);
        }
      } else if (curCW > 0 && curCH > 0) {
        lastStableCanvasW_ = curCW;
        lastStableCanvasH_ = curCH;
      }
    }

    if (!isDynamicViewportSyncEnabled() || !hasVideoInfo_) return;
    if (isActivePhysicalDisplayFollowWindow()) {
      std::string did = !cfg_.selectedDisplayId.empty() ? cfg_.selectedDisplayId : displays_.activeDisplayId;
      if (did.empty() || did == "vdd") return;
      auto ov = cfg_.overrideForDisplay(did);
      if (!ov.followWindow) return;
      uint32_t wantW = 1920, wantH = 1080;
      computeCurrentViewportDims(wantW, wantH);
      if (lastRequestedDynW_ > 0 && lastRequestedDynH_ > 0 &&
          std::abs(static_cast<int>(wantW) - static_cast<int>(lastRequestedDynW_)) < 24 &&
          std::abs(static_cast<int>(wantH) - static_cast<int>(lastRequestedDynH_)) < 24) {
        return;
      }
      lastRequestedDynW_ = wantW;
      lastRequestedDynH_ = wantH;
      streamClient_.sendSelectDisplay(did, static_cast<int>(wantW), static_cast<int>(wantH), ov.scalePercent, true);
      return;
    }
    uint32_t wantW = 0, wantH = 0;
    if (cfg_.isAndroidHost() && snappedAndroidW > 0 && snappedAndroidH > 0) {
      const int scale = mainWin_ ? std::max(1, gtk_widget_get_scale_factor(mainWin_)) : 1;
      wantW = static_cast<uint32_t>(std::clamp((snappedAndroidW * scale) & ~1, 256, 3840));
      wantH = static_cast<uint32_t>(std::clamp((snappedAndroidH * scale) & ~1, 256, 3840));
    } else {
      computeDesiredStreamDims(wantW, wantH);
    }
    if (cfg_.isAndroidHost()) {
      int dw = std::abs(static_cast<int>(wantW) - static_cast<int>(lastRequestedDynW_));
      int dh = std::abs(static_cast<int>(wantH) - static_cast<int>(lastRequestedDynH_));
      if (dw < 16 && dh < 16) return;
    } else if (!stream::shouldSyncDynamicStreamResize(
                   true, hasVideoInfo_, wantW, wantH,
                   videoInfo_.streamWidth, videoInfo_.streamHeight,
                   videoInfo_.captureWidth, videoInfo_.captureHeight,
                   lastRequestedDynW_, lastRequestedDynH_)) {
      return;
    }
    lastRequestedDynW_ = wantW;
    lastRequestedDynH_ = wantH;
    beginAdaptingResolution(4000);
    pushVideoConfigToRemote(false, wantW, wantH);
    queueCanvasRedraw();
  }

  void beginAdaptingResolution(int64_t timeoutMs = 4000) {
    isAdaptingResolution_ = true;
    adaptingClearAtMs_ = nowMs() + timeoutMs;
    if (!isFloating_) {
      showToast("正在适配分辨率，画面将短暂刷新...", 3500);
    }
  }

  void clearAdaptingResolution() {
    isAdaptingResolution_ = false;
    adaptingClearAtMs_ = 0;
  }

  void pushVideoConfigToRemote(bool persist, uint32_t overrideW = 0, uint32_t overrideH = 0) {
    uint32_t wantW = overrideW, wantH = overrideH;
    if (wantW == 0 || wantH == 0) {
      computeDesiredStreamDims(wantW, wantH);
    }
    int androidCode = cfg_.isAndroidHost()
                          ? stream::wireCodeForAndroidResolutionMode(cfg_.androidResolutionMode)
                          : stream::ANDROID_RES_MODE_NONE;
    int linuxScaleCode = cfg_.isLinuxHost()
                             ? stream::wireCodeForLinuxScaleMode(cfg_.linuxScaleMode)
                             : stream::LINUX_SCALE_MODE_NONE;
    streamClient_.sendVideoConfig(
        wantW, wantH, cfg_.streamFps, cfg_.targetBitrateMbps,
        cfg_.preferHevc, cfg_.useVirtualDisplay, cfg_.privacyScreen,
        cfg_.redirectAudio, cfg_.lockOnDisconnect, cfg_.scalePercent,
        cfg_.blockHostInput, androidCode, linuxScaleCode);
    if (persist) {
      ctrlClient_.sendSaveStreamDisplay(cfg_, fullscreen_);
    }
  }

  void startMicrophone() {
    if (micTimerId_ || viewOnly_ || isFloating_ || !cfg_.supportsStreamMicrophone() ||
        !hasVideoInfo_ || !streamClient_.isConnected()) return;
    micHint_ = "正在确认远端设备，可关闭取消";
    micDeadline_ = nowMs() + 3000;
    micRawLevel_.store(0.0f, std::memory_order_relaxed);
    micSmoothedLevel_ = 0.0f;
    micLastDrawnLevel_ = 0.0f;
    micActiveCodec_ = stream::micCodecCodeFromName(cfg_.microphoneCodec);
    streamClient_.sendMicrophoneControl(++micRequest_, true, micActiveCodec_);
    micTimerId_ = g_timeout_add(50, +[](gpointer data) -> gboolean {
      auto* self = static_cast<RemoteViewerApp*>(data);
      self->pollMicrophone();
      return self->micTimerId_ ? G_SOURCE_CONTINUE : G_SOURCE_REMOVE;
    }, this);
    queueCanvasRedraw();
  }

  void stopMicrophone(const std::string& reason = {}) {
    if (micTimerId_) {
      g_source_remove(micTimerId_);
      micTimerId_ = 0;
      micCapture_.reset();
      micOpusEncoder_.reset();
      streamClient_.sendMicrophoneControl(micRequest_, false);
    }
    micRawLevel_.store(0.0f, std::memory_order_relaxed);
    micSmoothedLevel_ = 0.0f;
    micLastDrawnLevel_ = 0.0f;
    micHint_ = reason.empty() ? "本机麦克风传到远端，仅本次会话" : reason;
    if (!reason.empty()) {
      showToast(reason);
      refreshHudSnapshot();
    }
    queueCanvasRedraw();
  }

  void onMicrophoneStatus(uint32_t request, uint8_t status) {
    if (!micTimerId_ || request != micRequest_ || nowMs() >= micDeadline_) return;
    switch (status) {
      case 1: break;
      case 2:
        return stopMicrophone(cfg_.isLinuxHost()
                                  ? "远端音频服务不可用（需 PipeWire 或 PulseAudio）"
                                  : cfg_.isMacHost()
                                        ? "远端需安装虚拟麦克风驱动（可在远端设置中一键安装）"
                                        : "远端需安装并启用 VB-CABLE");
      case 3: return stopMicrophone("远端虚拟麦克风正被其他会话占用");
      case 5: return stopMicrophone("请将远端默认播放设备改为实际扬声器");
      default: return stopMicrophone("请检查远端虚拟音频设备");
    }
    micDeadline_ = nowMs() + 3000;
    if (micCapture_) return;
    const bool useOpus = (micActiveCodec_ == stream::MIC_CODEC_OPUS);
    if (useOpus) {
      micOpusEncoder_ = std::make_unique<OpusMicEncoder>();
      if (!micOpusEncoder_->init(stream::kMicOpusBitrateBps)) {
        micOpusEncoder_.reset();
        return stopMicrophone("初始化 Opus 编码器失败");
      }
    } else {
      micOpusEncoder_.reset();
    }
    micCapture_ = std::make_unique<MicrophoneCapture>();
    const uint32_t reqId = micRequest_;
    micCaptureDeadline_.store(micDeadline_);
    if (!micCapture_->start([this, reqId, useOpus](const MicrophoneCapture::Frame& frame) {
          micCaptureDeadline_.store(nowMs() + 3000);
          micRawLevel_.store(
              computeMicLevelFromPcm16(frame.data(), frame.size()),
              std::memory_order_relaxed);
          if (useOpus) {
            std::vector<uint8_t> encoded;
            if (micOpusEncoder_ && micOpusEncoder_->encodeFrame(frame.data(), frame.size(), encoded)) {
              streamClient_.queueMicrophoneFrame(reqId, encoded.data(), encoded.size());
            }
          } else {
            streamClient_.queueMicrophoneFrame(reqId, frame.data(), frame.size());
          }
        })) {
      micCapture_.reset();
      micOpusEncoder_.reset();
      return stopMicrophone("请检查本机默认麦克风和录音权限");
    }
    micHint_ = (cfg_.isLinuxHost() || cfg_.isMacHost())
                   ? "传输中，远端应用请选择 LDQ Remote Microphone"
                   : "传输中，远端应用请选择 CABLE Output";
    refreshHudSnapshot();
    queueCanvasRedraw();
  }

  void pollMicrophone() {
    const int64_t now = nowMs();
    if (now >= micDeadline_ || !streamClient_.isConnected()) {
      return stopMicrophone("远端未响应，请检查网络和两端版本");
    }
    if (!micCapture_) return;
    if (now >= micCaptureDeadline_.load() || !micCapture_->isHealthy()) {
      stopMicrophone("请检查本机默认麦克风和录音权限");
      return;
    }
    if (shouldShowMicFloatingOrb()) {
      const float target = std::clamp(micRawLevel_.load(std::memory_order_relaxed), 0.0f, 1.0f);
      const float alpha = (target > micSmoothedLevel_) ? 0.65f : 0.25f;
      micSmoothedLevel_ += (target - micSmoothedLevel_) * alpha;
      if (micSmoothedLevel_ < 0.015f && target < 0.015f) {
        micSmoothedLevel_ = 0.0f;
      }
      if (std::fabs(micSmoothedLevel_ - micLastDrawnLevel_) >= 0.008f ||
          (micSmoothedLevel_ == 0.0f && micLastDrawnLevel_ > 0.0f)) {
        micLastDrawnLevel_ = micSmoothedLevel_;
        queueCanvasRedraw();
      }
    }
  }

  // ---------- Audio Focus Mute & Shortcut Intercept ----------

  void syncLocalAudioMuteState() {
    bool mutedByFocus = cfg_.muteWhenUnfocused && !isFloating_ && (!hasFocus_ || isMinimized_);
    streamClient_.setAudioPlaybackEnabled(cfg_.redirectAudio && !mutedByFocus);
  }

  bool isMainWinFocusedX11() const {
    if (!mainWin_ || isWaylandDisplay()) return true;
    GdkWindow* gwin = gtk_widget_get_window(mainWin_);
    if (!gwin) return false;
    return (gdk_window_get_state(gwin) & GDK_WINDOW_STATE_FOCUSED) != 0;
  }

  void dropStaleX11GrabIfUnfocused() {
    if (isWaylandDisplay() || !x11KbdGrabbed_ || isMainWinFocusedX11()) return;
    hasFocus_ = false;
    releaseAllHeldKeys();
    if (imCtx_) {
      gtk_im_context_focus_out(imCtx_);
    }
    syncLocalAudioMuteState();
    updateShortcutInterceptState();
  }

  void updateShortcutInterceptState() {
    bool wantGrab = cfg_.interceptSystemKeys &&
                    !interceptPaused_ &&
                    !hudPanel_.isOpen() &&
                    !hudPanel_.isWaitModalVisible() &&
                    !isFloating_ &&
                    !viewOnly_ &&
                    !cfg_.isAndroidHost() &&
                    hasFocus_ &&
                    !isMinimized_ &&
                    streamClient_.isConnected();

#ifdef LDQ_HAVE_WAYLAND_SHORTCUTS_INHIBIT
    wlInhibitor_.setActive(mainWin_, wantGrab);
#endif

    // X11 keyboard grab fallback (on Wayland gdk_seat_grab is a no-op/unneeded due to wlInhibitor)
    if (mainWin_ && gtk_widget_get_window(mainWin_)) {
      GdkWindow* gwin = gtk_widget_get_window(mainWin_);
      GdkDisplay* disp = gdk_window_get_display(gwin);
      if (!isWaylandDisplay() && disp) {
        GdkSeat* seat = gdk_display_get_default_seat(disp);
        if (seat) {
          if (wantGrab && !x11KbdGrabbed_ && isMainWinFocusedX11()) {
            if (gdk_seat_grab(seat, gwin, GDK_SEAT_CAPABILITY_KEYBOARD, FALSE, nullptr, nullptr, nullptr, nullptr) == GDK_GRAB_SUCCESS) {
              x11KbdGrabbed_ = true;
            }
          } else if (!wantGrab && x11KbdGrabbed_) {
            gdk_seat_ungrab(seat);
            gdk_display_flush(disp);
            x11KbdGrabbed_ = false;
          }
        }
      }
    }
  }

  void releaseAllHeldKeys() {
    if (!streamClient_.isConnected()) {
      heldKeys_.clear();
      return;
    }
    for (uint32_t packed : heldKeys_) {
      uint16_t sc = static_cast<uint16_t>(packed >> 1);
      bool ext = (packed & 1U) != 0;
      streamClient_.sendKeyEvent(sc, false, ext);
    }
    heldKeys_.clear();
  }

  // ---------- HUD Snapshot & Callbacks ----------

  HudSnapshot buildHudSnapshot() const {
    HudSnapshot s{};
    s.cfg = cfg_;
    s.telemetry = telemetry_;
    s.displays = displays_;
    s.encoders = encoders_;
    s.connected = streamClient_.isConnected() && hasVideoInfo_;
    s.hasVideoInfo = hasVideoInfo_;
    s.fullscreen = fullscreen_;
    s.viewOnly = viewOnly_;
    s.microphoneEnabled = micTimerId_ != 0;
    s.microphoneHint = micHint_;
    s.isFloating = isFloating_;
    s.showStatsHud = showStatsHud_;
    s.interceptPaused = interceptPaused_;
    s.isAdaptingResolution = isAdaptingResolution_;
    s.actualW = lastVideoW_ > 0 ? lastVideoW_ : static_cast<int>(videoInfo_.streamWidth);
    s.actualH = lastVideoH_ > 0 ? lastVideoH_ : static_cast<int>(videoInfo_.streamHeight);
    s.elapsedSeconds = std::max<int64_t>(0, (nowMs() - sessionStartMs_) / 1000);
    s.streamFpsNow = streamFpsNow_;
    s.streamRxMbps = streamRxMbps_;
    s.streamCodecTag = streamCodecTag_;
    s.networkLabel = networkLabel_;
    s.streamRetransTotal = streamRetransTotal_;
    s.microphoneStreaming = (micCapture_ != nullptr);
    s.statusNotice = statusNotice_;
    s.isLightTheme = cfg_.lightTheme;
    s.uiFont = cfg_.uiFont;
    return s;
  }

  void refreshHudSnapshot() {
    if (hudPanel_.isOpen()) {
      hudPanel_.updateSnapshot(buildHudSnapshot(), canvasW_, canvasH_, capsuleFraction_);
    }
  }

  void queueToastRedraw() {
    if (!toastArea_) return;
    const bool visible = !toastText_.empty() && toastAlpha_ > 0.004 && !isFloating_;
    if (visible) {
      if (!gtk_widget_get_visible(toastArea_)) gtk_widget_show(toastArea_);
      gtk_widget_queue_draw(toastArea_);
    } else {
      if (gtk_widget_get_visible(toastArea_)) gtk_widget_hide(toastArea_);
    }
  }

  void showToast(const std::string& msg, int64_t durationMs = 0) {
    if (msg.empty()) return;
    toastText_ = msg;
    toastTone_ = hud_fmt::classifyStatusNoticeTone(msg, false, false);
    if (durationMs <= 0) {
      durationMs = (toastTone_ == hud_fmt::HudNoticeTone::Info) ? 2600 : 3800;
    }
    toastStartMs_ = nowMs();
    toastHoldMs_ = std::clamp<int64_t>(durationMs, 1500, 6000);
    toastExpireMs_ = toastStartMs_ + 140 + toastHoldMs_ + 180;
    if (toastAlpha_ < 0.08) toastAlpha_ = 0.08;
    if (toastAnimTimerId_ == 0) {
      toastAnimTimerId_ = g_timeout_add(16, +[](gpointer data) -> gboolean {
        return static_cast<RemoteViewerApp*>(data)->tickToastAnimation();
      }, this);
    }
    queueToastRedraw();
  }

  gboolean tickToastAnimation() {
    if (toastText_.empty()) {
      toastAlpha_ = 0.0;
      toastAnimTimerId_ = 0;
      queueToastRedraw();
      return G_SOURCE_REMOVE;
    }
    const int64_t elapsed = std::max<int64_t>(0, nowMs() - toastStartMs_);
    constexpr int64_t kFadeInMs = 140;
    constexpr int64_t kFadeOutMs = 180;
    const int64_t fadeOutStart = kFadeInMs + toastHoldMs_;
    const int64_t totalMs = fadeOutStart + kFadeOutMs;
    if (elapsed >= totalMs) {
      toastText_.clear();
      toastAlpha_ = 0.0;
      toastAnimTimerId_ = 0;
      queueToastRedraw();
      return G_SOURCE_REMOVE;
    }
    double nextA = 1.0;
    if (elapsed < kFadeInMs) {
      nextA = std::max(0.08, static_cast<double>(elapsed) / static_cast<double>(kFadeInMs));
    } else if (elapsed > fadeOutStart) {
      nextA = 1.0 - static_cast<double>(elapsed - fadeOutStart) / static_cast<double>(kFadeOutMs);
    }
    nextA = std::clamp(nextA, 0.0, 1.0);
    if (std::fabs(nextA - toastAlpha_) >= 0.01) {
      toastAlpha_ = nextA;
      queueToastRedraw();
    }
    return G_SOURCE_CONTINUE;
  }

  HudCallbacks buildHudCallbacks() {
    HudCallbacks cb{};
    cb.onClosePanel = [this]() {
      gtk_widget_grab_focus(canvasArea_);
      reapplyCurrentCursor();
      updateShortcutInterceptState();
      queueCanvasRedraw();
    };
    cb.onDisconnect = [this]() { shutdownInternal(true); };
    cb.onToggleFullscreen = [this]() { applyFullscreen(!fullscreen_, true); };
    cb.onToggleAudio = [this](bool en) {
      cfg_.redirectAudio = en;
      syncLocalAudioMuteState();
      pushVideoConfigToRemote(true);
      refreshHudSnapshot();
    };
    cb.onSetAudioVolume = [this](int vol, bool persist) {
      cfg_.audioVolume = stream::clampAudioVolume(vol);
      streamClient_.setAudioVolume(cfg_.audioVolume);
      if (persist) {
        ctrlClient_.sendSaveStreamDisplay(cfg_, fullscreen_);
        refreshHudSnapshot();
      }
    };
    cb.onToggleMicrophone = [this](bool en) {
      if (en) startMicrophone();
      else stopMicrophone();
      refreshHudSnapshot();
    };
    cb.onSetMicrophoneCodec = [this](const std::string& codec) {
      const std::string norm = stream::normalizeMicrophoneCodec(codec);
      if (norm == stream::normalizeMicrophoneCodec(cfg_.microphoneCodec)) return;
      cfg_.microphoneCodec = norm;
      ctrlClient_.sendSaveStreamDisplay(cfg_, fullscreen_);
      if (micTimerId_ != 0) {
        stopMicrophone();
        startMicrophone();
      }
      refreshHudSnapshot();
    };
    cb.onSetShowMicFloating = [this](bool en) {
      if (cfg_.showMicFloatingButton == en) return;
      cfg_.showMicFloatingButton = en;
      ctrlClient_.sendSaveStreamDisplay(cfg_, fullscreen_);
      refreshHudSnapshot();
      queueCanvasRedraw();
    };
    cb.onToggleViewOnly = [this](bool en) {
      if (en) stopMicrophone();
      viewOnly_ = en;
      if (viewOnly_) releaseAllHeldKeys();
      updateShortcutInterceptState();
      refreshHudSnapshot();
      queueCanvasRedraw();
    };
    cb.onToggleFloating = [this]() {
      if (isFloating_) exitFloatingMode();
      else enterFloatingMode();
    };
    cb.onRotateScreen = [this]() {
      if (cfg_.isAndroidHost()) {
        showToast("Android 设备请在手机端旋转屏幕方向");
        return;
      }
      if (isActiveDisplayPhysical()) {
        if (!cfg_.isLinuxHost()) {
          showToast("当前显示模式不支持旋转屏幕");
          return;
        }
        std::string did = !cfg_.selectedDisplayId.empty() ? cfg_.selectedDisplayId : displays_.activeDisplayId;
        if (did.empty() || did == "vdd") {
          showToast("当前显示器暂不支持旋转方向");
          return;
        }
        auto ov = cfg_.overrideForDisplay(did);
        int curW = lastVideoW_ > 0 ? lastVideoW_ : (ov.width > 0 ? ov.width : 1920);
        int curH = lastVideoH_ > 0 ? lastVideoH_ : (ov.height > 0 ? ov.height : 1080);
        bool wantPortrait = (curW >= curH);
        int nw = 0, nh = 0;
        stream::computeRotatedStreamDimensions(curW, curH, wantPortrait, nw, nh);
        if (ov.followWindow && !fullscreen_ && !isFloating_ && mainWin_) {
          if (isMaximized_) gtk_window_unmaximize(GTK_WINDOW(mainWin_));
          int workW = 1920, workH = 1080;
          queryMonitorWorkArea(workW, workH);
          int snapW = canvasW_ > 0 ? canvasW_ : normalW_;
          int snapH = canvasH_ > 0 ? canvasH_ : normalH_;
          stream::computeSnapClientSizeForHostStream(
              snapW, snapH, nw, nh, nw, nh,
              std::max(320, workW - 40), std::max(240, workH - 80), snapW, snapH);
          gtk_window_resize(GTK_WINDOW(mainWin_), snapW, snapH);
          const int scale = std::max(1, gtk_widget_get_scale_factor(mainWin_));
          uint32_t reqW = static_cast<uint32_t>(std::clamp((snapW * scale) & ~1, 320, 7680));
          uint32_t reqH = static_cast<uint32_t>(std::clamp((snapH * scale) & ~1, 240, 4320));
          lastRequestedDynW_ = reqW;
          lastRequestedDynH_ = reqH;
          streamClient_.sendSelectDisplay(did, static_cast<int>(reqW), static_cast<int>(reqH), ov.scalePercent, true);
        } else {
          cfg_.setDisplayOverride(did, nw, nh, ov.scalePercent, false);
          streamClient_.sendSelectDisplay(did, nw, nh, ov.scalePercent, false);
          ctrlClient_.sendSaveStreamDisplay(cfg_, fullscreen_);
        }
        refreshHudSnapshot();
        return;
      }
      int curW = cfg_.width > 0 ? cfg_.width : lastVideoW_;
      int curH = cfg_.height > 0 ? cfg_.height : lastVideoH_;
      bool wantPortrait = (curW >= curH);
      int nw = 0, nh = 0;
      stream::computeRotatedStreamDimensions(curW, curH, wantPortrait, nw, nh);
      cfg_.width = nw;
      cfg_.height = nh;
      beginAdaptingResolution(8000);
      pushVideoConfigToRemote(true);
      refreshHudSnapshot();
      queueCanvasRedraw();
    };
    cb.onSendSpecialAction = [this](uint8_t act) {
      if (!viewOnly_) streamClient_.sendSpecialAction(act);
    };
    cb.onSendMacShortcut = [this](const std::string& which) {
      if (viewOnly_) return;
      if (which == "cmd") {
        streamClient_.sendSpecialAction(stream::SPECIAL_WIN_TAP);
      } else if (which == "cmd_tab") {
        streamClient_.sendKeyEvent(0x5B, true, true);
        streamClient_.sendKeyEvent(0x0F, true, false);
        streamClient_.sendKeyEvent(0x0F, false, false);
        streamClient_.sendKeyEvent(0x5B, false, true);
      } else if (which == "spotlight") {
        streamClient_.sendKeyEvent(0x5B, true, true);
        streamClient_.sendKeyEvent(0x39, true, false);
        streamClient_.sendKeyEvent(0x39, false, false);
        streamClient_.sendKeyEvent(0x5B, false, true);
      }
    };
    cb.onSyncClipboardNow = [this]() { pushLocalClipboard(true); };
    cb.onToggleAndroidKeepUnlocked = [this](bool en) {
      cfg_.androidKeepUnlocked = en;
      streamClient_.sendSpecialAction(en ? stream::SPECIAL_ANDROID_KEEP_UNLOCKED_ON : stream::SPECIAL_ANDROID_KEEP_UNLOCKED_OFF);
      ctrlClient_.sendSaveStreamDisplay(cfg_, fullscreen_);
      refreshHudSnapshot();
    };
    cb.onToggleAndroidDimScreen = [this](bool en) {
      cfg_.androidDimScreen = en;
      streamClient_.sendSpecialAction(en ? stream::SPECIAL_ANDROID_DIM_SCREEN_ON : stream::SPECIAL_ANDROID_DIM_SCREEN_OFF);
      ctrlClient_.sendSaveStreamDisplay(cfg_, fullscreen_);
      refreshHudSnapshot();
    };
    cb.onToggleAndroidBottomNav = [this](bool en) {
      const int prevNavH = androidBottomNavHeightPx();
      cfg_.androidBottomNav = en;
      syncAndroidBottomNavWindowLayout(prevNavH, false);
      ctrlClient_.sendSaveStreamDisplay(cfg_, fullscreen_);
      refreshHudSnapshot();
      queueCanvasRedraw();
    };
    cb.onOpenFileTransfer = [this]() { ctrlClient_.sendOpenFileTransfer(); };
    cb.onSetVirtualDisplay = [this](bool en) {
      cfg_.useVirtualDisplay = en;
      if (en) {
        cfg_.selectedDisplayId = "vdd";
      } else {
        cfg_.privacyScreen = false;
        if (cfg_.selectedDisplayId == "vdd") cfg_.selectedDisplayId.clear();
      }
      beginAdaptingResolution(8000);
      pushVideoConfigToRemote(true);
      if (!cfg_.selectedDisplayId.empty()) {
        auto ov = cfg_.overrideForDisplay(cfg_.selectedDisplayId);
        if (ov.followWindow) {
          uint32_t vw = 1920, vh = 1080;
          computeCurrentViewportDims(vw, vh);
          lastRequestedDynW_ = vw;
          lastRequestedDynH_ = vh;
          streamClient_.sendSelectDisplay(cfg_.selectedDisplayId, static_cast<int>(vw), static_cast<int>(vh), ov.scalePercent, true);
        } else {
          streamClient_.sendSelectDisplay(cfg_.selectedDisplayId, ov.width, ov.height, ov.scalePercent, false);
        }
      }
      refreshHudSnapshot();
    };
    cb.onSelectDisplay = [this](const std::string& did) {
      cfg_.selectedDisplayId = did;
      cfg_.useVirtualDisplay = (did == "vdd");
      if (!cfg_.useVirtualDisplay) cfg_.privacyScreen = false;
      auto ov = cfg_.overrideForDisplay(did);
      beginAdaptingResolution(8000);
      if (ov.followWindow) {
        uint32_t vw = 1920, vh = 1080;
        computeCurrentViewportDims(vw, vh);
        lastRequestedDynW_ = vw;
        lastRequestedDynH_ = vh;
        streamClient_.sendSelectDisplay(did, static_cast<int>(vw), static_cast<int>(vh), ov.scalePercent, true);
      } else {
        streamClient_.sendSelectDisplay(did, ov.width, ov.height, ov.scalePercent, false);
      }
      pushVideoConfigToRemote(true);
      refreshHudSnapshot();
    };
    cb.onSetResolution = [this](int w, int h) {
      std::string did = !cfg_.selectedDisplayId.empty() ? cfg_.selectedDisplayId : displays_.activeDisplayId;
      if (isActiveDisplayPhysical() && !did.empty()) {
        auto ov = cfg_.overrideForDisplay(did);
        const bool follow = (w < 0 || h < 0);
        cfg_.setDisplayOverride(did, follow ? 0 : w, follow ? 0 : h, ov.scalePercent, follow);
        if (follow) {
          uint32_t vw = 1920, vh = 1080;
          computeCurrentViewportDims(vw, vh);
          lastRequestedDynW_ = vw;
          lastRequestedDynH_ = vh;
          streamClient_.sendSelectDisplay(did, static_cast<int>(vw), static_cast<int>(vh), ov.scalePercent, true);
        } else {
          lastRequestedDynW_ = 0;
          lastRequestedDynH_ = 0;
          streamClient_.sendSelectDisplay(did, w, h, ov.scalePercent, false);
        }
        ctrlClient_.sendSaveStreamDisplay(cfg_, fullscreen_);
      } else {
        cfg_.width = w;
        cfg_.height = h;
        beginAdaptingResolution(8000);
        pushVideoConfigToRemote(true);
      }
      refreshHudSnapshot();
    };
    cb.onSetAndroidResolutionMode = [this](const std::string& mode) {
      cfg_.androidResolutionMode = stream::normalizeAndroidResolutionMode(mode);
      beginAdaptingResolution(8000);
      pushVideoConfigToRemote(true);
      refreshHudSnapshot();
    };
    cb.onSetLinuxScaleMode = [this](const std::string& mode) {
      cfg_.linuxScaleMode = stream::normalizeLinuxScaleMode(mode);
      beginAdaptingResolution(8000);
      pushVideoConfigToRemote(true);
      refreshHudSnapshot();
    };
    cb.onSetScalePercent = [this](int sc) {
      std::string did = !cfg_.selectedDisplayId.empty() ? cfg_.selectedDisplayId : displays_.activeDisplayId;
      if (isActiveDisplayPhysical() && !did.empty()) {
        auto ov = cfg_.overrideForDisplay(did);
        cfg_.setDisplayOverride(did, ov.width, ov.height, sc, ov.followWindow);
        if (ov.followWindow) {
          uint32_t vw = 1920, vh = 1080;
          computeCurrentViewportDims(vw, vh);
          lastRequestedDynW_ = vw;
          lastRequestedDynH_ = vh;
          streamClient_.sendSelectDisplay(did, static_cast<int>(vw), static_cast<int>(vh), sc, true);
        } else {
          streamClient_.sendSelectDisplay(did, ov.width, ov.height, sc, false);
        }
        ctrlClient_.sendSaveStreamDisplay(cfg_, fullscreen_);
      } else {
        cfg_.scalePercent = sc;
        pushVideoConfigToRemote(true);
      }
      refreshHudSnapshot();
    };
    cb.onSetStreamFps = [this](int fps) {
      cfg_.streamFps = std::clamp(fps, 15, 120);
      pushVideoConfigToRemote(true);
      refreshHudSnapshot();
    };
    cb.onSetTargetBitrateMbps = [this](int mbps) {
      cfg_.targetBitrateMbps = std::clamp(mbps, 0, 200);
      pushVideoConfigToRemote(true);
      refreshHudSnapshot();
    };
    cb.onSetPreferHevc = [this](bool hevc) {
      cfg_.preferHevc = hevc;
      pushVideoConfigToRemote(true);
      refreshHudSnapshot();
    };
    cb.onSetVideoEncoder = [this](const std::string& enc) {
      cfg_.videoEncoder = normalizeViewerVideoEncoder(enc);
      streamClient_.sendSetVideoEncoder(cfg_.videoEncoder);
      ctrlClient_.sendSaveStreamDisplay(cfg_, fullscreen_);
      refreshHudSnapshot();
    };
    cb.onSetRequireAuth = [this](bool en) {
      ctrlClient_.sendSetRequireAuth(en);
    };
    cb.onSetPrivacyScreen = [this](bool en) {
      if (!cfg_.useVirtualDisplay) return;
      cfg_.privacyScreen = en;
      if (en) cfg_.selectedDisplayId = "vdd";
      pushVideoConfigToRemote(true);
      refreshHudSnapshot();
    };
    cb.onSetLockOnDisconnect = [this](bool en) {
      cfg_.lockOnDisconnect = en;
      pushVideoConfigToRemote(true);
      refreshHudSnapshot();
    };
    cb.onQuickSwitchTransport = [this](const std::string& kind, const std::string& addr, bool relayDisabled) {
      if (relayDisabled || hud_fmt::isTargetRouteRelayDisabled(telemetry_, kind, addr)) {
        showToast("当前节点仅提供 P2P 协助，暂不提供中继服务");
        return;
      }
      ctrlClient_.sendSwitchRoute(kind, addr);
      showToast("正在切换传输线路…");
    };
    cb.onReconnectSession = [this]() {
      hudPanel_.close();
      ctrlClient_.sendReconnectSession();
      showToast("正在重新连接会话…");
    };
    cb.onSwitchRoute = [this](const std::string& kind, const std::string& addr) {
      ctrlClient_.sendSwitchRoute(kind, addr);
      showToast("正在切换线路…");
    };
    cb.onApplyNetworkConfig = [this](const DesktopControlClient::NetworkConfigUpdate& u) {
      if (u.hasAutoSwitchRelay) cfg_.autoSwitchRelay = u.autoSwitchRelay;
      if (u.hasIdlePrewarmMode) cfg_.idlePrewarmMode = u.idlePrewarmMode;
      if (u.hasPunchStrength) cfg_.punchStrength = u.punchStrength;
      if (u.hasTransportMode) cfg_.transportMode = u.transportMode;
      if (u.hasRelayPoolIds) cfg_.relayPoolIds = u.relayPoolIds;
      ctrlClient_.sendApplyNetworkConfig(u);
      if (u.reconnectNow) {
        hudPanel_.close();
        showToast("已应用网络配置，正在重连…");
      } else {
        refreshHudSnapshot();
      }
    };
    cb.onSetPortForwards = [this](const std::vector<PortForwardRule>& rules) {
      cfg_.portForwards = rules;
      telemetry_.portForwards = rules;
      telemetry_.hasPortForwards = true;
      ctrlClient_.sendSetPortForwards(rules);
      refreshHudSnapshot();
    };
    cb.onSetInterceptSystemKeys = [this](bool en) {
      cfg_.interceptSystemKeys = en;
      interceptPaused_ = false;
      updateShortcutInterceptState();
      ctrlClient_.sendSaveStreamDisplay(cfg_, fullscreen_);
      refreshHudSnapshot();
      queueCanvasRedraw();
    };
    cb.onResumeIntercept = [this]() {
      interceptPaused_ = false;
      updateShortcutInterceptState();
      refreshHudSnapshot();
      queueCanvasRedraw();
    };
    cb.onSetShowStatsHud = [this](bool en) {
      showStatsHud_ = en;
      refreshHudSnapshot();
      queueCanvasRedraw();
    };
    cb.onSetMuteWhenUnfocused = [this](bool en) {
      cfg_.muteWhenUnfocused = en;
      syncLocalAudioMuteState();
      ctrlClient_.sendSaveStreamDisplay(cfg_, fullscreen_);
      refreshHudSnapshot();
    };
    cb.onSetRedirectClipboard = [this](bool en) {
      const bool prev = cfg_.redirectClipboard;
      cfg_.redirectClipboard = en;
      if (en && !prev && clipboard_) {
        // Seed baseline on false -> true so text copied while disabled is not pushed immediately.
        if (gchar* txt = gtk_clipboard_wait_for_text(clipboard_)) {
          lastSyncedLocalClipKey_ = stream::normalizeClipboardLf(txt);
          g_free(txt);
        }
      }
      ctrlClient_.sendSaveStreamDisplay(cfg_, fullscreen_);
      refreshHudSnapshot();
    };
    cb.onSetBlockHostInput = [this](bool en) {
      cfg_.blockHostInput = en;
      pushVideoConfigToRemote(true);
      refreshHudSnapshot();
    };
    cb.onWaitModalCancel = [this]() { shutdownInternal(true); };
    cb.onWaitModalRetry = [this]() {
      sessionEnded_ = false;
      hostUpdating_ = false;
      awaitingConsent_ = false;
      autoRetryPaused_ = false;
      reconnecting_ = true;
      const int64_t now = nowMs();
      if (waitStartMs_ == 0) waitStartMs_ = now;
      lastAutoRetryMs_ = now;
      autoRetryIntervalMs_ = 10000;
      hudPanel_.showWaitModal(
          WaitModalMode::Reconnecting, "自动重连中",
          "正在重新建立连接",
          "正在尝试恢复与 " + (!cfg_.profileName.empty() ? cfg_.profileName : cfg_.host) + " 的串流通道…",
          "立即重试", "已等待 " + hud_fmt::formatElapsedMmSs((now - waitStartMs_) / 1000), false, true);
      if (cfg_.transportMode == "DIRECT_TCP") {
        startStreamConnection();
      } else {
        ctrlClient_.sendRetryReconnect();
      }
      queueCanvasRedraw();
    };
    return cb;
  }

  // ---------- Canvas Overlay Geometry (Floating Orb / Android IME Orb / Mic Orb / Bottom Nav) ----------

  bool isExpandedCapsuleMode() const {
    return false;
  }

  RectD computeCapsuleRect(int w, int h) const {
    const double marginR = 8.0, marginV = 8.0;
    const double capW = 42.0;
    const double capH = 42.0;
    const double x = std::max(marginR, static_cast<double>(w) - capW - marginR);
    const double minY = marginV;
    const double maxY = std::max(minY, static_cast<double>(h) - capH - marginV - androidBottomNavHeightPx());
    const double y = minY + (maxY - minY) * std::clamp(capsuleFraction_, 0.0, 1.0);
    return {x, y, capW, capH};
  }

  bool shouldShowAndroidImeOrb() const {
    return cfg_.isAndroidHost() && remoteCaret_.imeShown &&
           streamClient_.isConnected() && hasVideoInfo_ &&
           !viewOnly_ && !hudPanel_.isOpen() && !hudPanel_.isWaitModalVisible() && !isFloating_;
  }

  bool shouldShowMicFloatingOrb() const {
    return cfg_.supportsStreamMicrophone() && cfg_.showMicFloatingButton &&
           streamClient_.isConnected() && hasVideoInfo_ &&
           !viewOnly_ && !hudPanel_.isOpen() && !hudPanel_.isWaitModalVisible() && !isFloating_;
  }

  RectD computeAndroidImeOrbRect(int w, int h, const RectD& cap) const {
    const double sz = 42.0, gap = 8.0, marginR = 8.0, marginV = 8.0;
    const double x = std::max(marginR, static_cast<double>(w) - sz - marginR);
    const double minY = marginV;
    const double maxY = std::max(minY, static_cast<double>(h) - sz - marginV - androidBottomNavHeightPx());
    double y = cap.y + cap.h + gap;
    if (y > maxY) y = std::clamp(cap.y - gap - sz, minY, maxY);
    return {x, y, sz, sz};
  }

  RectD computeAndroidNavRect(int w, int h) const {
    const int navH = androidBottomNavHeightPx();
    if (navH <= 0) return {};
    auto fit = computeVideoFitRect(w, h);
    return {static_cast<double>(fit.x), static_cast<double>(fit.y + fit.h), static_cast<double>(fit.w), static_cast<double>(navH)};
  }

  void queueCanvasRedraw() {
    if (isFloating_ && pipCanvas_) {
      gtk_widget_queue_draw(pipCanvas_);
    } else if (canvasArea_) {
      gtk_widget_queue_draw(canvasArea_);
    }
  }

  // ---------- Main Canvas Rendering ----------

  static gboolean onCanvasDraw(GtkWidget* w, cairo_t* cr, gpointer data) {
    static_cast<RemoteViewerApp*>(data)->drawMainCanvas(w, cr);
    return FALSE;
  }

  void drawMainCanvas(GtkWidget* w, cairo_t* cr) {
    const int cw = gtk_widget_get_allocated_width(w);
    const int ch = gtk_widget_get_allocated_height(w);
    canvasW_ = cw;
    canvasH_ = ch;

    const bool clipRounded = roundedCorners_ && cw > 24 && ch > 24;
    if (clipRounded) {
      cairo_save(cr);
      drawBottomRoundedRectPath(cr, 0.0, 0.0, static_cast<double>(cw), static_cast<double>(ch), kViewerCornerRadius);
      cairo_clip(cr);
    }

    // 1. Black letterbox background + 2. Decoded video frame (Aspect-Fit)
    auto fit = computeVideoFitRect(cw, ch);
    const bool hasVideo = !uiFrame_.bgr0.empty() && uiFrame_.width > 0 && uiFrame_.height > 0 && fit.w > 0 && fit.h > 0;
    if (!hasVideo) {
      cairo_set_source_rgb(cr, 0.04, 0.04, 0.05);
      cairo_paint(cr);
    } else {
      // Paint only uncovered letterbox strips outside fit (and Android nav bar) so
      // bottom rounded corners are never double-painted with dark anti-aliased fringe.
      const int navH = androidBottomNavHeightPx();
      const int centerBottom = fit.y + fit.h + navH;
      cairo_set_source_rgb(cr, 0.04, 0.04, 0.05);
      if (fit.y > 0) {
        cairo_rectangle(cr, 0, 0, cw, fit.y);
        cairo_fill(cr);
      }
      if (fit.x > 0) {
        cairo_rectangle(cr, 0, fit.y, fit.x, std::max(0, ch - fit.y));
        cairo_fill(cr);
      }
      if (fit.x + fit.w < cw) {
        cairo_rectangle(cr, fit.x + fit.w, fit.y, cw - (fit.x + fit.w), std::max(0, ch - fit.y));
        cairo_fill(cr);
      }
      if (centerBottom < ch) {
        cairo_rectangle(cr, fit.x, centerBottom, fit.w, ch - centerBottom);
        cairo_fill(cr);
      }

      cairo_surface_t* img = cairo_image_surface_create_for_data(
          uiFrame_.bgr0.data(), CAIRO_FORMAT_RGB24, uiFrame_.width, uiFrame_.height, uiFrame_.stride);
      if (cairo_surface_status(img) == CAIRO_STATUS_SUCCESS) {
        const int devScale = std::max(1, gtk_widget_get_scale_factor(w));
        const bool is1to1 = (fit.w * devScale == uiFrame_.width && fit.h * devScale == uiFrame_.height);
        cairo_save(cr);
        cairo_rectangle(cr, fit.x, fit.y, fit.w, fit.h);
        cairo_clip(cr);
        cairo_translate(cr, fit.x, fit.y);
        cairo_scale(cr, static_cast<double>(fit.w) / uiFrame_.width, static_cast<double>(fit.h) / uiFrame_.height);
        cairo_set_source_surface(cr, img, 0.0, 0.0);
        cairo_pattern_set_filter(cairo_get_source(cr), is1to1 ? CAIRO_FILTER_NEAREST : CAIRO_FILTER_FAST);
        cairo_paint(cr);
        cairo_restore(cr);
      }
      cairo_surface_destroy(img);
    }

    // 3. Software cursor fallback (only if native GdkCursor creation failed)
    if (!nativeCursorApplied_ && curCursorVisible_ && !curCursorRgba_.empty() &&
        curCursorW_ > 0 && curCursorH_ > 0 && lastVideoW_ > 0 && lastVideoH_ > 0) {
      std::vector<uint8_t> argb;
      convertOrScaleRgbaToCairoArgb32(curCursorRgba_.data(), curCursorW_, curCursorH_, curCursorW_, curCursorH_, argb);
      cairo_surface_t* csurf = cairo_image_surface_create_for_data(
          argb.data(), CAIRO_FORMAT_ARGB32, curCursorW_, curCursorH_, curCursorW_ * 4);
      const double sx = static_cast<double>(fit.w) / static_cast<double>(lastVideoW_);
      const double sy = static_cast<double>(fit.h) / static_cast<double>(lastVideoH_);
      const double cx = fit.x + curCursorX_ * sx - curCursorHotX_ * sx;
      const double cy = fit.y + curCursorY_ * sy - curCursorHotY_ * sy;
      cairo_save(cr);
      cairo_translate(cr, cx, cy);
      cairo_scale(cr, sx, sy);
      cairo_set_source_surface(cr, csurf, 0.0, 0.0);
      cairo_paint(cr);
      cairo_restore(cr);
      cairo_surface_destroy(csurf);
    }

    // 4. Top-left transparent monospace network HUD
    if (showStatsHud_ && !hudPanel_.isWaitModalVisible()) {
      drawTopLeftStatsHud(cr);
    }

    // 5. Local IME preedit composition pill (Android host)
    if (!imePreedit_.empty()) {
      drawImePreeditPill(cr, cw, ch, fit);
    }

    // 6. Right floating orb / status capsule & Android IME orb
    if (!hudPanel_.isOpen() && !hudPanel_.isWaitModalVisible()) {
      drawRightFloatingOrbs(cr, cw, ch);
    }

    // 7. Android bottom 40px 3-button navigation bar
    if (androidBottomNavHeightPx() > 0) {
      drawAndroidBottomNav(cr, cw, ch);
    }

    if (clipRounded) {
      cairo_restore(cr);
    }
  }

  void drawOutlinedMonoText(cairo_t* cr, PangoLayout* layout, const std::string& text, double x, double y,
                            double r, double g, double b) {
    pango_layout_set_text(layout, text.c_str(), static_cast<int>(text.size()));
    static const double kCardOffsets[4][2] = {{-1, 0}, {1, 0}, {0, -1}, {0, 1}};
    static const double kDiagOffsets[4][2] = {{-1, -1}, {1, -1}, {-1, 1}, {1, 1}};
    cairo_set_source_rgba(cr, 9.0 / 255.0, 9.0 / 255.0, 11.0 / 255.0, 0.56);
    for (const auto& o : kCardOffsets) {
      cairo_move_to(cr, x + o[0], y + o[1]);
      pango_cairo_show_layout(cr, layout);
    }
    cairo_set_source_rgba(cr, 9.0 / 255.0, 9.0 / 255.0, 11.0 / 255.0, 0.22);
    for (const auto& o : kDiagOffsets) {
      cairo_move_to(cr, x + o[0], y + o[1]);
      pango_cairo_show_layout(cr, layout);
    }
    cairo_set_source_rgba(cr, r, g, b, 0.96);
    cairo_move_to(cr, x, y);
    pango_cairo_show_layout(cr, layout);
  }

  void drawTopLeftStatsHud(cairo_t* cr) {
    auto lines = hud_fmt::buildNetworkHudLines(
        cfg_, telemetry_,
        lastVideoW_ > 0 ? lastVideoW_ : static_cast<int>(videoInfo_.streamWidth),
        lastVideoH_ > 0 ? lastVideoH_ : static_cast<int>(videoInfo_.streamHeight),
        std::max<int64_t>(0, (nowMs() - sessionStartMs_) / 1000),
        streamFpsNow_, streamRxMbps_, streamCodecTag_, networkLabel_);

    if (lines.empty()) return;

    const int scale = canvasArea_ ? std::max(1, gtk_widget_get_scale_factor(canvasArea_)) : 1;
    std::string key;
    key.reserve(256);
    for (const auto& ln : lines) {
      key.append(ln.text);
      key.push_back('|');
      key.push_back(ln.isAlert ? 'A' : (ln.isWarning ? 'W' : 'N'));
      key.push_back('\n');
    }

    if (!hudCacheSurf_ || key != hudCacheKey_ || scale != hudCacheScale_) {
      if (hudCacheSurf_) {
        cairo_surface_destroy(hudCacheSurf_);
        hudCacheSurf_ = nullptr;
      }
      PangoLayout* measureLayout = pango_cairo_create_layout(cr);
      PangoFontDescription* desc = pango_font_description_from_string("JetBrains Mono, DejaVu Sans Mono, Noto Sans CJK SC 9.5");
      pango_layout_set_font_description(measureLayout, desc);
      int maxW = 120;
      for (const auto& ln : lines) {
        pango_layout_set_text(measureLayout, ln.text.c_str(), static_cast<int>(ln.text.size()));
        int tw = 0, th = 0;
        pango_layout_get_pixel_size(measureLayout, &tw, &th);
        if (tw > maxW) maxW = tw;
      }
      g_object_unref(measureLayout);

      const int surfW = maxW + 24;
      const int surfH = static_cast<int>(lines.size()) * 17 + 16;
      hudCacheSurf_ = cairo_image_surface_create(CAIRO_FORMAT_ARGB32, surfW * scale, surfH * scale);
      cairo_surface_set_device_scale(hudCacheSurf_, scale, scale);
      cairo_t* hcr = cairo_create(hudCacheSurf_);
      PangoLayout* layout = pango_cairo_create_layout(hcr);
      pango_layout_set_font_description(layout, desc);

      double y = 8.0;
      for (const auto& ln : lines) {
        double r = 250.0 / 255.0, g = 250.0 / 255.0, b = 250.0 / 255.0;
        if (ln.isAlert) { r = 239.0 / 255.0; g = 68.0 / 255.0; b = 68.0 / 255.0; }
        else if (ln.isWarning) { r = 245.0 / 255.0; g = 158.0 / 255.0; b = 11.0 / 255.0; }
        drawOutlinedMonoText(hcr, layout, ln.text, 10.0, y, r, g, b);
        y += 17.0;
      }
      pango_font_description_free(desc);
      g_object_unref(layout);
      cairo_destroy(hcr);
      hudCacheKey_ = std::move(key);
      hudCacheScale_ = scale;
    }

    if (hudCacheSurf_) {
      cairo_save(cr);
      cairo_set_source_surface(cr, hudCacheSurf_, 0.0, 0.0);
      cairo_paint(cr);
      cairo_restore(cr);
    }
  }

  void drawOrbSoftShadow(cairo_t* cr, double cx, double cy, double rVisual) {
    const double rOuter = rVisual + 4.0;
    const double rimStop = std::clamp((rVisual - 0.5) / rOuter, 0.1, 0.95);
    cairo_pattern_t* pat = cairo_pattern_create_radial(cx, cy, 0.0, cx, cy, rOuter);
    cairo_pattern_add_color_stop_rgba(pat, 0.0, 0.0, 0.0, 0.0, 0.0);
    cairo_pattern_add_color_stop_rgba(pat, rimStop, 0.0, 0.0, 0.0, 0.21);
    cairo_pattern_add_color_stop_rgba(pat, 1.0, 0.0, 0.0, 0.0, 0.0);
    cairo_save(cr);
    cairo_new_path(cr);
    cairo_arc(cr, cx, cy, rOuter, 0.0, 2.0 * 3.14159265358979323846);
    cairo_set_source(cr, pat);
    cairo_fill(cr);
    cairo_restore(cr);
    cairo_pattern_destroy(pat);
  }

  void drawRightFloatingOrbs(cairo_t* cr, int cw, int ch) {
    const RectD cap = computeCapsuleRect(cw, ch);
    {
      const double cx = cap.x + cap.w * 0.5;
      const double cy = cap.y + cap.h * 0.5;
      const double r = cap.w * 0.5;
      drawOrbSoftShadow(cr, cx, cy, r);

      cairo_new_path(cr);
      cairo_arc(cr, cx, cy, r - 0.5, 0.0, 2.0 * 3.14159265358979323846);
      if (hoverCapsule_) {
        cairo_set_source_rgba(cr, 76.0 / 255.0, 76.0 / 255.0, 86.0 / 255.0, 0.82);
      } else {
        cairo_set_source_rgba(cr, 60.0 / 255.0, 60.0 / 255.0, 68.0 / 255.0, 0.58);
      }
      cairo_fill_preserve(cr);

      const bool isWarn = !sessionEnded_ && (!streamClient_.isConnected() || !hasVideoInfo_ || isAdaptingResolution_ || interceptPaused_ || hostUpdating_);
      if (sessionEnded_) {
        cairo_set_source_rgba(cr, 239.0 / 255.0, 68.0 / 255.0, 68.0 / 255.0, hoverCapsule_ ? 0.92 : 0.75);
      } else if (isWarn) {
        cairo_set_source_rgba(cr, 245.0 / 255.0, 158.0 / 255.0, 11.0 / 255.0, hoverCapsule_ ? 0.90 : 0.72);
      } else {
        cairo_set_source_rgba(cr, 1.0, 1.0, 1.0, hoverCapsule_ ? 0.44 : 0.26);
      }
      cairo_set_line_width(cr, 1.0);
      cairo_stroke(cr);

      double ir = 244.0 / 255.0, ig = 244.0 / 255.0, ib = 245.0 / 255.0, ia = 1.0;
      if (sessionEnded_) { ir = 239.0 / 255.0; ig = 68.0 / 255.0; ib = 68.0 / 255.0; }
      else if (isWarn) { ir = 245.0 / 255.0; ig = 158.0 / 255.0; ib = 11.0 / 255.0; }
      svg_cairo::drawSvgIcon(cr, kSvgIconControlPanel, cx - 10.5, cy - 10.5, 21.0, ir, ig, ib, ia);
    }

    if (shouldShowAndroidImeOrb()) {
      const RectD imeRc = computeAndroidImeOrbRect(cw, ch, cap);
      const double cx = imeRc.x + imeRc.w * 0.5;
      const double cy = imeRc.y + imeRc.h * 0.5;
      const double r = imeRc.w * 0.5;
      drawOrbSoftShadow(cr, cx, cy, r);
      cairo_new_path(cr);
      cairo_arc(cr, cx, cy, r - 0.5, 0.0, 2.0 * 3.14159265358979323846);
      cairo_set_source_rgba(cr, hoverImeOrb_ ? 76.0 / 255.0 : 60.0 / 255.0,
                            hoverImeOrb_ ? 76.0 / 255.0 : 60.0 / 255.0,
                            hoverImeOrb_ ? 86.0 / 255.0 : 68.0 / 255.0,
                            hoverImeOrb_ ? 0.82 : 0.58);
      cairo_fill_preserve(cr);
      cairo_set_source_rgba(cr, 1.0, 1.0, 1.0, hoverImeOrb_ ? 0.44 : 0.26);
      cairo_set_line_width(cr, 1.0);
      cairo_stroke(cr);
      svg_cairo::drawSvgIcon(cr, kSvgIconKeyboard, cx - 10.5, cy - 10.5, 21.0, 244.0 / 255.0, 244.0 / 255.0, 245.0 / 255.0, 1.0);
    }

    if (shouldShowMicFloatingOrb()) {
      const RectD micRc = computeAndroidImeOrbRect(cw, ch, cap);
      const double cx = micRc.x + micRc.w * 0.5;
      const double cy = micRc.y + micRc.h * 0.5;
      const double r = micRc.w * 0.5;
      const double ringStroke = 2.4;
      const double rFill = r - 0.5;
      const double rRing = r - ringStroke * 0.5;
      const bool streaming = (micCapture_ != nullptr);
      const bool waiting = (!streaming && micTimerId_ != 0);

      drawOrbSoftShadow(cr, cx, cy, r);
      cairo_new_path(cr);
      cairo_arc(cr, cx, cy, rFill, 0.0, 2.0 * 3.14159265358979323846);
      cairo_set_source_rgba(cr,
                            hoverMicOrb_ ? 76.0 / 255.0 : 60.0 / 255.0,
                            hoverMicOrb_ ? 76.0 / 255.0 : 60.0 / 255.0,
                            hoverMicOrb_ ? 86.0 / 255.0 : 68.0 / 255.0,
                            hoverMicOrb_ ? 0.82 : 0.58);
      cairo_fill(cr);

      cairo_new_path(cr);
      cairo_arc(cr, cx, cy, rRing, 0.0, 2.0 * 3.14159265358979323846);
      const double bdAlpha = streaming ? (hoverMicOrb_ ? 0.34 : 0.20) : (hoverMicOrb_ ? 0.44 : 0.26);
      cairo_set_source_rgba(cr, 1.0, 1.0, 1.0, bdAlpha);
      cairo_set_line_width(cr, 1.0);
      cairo_stroke(cr);

      const double level = streaming ? std::clamp(static_cast<double>(micSmoothedLevel_), 0.0, 1.0) : 0.0;
      if (streaming && level > 0.004) {
        constexpr double kPi = 3.14159265358979323846;
        const double startAngle = kPi * 0.5;
        const double endAngle = startAngle + level * 2.0 * kPi;
        cairo_save(cr);
        cairo_new_path(cr);
        cairo_arc(cr, cx, cy, rRing, startAngle, endAngle);
        cairo_set_source_rgba(cr, 52.0 / 255.0, 199.0 / 255.0, 89.0 / 255.0, 1.0);
        cairo_set_line_width(cr, ringStroke);
        cairo_set_line_cap(cr, CAIRO_LINE_CAP_ROUND);
        cairo_stroke(cr);
        cairo_restore(cr);
      }

      if (streaming) {
        svg_cairo::drawSvgIcon(cr, kSvgIconMicOn, cx - 10.5, cy - 10.5, 21.0,
                               52.0 / 255.0, 199.0 / 255.0, 89.0 / 255.0, 1.0);
      } else if (waiting) {
        svg_cairo::drawSvgIcon(cr, kSvgIconMicOn, cx - 10.5, cy - 10.5, 21.0,
                               245.0 / 255.0, 158.0 / 255.0, 11.0 / 255.0, 1.0);
      } else {
        svg_cairo::drawSvgIcon(cr, kSvgIconMicOff, cx - 10.5, cy - 10.5, 21.0,
                               244.0 / 255.0, 244.0 / 255.0, 245.0 / 255.0, 1.0);
      }
    }
  }

  void drawAndroidBottomNav(cairo_t* cr, int cw, int ch) {
    const RectD nav = computeAndroidNavRect(cw, ch);
    if (nav.w <= 0 || nav.h <= 0) return;
    if (cfg_.lightTheme) {
      cairo_set_source_rgb(cr, 248.0 / 255.0, 249.0 / 255.0, 251.0 / 255.0);
    } else {
      cairo_set_source_rgb(cr, 22.0 / 255.0, 24.0 / 255.0, 30.0 / 255.0);
    }
    cairo_rectangle(cr, nav.x, nav.y, nav.w, nav.h);
    cairo_fill(cr);

    cairo_set_source_rgba(cr, cfg_.lightTheme ? 0.85 : 0.22, cfg_.lightTheme ? 0.87 : 0.24, cfg_.lightTheme ? 0.90 : 0.28, 1.0);
    cairo_rectangle(cr, nav.x, nav.y, nav.w, 1.0);
    cairo_fill(cr);

    const SvgStrokeIconSpec* icons[3] = {&kSvgIconAndroidNavRecents, &kSvgIconAndroidNavHome, &kSvgIconAndroidNavBack};
    const double segW = nav.w / 3.0;
    const double alpha = viewOnly_ ? 0.35 : 0.90;
    const double col = cfg_.lightTheme ? 0.15 : 0.92;
    for (int i = 0; i < 3; ++i) {
      const double ix = nav.x + segW * i + (segW - 18.0) * 0.5;
      const double iy = nav.y + (nav.h - 18.0) * 0.5;
      svg_cairo::drawSvgIcon(cr, *icons[i], ix, iy, 18.0, col, col, col, alpha);
    }
  }

  void drawImePreeditPill(cairo_t* cr, int cw, int ch, const stream::AspectFitRect& fit) {
    PangoLayout* layout = pango_cairo_create_layout(cr);
    PangoFontDescription* desc = pango_font_description_from_string("Noto Sans CJK SC 11");
    pango_layout_set_font_description(layout, desc);
    pango_layout_set_text(layout, imePreedit_.c_str(), static_cast<int>(imePreedit_.size()));
    int tw = 0, th = 0;
    pango_layout_get_pixel_size(layout, &tw, &th);

    const double pillH = 32.0;
    const double pillW = std::clamp(static_cast<double>(tw) + 28.0, 56.0, std::max(80.0, cw - 20.0));
    double px = fit.x + 12.0;
    double py = std::max(12.0, static_cast<double>(fit.y + fit.h) - 60.0);
    if (remoteCaret_.valid && lastVideoW_ > 0 && lastVideoH_ > 0) {
      int cx = 0, topY = 0, botY = 0;
      stream::mapStreamCaretToClient(remoteCaret_.x, remoteCaret_.y, remoteCaret_.height, fit,
                                     static_cast<uint32_t>(lastVideoW_), static_cast<uint32_t>(lastVideoH_),
                                     cx, topY, botY);
      px = std::clamp(static_cast<double>(cx), 10.0, std::max(10.0, cw - pillW - 10.0));
      py = (botY + 12 + pillH <= ch - 10) ? static_cast<double>(botY + 8) : std::max(10.0, static_cast<double>(topY - pillH - 8));
    }

    drawRoundedRectPath(cr, px, py, pillW, pillH, 8.0);
    cairo_set_source_rgba(cr, 18.0 / 255.0, 18.0 / 255.0, 24.0 / 255.0, 0.94);
    cairo_fill_preserve(cr);
    cairo_set_source_rgba(cr, 59.0 / 255.0, 130.0 / 255.0, 246.0 / 255.0, 0.65);
    cairo_set_line_width(cr, 1.0);
    cairo_stroke(cr);

    // Blue accent bar
    drawRoundedRectPath(cr, px + 8.0, py + (pillH - 14.0) * 0.5, 3.0, 14.0, 1.5);
    cairo_set_source_rgb(cr, 59.0 / 255.0, 130.0 / 255.0, 246.0 / 255.0);
    cairo_fill(cr);

    cairo_set_source_rgb(cr, 244.0 / 255.0, 244.0 / 255.0, 245.0 / 255.0);
    cairo_move_to(cr, px + 16.0, py + (pillH - th) * 0.5);
    pango_cairo_show_layout(cr, layout);

    pango_font_description_free(desc);
    g_object_unref(layout);
  }

  void drawToast(cairo_t* cr, int cw, int ch) {
    const double a = std::clamp(toastAlpha_, 0.0, 1.0);
    if (a <= 0.004 || cw < 60 || ch < 60) return;

    const double padX = 16.0, padY = 9.0, dotSz = 7.0, dotGap = 8.0;
    const double maxPillW = std::min(460.0, std::max(140.0, static_cast<double>(cw) - 32.0));
    const double maxTextW = std::max(60.0, maxPillW - padX * 2.0 - dotSz - dotGap);

    PangoLayout* layout = pango_cairo_create_layout(cr);
    std::string fontSpec = !cfg_.uiFont.empty() ? (cfg_.uiFont + ", Noto Sans CJK SC Medium 9.5") : "Noto Sans CJK SC Medium 9.5";
    PangoFontDescription* desc = pango_font_description_from_string(fontSpec.c_str());
    pango_layout_set_font_description(layout, desc);
    pango_layout_set_width(layout, static_cast<int>(maxTextW * PANGO_SCALE));
    pango_layout_set_wrap(layout, PANGO_WRAP_WORD_CHAR);
    pango_layout_set_ellipsize(layout, PANGO_ELLIPSIZE_END);
    pango_layout_set_height(layout, -2);
    pango_layout_set_text(layout, toastText_.c_str(), static_cast<int>(toastText_.size()));

    int tw = 0, th = 0;
    pango_layout_get_pixel_size(layout, &tw, &th);

    const double bw = std::min(maxPillW, static_cast<double>(tw) + padX * 2.0 + dotSz + dotGap);
    const double bh = std::max(34.0, static_cast<double>(th) + padY * 2.0);
    const double bx = (cw - bw) * 0.5;
    const double by = std::max(16.0, ch - androidBottomNavHeightPx() - bh - 28.0);
    const double radius = std::min(bh * 0.5, 22.0);

    // Soft layered drop shadow matching Android shadowElevation = 8dp
    const double shadowSpreads[3] = {5.0, 3.0, 1.5};
    const double shadowAlphas[3] = {0.06, 0.09, 0.12};
    for (int i = 0; i < 3; ++i) {
      const double sp = shadowSpreads[i];
      drawRoundedRectPath(cr, bx - sp * 0.45, by + 2.0 - sp * 0.25, bw + sp * 0.9, bh + sp * 0.8, radius + sp * 0.35);
      cairo_set_source_rgba(cr, 0.0, 0.0, 0.0, shadowAlphas[i] * a);
      cairo_fill(cr);
    }

    const bool isLight = cfg_.lightTheme;
    drawRoundedRectPath(cr, bx + 0.5, by + 0.5, bw - 1.0, bh - 1.0, radius);
    if (isLight) {
      cairo_set_source_rgba(cr, 1.0, 1.0, 1.0, 0.92 * a);
    } else {
      cairo_set_source_rgba(cr, 19.0 / 255.0, 19.0 / 255.0, 22.0 / 255.0, 0.92 * a);
    }
    cairo_fill_preserve(cr);

    double dotR = isLight ? 39.0 / 255.0 : 228.0 / 255.0;
    double dotG = isLight ? 39.0 / 255.0 : 228.0 / 255.0;
    double dotB = isLight ? 42.0 / 255.0 : 231.0 / 255.0;
    double bdR = isLight ? 203.0 / 255.0 : 58.0 / 255.0;
    double bdG = isLight ? 208.0 / 255.0 : 58.0 / 255.0;
    double bdB = isLight ? 216.0 / 255.0 : 68.0 / 255.0;
    double bdA = 0.70 * a;
    if (toastTone_ == hud_fmt::HudNoticeTone::Warning) {
      dotR = isLight ? 217.0 / 255.0 : 245.0 / 255.0;
      dotG = isLight ? 119.0 / 255.0 : 158.0 / 255.0;
      dotB = isLight ? 6.0 / 255.0 : 11.0 / 255.0;
      bdR = dotR; bdG = dotG; bdB = dotB; bdA = 0.48 * a;
    } else if (toastTone_ == hud_fmt::HudNoticeTone::Danger) {
      dotR = isLight ? 220.0 / 255.0 : 239.0 / 255.0;
      dotG = isLight ? 38.0 / 255.0 : 68.0 / 255.0;
      dotB = isLight ? 38.0 / 255.0 : 68.0 / 255.0;
      bdR = dotR; bdG = dotG; bdB = dotB; bdA = 0.48 * a;
    }
    cairo_set_source_rgba(cr, bdR, bdG, bdB, bdA);
    cairo_set_line_width(cr, 1.0);
    cairo_stroke(cr);

    cairo_new_path(cr);
    cairo_arc(cr, bx + padX + dotSz * 0.5, by + bh * 0.5, dotSz * 0.5, 0.0, 2.0 * 3.14159265358979323846);
    cairo_set_source_rgba(cr, dotR, dotG, dotB, a);
    cairo_fill(cr);

    if (isLight) {
      cairo_set_source_rgba(cr, 17.0 / 255.0, 24.0 / 255.0, 39.0 / 255.0, a);
    } else {
      cairo_set_source_rgba(cr, 244.0 / 255.0, 244.0 / 255.0, 245.0 / 255.0, a);
    }
    cairo_move_to(cr, bx + padX + dotSz + dotGap, by + (bh - th) * 0.5);
    pango_cairo_show_layout(cr, layout);

    pango_font_description_free(desc);
    g_object_unref(layout);
  }

  // ---------- Floating PiP Rendering & Pointer Handlers ----------

  bool isPipWaylandLayerActive() const {
#if defined(GDK_WINDOWING_WAYLAND) && defined(LDQ_HAVE_WAYLAND_LAYER_SHELL)
    return waylandLayerPip_.isActive();
#else
    return false;
#endif
  }

  void getPipWindowBounds(int& outX, int& outY, int& outW, int& outH) const {
#if defined(GDK_WINDOWING_WAYLAND) && defined(LDQ_HAVE_WAYLAND_LAYER_SHELL)
    if (waylandLayerPip_.isActive()) {
      outX = waylandLayerPip_.targetX();
      outY = waylandLayerPip_.targetY();
      outW = waylandLayerPip_.width();
      outH = waylandLayerPip_.height();
      return;
    }
#endif
    outX = 0;
    outY = 0;
    outW = pipUndockedW_;
    outH = pipUndockedH_;
    if (pipWin_) {
      gtk_window_get_position(GTK_WINDOW(pipWin_), &outX, &outY);
      gtk_window_get_size(GTK_WINDOW(pipWin_), &outW, &outH);
    }
  }

  void applyPipWindowBounds(int x, int y, int w, int h, bool dockRight = false, bool coalesceSync = false) {
    if (!pipWin_) return;
#if defined(GDK_WINDOWING_WAYLAND) && defined(LDQ_HAVE_WAYLAND_LAYER_SHELL)
    if (waylandLayerPip_.isActive()) {
      waylandLayerPip_.setGeometry(x, y, w, h, dockRight, coalesceSync);
      return;
    }
#endif
    (void)dockRight;
    (void)coalesceSync;
    gtk_window_resize(GTK_WINDOW(pipWin_), w, h);
    if (GdkWindow* gw = gtk_widget_get_window(pipWin_)) {
      gdk_window_move_resize(gw, x, y, w, h);
    } else {
      gtk_window_move(GTK_WINDOW(pipWin_), x, y);
    }
  }

  void queryPipWorkArea(GdkRectangle& outWork, int probeX = INT32_MIN, int probeY = INT32_MIN) const {
#if defined(GDK_WINDOWING_WAYLAND) && defined(LDQ_HAVE_WAYLAND_LAYER_SHELL)
    if (waylandLayerPip_.isActive()) {
      outWork = {0, 0, waylandLayerPip_.monitorW(), waylandLayerPip_.monitorH()};
      return;
    }
#endif
    outWork = {0, 0, 1920, 1080};
    GdkDisplay* disp = gdk_display_get_default();
    if (!disp) return;
    GdkMonitor* mon = nullptr;
    if (probeX != INT32_MIN && probeY != INT32_MIN) {
      mon = gdk_display_get_monitor_at_point(disp, probeX, probeY);
    }
    if (!mon && pipWin_ && gtk_widget_get_window(pipWin_)) {
      mon = gdk_display_get_monitor_at_window(disp, gtk_widget_get_window(pipWin_));
    }
    if (!mon && mainWin_ && gtk_widget_get_window(mainWin_)) {
      mon = gdk_display_get_monitor_at_window(disp, gtk_widget_get_window(mainWin_));
    }
    if (!mon) mon = gdk_display_get_primary_monitor(disp);
    if (!mon) mon = gdk_display_get_monitor(disp, 0);
    if (mon) {
      gdk_monitor_get_workarea(mon, &outWork);
    }
  }

  void queryPipDockAllowance(int probeX, int probeY, bool& allowLeft, bool& allowRight) const {
    allowLeft = true;
    allowRight = true;
    if (isPipWaylandLayerActive()) {
      // Layer-shell surface is pinned to a single wl_output, so both edges of that output dock cleanly.
      return;
    }
    GdkDisplay* disp = gdk_display_get_default();
    if (!disp) return;
    GdkMonitor* curMon = gdk_display_get_monitor_at_point(disp, probeX, probeY);
    if (!curMon) return;
    GdkRectangle cur{};
    gdk_monitor_get_geometry(curMon, &cur);
    const int n = gdk_display_get_n_monitors(disp);
    for (int i = 0; i < n; ++i) {
      GdkMonitor* otherMon = gdk_display_get_monitor(disp, i);
      if (!otherMon || otherMon == curMon) continue;
      GdkRectangle oth{};
      gdk_monitor_get_geometry(otherMon, &oth);
      const int overlapY = std::min(cur.y + cur.height, oth.y + oth.height) - std::max(cur.y, oth.y);
      if (overlapY <= 8) continue;
      if (std::abs((oth.x + oth.width) - cur.x) <= 8) allowLeft = false;
      if (std::abs(oth.x - (cur.x + cur.width)) <= 8) allowRight = false;
    }
  }

  static void applyPipAspectHints(GtkWidget* win, int rw, int rh, bool lockAspect) {
    if (!win) return;
    GdkGeometry hints{};
    hints.min_width = 160;
    hints.min_height = 100;
    int mask = GDK_HINT_MIN_SIZE;
    if (lockAspect && rw > 0 && rh > 0) {
      const double aspect = std::clamp(static_cast<double>(rw) / static_cast<double>(rh), 0.35, 3.2);
      hints.min_aspect = aspect;
      hints.max_aspect = aspect;
      mask |= GDK_HINT_ASPECT;
    } else {
      hints.min_width = 20;
      hints.min_height = 32;
    }
    gtk_window_set_geometry_hints(GTK_WINDOW(win), nullptr, &hints, static_cast<GdkWindowHints>(mask));
  }

  static GdkWindowEdge hitTestPipEdge(double x, double y, int pw, int ph) {
    const double edge = 8.0;
    const bool l = x < edge;
    const bool r = x >= pw - edge;
    const bool t = y < edge;
    const bool b = y >= ph - edge;
    if (t && l) return GDK_WINDOW_EDGE_NORTH_WEST;
    if (t && r) return GDK_WINDOW_EDGE_NORTH_EAST;
    if (b && l) return GDK_WINDOW_EDGE_SOUTH_WEST;
    if (b && r) return GDK_WINDOW_EDGE_SOUTH_EAST;
    if (l) return GDK_WINDOW_EDGE_WEST;
    if (r) return GDK_WINDOW_EDGE_EAST;
    if (t) return GDK_WINDOW_EDGE_NORTH;
    if (b) return GDK_WINDOW_EDGE_SOUTH;
    return static_cast<GdkWindowEdge>(-1);
  }

  static void drawPipDockedEdgeTab(
      cairo_t* cr,
      double x,
      double y,
      double w,
      double h,
      double outerR,
      bool attachedLeft,
      double alpha,
      bool hot) {
    constexpr double kPi = 3.14159265358979323846;
    const double r = std::clamp(outerR, 0.0, std::min(w, h * 0.5));
    const double half = 0.5;
    const double l = x + (attachedLeft ? 0.0 : half);
    const double ri = x + w - (attachedLeft ? half : 0.0);
    const double t = y + half;
    const double b = y + h - half;

    cairo_new_path(cr);
    if (attachedLeft) {
      cairo_move_to(cr, l, t);
      cairo_line_to(cr, ri - r, t);
      cairo_arc(cr, ri - r, t + r, r, -kPi * 0.5, 0.0);
      cairo_line_to(cr, ri, b - r);
      cairo_arc(cr, ri - r, b - r, r, 0.0, kPi * 0.5);
      cairo_line_to(cr, l, b);
      cairo_close_path(cr);
    } else {
      cairo_move_to(cr, ri, t);
      cairo_line_to(cr, l + r, t);
      cairo_arc_negative(cr, l + r, t + r, r, -kPi * 0.5, kPi);
      cairo_line_to(cr, l, b - r);
      cairo_arc_negative(cr, l + r, b - r, r, kPi, kPi * 0.5);
      cairo_line_to(cr, ri, b);
      cairo_close_path(cr);
    }

    if (hot) {
      cairo_set_source_rgba(cr, 34.0 / 255.0, 36.0 / 255.0, 44.0 / 255.0, 0.94 * alpha);
    } else {
      cairo_set_source_rgba(cr, 16.0 / 255.0, 16.0 / 255.0, 20.0 / 255.0, 0.88 * alpha);
    }
    cairo_fill_preserve(cr);
    cairo_set_source_rgba(cr, 1.0, 1.0, 1.0, (hot ? 0.48 : 0.28) * alpha);
    cairo_set_line_width(cr, 1.0);
    cairo_stroke(cr);

    // Centered chevron (> on left dock, < on right dock).
    const double cx = x + w * 0.5;
    const double cy = y + h * 0.5;
    const double sz = 12.0;
    const double dx = sz * 0.26;
    const double dy = sz * 0.44;
    const double dir = attachedLeft ? 1.0 : -1.0;
    cairo_new_path(cr);
    cairo_set_line_cap(cr, CAIRO_LINE_CAP_ROUND);
    cairo_set_line_join(cr, CAIRO_LINE_JOIN_ROUND);
    cairo_set_line_width(cr, 1.9);
    cairo_set_source_rgba(cr, 1.0, 1.0, 1.0, 0.95 * alpha);
    cairo_move_to(cr, cx - dir * dx, cy - dy);
    cairo_line_to(cr, cx + dir * dx, cy);
    cairo_line_to(cr, cx - dir * dx, cy + dy);
    cairo_stroke(cr);
  }

  void pushPipVelSample(int screenX, int64_t nowMsVal) {
    if (pipVelCount_ > 0 && pipVelSamples_[pipVelCount_ - 1].ms == nowMsVal) {
      pipVelSamples_[pipVelCount_ - 1].x = screenX;
      return;
    }
    constexpr int kCap = 6;
    if (pipVelCount_ < kCap) {
      pipVelSamples_[pipVelCount_++] = {screenX, nowMsVal};
    } else {
      for (int i = 1; i < kCap; ++i) pipVelSamples_[i - 1] = pipVelSamples_[i];
      pipVelSamples_[kCap - 1] = {screenX, nowMsVal};
    }
  }

  float computePipVelocityX(int curScreenX, int64_t nowMsVal) const {
    if (pipVelCount_ <= 0) return 0.0f;
    int refIdx = 0;
    for (int i = pipVelCount_ - 1; i >= 0; --i) {
      if (nowMsVal >= pipVelSamples_[i].ms && (nowMsVal - pipVelSamples_[i].ms) <= 120) {
        refIdx = i;
      } else if (nowMsVal - pipVelSamples_[i].ms > 120) {
        break;
      }
    }
    const int64_t dt = nowMsVal - pipVelSamples_[refIdx].ms;
    if (dt < 8) return 0.0f;
    return static_cast<float>(curScreenX - pipVelSamples_[refIdx].x) * 1000.0f / static_cast<float>(dt);
  }

  void stopPipDockSettleTimer() {
    if (pipDockSettleTimerId_ != 0) {
      g_source_remove(pipDockSettleTimerId_);
      pipDockSettleTimerId_ = 0;
    }
    if (pipAnimTimerId_ != 0) {
      g_source_remove(pipAnimTimerId_);
      pipAnimTimerId_ = 0;
    }
  }

  double pipLogicalScale() const {
    if (isPipWaylandLayerActive()) return 1.0;
    return pipWin_ ? std::max(1.0, static_cast<double>(gtk_widget_get_scale_factor(pipWin_))) : 1.0;
  }

  void onWaylandPipMonitorResized(int newW, int newH) {
    if (!isFloating_ || !pipWin_ || !isPipWaylandLayerActive()) return;
    if (newW <= 0 || newH <= 0) return;
    stopPipDockSettleTimer();
    pipAnimating_ = false;
    pipAnimDockEdge_ = stream::FloatingDockEdge::NONE;
    const int peekW = stream::computeFloatingDockPeekWidthPx(1.0);
    const int margin = 12;
    if (pipTabCollapsed_ && pipDockEdge_ != stream::FloatingDockEdge::NONE) {
      int dockW = pipUndockedW_, dockH = pipUndockedH_;
      stream::computeFloatingDockedWindowSize(
          newW, newH, 1.0, pipUndockedW_, pipUndockedH_, peekW, dockW, dockH);
      const int minY = margin;
      const int maxY = std::max(minY, newH - dockH - margin);
      const int ty = std::clamp(pipUndockedCenterY_ - dockH / 2, minY, maxY);
      const bool isRight = (pipDockEdge_ == stream::FloatingDockEdge::RIGHT);
      const int tx = isRight ? (newW - peekW) : 0;
      pipDockedFullW_ = dockW;
      pipDockedFullH_ = dockH;
      pipDockTargetX_ = tx;
      pipDockTargetY_ = ty;
      pipDockTargetW_ = peekW;
      pipDockTargetH_ = dockH;
      applyPipWindowBounds(tx, ty, peekW, dockH, isRight, false);
      if (pipCanvas_) gtk_widget_queue_draw(pipCanvas_);
      return;
    }
    int curX = 0, curY = 0, curW = pipUndockedW_, curH = pipUndockedH_;
    getPipWindowBounds(curX, curY, curW, curH);
    const int nx = std::clamp(curX, 0, std::max(0, newW - curW));
    const int ny = std::clamp(curY, 8, std::max(8, newH - curH - 8));
    pipUndockedCenterY_ = ny + curH / 2;
    applyPipWindowBounds(nx, ny, curW, curH, false, false);
  }

  void startPipFrameAnimation(int targetX, int targetY, int targetW, int targetH, bool poppingOut, stream::FloatingDockEdge animEdge) {
    if (!pipWin_) return;
    stopPipDockSettleTimer();
    int sx = 0, sy = 0, sw = pipUndockedW_, sh = pipUndockedH_;
    getPipWindowBounds(sx, sy, sw, sh);
    pipAnimStartX_ = sx;
    pipAnimStartY_ = sy;
    pipAnimStartW_ = std::max(1, sw);
    pipAnimStartH_ = std::max(1, sh);
    pipAnimTargetX_ = targetX;
    pipAnimTargetY_ = targetY;
    pipAnimTargetW_ = std::max(1, targetW);
    pipAnimTargetH_ = std::max(1, targetH);
    pipAnimStartMs_ = nowMs();
    pipAnimDurationMs_ = poppingOut ? 300 : 260;
    pipAnimSpringPop_ = poppingOut;
    pipAnimDockEdge_ = animEdge;
    pipAnimating_ = true;
    pipAnimTimerId_ = g_timeout_add(16, +[](gpointer data) -> gboolean {
      auto* self = static_cast<RemoteViewerApp*>(data);
      if (!self->isFloating_ || !self->pipWin_ || !self->pipAnimating_) {
        self->pipAnimTimerId_ = 0;
        self->pipAnimating_ = false;
        return G_SOURCE_REMOVE;
      }
      const double rawT = static_cast<double>(nowMs() - self->pipAnimStartMs_) / static_cast<double>(std::max(1, self->pipAnimDurationMs_));
      const double t = std::clamp(rawT, 0.0, 1.0);
      const double inv = 1.0 - t;
      const double cubicOut = 1.0 - inv * inv * inv;
      double easeX = cubicOut;
      if (self->pipAnimSpringPop_) {
        const double u = t - 1.0;
        constexpr double kTension = 0.60;
        easeX = u * u * ((kTension + 1.0) * u + kTension) + 1.0;
      }
      const int curW = std::max(1, self->pipAnimStartW_ + static_cast<int>(std::lround((self->pipAnimTargetW_ - self->pipAnimStartW_) * cubicOut)));
      const int curH = std::max(1, self->pipAnimStartH_ + static_cast<int>(std::lround((self->pipAnimTargetH_ - self->pipAnimStartH_) * cubicOut)));
      const int curY = self->pipAnimStartY_ + static_cast<int>(std::lround((self->pipAnimTargetY_ - self->pipAnimStartY_) * cubicOut));
      int curX = self->pipAnimStartX_ + static_cast<int>(std::lround((self->pipAnimTargetX_ - self->pipAnimStartX_) * easeX));
      const bool anchorRight = (!self->pipAnimSpringPop_ && self->pipAnimDockEdge_ == stream::FloatingDockEdge::RIGHT);
      if (anchorRight) {
        curX = self->pipAnimTargetX_ + self->pipAnimTargetW_ - curW;
      } else if (!self->pipAnimSpringPop_ && self->pipAnimDockEdge_ == stream::FloatingDockEdge::LEFT) {
        curX = self->pipAnimTargetX_;
      }
      self->applyPipWindowBounds(curX, curY, curW, curH, anchorRight, false);
      if (self->pipCanvas_) gtk_widget_queue_draw(self->pipCanvas_);
      if (t >= 1.0) {
        self->pipAnimating_ = false;
        self->pipAnimTimerId_ = 0;
        const bool finalAnchorRight = self->pipTabCollapsed_ && (self->pipDockEdge_ == stream::FloatingDockEdge::RIGHT);
        self->pipAnimDockEdge_ = stream::FloatingDockEdge::NONE;
        if (self->pipTabCollapsed_) {
          self->pipDockTargetX_ = self->pipAnimTargetX_;
          self->pipDockTargetY_ = self->pipAnimTargetY_;
          self->pipDockTargetW_ = self->pipAnimTargetW_;
          self->pipDockTargetH_ = self->pipAnimTargetH_;
        }
        self->applyPipWindowBounds(self->pipAnimTargetX_, self->pipAnimTargetY_,
                                   self->pipAnimTargetW_, self->pipAnimTargetH_,
                                   finalAnchorRight, false);
        if (self->pipCanvas_) gtk_widget_queue_draw(self->pipCanvas_);
        return G_SOURCE_REMOVE;
      }
      return G_SOURCE_CONTINUE;
    }, this);
  }

  void collapsePipToDockTab(stream::FloatingDockEdge edge) {
    if (!pipWin_ || edge == stream::FloatingDockEdge::NONE) return;
    stopPipDockSettleTimer();
    int wx = 0, wy = 0, ww = pipUndockedW_, wh = pipUndockedH_;
    getPipWindowBounds(wx, wy, ww, wh);
    if (!pipTabCollapsed_) {
      pipUndockedW_ = std::max(160, ww);
      pipUndockedH_ = std::max(100, wh);
      pipUndockedCenterY_ = wy + wh / 2;
    }
    GdkRectangle work{0, 0, 1920, 1080};
    queryPipWorkArea(work, wx + ww / 2, wy + wh / 2);
    const double scale = pipLogicalScale();
    const int peekW = stream::computeFloatingDockPeekWidthPx(scale);
    int dockW = pipUndockedW_, dockH = pipUndockedH_;
    stream::computeFloatingDockedWindowSize(
        work.width, work.height, scale, pipUndockedW_, pipUndockedH_, peekW, dockW, dockH);
    const int margin = 12;
    const int minY = work.y + margin;
    const int maxY = std::max(minY, work.y + work.height - dockH - margin);
    const int ty = std::clamp(pipUndockedCenterY_ - dockH / 2, minY, maxY);
    const int tx = (edge == stream::FloatingDockEdge::RIGHT) ? (work.x + work.width - peekW) : work.x;

    pipDockEdge_ = edge;
    pipDragDockHint_ = edge;
    pipTabCollapsed_ = true;
    pipTabHover_ = false;
    pipHover_ = false;
    pipHoverBtn_ = -1;
    pipDockedFullW_ = dockW;
    pipDockedFullH_ = dockH;
    pipDockTargetX_ = tx;
    pipDockTargetY_ = ty;
    pipDockTargetW_ = peekW;
    pipDockTargetH_ = dockH;
    if (pipAutoHideTimerId_ != 0) {
      g_source_remove(pipAutoHideTimerId_);
      pipAutoHideTimerId_ = 0;
    }
    if (!isPipWaylandLayerActive()) {
      // Clear aspect/min hints BEFORE animating down to (peekW, dockH) so Mutter X11
      // smoothly shrinks the exposed live video sliver to the uniform landscape height.
      gtk_widget_set_size_request(pipWin_, peekW, std::min(dockH, 80));
      applyPipAspectHints(pipWin_, 0, 0, false);
    }
    startPipFrameAnimation(tx, ty, peekW, dockH, false, edge);
    if (pipCanvas_) gtk_widget_queue_draw(pipCanvas_);
  }

  void expandPipFromDockTab(bool moveInside) {
    if (!pipWin_) return;
    stopPipDockSettleTimer();
    const stream::FloatingDockEdge prevEdge = pipDockEdge_;
    int wx = 0, wy = 0, ww = 0, wh = 0;
    getPipWindowBounds(wx, wy, ww, wh);
    GdkRectangle work{0, 0, 1920, 1080};
    queryPipWorkArea(work, wx + 14, wy + 42);
    const int ow = std::max(160, pipUndockedW_);
    const int oh = std::max(100, pipUndockedH_);
    const int margin = 12;
    const int minY = work.y + margin;
    const int maxY = std::max(minY, work.y + work.height - oh - margin);
    const int targetY = std::clamp(pipUndockedCenterY_ - oh / 2, minY, maxY);
    const int targetX = moveInside
        ? ((prevEdge == stream::FloatingDockEdge::RIGHT)
               ? std::max(work.x + margin, work.x + work.width - ow - margin)
               : (work.x + margin))
        : ((prevEdge == stream::FloatingDockEdge::RIGHT)
               ? std::max(work.x, work.x + work.width - ow)
               : work.x);

    int rw = lastVideoW_ > 0 ? lastVideoW_ : (cfg_.hostScreenWidth > 0 ? cfg_.hostScreenWidth : 1920);
    int rh = lastVideoH_ > 0 ? lastVideoH_ : (cfg_.hostScreenHeight > 0 ? cfg_.hostScreenHeight : 1080);
    pipTabCollapsed_ = false;
    pipTabHover_ = false;
    pipDockEdge_ = moveInside ? stream::FloatingDockEdge::NONE : prevEdge;
    pipDragDockHint_ = pipDockEdge_;
    if (!isPipWaylandLayerActive()) {
      gtk_widget_set_size_request(pipWin_, 160, 100);
      applyPipAspectHints(pipWin_, rw, rh, true);
    }
    if (moveInside) {
      startPipFrameAnimation(targetX, targetY, ow, oh, true, prevEdge);
    } else {
      applyPipWindowBounds(targetX, targetY, ow, oh, false, false);
    }
    if (pipCanvas_) gtk_widget_queue_draw(pipCanvas_);
  }

  static void computePipButtonMetrics(int pw, int ph, double& btnSize, double& pad, double& gap) {
    btnSize = std::clamp(std::min(static_cast<double>(pw) * 0.14, static_cast<double>(ph) * 0.26), 28.0, 38.0);
    pad = (pw < 220) ? 8.0 : 10.0;
    gap = 8.0;
  }

  void schedulePipControlsAutoHide() {
    if (pipAutoHideTimerId_ != 0) {
      g_source_remove(pipAutoHideTimerId_);
      pipAutoHideTimerId_ = 0;
    }
    pipAutoHideTimerId_ = g_timeout_add(3000, +[](gpointer data) -> gboolean {
      auto* self = static_cast<RemoteViewerApp*>(data);
      self->pipAutoHideTimerId_ = 0;
      if (self->pipHover_) {
        self->pipHover_ = false;
        self->pipHoverBtn_ = -1;
        if (self->pipCanvas_) gtk_widget_queue_draw(self->pipCanvas_);
      }
      return G_SOURCE_REMOVE;
    }, this);
  }

  static gboolean onPipDraw(GtkWidget* w, cairo_t* cr, gpointer data) {
    auto* self = static_cast<RemoteViewerApp*>(data);
    const int pw = gtk_widget_get_allocated_width(w);
    const int ph = gtk_widget_get_allocated_height(w);
    cairo_set_operator(cr, CAIRO_OPERATOR_SOURCE);
    cairo_set_source_rgba(cr, 0, 0, 0, 0);
    cairo_paint(cr);
    cairo_set_operator(cr, CAIRO_OPERATOR_OVER);

    const bool drawDockedSliver = (self->pipTabCollapsed_ && self->pipDockEdge_ != stream::FloatingDockEdge::NONE) ||
                                  (self->pipAnimating_ && self->pipAnimDockEdge_ != stream::FloatingDockEdge::NONE);
    if (drawDockedSliver) {
      const stream::FloatingDockEdge edge =
          self->pipAnimating_ ? self->pipAnimDockEdge_ : self->pipDockEdge_;
      const bool attachedLeft = (edge == stream::FloatingDockEdge::LEFT);
      drawRoundedRectPath(cr, 0.5, 0.5, pw - 1.0, ph - 1.0, 10.0);
      cairo_save(cr);
      cairo_clip(cr);
      cairo_set_source_rgb(cr, 0.04, 0.04, 0.05);
      cairo_paint(cr);
      if (!self->uiFrame_.bgr0.empty() && self->uiFrame_.width > 0 && self->uiFrame_.height > 0) {
        const int fullW = std::max(pw, self->pipAnimating_ ? std::max(self->pipDockedFullW_, self->pipUndockedW_) : self->pipDockedFullW_);
        const int fullH = std::max(1, ph);
        auto fit = stream::computeAspectFitRect(fullW, fullH, self->uiFrame_.width, self->uiFrame_.height);
        const double offsetX = attachedLeft ? static_cast<double>(pw - fullW) : 0.0;
        cairo_surface_t* img = cairo_image_surface_create_for_data(
            self->uiFrame_.bgr0.data(), CAIRO_FORMAT_RGB24, self->uiFrame_.width, self->uiFrame_.height, self->uiFrame_.stride);
        if (cairo_surface_status(img) == CAIRO_STATUS_SUCCESS) {
          cairo_save(cr);
          cairo_translate(cr, offsetX + fit.x, fit.y);
          cairo_scale(cr, static_cast<double>(fit.w) / self->uiFrame_.width, static_cast<double>(fit.h) / self->uiFrame_.height);
          cairo_set_source_surface(cr, img, 0.0, 0.0);
          cairo_pattern_set_filter(cairo_get_source(cr), CAIRO_FILTER_BILINEAR);
          cairo_paint(cr);
          cairo_restore(cr);
        }
        cairo_surface_destroy(img);
      }
      cairo_set_source_rgba(cr, 0.0, 0.0, 0.0, self->pipTabCollapsed_ ? 0.42 : 0.26);
      cairo_paint(cr);

      // Sleek pill handle centered vertically inside the exposed video sliver
      const double pillW = 18.0;
      const double pillH = std::min(56.0, std::max(28.0, static_cast<double>(ph) - 16.0));
      const double pillInset = 5.0;
      const double pillY = (ph - pillH) * 0.5;
      const double pillX = attachedLeft
          ? std::max(0.0, static_cast<double>(pw) - pillInset - pillW)
          : std::min(std::max(0.0, static_cast<double>(pw) - pillW), pillInset);
      drawRoundedRectPath(cr, pillX, pillY, pillW, pillH, pillW * 0.5);
      const bool hot = self->pipTabCollapsed_ && self->pipTabHover_;
      if (hot) cairo_set_source_rgba(cr, 34.0 / 255.0, 36.0 / 255.0, 44.0 / 255.0, 0.92);
      else cairo_set_source_rgba(cr, 16.0 / 255.0, 16.0 / 255.0, 20.0 / 255.0, 0.78);
      cairo_fill_preserve(cr);
      cairo_set_source_rgba(cr, 1.0, 1.0, 1.0, hot ? 0.50 : 0.30);
      cairo_set_line_width(cr, 1.0);
      cairo_stroke(cr);

      const double cx = pillX + pillW * 0.5;
      const double cy = pillY + pillH * 0.5;
      const double sz = 11.0;
      const double dx = sz * 0.26;
      const double dy = sz * 0.44;
      const double dir = attachedLeft ? 1.0 : -1.0;
      cairo_new_path(cr);
      cairo_set_line_cap(cr, CAIRO_LINE_CAP_ROUND);
      cairo_set_line_join(cr, CAIRO_LINE_JOIN_ROUND);
      cairo_set_line_width(cr, 1.8);
      cairo_set_source_rgba(cr, 1.0, 1.0, 1.0, 0.95);
      cairo_move_to(cr, cx - dir * dx, cy - dy);
      cairo_line_to(cr, cx + dir * dx, cy);
      cairo_line_to(cr, cx - dir * dx, cy + dy);
      cairo_stroke(cr);
      cairo_restore(cr);

      drawRoundedRectPath(cr, 0.5, 0.5, pw - 1.0, ph - 1.0, 10.0);
      cairo_set_source_rgba(cr, 1.0, 1.0, 1.0, 0.30);
      cairo_set_line_width(cr, 1.0);
      cairo_stroke(cr);
      return FALSE;
    }

    drawRoundedRectPath(cr, 0.5, 0.5, pw - 1.0, ph - 1.0, 10.0);
    cairo_save(cr);
    cairo_clip(cr);
    cairo_set_source_rgb(cr, 0.04, 0.04, 0.05);
    cairo_paint(cr);

    if (!self->uiFrame_.bgr0.empty() && self->uiFrame_.width > 0 && self->uiFrame_.height > 0) {
      auto fit = stream::computeAspectFitRect(pw, ph, self->uiFrame_.width, self->uiFrame_.height);
      cairo_surface_t* img = cairo_image_surface_create_for_data(
          self->uiFrame_.bgr0.data(), CAIRO_FORMAT_RGB24, self->uiFrame_.width, self->uiFrame_.height, self->uiFrame_.stride);
      if (cairo_surface_status(img) == CAIRO_STATUS_SUCCESS) {
        cairo_save(cr);
        cairo_translate(cr, fit.x, fit.y);
        cairo_scale(cr, static_cast<double>(fit.w) / self->uiFrame_.width, static_cast<double>(fit.h) / self->uiFrame_.height);
        cairo_set_source_surface(cr, img, 0.0, 0.0);
        cairo_pattern_set_filter(cairo_get_source(cr), CAIRO_FILTER_BILINEAR);
        cairo_paint(cr);
        cairo_restore(cr);
      }
      cairo_surface_destroy(img);
    }

    if (self->pipHover_ && !self->pipDragging_) {
      cairo_set_source_rgba(cr, 0.0, 0.0, 0.0, 0.36);
      cairo_paint(cr);

      double btnSz = 32.0, pad = 10.0, gap = 8.0;
      computePipButtonMetrics(pw, ph, btnSz, pad, gap);
      const double r = btnSz * 0.5;
      const double closeCx = pad + r;
      const double closeCy = pad + r;
      const double restoreCx = pw - pad - r;
      const double muteCx = restoreCx - btnSz - gap;

      auto drawCircleBase = [&](double cx, double cy, int idx, bool isClose) {
        const bool hot = (self->pipHoverBtn_ == idx);
        cairo_new_path(cr);
        cairo_arc(cr, cx, cy, r - 0.5, 0.0, 2.0 * 3.14159265358979323846);
        if (hot && isClose) {
          cairo_set_source_rgba(cr, 239.0 / 255.0, 68.0 / 255.0, 68.0 / 255.0, 0.78);
        } else if (hot) {
          cairo_set_source_rgba(cr, 36.0 / 255.0, 36.0 / 255.0, 42.0 / 255.0, 0.84);
        } else {
          cairo_set_source_rgba(cr, 10.0 / 255.0, 10.0 / 255.0, 12.0 / 255.0, 0.50);
        }
        cairo_fill_preserve(cr);
        cairo_set_source_rgba(cr, 1.0, 1.0, 1.0, hot ? 0.52 : 0.24);
        cairo_set_line_width(cr, 1.0);
        cairo_stroke(cr);
      };

      // Top-left Close / Disconnect button (× matching Windows/macOS/Android)
      drawCircleBase(closeCx, closeCy, 0, true);
      {
        const double arm = btnSz * 0.22;
        cairo_new_path(cr);
        cairo_set_line_cap(cr, CAIRO_LINE_CAP_ROUND);
        cairo_set_line_width(cr, std::max(2.0, btnSz * 0.065));
        cairo_set_source_rgba(cr, 250.0 / 255.0, 250.0 / 255.0, 250.0 / 255.0, 0.96);
        cairo_move_to(cr, closeCx - arm, closeCy - arm);
        cairo_line_to(cr, closeCx + arm, closeCy + arm);
        cairo_move_to(cr, closeCx + arm, closeCy - arm);
        cairo_line_to(cr, closeCx - arm, closeCy + arm);
        cairo_stroke(cr);
      }

      // Top-right Audio toggle
      drawCircleBase(muteCx, closeCy, 1, false);
      {
        const double iconSz = btnSz * 0.54;
        svg_cairo::drawSvgIcon(
            cr,
            self->cfg_.redirectAudio ? kSvgIconAudioOn : kSvgIconAudioOff,
            muteCx - iconSz * 0.5, closeCy - iconSz * 0.5, iconSz, 1.0, 1.0, 1.0, 0.96);
      }

      // Top-right Restore main window (monitor + mini-PiP + top-left expand arrow)
      drawCircleBase(restoreCx, closeCy, 2, false);
      {
        const double s = btnSz * 0.62;
        const double x0 = restoreCx - s * 0.5;
        const double y0 = closeCy - s * 0.5;
        const double sw = std::max(1.6, s * 0.09);
        cairo_set_line_cap(cr, CAIRO_LINE_CAP_ROUND);
        cairo_set_line_join(cr, CAIRO_LINE_JOIN_ROUND);
        cairo_set_source_rgba(cr, 250.0 / 255.0, 250.0 / 255.0, 250.0 / 255.0, 0.96);
        cairo_set_line_width(cr, sw);
        drawRoundedRectPath(cr, x0 + s * 0.14, y0 + s * 0.20, s * 0.72, s * 0.54, s * 0.08);
        cairo_stroke(cr);
        drawRoundedRectPath(cr, x0 + s * 0.50, y0 + s * 0.46, s * 0.40, s * 0.38, s * 0.07);
        cairo_fill(cr);
        cairo_new_path(cr);
        cairo_move_to(cr, x0 + s * 0.27, y0 + s * 0.33);
        cairo_line_to(cr, x0 + s * 0.45, y0 + s * 0.50);
        cairo_move_to(cr, x0 + s * 0.27, y0 + s * 0.33);
        cairo_line_to(cr, x0 + s * 0.40, y0 + s * 0.33);
        cairo_move_to(cr, x0 + s * 0.27, y0 + s * 0.33);
        cairo_line_to(cr, x0 + s * 0.27, y0 + s * 0.46);
        cairo_stroke(cr);
      }

      // Bottom-left ellipsized host label with configured UI font
      PangoLayout* layout = pango_cairo_create_layout(cr);
      std::string fontStr = self->cfg_.uiFont.empty() ? "Noto Sans CJK SC" : self->cfg_.uiFont;
      PangoFontDescription* desc = pango_font_description_from_string((fontStr + " Semi-Bold 9.5").c_str());
      pango_layout_set_font_description(layout, desc);
      pango_layout_set_width(layout, std::max(40, pw - static_cast<int>(pad * 2.0)) * PANGO_SCALE);
      pango_layout_set_ellipsize(layout, PANGO_ELLIPSIZE_END);
      std::string name = !self->cfg_.profileName.empty() ? self->cfg_.profileName : self->cfg_.host;
      if (name.empty()) name = "LDQ远程";
      self->drawOutlinedMonoText(cr, layout, name, pad, ph - pad - 18.0, 0.96, 0.96, 0.97);
      pango_font_description_free(desc);
      g_object_unref(layout);
    }

    if (self->pipDragDockHint_ != stream::FloatingDockEdge::NONE) {
      const double pillW = 18.0;
      const double pillH = std::min(56.0, std::max(28.0, static_cast<double>(ph) - 16.0));
      const double pillInset = 5.0;
      const double pillY = (ph - pillH) * 0.5;
      const bool attachedLeft = (self->pipDragDockHint_ == stream::FloatingDockEdge::LEFT);
      const double pillX = attachedLeft
          ? std::max(0.0, static_cast<double>(pw) - pillInset - pillW)
          : pillInset;
      drawRoundedRectPath(cr, pillX, pillY, pillW, pillH, pillW * 0.5);
      cairo_set_source_rgba(cr, 16.0 / 255.0, 16.0 / 255.0, 20.0 / 255.0, 0.78 * 0.78);
      cairo_fill_preserve(cr);
      cairo_set_source_rgba(cr, 1.0, 1.0, 1.0, 0.30 * 0.78);
      cairo_set_line_width(cr, 1.0);
      cairo_stroke(cr);
      const double cx = pillX + pillW * 0.5;
      const double cy = pillY + pillH * 0.5;
      const double sz = 11.0;
      const double dx = sz * 0.26;
      const double dy = sz * 0.44;
      const double dir = attachedLeft ? 1.0 : -1.0;
      cairo_new_path(cr);
      cairo_set_line_cap(cr, CAIRO_LINE_CAP_ROUND);
      cairo_set_line_join(cr, CAIRO_LINE_JOIN_ROUND);
      cairo_set_line_width(cr, 1.8);
      cairo_set_source_rgba(cr, 1.0, 1.0, 1.0, 0.95 * 0.78);
      cairo_move_to(cr, cx - dir * dx, cy - dy);
      cairo_line_to(cr, cx + dir * dx, cy);
      cairo_line_to(cr, cx - dir * dx, cy + dy);
      cairo_stroke(cr);
    }
    cairo_restore(cr);

    drawRoundedRectPath(cr, 0.5, 0.5, pw - 1.0, ph - 1.0, 10.0);
    cairo_set_source_rgba(cr, 1.0, 1.0, 1.0, (self->pipHover_ || self->pipDragging_ || self->pipDragDockHint_ != stream::FloatingDockEdge::NONE) ? 0.30 : 0.18);
    cairo_set_line_width(cr, 1.0);
    cairo_stroke(cr);
    return FALSE;
  }

  static void updatePipCursorForPoint(GtkWidget* w, double x, double y, int pw, int ph, bool tabCollapsed) {
    GdkWindow* gwin = gtk_widget_get_window(w);
    if (!gwin) return;
    GdkDisplay* disp = gdk_window_get_display(gwin);
    const char* name = "default";
    if (tabCollapsed) {
      name = "pointer";
    } else {
      switch (hitTestPipEdge(x, y, pw, ph)) {
        case GDK_WINDOW_EDGE_NORTH_WEST:
        case GDK_WINDOW_EDGE_SOUTH_EAST: name = "nwse-resize"; break;
        case GDK_WINDOW_EDGE_NORTH_EAST:
        case GDK_WINDOW_EDGE_SOUTH_WEST: name = "nesw-resize"; break;
        case GDK_WINDOW_EDGE_WEST:
        case GDK_WINDOW_EDGE_EAST: name = "ew-resize"; break;
        case GDK_WINDOW_EDGE_NORTH:
        case GDK_WINDOW_EDGE_SOUTH: name = "ns-resize"; break;
        default: break;
      }
    }
    if (GdkCursor* cur = gdk_cursor_new_from_name(disp, name)) {
      gdk_window_set_cursor(gwin, cur);
      g_object_unref(cur);
    }
  }

  void applyPipDragDelta(double dx, double dy) {
    if (!pipWin_ || (!pipDragging_ && !pipResizing_)) return;
    GdkRectangle work{0, 0, 1920, 1080};
    queryPipWorkArea(work);

    if (pipResizing_ && isPipWaylandLayerActive()) {
      pipDragAccumX_ += dx;
      pipDragAccumY_ += dy;
      int rw = lastVideoW_ > 0 ? lastVideoW_ : (cfg_.hostScreenWidth > 0 ? cfg_.hostScreenWidth : 1920);
      int rh = lastVideoH_ > 0 ? lastVideoH_ : (cfg_.hostScreenHeight > 0 ? cfg_.hostScreenHeight : 1080);
      const double aspect = std::clamp(static_cast<double>(std::max(1, rw)) / static_cast<double>(std::max(1, rh)), 0.35, 3.2);
      const int maxW = std::max(200, work.width - 24);
      const int maxH = std::max(120, work.height - 24);
      const GdkWindowEdge edge = pipResizeEdge_;
      const bool isLeft = (edge == GDK_WINDOW_EDGE_WEST || edge == GDK_WINDOW_EDGE_NORTH_WEST || edge == GDK_WINDOW_EDGE_SOUTH_WEST);
      const bool isRight = (edge == GDK_WINDOW_EDGE_EAST || edge == GDK_WINDOW_EDGE_NORTH_EAST || edge == GDK_WINDOW_EDGE_SOUTH_EAST);
      const bool isTop = (edge == GDK_WINDOW_EDGE_NORTH || edge == GDK_WINDOW_EDGE_NORTH_WEST || edge == GDK_WINDOW_EDGE_NORTH_EAST);
      const bool isBottom = (edge == GDK_WINDOW_EDGE_SOUTH || edge == GDK_WINDOW_EDGE_SOUTH_WEST || edge == GDK_WINDOW_EDGE_SOUTH_EAST);
      const double signedDx = isLeft ? -pipDragAccumX_ : (isRight ? pipDragAccumX_ : 0.0);
      const double signedDy = isTop ? -pipDragAccumY_ : (isBottom ? pipDragAccumY_ : 0.0);
      int nw = pipResizeStartW_;
      int nh = pipResizeStartH_;
      if ((isLeft || isRight) && !(isTop || isBottom)) {
        nw = std::clamp(static_cast<int>(std::lround(pipResizeStartW_ + signedDx)), 160, maxW);
        nh = std::clamp(static_cast<int>(std::lround(static_cast<double>(nw) / aspect)), 100, maxH);
        nw = std::clamp(static_cast<int>(std::lround(static_cast<double>(nh) * aspect)), 160, maxW);
      } else if ((isTop || isBottom) && !(isLeft || isRight)) {
        nh = std::clamp(static_cast<int>(std::lround(pipResizeStartH_ + signedDy)), 100, maxH);
        nw = std::clamp(static_cast<int>(std::lround(static_cast<double>(nh) * aspect)), 160, maxW);
        nh = std::clamp(static_cast<int>(std::lround(static_cast<double>(nw) / aspect)), 100, maxH);
      } else {
        const double dFromH = signedDy * aspect;
        const double effDw = (std::abs(signedDx) >= std::abs(dFromH)) ? signedDx : dFromH;
        nw = std::clamp(static_cast<int>(std::lround(pipResizeStartW_ + effDw)), 160, maxW);
        nh = std::clamp(static_cast<int>(std::lround(static_cast<double>(nw) / aspect)), 100, maxH);
        nw = std::clamp(static_cast<int>(std::lround(static_cast<double>(nh) * aspect)), 160, maxW);
      }
      const int startRight = pipResizeStartX_ + pipResizeStartW_;
      const int startBottom = pipResizeStartY_ + pipResizeStartH_;
      int nx = isLeft ? (startRight - nw) : pipResizeStartX_;
      int ny = isTop ? (startBottom - nh) : pipResizeStartY_;
      nx = std::clamp(nx, work.x, std::max(work.x, work.x + work.width - nw));
      ny = std::clamp(ny, work.y, std::max(work.y, work.y + work.height - nh));
      pipUndockedW_ = nw;
      pipUndockedH_ = nh;
      pipUndockedCenterY_ = ny + nh / 2;
      applyPipWindowBounds(nx, ny, nw, nh, false, false);
      if (pipCanvas_) gtk_widget_queue_draw(pipCanvas_);
      return;
    }

    if (!pipDragging_) return;
    pipDragAccumX_ += dx;
    pipDragAccumY_ += dy;
    const double ptrX = std::clamp(pipDragStartPtrX_ + pipDragAccumX_, static_cast<double>(work.x), static_cast<double>(work.x + work.width));
    pipLastPtrX_ = ptrX;
    pipLastPtrY_ = std::clamp(pipDragStartPtrY_ + pipDragAccumY_, static_cast<double>(work.y), static_cast<double>(work.y + work.height));
    pushPipVelSample(static_cast<int>(std::lround(ptrX)), nowMs());

    if (!pipMoved_ && (pipDragAccumX_ * pipDragAccumX_ + pipDragAccumY_ * pipDragAccumY_) > 16.0) {
      pipMoved_ = true;
      if (pipTabCollapsed_) {
        expandPipFromDockTab(false);
        int curX = 0, curY = 0, curW = 0, curH = 0;
        getPipWindowBounds(curX, curY, curW, curH);
        pipDragStartWinX_ = curX;
        pipDragStartWinY_ = curY;
        pipDragAccumX_ = 0.0;
        pipDragAccumY_ = 0.0;
        pipDragStartPtrX_ = ptrX;
        pipDragStartPtrY_ = pipLastPtrY_;
      }
      pipHover_ = false;
      pipHoverBtn_ = -1;
      if (pipCanvas_) gtk_widget_queue_draw(pipCanvas_);
    }
    if (!pipMoved_) return;

    int wxTmp = 0, wyTmp = 0, curW = pipUndockedW_, curH = pipUndockedH_;
    getPipWindowBounds(wxTmp, wyTmp, curW, curH);
    const int hideOverlap = std::max(36, static_cast<int>(std::lround(curW * 0.20)));
    const int maxOvershoot = std::max(hideOverlap + 32, 160);
    const int minRawX = work.x - maxOvershoot;
    const int maxRawX = std::max(work.x, work.x + work.width - curW) + maxOvershoot;
    int rawX = pipDragStartWinX_ + static_cast<int>(std::lround(pipDragAccumX_));
    if (rawX < minRawX) {
      rawX = minRawX;
      pipDragAccumX_ = static_cast<double>(rawX - pipDragStartWinX_);
    } else if (rawX > maxRawX) {
      rawX = maxRawX;
      pipDragAccumX_ = static_cast<double>(rawX - pipDragStartWinX_);
    }
    const int minRawY = work.y + 8;
    const int maxRawY = std::max(minRawY, work.y + work.height - curH - 8);
    int rawY = pipDragStartWinY_ + static_cast<int>(std::lround(pipDragAccumY_));
    if (rawY < minRawY) {
      rawY = minRawY;
      pipDragAccumY_ = static_cast<double>(rawY - pipDragStartWinY_);
    } else if (rawY > maxRawY) {
      rawY = maxRawY;
      pipDragAccumY_ = static_cast<double>(rawY - pipDragStartWinY_);
    }
    pipLastDragRawX_ = rawX;
    pipLastDragRawY_ = rawY;

    const int cx = std::clamp(rawX, work.x, std::max(work.x, work.x + work.width - curW));
    const int cy = std::clamp(rawY, minRawY, maxRawY);
    const bool bezelLeft = ptrX <= work.x + 6.0 && pipDragAccumX_ <= -18.0;
    const bool bezelRight = ptrX >= work.x + work.width - 6.0 && pipDragAccumX_ >= 18.0;
    stream::FloatingDockEdge nextHint = stream::FloatingDockEdge::NONE;
    if (rawX <= work.x - hideOverlap || bezelLeft) {
      nextHint = stream::FloatingDockEdge::LEFT;
    } else if (rawX + curW >= work.x + work.width + hideOverlap || bezelRight) {
      nextHint = stream::FloatingDockEdge::RIGHT;
    }
    const bool hintChanged = (nextHint != pipDragDockHint_);
    pipDragDockHint_ = nextHint;
    applyPipWindowBounds(cx, cy, curW, curH, false, false);
    if (hintChanged && pipCanvas_) {
      gtk_widget_queue_draw(pipCanvas_);
    }
  }

  static gboolean onPipMotion(GtkWidget* w, GdkEventMotion* ev, gpointer data) {
    auto* self = static_cast<RemoteViewerApp*>(data);
    const int pw = gtk_widget_get_allocated_width(w);
    const int ph = gtk_widget_get_allocated_height(w);
    const bool layerActive = self->isPipWaylandLayerActive();

    if (layerActive && (self->pipDragging_ || self->pipResizing_)) {
      // Primary path: zwp_relative_pointer_v1 feeds unclipped global deltas directly with zero
      // surface-origin feedback loop.
      if (self->pipRelSawEvent_) {
        return TRUE;
      }
      // Fallback (e.g., compositor without relative_pointer or portal NotifyPointerMotionAbsolute
      // when KWin suppresses relative deltas): wait for wl_display_sync + 2 frames (~32ms) so
      // targetX/targetY matches the latched surface origin, then compute exact global pointer
      // delta (committedOrigin + ev->pos - startPtr) - accum so neither double-counting nor
      // screen-edge drift can happen.
      const int64_t now = nowMs();
#if defined(GDK_WINDOWING_WAYLAND) && defined(LDQ_HAVE_WAYLAND_LAYER_SHELL)
      if (self->waylandLayerPip_.isFallbackSyncPending() || now < self->pipFallbackUnlockMs_) {
        return TRUE;
      }
      const int prevX = self->waylandLayerPip_.targetX();
      const int prevY = self->waylandLayerPip_.targetY();
      const double curPtrX = static_cast<double>(prevX) + ev->x;
      const double curPtrY = static_cast<double>(prevY) + ev->y;
      const double dx = (curPtrX - self->pipDragStartPtrX_) - self->pipDragAccumX_;
      const double dy = (curPtrY - self->pipDragStartPtrY_) - self->pipDragAccumY_;
      if (std::abs(dx) >= 1.0 || std::abs(dy) >= 1.0) {
        self->applyPipDragDelta(dx, dy);
        if (self->waylandLayerPip_.targetX() != prevX || self->waylandLayerPip_.targetY() != prevY) {
          self->waylandLayerPip_.requestFallbackSync();
          self->pipFallbackUnlockMs_ = now + 32;
        }
      }
#else
      (void)now;
#endif
      return TRUE;
    }

    if (self->pipDragging_ && self->pipWin_) {
      const double dx = ev->x_root - self->pipDragStartRootX_;
      const double dy = ev->y_root - self->pipDragStartRootY_;
      self->pushPipVelSample(static_cast<int>(std::lround(ev->x_root)), nowMs());
      if (!self->pipMoved_ && (dx * dx + dy * dy) > 16.0) {
        self->pipMoved_ = true;
        if (self->pipTabCollapsed_) {
          self->expandPipFromDockTab(false);
          int curX = 0, curY = 0, curW = 0, curH = 0;
          self->getPipWindowBounds(curX, curY, curW, curH);
          self->pipDragStartWinX_ = curX;
          self->pipDragStartWinY_ = curY;
        }
        self->pipHover_ = false;
        self->pipHoverBtn_ = -1;
      }
      if (self->pipMoved_) {
        int wxTmp = 0, wyTmp = 0, curW = pw, curH = ph;
        self->getPipWindowBounds(wxTmp, wyTmp, curW, curH);
        const int rawX = self->pipDragStartWinX_ + static_cast<int>(std::lround(dx));
        const int rawY = self->pipDragStartWinY_ + static_cast<int>(std::lround(dy));
        self->pipLastDragRawX_ = rawX;
        self->pipLastDragRawY_ = rawY;
        GdkRectangle work{0, 0, 1920, 1080};
        self->queryPipWorkArea(work, static_cast<int>(std::lround(ev->x_root)), static_cast<int>(std::lround(ev->y_root)));
        bool allowL = true, allowR = true;
        self->queryPipDockAllowance(static_cast<int>(std::lround(ev->x_root)), static_cast<int>(std::lround(ev->y_root)), allowL, allowR);
        const int peekW = stream::computeFloatingDockPeekWidthPx(self->pipLogicalScale());
        int cx = rawX, cy = rawY;
        stream::clampFloatingDragPosition(
            rawX, rawY, curW, curH,
            work.x, work.y, work.width, work.height,
            12, peekW, allowL, allowR, cx, cy);
        const int hideOverlap = std::max(36, static_cast<int>(std::lround(curW * 0.20)));
        const bool bezelLeft = allowL && ev->x_root <= work.x + 6.0 && dx <= -18.0;
        const bool bezelRight = allowR && ev->x_root >= work.x + work.width - 6.0 && dx >= 18.0;
        stream::FloatingDockEdge nextHint = stream::FloatingDockEdge::NONE;
        if (allowL && (cx <= work.x - hideOverlap || bezelLeft)) nextHint = stream::FloatingDockEdge::LEFT;
        else if (allowR && (cx + curW >= work.x + work.width + hideOverlap || bezelRight)) nextHint = stream::FloatingDockEdge::RIGHT;
        self->pipDragDockHint_ = nextHint;
        self->applyPipWindowBounds(cx, cy, curW, curH, false, false);
        gtk_widget_queue_draw(w);
      }
      return TRUE;
    }

    if (self->pipTabCollapsed_) {
      updatePipCursorForPoint(w, ev->x, ev->y, pw, ph, true);
      if (!self->pipTabHover_) {
        self->pipTabHover_ = true;
        gtk_widget_queue_draw(w);
      }
      return FALSE;
    }

    double btnSz = 32.0, pad = 10.0, gap = 8.0;
    computePipButtonMetrics(pw, ph, btnSz, pad, gap);
    const double r = btnSz * 0.5 + 2.0;
    const double closeCx = pad + btnSz * 0.5;
    const double cy = pad + btnSz * 0.5;
    const double restoreCx = pw - pad - btnSz * 0.5;
    const double muteCx = restoreCx - btnSz - gap;
    auto hit = [&](double cx) {
      double dx = ev->x - cx, dy = ev->y - cy;
      return dx * dx + dy * dy <= r * r;
    };
    int nextBtn = -1;
    if (hit(closeCx)) nextBtn = 0;
    else if (hit(muteCx)) nextBtn = 1;
    else if (hit(restoreCx)) nextBtn = 2;

    if (nextBtn >= 0) {
      if (GdkWindow* gwin = gtk_widget_get_window(w)) {
        if (GdkCursor* cur = gdk_cursor_new_from_name(gdk_window_get_display(gwin), "pointer")) {
          gdk_window_set_cursor(gwin, cur);
          g_object_unref(cur);
        }
      }
    } else {
      updatePipCursorForPoint(w, ev->x, ev->y, pw, ph, false);
    }

    const bool changed = !self->pipHover_ || (nextBtn != self->pipHoverBtn_);
    self->pipHover_ = true;
    self->pipHoverBtn_ = nextBtn;
    self->schedulePipControlsAutoHide();
    if (changed) gtk_widget_queue_draw(w);
    return FALSE;
  }

  static gboolean onPipLeave(GtkWidget* w, GdkEventCrossing*, gpointer data) {
    auto* self = static_cast<RemoteViewerApp*>(data);
    if (self->pipDragging_ || self->pipResizing_) return FALSE;
    self->pipHover_ = false;
    self->pipHoverBtn_ = -1;
    self->pipTabHover_ = false;
    if (self->pipAutoHideTimerId_ != 0) {
      g_source_remove(self->pipAutoHideTimerId_);
      self->pipAutoHideTimerId_ = 0;
    }
    gtk_widget_queue_draw(w);
    return FALSE;
  }

  void beginPipInteractionDrag(double localX, double localY, double rootX, double rootY) {
    pipDragging_ = true;
    pipMoved_ = false;
    pipRelSawEvent_ = false;
    pipFallbackUnlockMs_ = 0;
    pipDragAccumX_ = 0.0;
    pipDragAccumY_ = 0.0;
    pipPressLocalX_ = localX;
    pipPressLocalY_ = localY;
    int curW = 0, curH = 0;
    getPipWindowBounds(pipDragStartWinX_, pipDragStartWinY_, curW, curH);
    pipLastDragRawX_ = pipDragStartWinX_;
    pipLastDragRawY_ = pipDragStartWinY_;
    if (isPipWaylandLayerActive()) {
      pipDragStartPtrX_ = static_cast<double>(pipDragStartWinX_) + localX;
      pipDragStartPtrY_ = static_cast<double>(pipDragStartWinY_) + localY;
      pipDragStartRootX_ = pipDragStartPtrX_;
      pipDragStartRootY_ = pipDragStartPtrY_;
      pipLastPtrX_ = pipDragStartPtrX_;
      pipLastPtrY_ = pipDragStartPtrY_;
#if defined(GDK_WINDOWING_WAYLAND) && defined(LDQ_HAVE_WAYLAND_LAYER_SHELL)
      waylandLayerPip_.beginRelativeDrag([this](double dx, double dy) {
        pipRelSawEvent_ = true;
        applyPipDragDelta(dx, dy);
      });
#endif
    } else {
      pipDragStartPtrX_ = rootX;
      pipDragStartPtrY_ = rootY;
      pipDragStartRootX_ = rootX;
      pipDragStartRootY_ = rootY;
      pipLastPtrX_ = rootX;
      pipLastPtrY_ = rootY;
    }
    pipVelCount_ = 0;
    pushPipVelSample(static_cast<int>(std::lround(pipLastPtrX_)), nowMs());
  }

  void endPipWaylandRelativeDrag() {
#if defined(GDK_WINDOWING_WAYLAND) && defined(LDQ_HAVE_WAYLAND_LAYER_SHELL)
    waylandLayerPip_.endRelativeDrag();
#endif
    pipRelSawEvent_ = false;
  }

  static gboolean onPipButtonPress(GtkWidget* w, GdkEventButton* ev, gpointer data) {
    auto* self = static_cast<RemoteViewerApp*>(data);
    if (ev->button != 1) return FALSE;
    const bool layerActive = self->isPipWaylandLayerActive();
    const bool canCustomDrag = !self->isWaylandDisplay() || layerActive;

    if (self->pipTabCollapsed_) {
      if (ev->type == GDK_2BUTTON_PRESS) {
        self->endPipWaylandRelativeDrag();
        self->pipDragging_ = false;
        self->pipMoved_ = false;
        self->expandPipFromDockTab(true);
        return TRUE;
      }
      if (canCustomDrag) {
        self->beginPipInteractionDrag(ev->x, ev->y, ev->x_root, ev->y_root);
        return TRUE;
      }
      self->expandPipFromDockTab(true);
      return TRUE;
    }

    const int pw = gtk_widget_get_allocated_width(w);
    const int ph = gtk_widget_get_allocated_height(w);
    double btnSz = 32.0, pad = 10.0, gap = 8.0;
    computePipButtonMetrics(pw, ph, btnSz, pad, gap);
    const double hitR = btnSz * 0.5 + 2.0;
    const double closeCx = pad + btnSz * 0.5;
    const double cy = pad + btnSz * 0.5;
    const double restoreCx = pw - pad - btnSz * 0.5;
    const double muteCx = restoreCx - btnSz - gap;
    auto dist2 = [&](double cx, double y) {
      double dx = ev->x - cx, dy = ev->y - y;
      return dx * dx + dy * dy;
    };
    if (dist2(closeCx, cy) <= hitR * hitR) {
      self->endPipWaylandRelativeDrag();
      self->shutdownInternal(true);
      return TRUE;
    }
    if (dist2(muteCx, cy) <= hitR * hitR) {
      self->endPipWaylandRelativeDrag();
      self->cfg_.redirectAudio = !self->cfg_.redirectAudio;
      self->syncLocalAudioMuteState();
      self->pushVideoConfigToRemote(true);
      self->schedulePipControlsAutoHide();
      gtk_widget_queue_draw(w);
      return TRUE;
    }
    if (dist2(restoreCx, cy) <= hitR * hitR) {
      self->endPipWaylandRelativeDrag();
      self->exitFloatingMode();
      return TRUE;
    }
    if (ev->type == GDK_2BUTTON_PRESS) {
      self->endPipWaylandRelativeDrag();
      self->pipDragging_ = false;
      self->pipMoved_ = false;
      self->pipLarge_ = !self->pipLarge_;
      GdkRectangle work{0, 0, 1920, 1080};
      self->queryPipWorkArea(work);
      const double scale = self->pipLogicalScale();
      int rw = self->lastVideoW_ > 0 ? self->lastVideoW_ : (self->cfg_.hostScreenWidth > 0 ? self->cfg_.hostScreenWidth : 1920);
      int rh = self->lastVideoH_ > 0 ? self->lastVideoH_ : (self->cfg_.hostScreenHeight > 0 ? self->cfg_.hostScreenHeight : 1080);
      int nw = 480, nh = 270;
      stream::computeFloatingWindowSize(work.width, work.height, scale, rw, rh, self->pipLarge_, nw, nh);
      int wx = 0, wy = 0, ww = pw, wh = ph;
      self->getPipWindowBounds(wx, wy, ww, wh);
      const int cx = wx + ww / 2;
      const int cyMid = wy + wh / 2;
      const int margin = 12;
      const int nx = std::clamp(cx - nw / 2, work.x + margin, std::max(work.x + margin, work.x + work.width - nw - margin));
      const int ny = std::clamp(cyMid - nh / 2, work.y + margin, std::max(work.y + margin, work.y + work.height - nh - margin));
      self->pipUndockedW_ = nw;
      self->pipUndockedH_ = nh;
      self->pipUndockedCenterY_ = ny + nh / 2;
      self->applyPipWindowBounds(nx, ny, nw, nh, false, false);
      return TRUE;
    }
    GdkWindowEdge edge = hitTestPipEdge(ev->x, ev->y, pw, ph);
    if (static_cast<int>(edge) >= 0) {
      if (layerActive) {
        self->pipResizing_ = true;
        self->pipResizeEdge_ = edge;
        self->pipHover_ = false;
        self->pipHoverBtn_ = -1;
        self->pipRelSawEvent_ = false;
        self->pipFallbackUnlockMs_ = 0;
        self->pipDragAccumX_ = 0.0;
        self->pipDragAccumY_ = 0.0;
        self->pipPressLocalX_ = ev->x;
        self->pipPressLocalY_ = ev->y;
        self->getPipWindowBounds(self->pipResizeStartX_, self->pipResizeStartY_,
                                 self->pipResizeStartW_, self->pipResizeStartH_);
        self->pipDragStartPtrX_ = static_cast<double>(self->pipResizeStartX_) + ev->x;
        self->pipDragStartPtrY_ = static_cast<double>(self->pipResizeStartY_) + ev->y;
#if defined(GDK_WINDOWING_WAYLAND) && defined(LDQ_HAVE_WAYLAND_LAYER_SHELL)
        self->waylandLayerPip_.beginRelativeDrag([self](double dx, double dy) {
          self->pipRelSawEvent_ = true;
          self->applyPipDragDelta(dx, dy);
        });
#endif
        gtk_widget_queue_draw(w);
        return TRUE;
      }
      gtk_window_begin_resize_drag(GTK_WINDOW(self->pipWin_), edge,
                                   static_cast<gint>(ev->button), static_cast<gint>(ev->x_root),
                                   static_cast<gint>(ev->y_root), ev->time);
      return TRUE;
    }
    if (!canCustomDrag) {
      gtk_window_begin_move_drag(GTK_WINDOW(self->pipWin_), static_cast<gint>(ev->button),
                                 static_cast<gint>(ev->x_root), static_cast<gint>(ev->y_root), ev->time);
      return TRUE;
    }
    self->beginPipInteractionDrag(ev->x, ev->y, ev->x_root, ev->y_root);
    return TRUE;
  }

  static gboolean onPipButtonRelease(GtkWidget* w, GdkEventButton* ev, gpointer data) {
    auto* self = static_cast<RemoteViewerApp*>(data);
    if (ev->button != 1) return FALSE;
    self->endPipWaylandRelativeDrag();
    if (self->pipResizing_) {
      self->pipResizing_ = false;
      gtk_widget_queue_draw(w);
      return TRUE;
    }
    if (!self->pipDragging_) return FALSE;
    const bool layerActive = self->isPipWaylandLayerActive();
    const double ptrRootX = layerActive ? self->pipLastPtrX_ : ev->x_root;
    const double ptrRootY = layerActive ? self->pipLastPtrY_ : ev->y_root;
    const bool didDrag = self->pipMoved_;
    const float vx = didDrag ? self->computePipVelocityX(static_cast<int>(std::lround(ptrRootX)), nowMs()) : 0.0f;
    self->pipDragging_ = false;
    self->pipMoved_ = false;
    if (!didDrag) {
      if (self->pipTabCollapsed_) {
        self->expandPipFromDockTab(true);
      } else {
        self->pipHover_ = !self->pipHover_;
        if (self->pipHover_) self->schedulePipControlsAutoHide();
        gtk_widget_queue_draw(w);
      }
      return TRUE;
    }

    int wx = 0, wy = 0, ww = self->pipUndockedW_, wh = self->pipUndockedH_;
    self->getPipWindowBounds(wx, wy, ww, wh);
    GdkRectangle work{0, 0, 1920, 1080};
    self->queryPipWorkArea(work, static_cast<int>(std::lround(ptrRootX)), static_cast<int>(std::lround(ptrRootY)));
    bool allowL = true, allowR = true;
    self->queryPipDockAllowance(static_cast<int>(std::lround(ptrRootX)), static_cast<int>(std::lround(ptrRootY)), allowL, allowR);
    const double scale = self->pipLogicalScale();
    const int peekW = stream::computeFloatingDockPeekWidthPx(scale);
    const int evalX = layerActive ? self->pipLastDragRawX_ : wx;
    const int evalY = layerActive ? self->pipLastDragRawY_ : wy;
    auto decision = stream::decideFloatingReleaseTarget(
        evalX, evalY, vx, self->pipDockEdge_,
        ww, wh, work.x, work.y, work.width, work.height,
        peekW, 12, scale, allowL, allowR);
    if (self->pipDockEdge_ == stream::FloatingDockEdge::NONE && decision.dockEdge == stream::FloatingDockEdge::NONE) {
      const double totalDx = ptrRootX - self->pipDragStartRootX_;
      if (self->pipDragDockHint_ == stream::FloatingDockEdge::LEFT && allowL) {
        decision.dockEdge = stream::FloatingDockEdge::LEFT;
      } else if (self->pipDragDockHint_ == stream::FloatingDockEdge::RIGHT && allowR) {
        decision.dockEdge = stream::FloatingDockEdge::RIGHT;
      } else if (allowL && ptrRootX <= work.x + 6.0 && totalDx <= -18.0) {
        decision.dockEdge = stream::FloatingDockEdge::LEFT;
      } else if (allowR && ptrRootX >= work.x + work.width - 6.0 && totalDx >= 18.0) {
        decision.dockEdge = stream::FloatingDockEdge::RIGHT;
      }
    }
    self->pipDragDockHint_ = decision.dockEdge;
    if (decision.dockEdge != stream::FloatingDockEdge::NONE) {
      self->pipUndockedW_ = std::max(160, ww);
      self->pipUndockedH_ = std::max(100, wh);
      self->pipUndockedCenterY_ = decision.targetY + wh / 2;
      self->collapsePipToDockTab(decision.dockEdge);
    } else {
      self->pipDockEdge_ = stream::FloatingDockEdge::NONE;
      self->pipUndockedW_ = std::max(160, ww);
      self->pipUndockedH_ = std::max(100, wh);
      self->pipUndockedCenterY_ = decision.targetY + wh / 2;
      self->applyPipWindowBounds(decision.targetX, decision.targetY, ww, wh, false, false);
      gtk_widget_queue_draw(w);
    }
    return TRUE;
  }

  // ---------- Main Window & Input Event Handlers ----------

  static gboolean onMainDeleteEvent(GtkWidget*, GdkEvent*, gpointer data) {
    static_cast<RemoteViewerApp*>(data)->shutdownInternal(true);
    return TRUE;
  }

  static gboolean onWindowStateEvent(GtkWidget*, GdkEventWindowState* ev, gpointer data) {
    auto* self = static_cast<RemoteViewerApp*>(data);
    bool wasMax = self->isMaximized_;
    const GdkWindowState tiledMask = static_cast<GdkWindowState>(
        GDK_WINDOW_STATE_TILED |
        GDK_WINDOW_STATE_TOP_TILED |
        GDK_WINDOW_STATE_BOTTOM_TILED |
        GDK_WINDOW_STATE_LEFT_TILED |
        GDK_WINDOW_STATE_RIGHT_TILED);
    self->isMaximized_ = (ev->new_window_state & GDK_WINDOW_STATE_MAXIMIZED) != 0;
    self->isMinimized_ = (ev->new_window_state & GDK_WINDOW_STATE_ICONIFIED) != 0;
    self->fullscreen_ = (ev->new_window_state & GDK_WINDOW_STATE_FULLSCREEN) != 0;
    self->isTiled_ = (ev->new_window_state & tiledMask) != 0;
    // On X11, an active keyboard grab suppresses FocusOut (NotifyWhileGrabbed) when another window
    // becomes active; _NET_WM_STATE_FOCUSED (GDK_WINDOW_STATE_FOCUSED) still tracks real activation.
    if ((ev->changed_mask & GDK_WINDOW_STATE_FOCUSED) != 0) {
      const bool winFocused = (ev->new_window_state & GDK_WINDOW_STATE_FOCUSED) != 0;
      const bool wasFocused = self->hasFocus_;
      self->hasFocus_ = winFocused;
      if (!winFocused) {
        self->releaseAllHeldKeys();
        if (self->imCtx_) {
          gtk_im_context_focus_out(self->imCtx_);
        }
      } else if (!wasFocused && self->interceptPaused_) {
        self->interceptPaused_ = false;
        self->queueCanvasRedraw();
      }
    }
    self->syncWindowRoundedState();
    self->syncX11AspectHints();
    self->streamClient_.setMinimized(self->isMinimized_);
    self->syncLocalAudioMuteState();
    self->updateShortcutInterceptState();
    if (self->isMinimized_) {
      self->releaseAllHeldKeys();
      if (self->hudPanel_.isDockedOutside() && self->hudPanel_.isOpen()) {
        self->hudPanel_.close();
      }
    }
    if (wasMax != self->isMaximized_) {
      self->scheduleDynamicResize(true);
    }
    return FALSE;
  }

  static void onCompositedChanged(GtkWidget*, gpointer data) {
    static_cast<RemoteViewerApp*>(data)->syncWindowRoundedState();
  }

  static gboolean onFocusIn(GtkWidget*, GdkEventFocus*, gpointer data) {
    auto* self = static_cast<RemoteViewerApp*>(data);
    const bool wasFocused = self->hasFocus_;
    self->hasFocus_ = true;
    // Only auto-resume hotkey interception on a real unfocused -> focused transition;
    // synthetic NotifyUngrab FocusIn after Ctrl+Alt ungrab must NOT immediately re-grab.
    if (!wasFocused && self->interceptPaused_) {
      self->interceptPaused_ = false;
      self->queueCanvasRedraw();
    }
    self->syncLocalAudioMuteState();
    self->updateShortcutInterceptState();
    if (self->cfg_.isAndroidHost() && self->imCtx_) {
      gtk_im_context_focus_in(self->imCtx_);
    }
    self->pushLocalClipboard(false);
    return FALSE;
  }

  static gboolean onFocusOut(GtkWidget*, GdkEventFocus*, gpointer data) {
    auto* self = static_cast<RemoteViewerApp*>(data);
    self->hasFocus_ = false;
    self->releaseAllHeldKeys();
    self->syncLocalAudioMuteState();
    self->updateShortcutInterceptState();
    if (self->imCtx_) {
      gtk_im_context_focus_out(self->imCtx_);
    }
    return FALSE;
  }

  static gboolean onMainMapEvent(GtkWidget*, GdkEvent*, gpointer data) {
    auto* self = static_cast<RemoteViewerApp*>(data);
    if (!self || self->isWaylandDisplay() || self->restoreIdleId_ != 0) return FALSE;
    self->restoreIdleId_ = g_idle_add(+[](gpointer d) -> gboolean {
      auto* app = static_cast<RemoteViewerApp*>(d);
      if (!app) return G_SOURCE_REMOVE;
      app->restoreIdleId_ = 0;
      if (app->shuttingDown_ || !app->mainWin_) return G_SOURCE_REMOVE;
      if (app->restorePosPending_) {
        app->restorePosPending_ = false;
        if (!app->fullscreen_ && !app->isMaximized_ && !app->isFloating_) {
          int wx = 0, wy = 0;
          gtk_window_get_position(GTK_WINDOW(app->mainWin_), &wx, &wy);
          if (std::abs(wx - app->restoreTargetX_) > 2 || std::abs(wy - app->restoreTargetY_) > 2) {
            gtk_window_move(GTK_WINDOW(app->mainWin_), app->restoreTargetX_, app->restoreTargetY_);
          }
          app->normalX_ = app->restoreTargetX_;
          app->normalY_ = app->restoreTargetY_;
          app->hasNormalPos_ = true;
        }
      }
      app->syncX11AspectHints(true);
      return G_SOURCE_REMOVE;
    }, self);
    return FALSE;
  }

  static gboolean onMainConfigure(GtkWidget* w, GdkEventConfigure*, gpointer data) {
    auto* self = static_cast<RemoteViewerApp*>(data);
    if (!self->fullscreen_ && !self->isMaximized_ && !self->isFloating_) {
      GdkWindow* gw = gtk_widget_get_window(w);
      GdkWindowState st = gw ? gdk_window_get_state(gw) : static_cast<GdkWindowState>(0);
      const GdkWindowState nonNormal = static_cast<GdkWindowState>(
          GDK_WINDOW_STATE_MAXIMIZED | GDK_WINDOW_STATE_FULLSCREEN | GDK_WINDOW_STATE_ICONIFIED |
          GDK_WINDOW_STATE_TILED | GDK_WINDOW_STATE_TOP_TILED | GDK_WINDOW_STATE_BOTTOM_TILED |
          GDK_WINDOW_STATE_LEFT_TILED | GDK_WINDOW_STATE_RIGHT_TILED);
      if ((st & nonNormal) == 0) {
        int ww = 0, wh = 0;
        gtk_window_get_size(GTK_WINDOW(w), &ww, &wh);
        if (ww >= self->minClientWidthDip() && wh >= 200) {
          self->normalW_ = ww;
          self->normalH_ = wh;
        }
        if (!self->isWaylandDisplay() && !self->restorePosPending_ && gtk_widget_get_mapped(w)) {
          int wx = 0, wy = 0;
          gtk_window_get_position(GTK_WINDOW(w), &wx, &wy);
          self->normalX_ = wx;
          self->normalY_ = wy;
          self->hasNormalPos_ = true;
        }
      }
    }
    if (self->hudPanel_.isOpen() && self->hudPanel_.isDockedOutside()) {
      self->hudPanel_.repositionIfDocked(self->canvasW_, self->canvasH_, self->capsuleFraction_);
    }
    self->syncX11AspectHints();
    return FALSE;
  }

  static void onCanvasSizeAllocate(GtkWidget*, GtkAllocation* alloc, gpointer data) {
    auto* self = static_cast<RemoteViewerApp*>(data);
    if (alloc->width == self->canvasW_ && alloc->height == self->canvasH_) return;
    self->canvasW_ = alloc->width;
    self->canvasH_ = alloc->height;
    self->syncX11AspectHints();
    const bool isPendingSnap = (self->pendingSnapW_ > 0 &&
                                std::abs(alloc->width - self->pendingSnapW_) <= 2 &&
                                std::abs(alloc->height - self->pendingSnapH_) <= 2);
    if (isPendingSnap) {
      self->pendingSnapW_ = 0;
      self->pendingSnapH_ = 0;
      self->lastStableCanvasW_ = alloc->width;
      self->lastStableCanvasH_ = std::max(1, alloc->height - self->androidBottomNavHeightPx());
    } else {
      self->scheduleDynamicResize(false);
    }
    if (self->hudPanel_.isOpen()) {
      self->hudPanel_.updateSnapshot(self->buildHudSnapshot(), self->canvasW_, self->canvasH_, self->capsuleFraction_);
    }
  }

  static void onDragDataReceived(GtkWidget*, GdkDragContext* ctx, gint, gint, GtkSelectionData* sel, guint, guint time, gpointer data) {
    auto* self = static_cast<RemoteViewerApp*>(data);
    std::vector<std::string> paths;
    if (gchar** uris = gtk_selection_data_get_uris(sel)) {
      for (int i = 0; uris[i] != nullptr; ++i) {
        gchar* localPath = g_filename_from_uri(uris[i], nullptr, nullptr);
        if (localPath) {
          paths.emplace_back(localPath);
          g_free(localPath);
        }
      }
      g_strfreev(uris);
    }
    if (!paths.empty()) {
      self->ctrlClient_.sendUploadDroppedFiles(paths);
      self->showToast("已开始上传 " + std::to_string(paths.size()) + " 项到被控端桌面");
    }
    gtk_drag_finish(ctx, !paths.empty(), FALSE, time);
  }

  static gboolean onCanvasMotion(GtkWidget*, GdkEventMotion* ev, gpointer data) {
    auto* self = static_cast<RemoteViewerApp*>(data);
    return self->handleCanvasMotion(ev);
  }

  gboolean handleCanvasMotion(GdkEventMotion* ev) {
    if (hudPanel_.isOpen() || hudPanel_.isWaitModalVisible()) return FALSE;

    // 1. Dragging floating orb vertically
    if (draggingCapsule_ || draggingImeOrb_ || draggingMicOrb_) {
      double dy = ev->y - capsuleDragStartY_;
      if (std::fabs(dy) >= 5.0) capsuleDidDrag_ = true;
      const double capH = 42.0;
      const double minY = 8.0;
      const double maxY = std::max(minY + 1.0, static_cast<double>(canvasH_) - capH - 8.0 - androidBottomNavHeightPx());
      capsuleFraction_ = std::clamp((capsuleDragOriginY_ + dy - minY) / (maxY - minY), 0.0, 1.0);
      queueCanvasRedraw();
      return TRUE;
    }

    // 2. Android bottom nav upward swipe takeover
    if (androidNavPressed_) {
      const RectD nav = computeAndroidNavRect(canvasW_, canvasH_);
      const double relY = ev->y - nav.y;
      if (!androidNavSwiping_ && relY < 0.0 && !viewOnly_ && lastVideoW_ > 0 && lastVideoH_ > 0) {
        androidNavSwiping_ = true;
        auto fit = computeVideoFitRect(canvasW_, canvasH_);
        double sxD = 0, syD = 0;
        hud_fmt::computeAndroidBottomNavCanvasSwipePoint(true, androidNavDownX_ - fit.x, androidNavDownY_ - nav.y,
                                                         ev->x - fit.x, relY, fit.w, fit.h, sxD, syD);
        uint16_t rx = 0, ry = 0;
        stream::mapClientFloatToStreamCoords(fit.x + sxD, fit.y + syD, fit, lastVideoW_, lastVideoH_, rx, ry);
        streamClient_.sendMouseButton(1, true, rx, ry);
      }
      if (androidNavSwiping_ && lastVideoW_ > 0 && lastVideoH_ > 0) {
        auto fit = computeVideoFitRect(canvasW_, canvasH_);
        double sxD = 0, syD = 0;
        hud_fmt::computeAndroidBottomNavCanvasSwipePoint(false, androidNavDownX_ - fit.x, androidNavDownY_ - nav.y,
                                                         ev->x - fit.x, relY, fit.w, fit.h, sxD, syD);
        uint16_t rx = 0, ry = 0;
        stream::mapClientFloatToStreamCoords(fit.x + sxD, fit.y + syD, fit, lastVideoW_, lastVideoH_, rx, ry);
        streamClient_.queueMouseMove(rx, ry);
      }
      return TRUE;
    }

    // 3. Hover check for floating orbs / nav bar
    const RectD cap = computeCapsuleRect(canvasW_, canvasH_);
    const bool overCap = cap.contains(ev->x, ev->y);
    const bool overIme = shouldShowAndroidImeOrb() && computeAndroidImeOrbRect(canvasW_, canvasH_, cap).contains(ev->x, ev->y);
    const bool overMic = shouldShowMicFloatingOrb() && computeAndroidImeOrbRect(canvasW_, canvasH_, cap).contains(ev->x, ev->y);
    const bool overNav = androidBottomNavHeightPx() > 0 && computeAndroidNavRect(canvasW_, canvasH_).contains(ev->x, ev->y);
    const bool overChrome = overCap || overIme || overMic || overNav;
    if (overCap != hoverCapsule_ || overIme != hoverImeOrb_ || overMic != hoverMicOrb_ || overChrome != hoveringHudChrome_) {
      hoverCapsule_ = overCap;
      hoverImeOrb_ = overIme;
      hoverMicOrb_ = overMic;
      hoveringHudChrome_ = overChrome;
      reapplyCurrentCursor();
      queueCanvasRedraw();
    }
    if (overChrome) return TRUE;

    // 4. Forward mouse move to remote host
    if (viewOnly_ || !streamClient_.isConnected() || lastVideoW_ <= 0 || lastVideoH_ <= 0) return FALSE;
    auto fit = computeVideoFitRect(canvasW_, canvasH_);
    if (cfg_.isAndroidHost()) {
      auto res = androidDragFilter_.onMouseMove((ev->state & GDK_BUTTON1_MASK) != 0,
                                                static_cast<int>(ev->x), static_cast<int>(ev->y),
                                                fit, static_cast<uint32_t>(lastVideoW_), static_cast<uint32_t>(lastVideoH_));
      if (res.action == stream::AndroidLeftDragResult::Action::EmitBoundaryUp) {
        streamClient_.sendMouseButton(1, false, res.streamX, res.streamY);
        return TRUE;
      }
      if (res.action == stream::AndroidLeftDragResult::Action::DropAfterExit) {
        return TRUE;
      }
    }
    uint16_t sx = 0, sy = 0;
    stream::mapClientFloatToStreamCoords(ev->x, ev->y, fit, static_cast<uint32_t>(lastVideoW_), static_cast<uint32_t>(lastVideoH_), sx, sy);
    streamClient_.queueMouseMove(sx, sy);
    return TRUE;
  }

  static gboolean onCanvasButtonPress(GtkWidget*, GdkEventButton* ev, gpointer data) {
    return static_cast<RemoteViewerApp*>(data)->handleCanvasButton(ev, true);
  }

  static gboolean onCanvasButtonRelease(GtkWidget*, GdkEventButton* ev, gpointer data) {
    return static_cast<RemoteViewerApp*>(data)->handleCanvasButton(ev, false);
  }

  gboolean handleCanvasButton(GdkEventButton* ev, bool isDown) {
    if (ev->type == GDK_2BUTTON_PRESS || ev->type == GDK_3BUTTON_PRESS) return TRUE;
    if (hudPanel_.isWaitModalVisible()) return FALSE;
    if (hudPanel_.isOpen()) {
      if (isDown && hudPanel_.isDockedOutside()) {
        suppressNextCanvasRelease_ = true;
        hudPanel_.close();
        gtk_widget_grab_focus(canvasArea_);
        reapplyCurrentCursor();
        updateShortcutInterceptState();
        queueCanvasRedraw();
        return TRUE;
      }
      return FALSE;
    }
    if (!isDown && suppressNextCanvasRelease_) {
      suppressNextCanvasRelease_ = false;
      return TRUE;
    }

    if (isDown) {
      gtk_widget_grab_focus(canvasArea_);
      if (interceptPaused_) {
        interceptPaused_ = false;
        updateShortcutInterceptState();
        queueCanvasRedraw();
      }
    }

    const RectD cap = computeCapsuleRect(canvasW_, canvasH_);
    if (isDown && ev->button == 1 && cap.contains(ev->x, ev->y)) {
      draggingCapsule_ = true;
      capsuleDidDrag_ = false;
      capsuleDragStartY_ = ev->y;
      capsuleDragOriginY_ = cap.y;
      return TRUE;
    }
    if (!isDown && ev->button == 1 && draggingCapsule_) {
      draggingCapsule_ = false;
      if (capsuleDidDrag_) {
        saveHudCapsuleFraction(capsuleFraction_);
      } else {
        releaseAllHeldKeys();
        hudPanel_.open(HudPage::Home, buildHudSnapshot(), canvasW_, canvasH_, capsuleFraction_);
        reapplyCurrentCursor();
        updateShortcutInterceptState();
        queueCanvasRedraw();
      }
      return TRUE;
    }

    if (isDown && ev->button == 1 && shouldShowAndroidImeOrb() &&
        computeAndroidImeOrbRect(canvasW_, canvasH_, cap).contains(ev->x, ev->y)) {
      draggingImeOrb_ = true;
      capsuleDidDrag_ = false;
      capsuleDragStartY_ = ev->y;
      capsuleDragOriginY_ = cap.y;
      return TRUE;
    }
    if (!isDown && ev->button == 1 && draggingImeOrb_) {
      draggingImeOrb_ = false;
      if (capsuleDidDrag_) {
        saveHudCapsuleFraction(capsuleFraction_);
      } else if (shouldShowAndroidImeOrb() && !viewOnly_ &&
                 computeAndroidImeOrbRect(canvasW_, canvasH_, cap).contains(ev->x, ev->y)) {
        streamClient_.sendSpecialAction(stream::SPECIAL_ANDROID_SWITCH_IME);
      }
      return TRUE;
    }

    if (isDown && ev->button == 1 && shouldShowMicFloatingOrb() &&
        computeAndroidImeOrbRect(canvasW_, canvasH_, cap).contains(ev->x, ev->y)) {
      draggingMicOrb_ = true;
      capsuleDidDrag_ = false;
      capsuleDragStartY_ = ev->y;
      capsuleDragOriginY_ = cap.y;
      return TRUE;
    }
    if (!isDown && ev->button == 1 && draggingMicOrb_) {
      draggingMicOrb_ = false;
      if (capsuleDidDrag_) {
        saveHudCapsuleFraction(capsuleFraction_);
      } else if (shouldShowMicFloatingOrb() &&
                 computeAndroidImeOrbRect(canvasW_, canvasH_, cap).contains(ev->x, ev->y)) {
        if (micTimerId_ != 0) {
          stopMicrophone();
        } else {
          startMicrophone();
        }
        refreshHudSnapshot();
        queueCanvasRedraw();
      }
      return TRUE;
    }

    if (androidBottomNavHeightPx() > 0) {
      const RectD nav = computeAndroidNavRect(canvasW_, canvasH_);
      if (isDown && ev->button == 1 && nav.contains(ev->x, ev->y)) {
        androidNavPressed_ = true;
        androidNavSwiping_ = false;
        androidNavDownX_ = ev->x;
        androidNavDownY_ = ev->y;
        return TRUE;
      }
      if (!isDown && ev->button == 1 && androidNavPressed_) {
        androidNavPressed_ = false;
        if (androidNavSwiping_) {
          androidNavSwiping_ = false;
          if (!viewOnly_ && lastVideoW_ > 0 && lastVideoH_ > 0) {
            auto fit = computeVideoFitRect(canvasW_, canvasH_);
            double sxD = 0, syD = 0;
            hud_fmt::computeAndroidBottomNavCanvasSwipePoint(false, androidNavDownX_ - fit.x, androidNavDownY_ - nav.y,
                                                             ev->x - fit.x, ev->y - nav.y, fit.w, fit.h, sxD, syD);
            uint16_t rx = 0, ry = 0;
            stream::mapClientFloatToStreamCoords(fit.x + sxD, fit.y + syD, fit, lastVideoW_, lastVideoH_, rx, ry);
            streamClient_.sendMouseButton(1, false, rx, ry);
          }
        } else if (!viewOnly_ && nav.contains(ev->x, ev->y)) {
          int tab = hud_fmt::resolveAndroidBottomNavTabIndex(ev->x - nav.x, nav.w);
          streamClient_.sendSpecialAction(hud_fmt::androidBottomNavActionForTab(tab));
        }
        return TRUE;
      }
    }

    if (viewOnly_ || !streamClient_.isConnected() || lastVideoW_ <= 0 || lastVideoH_ <= 0) return FALSE;
    uint8_t protoBtn = 0;
    switch (ev->button) {
      case 1: protoBtn = 1; break;  // Left
      case 3: protoBtn = 2; break;  // Right
      case 2: protoBtn = 3; break;  // Middle
      case 8: protoBtn = 4; break;  // X1 Back
      case 9: protoBtn = 5; break;  // X2 Forward
      default: return FALSE;
    }
    auto fit = computeVideoFitRect(canvasW_, canvasH_);
    uint16_t sx = 0, sy = 0;
    stream::mapClientFloatToStreamCoords(ev->x, ev->y, fit, static_cast<uint32_t>(lastVideoW_), static_cast<uint32_t>(lastVideoH_), sx, sy);

    if (cfg_.isAndroidHost() && protoBtn == 1) {
      if (isDown) {
        androidDragFilter_.onLeftButtonDown(static_cast<int>(ev->x), static_cast<int>(ev->y), fit, sx, sy);
        if (imCtx_) {
          GdkRectangle loc{static_cast<int>(ev->x), static_cast<int>(ev->y), 2, 24};
          gtk_im_context_set_cursor_location(imCtx_, &loc);
        }
      } else {
        auto res = androidDragFilter_.onLeftButtonUp();
        if (res.action == stream::AndroidLeftDragResult::Action::DropAfterExit) return TRUE;
      }
    }

    streamClient_.sendMouseButton(protoBtn, isDown, sx, sy);
    return TRUE;
  }

  static gboolean onCanvasScroll(GtkWidget*, GdkEventScroll* ev, gpointer data) {
    auto* self = static_cast<RemoteViewerApp*>(data);
    if (self->viewOnly_ || self->hudPanel_.isOpen() || self->hudPanel_.isWaitModalVisible() || !self->streamClient_.isConnected()) {
      return FALSE;
    }
    int16_t dx = 0, dy = 0;
    switch (ev->direction) {
      case GDK_SCROLL_UP:    dy = 120; break;
      case GDK_SCROLL_DOWN:  dy = -120; break;
      case GDK_SCROLL_RIGHT: dx = 120; break;
      case GDK_SCROLL_LEFT:  dx = -120; break;
      case GDK_SCROLL_SMOOTH: {
        self->smoothScrollAccX_ += ev->delta_x * 120.0;
        self->smoothScrollAccY_ += -ev->delta_y * 120.0;
        int ix = static_cast<int>(std::trunc(self->smoothScrollAccX_));
        int iy = static_cast<int>(std::trunc(self->smoothScrollAccY_));
        self->smoothScrollAccX_ -= ix;
        self->smoothScrollAccY_ -= iy;
        dx = static_cast<int16_t>(std::clamp(ix, -1200, 1200));
        dy = static_cast<int16_t>(std::clamp(iy, -1200, 1200));
        break;
      }
      default: break;
    }
    if (dx != 0 || dy != 0) {
      self->streamClient_.sendMouseScroll(dx, dy);
    }
    return TRUE;
  }

  static gboolean onCanvasLeave(GtkWidget*, GdkEventCrossing*, gpointer data) {
    auto* self = static_cast<RemoteViewerApp*>(data);
    if (self->hoverCapsule_ || self->hoverImeOrb_ || self->hoverMicOrb_) {
      self->hoverCapsule_ = false;
      self->hoverImeOrb_ = false;
      self->hoverMicOrb_ = false;
      self->hoveringHudChrome_ = false;
      self->queueCanvasRedraw();
    }
    return FALSE;
  }

  static gboolean onKeyPress(GtkWidget*, GdkEventKey* ev, gpointer data) {
    return static_cast<RemoteViewerApp*>(data)->handleKeyEvent(ev, true);
  }

  static gboolean onKeyRelease(GtkWidget*, GdkEventKey* ev, gpointer data) {
    return static_cast<RemoteViewerApp*>(data)->handleKeyEvent(ev, false);
  }

  gboolean handleKeyEvent(GdkEventKey* ev, bool isDown) {
    if (!isWaylandDisplay() && x11KbdGrabbed_ && !isMainWinFocusedX11()) {
      dropStaleX11GrabIfUnfocused();
      return FALSE;
    }
    if (hudPanel_.isWaitModalVisible()) {
      if (isDown && ev->keyval == GDK_KEY_Escape) {
        shutdownInternal(true);
        return TRUE;
      }
      return FALSE;
    }
    if (hudPanel_.isOpen()) {
      if (isDown && ev->keyval == GDK_KEY_Escape) {
        hudPanel_.close();
        gtk_widget_grab_focus(canvasArea_);
        reapplyCurrentCursor();
        updateShortcutInterceptState();
        queueCanvasRedraw();
        return TRUE;
      }
      return FALSE;
    }

    const bool ctrlDown = (ev->state & GDK_CONTROL_MASK) != 0;
    const bool altDown = (ev->state & GDK_MOD1_MASK) != 0;
    const bool isCtrlKey = (ev->keyval == GDK_KEY_Control_L || ev->keyval == GDK_KEY_Control_R);
    const bool isAltKey = (ev->keyval == GDK_KEY_Alt_L || ev->keyval == GDK_KEY_Alt_R);

    // Track standalone Ctrl+Alt press/release escape chord
    if (isDown) {
      if ((ctrlDown && isAltKey) || (altDown && isCtrlKey)) {
        ctrlAltChordArmed_ = true;
      } else if (!isCtrlKey && !isAltKey) {
        ctrlAltChordArmed_ = false;
      }
    } else if (ctrlAltChordArmed_ && (isCtrlKey || isAltKey)) {
      ctrlAltChordArmed_ = false;
      releaseAllHeldKeys();
      interceptPaused_ = !interceptPaused_;
      updateShortcutInterceptState();
      showToast(interceptPaused_ ? "热键拦截已暂停，按 Ctrl+Alt 或点击画面恢复" : "已恢复全键盘按键拦截");
      refreshHudSnapshot();
      queueCanvasRedraw();
      return TRUE;
    }

    // Emergency escape hotkeys (always consumed locally)
    if (isDown && ctrlDown && altDown) {
      if (ev->keyval == GDK_KEY_Return || ev->keyval == GDK_KEY_KP_Enter ||
          ev->keyval == GDK_KEY_Pause || ev->keyval == GDK_KEY_Break) {
        releaseAllHeldKeys();
        applyFullscreen(!fullscreen_, true);
        return TRUE;
      }
      if (ev->keyval == GDK_KEY_Home) {
        releaseAllHeldKeys();
        hudPanel_.open(HudPage::Home, buildHudSnapshot(), canvasW_, canvasH_, capsuleFraction_);
        reapplyCurrentCursor();
        updateShortcutInterceptState();
        queueCanvasRedraw();
        return TRUE;
      }
    }
    if (isDown && ev->keyval == GDK_KEY_F11 && (!cfg_.interceptSystemKeys || interceptPaused_)) {
      applyFullscreen(!fullscreen_, true);
      return TRUE;
    }

    if (viewOnly_ || !streamClient_.isConnected()) return TRUE;

    // Android host: route regular typing through local GtkIMContext for seamless CJK input
    if (cfg_.isAndroidHost() && imCtx_) {
      if (gtk_im_context_filter_keypress(imCtx_, ev)) {
        return TRUE;
      }
      if (!keymap::isAndroidLocalImeAllowedKeyval(ev->keyval, ctrlDown, altDown, imeComposing_)) {
        return TRUE;
      }
    }

    keymap::WinScancode sc = keymap::gdkEventToWinScancode(ev->hardware_keycode, ev->keyval);
    if (!sc.valid()) return TRUE;

    const uint32_t packed = (static_cast<uint32_t>(sc.code) << 1) | (sc.extended ? 1U : 0U);
    if (isDown) heldKeys_.insert(packed);
    else heldKeys_.erase(packed);

    bool hasNumLock = false;
    bool numLockOn = false;
    if (isDown && stream::isNumpadDigitOrDecimalScancode(sc.code, sc.extended)) {
      hasNumLock = true;
      if (GdkDisplay* disp = gdk_display_get_default()) {
        if (GdkKeymap* km = gdk_keymap_get_for_display(disp)) {
          numLockOn = gdk_keymap_get_num_lock_state(km) != FALSE;
        }
      }
    }

    streamClient_.sendKeyEvent(sc.code, isDown, sc.extended, hasNumLock, numLockOn);
    return TRUE;
  }

  // ---------- Periodic 500ms Timer ----------

  static gboolean onTickTimer(gpointer data) {
    static_cast<RemoteViewerApp*>(data)->onTick();
    return G_SOURCE_CONTINUE;
  }

  void onTick() {
    dropStaleX11GrabIfUnfocused();
    const int64_t now = nowMs();
    if (hudPanel_.isWaitModalVisible() && !sessionEnded_) {
      if (waitStartMs_ == 0) waitStartMs_ = now;
      hudPanel_.updateWaitModalElapsed("已等待 " + hud_fmt::formatElapsedMmSs((now - waitStartMs_) / 1000));
      if (reconnecting_ && !autoRetryPaused_ && !hasVideoInfo_ && now - lastAutoRetryMs_ >= autoRetryIntervalMs_) {
        lastAutoRetryMs_ = now;
        autoRetryIntervalMs_ = 10000;
        if (cfg_.transportMode == "DIRECT_TCP") {
          startStreamConnection();
        } else {
          ctrlClient_.sendRetryReconnect();
        }
      }
    }
    if (isAdaptingResolution_ && adaptingClearAtMs_ > 0 && now >= adaptingClearAtMs_) {
      clearAdaptingResolution();
      refreshHudSnapshot();
      queueCanvasRedraw();
    }
    if (!toastText_.empty() && now >= toastExpireMs_) {
      toastText_.clear();
      toastAlpha_ = 0.0;
      if (toastAnimTimerId_ != 0) {
        g_source_remove(toastAnimTimerId_);
        toastAnimTimerId_ = 0;
      }
      queueToastRedraw();
    }
    if (++tickCount_ % 2 == 0) {
      if (tickCount_ % 20 == 0) networkLabel_ = detectLocalNetworkLabel();
      if (showStatsHud_) queueCanvasRedraw();
      if (hudPanel_.isOpen() && (hudPanel_.currentPage() == HudPage::Network || hudPanel_.currentPage() == HudPage::Home)) {
        hudPanel_.updateLiveTelemetryOnly(buildHudSnapshot());
      }
    }
  }

  // ---------- Clean Shutdown ----------

  void shutdownInternal(bool notifyController) {
    if (shuttingDown_) return;
    stopMicrophone();
    shuttingDown_ = true;

    if (tickTimerId_ != 0) { g_source_remove(tickTimerId_); tickTimerId_ = 0; }
    if (resizeTimerId_ != 0) { g_source_remove(resizeTimerId_); resizeTimerId_ = 0; }
    if (restoreIdleId_ != 0) { g_source_remove(restoreIdleId_); restoreIdleId_ = 0; }
    if (toastAnimTimerId_ != 0) { g_source_remove(toastAnimTimerId_); toastAnimTimerId_ = 0; }
    if (pipAutoHideTimerId_ != 0) { g_source_remove(pipAutoHideTimerId_); pipAutoHideTimerId_ = 0; }
    stopPipDockSettleTimer();
    if (sizingEdge_ != 0) finishActiveAspectResize();
    gdk_event_handler_set(+[](GdkEvent* ev, gpointer) { gtk_main_do_event(ev); }, nullptr, nullptr);
    if (clipboard_ && clipSignalId_ != 0) {
      g_signal_handler_disconnect(clipboard_, clipSignalId_);
      clipSignalId_ = 0;
    }

    releaseAllHeldKeys();
    if (cfg_.lockOnDisconnect && hasVideoInfo_ && streamClient_.isConnected()) {
      streamClient_.sendSpecialAction(stream::SPECIAL_DISCONNECT_LOCK);
      ::usleep(50000);
    }

    persistWindowGeometry();
    updateShortcutInterceptState();

    if (notifyController) {
      ctrlClient_.sendDisconnect();
    }
    streamClient_.stop();
    ctrlClient_.close();

    if (hudCacheSurf_) { cairo_surface_destroy(hudCacheSurf_); hudCacheSurf_ = nullptr; }
    if (windowRoundedCss_) {
      if (GdkScreen* scr = gdk_screen_get_default()) {
        gtk_style_context_remove_provider_for_screen(scr, GTK_STYLE_PROVIDER(windowRoundedCss_));
      }
      g_object_unref(windowRoundedCss_);
      windowRoundedCss_ = nullptr;
    }
    if (blankCursor_) { g_object_unref(blankCursor_); blankCursor_ = nullptr; }
    if (imCtx_) { g_object_unref(imCtx_); imCtx_ = nullptr; }
#if defined(GDK_WINDOWING_WAYLAND) && defined(LDQ_HAVE_WAYLAND_LAYER_SHELL)
    waylandLayerPip_.detach();
#endif
    if (pipWin_) { gtk_widget_destroy(pipWin_); pipWin_ = nullptr; }
    if (mainWin_) { gtk_widget_destroy(mainWin_); mainWin_ = nullptr; }
    gtk_main_quit();
  }

  // ---------- Members ----------

  ViewerConfig cfg_;
  ViewerTelemetry telemetry_{};
  stream::VideoInfo videoInfo_{};
  stream::HostDisplayList displays_{};
  stream::HostEncoderList encoders_{};
  DesktopControlClient ctrlClient_;
  DirectStreamClient streamClient_;
  std::unique_ptr<MicrophoneCapture> micCapture_;
  std::unique_ptr<OpusMicEncoder> micOpusEncoder_;
  uint8_t micActiveCodec_ = stream::MIC_CODEC_PCM;
  guint micTimerId_ = 0;
  uint32_t micRequest_ = 0;
  int64_t micDeadline_ = 0;
  std::atomic<int64_t> micCaptureDeadline_{0};
  std::string micHint_ = "本机麦克风传到远端，仅本次会话";
  HudPanel hudPanel_;
  GtkRemoteCursorCache cursorCache_;

  GtkWidget* mainWin_ = nullptr;
  GtkWidget* headerBar_ = nullptr;
  GtkWidget* overlay_ = nullptr;
  GtkWidget* canvasArea_ = nullptr;
  GtkWidget* pipWin_ = nullptr;
  GtkWidget* pipCanvas_ = nullptr;
  GtkCssProvider* windowRoundedCss_ = nullptr;
  GtkIMContext* imCtx_ = nullptr;
  GtkClipboard* clipboard_ = nullptr;
  gulong clipSignalId_ = 0;

  DecodedVideoFrame uiFrame_{};
  uint64_t uiFrameSerial_ = 0;
  std::atomic<bool> redrawQueued_{false};
  cairo_surface_t* hudCacheSurf_ = nullptr;
  std::string hudCacheKey_;
  int hudCacheScale_ = 0;

  int normalW_ = 1280;
  int normalH_ = 800;
  int normalX_ = 0;
  int normalY_ = 0;
  bool hasNormalPos_ = false;
  bool restorePosPending_ = false;
  int restoreTargetX_ = 0;
  int restoreTargetY_ = 0;
  guint restoreIdleId_ = 0;
  int canvasW_ = 1280;
  int canvasH_ = 800;
  int lastStableCanvasW_ = 0;
  int lastStableCanvasH_ = 0;
  int pendingSnapW_ = 0;
  int pendingSnapH_ = 0;
  bool lastHintLocked_ = false;
  int lastHintFW_ = -1;
  int lastHintFH_ = -1;
  int lastHintNavH_ = -1;
  int lastHintAW_ = -1;
  int lastHintAH_ = -1;
  int lastHintMinW_ = -1;
  int sizingEdge_ = 0;
  int sizingCornerAxis_ = -1;
  double sizingStartRootX_ = 0.0;
  double sizingStartRootY_ = 0.0;
  long sizingStartL_ = 0;
  long sizingStartT_ = 0;
  long sizingStartR_ = 0;
  long sizingStartB_ = 0;
  int sizingFW_ = 0;
  int sizingFH_ = 0;
  int sizingNavH_ = 0;
  int sizingStartCW_ = 0;
  int sizingStartCH_ = 0;
  int sizingAW_ = 0;
  int sizingAH_ = 0;
  int lastAppliedMoveL_ = -99999;
  int lastAppliedMoveT_ = -99999;
  int hoverResizeEdge_ = 0;
  GdkWindow* hoverResizeWin_ = nullptr;
  int lastVideoW_ = 0;
  int lastVideoH_ = 0;
  bool initialMaximized_ = false;
  bool isMaximized_ = false;
  bool isMinimized_ = false;
  bool isTiled_ = false;
  bool roundedCorners_ = false;
  bool fullscreen_ = false;
  bool hasFocus_ = true;
  bool viewOnly_ = false;
  bool isFloating_ = false;
  bool preFloatingFullscreen_ = false;
  bool pipLarge_ = false;
  bool pipHover_ = false;
  int pipHoverBtn_ = -1;
  bool pipTabCollapsed_ = false;
  bool pipTabHover_ = false;
  bool pipDragging_ = false;
  bool pipResizing_ = false;
  GdkWindowEdge pipResizeEdge_ = GDK_WINDOW_EDGE_SOUTH_EAST;
  int pipResizeStartX_ = 0;
  int pipResizeStartY_ = 0;
  int pipResizeStartW_ = 480;
  int pipResizeStartH_ = 270;
  bool pipMoved_ = false;
  double pipDragStartRootX_ = 0.0;
  double pipDragStartRootY_ = 0.0;
  int pipDragStartWinX_ = 0;
  int pipDragStartWinY_ = 0;
  int pipLastDragRawX_ = 0;
  int pipLastDragRawY_ = 0;
  double pipDragStartPtrX_ = 0.0;
  double pipDragStartPtrY_ = 0.0;
  double pipLastPtrX_ = 0.0;
  double pipLastPtrY_ = 0.0;
  double pipDragAccumX_ = 0.0;
  double pipDragAccumY_ = 0.0;
  double pipPressLocalX_ = 0.0;
  double pipPressLocalY_ = 0.0;
  bool pipRelSawEvent_ = false;
  int64_t pipFallbackUnlockMs_ = 0;
  int pipUndockedW_ = 480;
  int pipUndockedH_ = 270;
  int pipUndockedCenterY_ = 540;
  stream::FloatingDockEdge pipDockEdge_ = stream::FloatingDockEdge::NONE;
  stream::FloatingDockEdge pipDragDockHint_ = stream::FloatingDockEdge::NONE;
  struct PipVelSample {
    int x = 0;
    int64_t ms = 0;
  };
  PipVelSample pipVelSamples_[6]{};
  int pipVelCount_ = 0;
  guint pipAutoHideTimerId_ = 0;
  guint pipDockSettleTimerId_ = 0;
  guint pipAnimTimerId_ = 0;
  bool pipAnimating_ = false;
  int pipAnimStartX_ = 0;
  int pipAnimStartY_ = 0;
  int pipAnimStartW_ = 0;
  int pipAnimStartH_ = 0;
  int pipAnimTargetX_ = 0;
  int pipAnimTargetY_ = 0;
  int pipAnimTargetW_ = 0;
  int pipAnimTargetH_ = 0;
  int64_t pipAnimStartMs_ = 0;
  int pipAnimDurationMs_ = 260;
  bool pipAnimSpringPop_ = false;
  stream::FloatingDockEdge pipAnimDockEdge_ = stream::FloatingDockEdge::NONE;
  int pipDockedFullW_ = 480;
  int pipDockedFullH_ = 270;
  int pipDockTargetX_ = 0;
  int pipDockTargetY_ = 0;
  int pipDockTargetW_ = 28;
  int pipDockTargetH_ = 84;
  int pipDockSettleTicks_ = 0;
  bool showStatsHud_ = true;
  bool hasVideoInfo_ = false;
  bool isAdaptingResolution_ = false;
  int64_t adaptingClearAtMs_ = 0;
  bool interceptPaused_ = false;
  bool ctrlAltChordArmed_ = false;
  bool x11KbdGrabbed_ = false;
  bool shuttingDown_ = false;
  bool testOpenPanelOnReady_ = false;

  bool reconnecting_ = false;
  bool hostUpdating_ = false;
  bool awaitingConsent_ = false;
  bool sessionEnded_ = false;
  bool autoRetryPaused_ = false;
  int64_t sessionStartMs_ = 0;
  int64_t waitStartMs_ = 0;
  int64_t lastAutoRetryMs_ = 0;
  int64_t autoRetryIntervalMs_ = 2500;
  uint64_t streamGen_ = 0;
  uint64_t tickCount_ = 0;

  uint32_t lastRequestedDynW_ = 0;
  uint32_t lastRequestedDynH_ = 0;
  guint resizeTimerId_ = 0;
  guint tickTimerId_ = 0;

  double streamFpsNow_ = 0.0;
  double streamRxMbps_ = 0.0;
  std::string streamCodecTag_;
  std::string networkLabel_;
  int64_t streamRetransTotal_ = -1;
  std::string statusNotice_;

  // Floating orb & Android bottom nav interaction
  double capsuleFraction_ = 0.5;
  bool hoverCapsule_ = false;
  bool hoverImeOrb_ = false;
  bool hoverMicOrb_ = false;
  bool hoveringHudChrome_ = false;
  bool draggingCapsule_ = false;
  bool draggingImeOrb_ = false;
  bool draggingMicOrb_ = false;
  bool capsuleDidDrag_ = false;
  std::atomic<float> micRawLevel_{0.0f};
  float micSmoothedLevel_ = 0.0f;
  float micLastDrawnLevel_ = 0.0f;
  bool suppressNextCanvasRelease_ = false;
  double capsuleDragStartY_ = 0.0;
  double capsuleDragOriginY_ = 0.0;

  bool androidNavPressed_ = false;
  bool androidNavSwiping_ = false;
  double androidNavDownX_ = 0.0;
  double androidNavDownY_ = 0.0;
  stream::AndroidLeftDragBoundsFilter androidDragFilter_;

  // Cursor state
  bool hadCursorUpdate_ = false;
  bool curCursorVisible_ = true;
  bool lastAppliedCursorVisible_ = true;
  bool nativeCursorApplied_ = true;
  uint16_t curCursorX_ = 0, curCursorY_ = 0;
  uint16_t curCursorW_ = 0, curCursorH_ = 0;
  uint16_t curCursorHotX_ = 0, curCursorHotY_ = 0;
  uint16_t remoteCursorRefHeightPx_ = 0;
  uint16_t remoteHostScalePercent_ = 0;
  uint16_t localArrowRefHeightPx_ = 0;
  int localArrowRefScale_ = 0;
  std::vector<uint8_t> curCursorRgba_;
  GdkCursor* blankCursor_ = nullptr;

  // Clipboard anti-echo
  std::string lastRemoteClipKey_;
  std::string lastSyncedLocalClipKey_;
  int64_t suppressLocalClipUntilMs_ = 0;

  // Input / IME
  std::set<uint32_t> heldKeys_;
  double smoothScrollAccX_ = 0.0;
  double smoothScrollAccY_ = 0.0;
  stream::CaretPosPacket remoteCaret_{};
  bool imeComposing_ = false;
  std::string imePreedit_;
  int imePreeditCursor_ = 0;

  // Toast
  GtkWidget* toastArea_ = nullptr;
  std::string toastText_;
  hud_fmt::HudNoticeTone toastTone_ = hud_fmt::HudNoticeTone::Info;
  int64_t toastStartMs_ = 0;
  int64_t toastHoldMs_ = 2600;
  int64_t toastExpireMs_ = 0;
  double toastAlpha_ = 0.0;
  guint toastAnimTimerId_ = 0;

#ifdef LDQ_HAVE_WAYLAND_SHORTCUTS_INHIBIT
  WaylandShortcutsInhibitor wlInhibitor_;
#endif
#if defined(GDK_WINDOWING_WAYLAND) && defined(LDQ_HAVE_WAYLAND_LAYER_SHELL)
  WaylandLayerPip waylandLayerPip_;
#endif
};

}  // namespace ldq_viewer

namespace {

bool fileReadable(const std::string& p) {
  return !p.empty() && ::access(p.c_str(), R_OK) == 0;
}

bool ensureX11BackendReadyForAndroid() {
  const char* disp = std::getenv("DISPLAY");
  if (!disp || disp[0] == '\0') return false;
  const char* curAuth = std::getenv("XAUTHORITY");
  if (curAuth && curAuth[0] != '\0' && fileReadable(curAuth)) return true;
  if (const char* home = std::getenv("HOME"); home && home[0] != '\0') {
    std::string p = std::string(home) + "/.Xauthority";
    if (fileReadable(p)) return true;
  }
  const char* runDir = std::getenv("XDG_RUNTIME_DIR");
  if (!runDir || runDir[0] == '\0') return false;
  DIR* dir = ::opendir(runDir);
  if (!dir) return false;
  std::string found;
  while (dirent* ent = ::readdir(dir)) {
    std::string name = ent->d_name;
    if (name.rfind("xauth_", 0) == 0 || name.rfind(".mutter-Xwaylandauth.", 0) == 0) {
      std::string cand = std::string(runDir) + "/" + name;
      if (fileReadable(cand)) {
        found = cand;
        break;
      }
    }
  }
  ::closedir(dir);
  if (!found.empty()) {
    g_setenv("XAUTHORITY", found.c_str(), TRUE);
    return true;
  }
  return false;
}

}  // namespace

int main(int argc, char** argv) {
  std::signal(SIGPIPE, SIG_IGN);

  ldq_viewer::ViewerConfig cfg{};
  bool readStdinInit = false;
  bool testOpenPanel = false;

  for (int i = 1; i < argc; ++i) {
    std::string arg = argv[i];
    if (arg == "--stdin-init") {
      readStdinInit = true;
    } else if (arg == "--test-open-panel") {
      testOpenPanel = true;
    } else if (arg == "--host" && i + 1 < argc) {
      cfg.host = argv[++i];
    } else if (arg == "--port" && i + 1 < argc) {
      cfg.port = std::atoi(argv[++i]);
    } else if (arg == "--name" && i + 1 < argc) {
      cfg.profileName = argv[++i];
    } else if (arg == "--width" && i + 1 < argc) {
      cfg.width = std::atoi(argv[++i]);
    } else if (arg == "--height" && i + 1 < argc) {
      cfg.height = std::atoi(argv[++i]);
    } else if (arg == "--scale" && i + 1 < argc) {
      cfg.scalePercent = std::atoi(argv[++i]);
    } else if (arg == "--windowed") {
      cfg.fullscreen = false;
    } else if (arg == "--fullscreen") {
      cfg.fullscreen = true;
    } else if (arg == "--intercept") {
      cfg.interceptSystemKeys = true;
    } else if (arg == "--no-intercept") {
      cfg.interceptSystemKeys = false;
    } else if (arg == "--token" && i + 1 < argc) {
      cfg.authToken = argv[++i];
    }
  }

  if (readStdinInit) {
    std::string line;
    if (std::getline(std::cin, line)) {
      if (!line.empty() && line.back() == '\r') line.pop_back();
      ldq_viewer::parseViewerConfigJson(line, cfg);
    }
  }

  if (cfg.host.empty()) {
    std::fprintf(stderr, "[ldq-remote-viewer] missing target host (--stdin-init or --host <ip>)\n");
    return 2;
  }

  g_set_prgname("ldq-remote-viewer");
  g_set_application_name("LDQ远程串流");
  if (cfg.isAndroidHost() && ensureX11BackendReadyForAndroid()) {
    // Wayland xdg_toplevel lacks an aspect-ratio lock protocol, so Android viewer windows
    // prefer X11/XWayland when available for real-time ICCCM PAspect resize locking.
    g_setenv("GDK_BACKEND", "x11,wayland", TRUE);
  }
  gtk_init(&argc, &argv);

  ldq_viewer::RemoteViewerApp app(std::move(cfg), testOpenPanel);
  app.run();
  return 0;
}
